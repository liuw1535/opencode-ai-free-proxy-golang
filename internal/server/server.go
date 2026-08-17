// Package server implements the proxy's HTTP routing and the GET /v1/models
// handler with its filtered cache, keeping wire responses byte-exact.
package server

import (
	"bytes"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"opencode-ai-free-proxy-golang/internal/auth"
	"opencode-ai-free-proxy-golang/internal/config"
	"opencode-ai-free-proxy-golang/internal/httputil"
	"opencode-ai-free-proxy-golang/internal/id"
	"opencode-ai-free-proxy-golang/internal/models"
	"opencode-ai-free-proxy-golang/internal/sse"
	"opencode-ai-free-proxy-golang/internal/upstream"
)

// errorDetail keeps the fixed key order message, then type, then code.
// Code is omitempty so the 404/502 payloads (which have no code key)
// stay byte-exact.
type errorDetail struct {
	Message string `json:"message"`
	Type    string `json:"type"`
	Code    string `json:"code,omitempty"`
}

type errorBody struct {
	Error errorDetail `json:"error"`
}

// chatErrorDetail mirrors the 413 object literal: message, type, param,
// code. It must be a separate type because the param key is REQUIRED as
// JSON null — omitempty on a nil *string would drop the key entirely.
type chatErrorDetail struct {
	Message string  `json:"message"`
	Type    string  `json:"type"`
	Param   *string `json:"param"`
	Code    string  `json:"code"`
}

type chatErrorBody struct {
	Error chatErrorDetail `json:"error"`
}

// Server routes requests and owns the /v1/models cache. Cache fields are
// guarded by mu; fetching happens OUTSIDE the lock (no singleflight, no
// request coalescing — D13), so concurrent cache misses each hit upstream.
type Server struct {
	local          config.LocalConfig
	upstream       config.UpstreamConfig
	client         *http.Client
	mu             sync.Mutex
	cacheBody      []byte
	cacheExpiresAt int64 // UnixMilli deadline, written under mu
	shuttingDown   atomic.Bool
}

// NewServer builds a proxy server. The http.Client has a zero timeout and the
// default Transport; decompression stays enabled on purpose.
func NewServer(local config.LocalConfig, upstream config.UpstreamConfig) *Server {
	return &Server{
		local:    local,
		upstream: upstream,
		client:   &http.Client{Transport: http.DefaultTransport},
	}
}

// SetShuttingDown flips the 503 gate used by graceful shutdown (T12) and by
// the integration tests.
func (s *Server) SetShuttingDown(b bool) {
	s.shuttingDown.Store(b)
}

// CloseIdleConnections closes the underlying client's idle keep-alive connections.
func (s *Server) CloseIdleConnections() {
	s.client.CloseIdleConnections()
}

// ServeHTTP implements the strict routing order (D9):
// 1. shutting down → 503, 2. OPTIONS → 204, 3. auth (401 before routing),
// 4. GET /v1/models, 5. POST /v1/chat/completions, 6. everything else → 404.
func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if s.shuttingDown.Load() {
		httputil.JSONResponse(w, http.StatusServiceUnavailable, errorBody{
			Error: errorDetail{
				Message: "Server is shutting down",
				Type:    "server_error",
				Code:    "server_shutting_down",
			},
		})
		return
	}

	if r.Method == http.MethodOptions {
		h := w.Header()
		for k, vv := range httputil.CORSHeaders() {
			h[k] = vv
		}
		w.WriteHeader(http.StatusNoContent)
		return
	}

	// Local API key check (skipped for CORS preflight). When apiKey is set,
	// unauthorized requests — including unknown paths — get 401, never 404.
	if !auth.RequireAuth(w, r, s.local.ApiKey) {
		return
	}

	// Routing predicates use the DECODED path (r.URL.Path); the 404 message
	// uses r.URL.EscapedPath() to preserve percent-encoding (D18/F9).
	switch {
	case r.Method == http.MethodGet && r.URL.Path == "/v1/models":
		s.handleModels(w, r)
	case r.Method == http.MethodPost && r.URL.Path == "/v1/chat/completions":
		s.handleChat(w, r)
	default:
		httputil.JSONResponse(w, http.StatusNotFound, errorBody{
			Error: errorDetail{
				Message: "Not found: " + r.Method + " " + r.URL.EscapedPath(),
				Type:    "not_found_error",
			},
		})
	}
}

