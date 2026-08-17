// Package server implements the proxy's HTTP routing and the GET /v1/models
// handler with its filtered cache, mirroring src/server.ts and
// src/api/models.ts byte-for-byte where applicable.
package server

import (
	"bytes"
	"fmt"
	"io"
	"net/http"
	"sync"
	"sync/atomic"
	"time"

	"opencode-ai-free-proxy-golang/internal/auth"
	"opencode-ai-free-proxy-golang/internal/config"
	"opencode-ai-free-proxy-golang/internal/httputil"
	"opencode-ai-free-proxy-golang/internal/id"
	"opencode-ai-free-proxy-golang/internal/models"
	"opencode-ai-free-proxy-golang/internal/upstream"
)

// errorDetail mirrors the source's object-literal key order:
// message, then type, then code. Code is omitempty so the 404/502 payloads
// (which have no code key in the source) stay byte-exact.
type errorDetail struct {
	Message string `json:"message"`
	Type    string `json:"type"`
	Code    string `json:"code,omitempty"`
}

type errorBody struct {
	Error errorDetail `json:"error"`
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
// default Transport (DefaultTransport — decompression stays enabled on
// purpose, matching the source's Bun fetch behavior).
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

// ServeHTTP implements the strict routing order of src/server.ts (D9):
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

// serveModelsFailure is the shared degrade path (source catch block): serve
// the stale cache if present, otherwise a 502 with the deterministic message.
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

// handleChat forwards POST /v1/chat/completions verbatim: original body,
// UpstreamHeaders + per-request x-opencode-request/x-opencode-session ids
// + accept: */*; the upstream status, its Content-Type (when present) and
// CORS go back with the raw body streamed through.
//
// NOTE(T10): this is the basic forwarding shape. T10 will upgrade it to the
// full-fidelity path: 413 body limit (ReadBodyWithLimit), SSE heartbeat
// wrapping, gzip decompression/header stripping, and the exact 502 JSON.
func (s *Server) handleChat(w http.ResponseWriter, r *http.Request) {
	body, err := io.ReadAll(r.Body)
	if err != nil {
		// A read failure here leaves nothing to forward; respond like the
		// upstream-failure path (T10 owns the exact envelope).
		httputil.JSONResponse(w, http.StatusBadGateway, errorBody{
			Error: errorDetail{
				Message: "Upstream request failed: " + err.Error(),
				Type:    "upstream_error",
			},
		})
		return
	}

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
		httputil.JSONResponse(w, http.StatusBadGateway, errorBody{
			Error: errorDetail{
				Message: "Upstream request failed: " + err.Error(),
				Type:    "upstream_error",
			},
		})
		return
	}
	defer upstreamRes.Body.Close()

	h := w.Header()
	for k, vv := range httputil.CORSHeaders() {
		h[k] = vv
	}
	if ct := upstreamRes.Header.Get("Content-Type"); ct != "" {
		h.Set("Content-Type", ct)
	}
	// No Content-Length on purpose: neither upstream Content-Length nor a
	// computed one. Do not set Content-Encoding either (T10/F8/F10).
	w.WriteHeader(upstreamRes.StatusCode)
	io.Copy(w, upstreamRes.Body)
}