// handleModels proxies GET /v1/models: upstream fetch → FilterFreeModels →
// cache (expires at now + ModelsCacheTtlMs); a stale cache is served on any
// upstream failure; with no cache a deterministic 502 is returned (D10).
func (s *Server) handleModels(w http.ResponseWriter, r *http.Request) {
	now := time.Now().UnixMilli()

	s.mu.Lock()
	valid := s.cacheBody != nil && now < s.cacheExpiresAt
	cached := s.cacheBody
	s.mu.Unlock()
	if valid {
		writeModelsOK(w, cached)
		return
	}

	headers := upstream.UpstreamHeaders(s.upstream.ZenAuthToken)
	headers.Set("accept", "*/*")

	req, err := http.NewRequest(http.MethodGet, s.upstream.ModelsUrl, nil)
	if err != nil {
		s.serveModelsFailure(w, err.Error())
		return
	}
	req.Header = headers

	upstreamRes, err := s.client.Do(req)
	if err != nil {
		// Go-native network error text (D10).
		s.serveModelsFailure(w, err.Error())
		return
	}
	defer upstreamRes.Body.Close()

	if upstreamRes.StatusCode < 200 || upstreamRes.StatusCode > 299 {
		// Deterministic message built with fmt (D10): non-2xx must not
		// surface as an opaque network error.
		s.serveModelsFailure(w, fmt.Sprintf(
			"upstream /v1/models returned %d", upstreamRes.StatusCode))
		return
	}

	body, err := io.ReadAll(upstreamRes.Body)
	if err != nil {
		s.serveModelsFailure(w, err.Error())
		return
	}

	filtered := models.FilterFreeModels(body)

	// Lock protects only the cache fields; the fetch happened outside it.
	s.mu.Lock()
	s.cacheBody = filtered
	s.cacheExpiresAt = time.Now().UnixMilli() + s.local.ModelsCacheTtlMs
	s.mu.Unlock()

	writeModelsOK(w, filtered)
}

// serveModelsFailure is the shared degrade path: serve the stale cache if
// present, otherwise a 502 with the deterministic message.
func (s *Server) serveModelsFailure(w http.ResponseWriter, msg string) {
	s.mu.Lock()
	cached := s.cacheBody
	hasCache := cached != nil
	s.mu.Unlock()

	if hasCache {
		writeModelsOK(w, cached)
		return
	}
	httputil.JSONResponse(w, http.StatusBadGateway, errorBody{
		Error: errorDetail{
			Message: "Failed to fetch models: " + msg,
			Type:    "upstream_error",
		},
	})
}

// writeModelsOK emits 200 + application/json + CORS with the already-filtered
// cached or fresh body (never re-filtered).
func writeModelsOK(w http.ResponseWriter, body []byte) {
	h := w.Header()
	h.Set("Content-Type", "application/json")
	for k, vv := range httputil.CORSHeaders() {
		h[k] = vv
	}
	w.WriteHeader(http.StatusOK)
	w.Write(body)
}

// handleChat forwards POST /v1/chat/completions verbatim: the request body is
// read under the MaxBodySizeMb cap (over-limit → 413), then POSTed to the
// upstream with the opencode CLI headers plus per-request
// x-opencode-request / x-opencode-session ids. The upstream status, its
// Content-Type (when present) and CORS go back; the body is copied through —
// raw for non-SSE responses, wrapped with SSE heartbeats when the upstream
// streams text/event-stream and HeartbeatIntervalMs > 0 (F1/F2/F16).
//
// Hop-by-hop headers are never copied or set: no Accept-Encoding is added by
// us — Go's default transport advertises gzip itself and transparently
// decompresses the response while stripping Content-Encoding and
// Content-Length (F10). No Content-Encoding, no Content-Length on our side
// either; when the upstream omits Content-Type, Go may sniff the body (F8).
// client.Do failures (network-level) yield the 502 envelope (D10); a
// non-2xx upstream status is a successful request and is streamed through
// verbatim. All paths close the upstream body (F15/M3).
func (s *Server) handleChat(w http.ResponseWriter, r *http.Request) {
	maxBodyBytes := int64(s.local.MaxBodySizeMb) * 1024 * 1024

	body, ok := httputil.ReadBodyWithLimit(r, maxBodyBytes)
	if !ok {
		// Over the cap (Content-Length precheck short-circuits without
		// touching the body, or the read limit tripped). Release the body
		// before responding (M7).
		r.Body.Close()
		httputil.JSONResponse(w, http.StatusRequestEntityTooLarge, chatErrorBody{
			Error: chatErrorDetail{
				Message: fmt.Sprintf(
					"Request body exceeds the maximum allowed size of %d MB",
					s.local.MaxBodySizeMb),
				Type:  "invalid_request_error",
				Param: nil, // marshals as JSON null
				Code:  "request_too_large",
			},
		})
		return
	}

	// Rewrite out-of-whitelist message roles (e.g. "developer") to "system"
	// before forwarding; bodies whose roles are all allowed pass through
	// verbatim.
	body = sanitizeMessageRoles(body)

	req, err := http.NewRequest(http.MethodPost, s.upstream.ChatUrl, bytes.NewReader(body))
	if err != nil {
		httputil.JSONResponse(w, http.StatusBadGateway, errorBody{
			Error: errorDetail{
				Message: "Upstream request failed: " + err.Error(),
				Type:    "upstream_error",
			},
		})
		return
	}
	headers := upstream.UpstreamHeaders(s.upstream.ZenAuthToken)
	headers.Set("x-opencode-request", id.GenerateID("msg"))
	headers.Set("x-opencode-session", id.GenerateID("ses"))
	headers.Set("accept", "*/*")
	req.Header = headers

	upstreamRes, err := s.client.Do(req)
	if err != nil {
		// Go-native error text (D10): the upstream was unreachable or the
		// transport failed — this is the only 502 path.
		httputil.JSONResponse(w, http.StatusBadGateway, errorBody{
			Error: errorDetail{
				Message: "Upstream request failed: " + err.Error(),
				Type:    "upstream_error",
			},
		})
		return
	}
	// Every path closes the upstream body (F15/M3); both Heartbeat and
	// io.Copy return only once the read loop has converged.
	defer upstreamRes.Body.Close()

	// Entry assertion (F1): net/http response writers and
	// httptest.ResponseRecorder always implement Flusher; if one ever
	// didn't, fail with 500 instead of panicking.
	flusher, ok := w.(http.Flusher)
	if !ok {
		httputil.JSONResponse(w, http.StatusInternalServerError, errorBody{
			Error: errorDetail{
				Message: "Response writer does not support flushing",
				Type:    "server_error",
			},
		})
		return
	}

	ct := upstreamRes.Header.Get("Content-Type")
	isSse := strings.Contains(ct, "text/event-stream") &&
		upstreamRes.Body != nil && s.local.HeartbeatIntervalMs > 0

	h := w.Header()
	for k, vv := range httputil.CORSHeaders() {
		h[k] = vv
	}
	if ct != "" {
		h.Set("Content-Type", ct)
	}

	w.WriteHeader(upstreamRes.StatusCode)
	if isSse {
		sse.Heartbeat(r.Context(), w, flusher.Flush, upstreamRes.Body,
			time.Duration(s.local.HeartbeatIntervalMs)*time.Millisecond)
		return
	}
	io.Copy(w, upstreamRes.Body)
}
