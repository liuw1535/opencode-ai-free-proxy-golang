package server_test

import (
	"compress/gzip"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"regexp"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"opencode-ai-free-proxy-golang/internal/config"
	"opencode-ai-free-proxy-golang/internal/server"
	"opencode-ai-free-proxy-golang/internal/upstream"
)

// zenToken is the fake upstream auth token the tests inject.
const zenToken = "zen-token"

// modelsPayload carries one free and one non-free model, as the real Zen
// endpoint does. The exact bytes must stay valid JSON for FilterFreeModels.
const modelsPayload = `{"object":"list","data":[{"id":"deepseek-v4-flash-free","object":"model","created":1234567890,"owned_by":"opencode"},{"id":"gpt-4o","object":"model","created":1234567890,"owned_by":"openai"}]}`

// want404Body and want503Body are exact source-verbatim payloads (key order
// and absence of the code key in the 404 guaranteed by omitempty).
const want404Body = `{"error":{"message":"Not found: GET /nope","type":"not_found_error"}}`
const want503Body = `{"error":{"message":"Server is shutting down","type":"server_error","code":"server_shutting_down"}}`

// launch launches a fake upstream that serves modelsPayload and returns the
// server, the fake (with its request log), and a done func to clean up.
func launch(t *testing.T, upstreamStatus func() int, requestLog *[]*http.Request) (*server.Server, *httptest.Server) {
	t.Helper()
	fake := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if requestLog != nil {
			*requestLog = append(*requestLog, r)
		}
		status := http.StatusOK
		if upstreamStatus != nil {
			status = upstreamStatus()
		}
		if status >= 300 {
			http.Error(w, "upstream boom", status)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.Write([]byte(modelsPayload))
	}))
	srv := server.NewServer(
		config.LocalConfig{ApiKey: "", MaxBodySizeMb: 100, ModelsCacheTtlMs: 60000},
		config.UpstreamConfig{ZenAuthToken: zenToken, ModelsUrl: fake.URL + "/v1/models"},
	)
	return srv, fake
}

func do(t *testing.T, srv *server.Server, method, path string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(method, path, nil)
	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	return rec
}

func assertCORS(t *testing.T, h http.Header) {
	t.Helper()
	want := map[string]string{
		"Access-Control-Allow-Origin":  "*",
		"Access-Control-Allow-Methods": "GET, POST, OPTIONS",
		"Access-Control-Allow-Headers": "*",
	}
	for k, v := range want {
		if got := h.Get(k); got != v {
			t.Errorf("CORS header %q = %q, want %q", k, got, v)
		}
	}
}

// assertModelsFiltered parses the response body and asserts the semantic
// contract: every entry is -free, the free id is present, the non-free is
// absent, and the response itself was 200 with the right content-type.
func assertModelsFiltered(t *testing.T, rec *httptest.ResponseRecorder) {
	t.Helper()
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d (body %q)", rec.Code, rec.Body.String())
	}
	if got := rec.Header().Get("Content-Type"); got != "application/json" {
		t.Fatalf("content-type = %q, want %q", got, "application/json")
	}
	var body struct {
		Data []struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("response is not valid JSON: %v (%q)", err, rec.Body.String())
	}
	if len(body.Data) != 1 {
		t.Fatalf("expected exactly 1 model entry, got %d: %q", len(body.Data), rec.Body.String())
	}
	for _, m := range body.Data {
		if !strings.HasSuffix(m.ID, "-free") {
			t.Errorf("non-free model leaked through: %q", m.ID)
		}
	}
	if body.Data[0].ID != "deepseek-v4-flash-free" {
		t.Errorf("expected deepseek-v4-flash-free, got %q", body.Data[0].ID)
	}
}

// TestModelsCacheMissFetchesFiltersAndCaches is the happy path: cache miss
// hits the fake upstream, the response carries only -free models, and the
// upstream received the opencode CLI headers (UA, Bearer auth, accept).
func TestModelsCacheMissFetchesFiltersAndCaches(t *testing.T) {
	var logged []*http.Request
	srv, fake := launch(t, nil, &logged)
	defer fake.Close()

	rec := do(t, srv, http.MethodGet, "/v1/models")
	assertModelsFiltered(t, rec)
	assertCORS(t, rec.Header())

	if len(logged) != 1 {
		t.Fatalf("expected exactly 1 upstream request, got %d", len(logged))
	}
	got := logged[0]
	if got.Method != http.MethodGet {
		t.Errorf("upstream method = %q, want GET", got.Method)
	}
	if got.URL.Path != "/v1/models" {
		t.Errorf("upstream path = %q, want /v1/models", got.URL.Path)
	}
	if v := got.Header.Get("Authorization"); v != "Bearer "+zenToken {
		t.Errorf("authorization = %q, want %q", v, "Bearer "+zenToken)
	}
	if v := got.Header.Get("User-Agent"); v != upstream.UserAgent {
		t.Errorf("user-agent = %q, want %q", v, upstream.UserAgent)
	}
	if v := got.Header.Get("Accept"); v != "*/*" {
		t.Errorf("accept = %q, want %q", v, "*/*")
	}
}

// TestNocacheUpstream500YieldsDeterministic502 locks the degrade path with
// no cache: 502 carrying the exact deterministic message (D10).
func TestModelsUpstream500NoCacheYields502(t *testing.T) {
	srv, fake := launch(t, func() int { return http.StatusInternalServerError }, nil)
	defer fake.Close()

	rec := do(t, srv, http.MethodGet, "/v1/models")
	if rec.Code != http.StatusBadGateway {
		t.Fatalf("expected 502, got %d (body %q)", rec.Code, rec.Body.String())
	}
	body := rec.Body.String()
	const wantMsg = "Failed to fetch models: upstream /v1/models returned 500"
	if !strings.Contains(body, wantMsg) {
		t.Errorf("502 body %q must contain %q", body, wantMsg)
	}
	if !strings.Contains(body, `"type":"upstream_error"`) {
		t.Errorf("502 body %q must carry type upstream_error", body)
	}
	assertCORS(t, rec.Header())
}

// TestModelsStaleCacheServedOnUpstream500: after a successful fetch, an
// upstream 500 must still yield 200 with the *cached filtered* body.
func TestModelsStaleCacheServedOnUpstream500(t *testing.T) {
	var status atomic.Int64
	srv, fake := launch(t, func() int { return int(status.Load()) }, nil)
	defer fake.Close()

	status.Store(http.StatusOK)
	first := do(t, srv, http.MethodGet, "/v1/models")
	assertModelsFiltered(t, first)

	status.Store(http.StatusInternalServerError)
	second := do(t, srv, http.MethodGet, "/v1/models")
	if second.Code != http.StatusOK {
		t.Fatalf("stale cache must serve 200, got %d (body %q)", second.Code, second.Body.String())
	}
	if got := second.Header().Get("Content-Type"); got != "application/json" {
		t.Fatalf("stale cache content-type = %q, want application/json", got)
	}
	if second.Body.String() != first.Body.String() {
		t.Errorf("stale cache body differs from original cached body:\n  first %q\n  second %q",
			first.Body.String(), second.Body.String())
	}
	assertCORS(t, second.Header())
}

// TestModelsCacheHitServesWithoutUpstream proves the cache-hit branch never
// touches the network: the fake upstream is closed and the cached body still
// comes back 200.
func TestModelsCacheHitServesWithoutUpstream(t *testing.T) {
	srv, fake := launch(t, nil, nil)
	first := do(t, srv, http.MethodGet, "/v1/models")
	assertModelsFiltered(t, first)

	fake.Close() // upstream gone — cache must be self-sufficient

	second := do(t, srv, http.MethodGet, "/v1/models")
	if second.Code != http.StatusOK {
		t.Fatalf("cache hit must serve 200 without upstream, got %d (body %q)",
			second.Code, second.Body.String())
	}
	if second.Body.String() != first.Body.String() {
		t.Errorf("cache-hit body differs from first response:\n  first %q\n  second %q",
			first.Body.String(), second.Body.String())
	}
}

// TestModelsTtlExpiryRefetches injects a 1ms TTL and proves the second
// request re-fetches (upstream hit counter == 2).
func TestModelsTtlExpiryRefetches(t *testing.T) {
	var hits atomic.Int64
	fake := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		w.Header().Set("Content-Type", "application/json")
		w.Write([]byte(modelsPayload))
	}))
	defer fake.Close()

	srv := server.NewServer(
		config.LocalConfig{ApiKey: "", ModelsCacheTtlMs: 1},
		config.UpstreamConfig{ZenAuthToken: zenToken, ModelsUrl: fake.URL + "/v1/models"},
	)

	rec := do(t, srv, http.MethodGet, "/v1/models")
	assertModelsFiltered(t, rec)
	if hits.Load() != 1 {
		t.Fatalf("expected 1 upstream hit after first request, got %d", hits.Load())
	}

	time.Sleep(10 * time.Millisecond) // let the 1ms TTL lapse deterministically
	rec = do(t, srv, http.MethodGet, "/v1/models")
	assertModelsFiltered(t, rec)
	if hits.Load() != 2 {
		t.Fatalf("expired TTL must refetch: expected 2 upstream hits, got %d", hits.Load())
	}
}

// TestOptionsPreflight204 locks the CORS preflight branch: 204, empty body,
// exactly the three CORS headers — and no auth required.
func TestOptionsPreflight204(t *testing.T) {
	srv, fake := launch(t, nil, nil)
	defer fake.Close()

	req := httptest.NewRequest(http.MethodOptions, "/v1/models", nil)
	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, req)

	if rec.Code != http.StatusNoContent {
		t.Fatalf("expected 204, got %d", rec.Code)
	}
	if rec.Body.Len() != 0 {
		t.Fatalf("OPTIONS body must be empty, got %q", rec.Body.String())
	}
	assertCORS(t, rec.Header())
}

// TestUnknownPath404 locks the fallback: byte-exact source payload and the
// escaped path preserved in the message (D18/F9).
func TestUnknownPath404(t *testing.T) {
	srv, fake := launch(t, nil, nil)
	defer fake.Close()

	rec := do(t, srv, http.MethodGet, "/nope")
	if rec.Code != http.StatusNotFound {
		t.Fatalf("expected 404, got %d (body %q)", rec.Code, rec.Body.String())
	}
	if body := rec.Body.String(); body != want404Body {
		t.Errorf("404 body = %q, want %q", body, want404Body)
	}
	assertCORS(t, rec.Header())
}

// TestUnknownPath404KeepsPercentEncoding: routing compares the DECODED path,
// but the 404 message must preserve the raw escaped path.
func TestUnknownPath404KeepsPercentEncoding(t *testing.T) {
	srv, fake := launch(t, nil, nil)
	defer fake.Close()

	req := httptest.NewRequest(http.MethodGet, "/v1/model%20s", nil)
	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, req)

	if rec.Code != http.StatusNotFound {
		t.Fatalf("expected 404 (escaped path must not route), got %d", rec.Code)
	}
	body := rec.Body.String()
	if !strings.Contains(body, "GET /v1/model%20s") {
		t.Errorf("404 message must keep percent-encoding, body %q", body)
	}
}

// TestShuttingDown503 locks the shutdown gate: it precedes every other
// branch, so even a valid models request gets the exact 503 payload.
func TestShuttingDown503(t *testing.T) {
	srv, fake := launch(t, nil, nil)
	defer fake.Close()

	srv.SetShuttingDown(true)
	defer srv.SetShuttingDown(false)

	rec := do(t, srv, http.MethodGet, "/v1/models")
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("expected 503, got %d (body %q)", rec.Code, rec.Body.String())
	}
	if body := rec.Body.String(); body != want503Body {
		t.Errorf("503 body = %q, want %q", body, want503Body)
	}
	assertCORS(t, rec.Header())
}

func keyed(t *testing.T) (*server.Server, *httptest.Server) {
	t.Helper()
	fake := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Write([]byte(modelsPayload))
	}))
	srv := server.NewServer(
		config.LocalConfig{ApiKey: "secret", MaxBodySizeMb: 100, ModelsCacheTtlMs: 60000},
		config.UpstreamConfig{ZenAuthToken: zenToken, ModelsUrl: fake.URL + "/v1/models"},
	)
	return srv, fake
}

// TestWrongKey401BeforeRouting: with an apiKey set, a wrong key on a valid
// route must yield 401 — auth runs before any routing.
func TestWrongKey401BeforeRouting(t *testing.T) {
	srv, fake := keyed(t)
	defer fake.Close()

	req := httptest.NewRequest(http.MethodGet, "/v1/models", nil)
	req.Header.Set("Authorization", "Bearer wrong")
	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, req)

	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401, got %d (body %q)", rec.Code, rec.Body.String())
	}
	if body := rec.Body.String(); !strings.Contains(body, "invalid_api_key") {
		t.Errorf("401 body must carry invalid_api_key, got %q", body)
	}
	assertCORS(t, rec.Header())
	if got := rec.Header().Get("WWW-Authenticate"); got != "Bearer" {
		t.Errorf("www-authenticate = %q, want Bearer", got)
	}
}

// TestWrongKeyUnknownPath401Not404: unknown paths are still gated by auth —
// the 401 must win over the 404.
func TestWrongKeyUnknownPath401Not404(t *testing.T) {
	srv, fake := keyed(t)
	defer fake.Close()

	req := httptest.NewRequest(http.MethodGet, "/nope", nil)
	req.Header.Set("Authorization", "Bearer wrong")
	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, req)

	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("unknown path with wrong key must be 401 not 404, got %d (body %q)",
			rec.Code, rec.Body.String())
	}
	if strings.Contains(rec.Body.String(), "Not found") {
		t.Errorf("401 must not leak the 404 payload, got %q", rec.Body.String())
	}
}

// TestCorrectKeyAuthorizedServesModels: a correct Bearer key on the models
// route passes auth and reaches the handler.
func TestCorrectKeyAuthorizedServesModels(t *testing.T) {
	srv, fake := keyed(t)
	defer fake.Close()

	req := httptest.NewRequest(http.MethodGet, "/v1/models", nil)
	req.Header.Set("Authorization", "Bearer secret")
	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, req)

	assertModelsFiltered(t, rec)
	assertCORS(t, rec.Header())
}

// TestChatForwardBasic is the T9 shape of handleChat: the body reaches the
// upstream byte-identical with the opencode ids headers, and the upstream
// status/content-type/CORS come back with the body streamed through. T10
// owns 413/SSE/gzip/502 fidelity.
func TestChatForwardBasic(t *testing.T) {
	var logged []*http.Request
	var upstreamGotBody []byte
	fake := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		logged = append(logged, r)
		upstreamGotBody, _ = io.ReadAll(r.Body)
		w.Header().Set("Content-Type", "application/json")
		w.Write([]byte(`{"id":"zen-reply","ok":true}`))
	}))
	defer fake.Close()

	srv := server.NewServer(
		config.LocalConfig{ApiKey: "", MaxBodySizeMb: 100, ModelsCacheTtlMs: 60000},
		config.UpstreamConfig{ZenAuthToken: zenToken, ChatUrl: fake.URL + "/v1/chat/completions"},
	)

	const payload = `{"model":"deepseek-v4-flash-free","messages":[{"role":"user","content":"hi"}]}`
	req := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(payload))
	req.Header.Set("Authorization", "Bearer ignored") // local auth is disabled
	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d (body %q)", rec.Code, rec.Body.String())
	}
	if got := rec.Header().Get("Content-Type"); got != "application/json" {
		t.Errorf("content-type = %q, want upstream's application/json", got)
	}
	if got := rec.Body.String(); got != `{"id":"zen-reply","ok":true}` {
		t.Errorf("forwarded body = %q, want the upstream echo", got)
	}
	assertCORS(t, rec.Header())

	if len(logged) != 1 {
		t.Fatalf("expected 1 upstream chat request, got %d", len(logged))
	}
	got := logged[0]
	if got.Method != http.MethodPost {
		t.Errorf("upstream method = %q, want POST", got.Method)
	}
	if got.URL.Path != "/v1/chat/completions" {
		t.Errorf("upstream path = %q", got.URL.Path)
	}
	if v := got.Header.Get("Authorization"); v != "Bearer "+zenToken {
		t.Errorf("authorization = %q, want %q", v, "Bearer "+zenToken)
	}
	if v := got.Header.Get("User-Agent"); v != upstream.UserAgent {
		t.Errorf("user-agent = %q, want %q", v, upstream.UserAgent)
	}
	if v := got.Header.Get("X-Opencode-Client"); v != "cli" {
		t.Errorf("x-opencode-client = %q, want cli", v)
	}
	if v := got.Header.Get("X-Opencode-Project"); v != "global" {
		t.Errorf("x-opencode-project = %q, want global", v)
	}
	if v := got.Header.Get("Accept"); v != "*/*" {
		t.Errorf("accept = %q, want */*", v)
	}
	idRe := regexp.MustCompile(`^[0-9a-zA-Z]{24}$`)
	for key, wantPrefix := range map[string]string{
		"X-Opencode-Request": "msg",
		"X-Opencode-Session": "ses",
	} {
		v := got.Header.Get(key)
		if !strings.HasPrefix(v, wantPrefix+"_") || !idRe.MatchString(strings.TrimPrefix(v, wantPrefix+"_")) {
			t.Errorf("header %s = %q, want %s_<24 base62>", key, v, wantPrefix)
		}
	}
	if got.Header.Get("X-Opencode-Request") == got.Header.Get("X-Opencode-Session") {
		t.Error("msg and ses ids must differ")
	}
	if string(upstreamGotBody) != payload {
		t.Errorf("upstream body = %q, want verbatim %q", string(upstreamGotBody), payload)
	}
}

// TestChatForwardSanitizesDeveloperRole: a message with the out-of-whitelist
// "developer" role reaches the upstream rewritten to "system", while the
// whitelisted roles and the rest of the body survive unchanged.
func TestChatForwardSanitizesDeveloperRole(t *testing.T) {
	var upstreamGotBody []byte
	fake := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		upstreamGotBody, _ = io.ReadAll(r.Body)
		w.Header().Set("Content-Type", "application/json")
		w.Write([]byte(`{"id":"zen-reply","ok":true}`))
	}))
	defer fake.Close()

	srv := server.NewServer(
		config.LocalConfig{ApiKey: "", MaxBodySizeMb: 100, ModelsCacheTtlMs: 60000},
		config.UpstreamConfig{ZenAuthToken: zenToken, ChatUrl: fake.URL + "/v1/chat/completions"},
	)

	payload := `{"model":"deepseek-v4-flash-free","stream":false,"messages":[` +
		`{"role":"developer","content":"plan"}` +
		`,{"role":"user","content":"hello"}` +
		`,{"role":"assistant","content":"world"}` +
		`,{"role":"system","content":"sys"}` +
		`,{"role":"tool","tool_call_id":"t1","content":"result"}]}`
	req := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(payload))
	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d (body %q)", rec.Code, rec.Body.String())
	}

	var got struct {
		Model    string `json:"model"`
		Stream   bool   `json:"stream"`
		Messages []struct {
			Role    string `json:"role"`
			Content string `json:"content"`
		} `json:"messages"`
	}
	if err := json.Unmarshal(upstreamGotBody, &got); err != nil {
		t.Fatalf("upstream body is not valid JSON: %v\nbody: %s", err, upstreamGotBody)
	}
	if got.Model != "deepseek-v4-flash-free" {
		t.Errorf("model = %q, want deepseek-v4-flash-free", got.Model)
	}
	if got.Stream {
		t.Errorf("stream = true, want false (other fields must survive)")
	}
	if len(got.Messages) != 5 {
		t.Fatalf("messages count = %d, want 5", len(got.Messages))
	}
	wantRoles := []string{"system", "user", "assistant", "system", "tool"}
	for i, want := range wantRoles {
		if got.Messages[i].Role != want {
			t.Errorf("messages[%d].role = %q, want %q", i, got.Messages[i].Role, want)
		}
	}
	if got.Messages[0].Content != "plan" {
		t.Errorf("developer message content = %q, want %q (rewrite must not touch content)", got.Messages[0].Content, "plan")
	}
}

// TestChatForwardKeepsAllowedRolesVerbatim: a body whose roles are all inside
// the whitelist is forwarded byte-identical (no re-marshaling on the hot path).
func TestChatForwardKeepsAllowedRolesVerbatim(t *testing.T) {
	var upstreamGotBody []byte
	fake := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		upstreamGotBody, _ = io.ReadAll(r.Body)
		w.Header().Set("Content-Type", "application/json")
		w.Write([]byte(`{}`))
	}))
	defer fake.Close()

	srv := server.NewServer(
		config.LocalConfig{ApiKey: "", MaxBodySizeMb: 100, ModelsCacheTtlMs: 60000},
		config.UpstreamConfig{ZenAuthToken: zenToken, ChatUrl: fake.URL + "/v1/chat/completions"},
	)

	payload := `{"model":"deepseek-v4-flash-free","messages":[` +
		`{"role":"user","content":"hello"}` +
		`,{"role":"assistant","content":"world"}` +
		`,{"role":"system","content":"sys"}` +
		`,{"role":"tool","tool_call_id":"t1","content":"result"}]}`
	req := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(payload))
	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d (body %q)", rec.Code, rec.Body.String())
	}
	if string(upstreamGotBody) != payload {
		t.Errorf("upstream body = %q, want verbatim %q", string(upstreamGotBody), payload)
	}
}

// want413Body is the exact source-verbatim over-limit payload; param must be
// JSON null (a nil *string marshals as null, never omitted).
const want413Body = `{"error":{"message":"Request body exceeds the maximum allowed size of 100 MB","type":"invalid_request_error","param":null,"code":"request_too_large"}}`

// TestChat413ContentLengthOverLimit: Content-Length beyond MaxBodySizeMb
// short-circuits inside ReadBodyWithLimit (body untouched) straight into the
// fixed 413 JSON with param: null.
func TestChat413ContentLengthOverLimit(t *testing.T) {
	srv := server.NewServer(
		config.LocalConfig{ApiKey: "", MaxBodySizeMb: 100, ModelsCacheTtlMs: 60000},
		config.UpstreamConfig{ZenAuthToken: zenToken},
	)

	req := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(`{"small":true}`))
	req.ContentLength = 100*1024*1024 + 1 // bigger than the cap, no real body needed
	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, req)

	if rec.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("expected 413, got %d (body %q)", rec.Code, rec.Body.String())
	}
	if body := rec.Body.String(); body != want413Body {
		t.Errorf("413 body = %q, want %q", body, want413Body)
	}
	var parsed struct {
		Error struct {
			Param any `json:"param"`
		} `json:"error"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &parsed); err != nil {
		t.Fatalf("413 body is not valid JSON: %v", err)
	}
	if parsed.Error.Param != nil {
		t.Errorf("param must be JSON null, got %v", parsed.Error.Param)
	}
	assertCORS(t, rec.Header())
}

// TestChatSseHeartbeatAfterData: the fake upstream streams text/event-stream
// with an idle gap > the 10ms heartbeat interval — the recorder must see
// data first, then ": ping\n\n", then more data (channel + 1s guard), and
// the Heartbeat read goroutine must converge back to the baseline count.
func TestChatSseHeartbeatAfterData(t *testing.T) {
	fake := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		fl := w.(http.Flusher)
		io.WriteString(w, "data: a\n\n")
		fl.Flush()
		time.Sleep(50 * time.Millisecond) // idle >> 10ms interval → pings fire
		io.WriteString(w, "data: b\n\n")
		fl.Flush()
	}))
	defer fake.Close()

	srv := server.NewServer(
		config.LocalConfig{ApiKey: "", MaxBodySizeMb: 100, ModelsCacheTtlMs: 60000, HeartbeatIntervalMs: 10},
		config.UpstreamConfig{ZenAuthToken: zenToken, ChatUrl: fake.URL + "/v1/chat/completions"},
	)

	baseline := runtime.NumGoroutine()

	req := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(`{}`))
	rec := httptest.NewRecorder()
	done := make(chan struct{})
	go func() {
		srv.ServeHTTP(rec, req)
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(1 * time.Second):
		t.Fatal("SSE chat handler must finish once the upstream stream closes (1s guard)")
	}

	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d (body %q)", rec.Code, rec.Body.String())
	}
	if got := rec.Header().Get("Content-Type"); got != "text/event-stream" {
		t.Errorf("content-type = %q, want text/event-stream", got)
	}
	assertCORS(t, rec.Header())

	body := rec.Body.String()
	iA := strings.Index(body, "data: a\n\n")
	iPing := strings.Index(body, ": ping\n\n")
	iB := strings.Index(body, "data: b\n\n")
	if iA < 0 || iPing < 0 || iB < 0 {
		t.Fatalf("body missing markers (data / ping / data), got %q", body)
	}
	if !(iA < iPing && iPing < iB) {
		t.Fatalf("expected data before ping before data, got %q", body)
	}

	// Goroutine convergence (race-free substitute on android/arm64): the
	// Heartbeat reader loop must be gone once the stream ended. Drop the
	// transport's idle keep-alive conn first so its persistConn machinery
	// (client readLoop + server conn goroutine) doesn't pollute the count —
	// Heartbeat's own readLoop (T8) has already converged by now.
	srv.CloseIdleConnections()
	deadline := time.Now().Add(1 * time.Second)
	for time.Now().Before(deadline) {
		if runtime.NumGoroutine() <= baseline {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("goroutines did not converge back to baseline %d (now %d)",
		baseline, runtime.NumGoroutine())
}

// TestChatGzipDecompressed: the fake upstream serves a gzipped body with
// Content-Encoding: gzip. Go's default transport (Accept-Encoding added by
// itself, F10) must decompress transparently and strip
// content-encoding/content-length — the recorder must receive plain text
// and neither header.
func TestChatGzipDecompressed(t *testing.T) {
	gotAcceptEncoding := make(chan string, 1)
	fake := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAcceptEncoding <- r.Header.Get("Accept-Encoding")
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Content-Encoding", "gzip")
		gz := gzip.NewWriter(w)
		gz.Write([]byte(`{"compressed":true,"n":1}`))
		gz.Close()
	}))
	defer fake.Close()

	srv := server.NewServer(
		config.LocalConfig{ApiKey: "", MaxBodySizeMb: 100, ModelsCacheTtlMs: 60000},
		config.UpstreamConfig{ZenAuthToken: zenToken, ChatUrl: fake.URL + "/v1/chat/completions"},
	)

	rec := do(t, srv, http.MethodPost, "/v1/chat/completions")

	// If the transport has decompressed transparently, the response is the
	// plain upstream text with no encoding/length headers on our side.
	if got := rec.Body.String(); got != `{"compressed":true,"n":1}` {
		t.Errorf("body = %q, want the decompressed upstream text", got)
	}
	if v := rec.Header().Get("Content-Encoding"); v != "" {
		t.Errorf("content-encoding must not be copied, got %q", v)
	}
	if v := rec.Header().Get("Content-Length"); v != "" {
		t.Errorf("content-length must not be copied, got %q", v)
	}
	assertCORS(t, rec.Header())

	select {
	case v := <-gotAcceptEncoding:
		if !strings.Contains(v, "gzip") {
			t.Errorf("transport must advertise Accept-Encoding: gzip, got %q", v)
		}
	default:
		t.Error("fake upstream never saw the request")
	}
}

// TestChatUpstreamStatusPassthrough: a non-2xx upstream is a SUCCESSFUL
// request — its status and body are streamed through verbatim (source
// chat.ts line 80: status: upstreamRes.status). The 502 envelope is reserved
// for transport-level failures only (test below).
func TestChatUpstreamStatusPassthrough(t *testing.T) {
	fake := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusInternalServerError)
		w.Write([]byte(`{"error":{"message":"upstream exploded"}}`))
	}))
	defer fake.Close()

	srv := server.NewServer(
		config.LocalConfig{ApiKey: "", MaxBodySizeMb: 100, ModelsCacheTtlMs: 60000},
		config.UpstreamConfig{ZenAuthToken: zenToken, ChatUrl: fake.URL + "/v1/chat/completions"},
	)

	rec := do(t, srv, http.MethodPost, "/v1/chat/completions")
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("upstream 500 must be copied verbatim, got %d (body %q)",
			rec.Code, rec.Body.String())
	}
	if got := rec.Body.String(); got != `{"error":{"message":"upstream exploded"}}` {
		t.Errorf("body = %q, want the upstream error body verbatim", got)
	}
	if strings.Contains(rec.Body.String(), "upstream_error") {
		t.Error("non-2xx upstream must NOT be wrapped in the 502 envelope (1:1 parity)")
	}
	assertCORS(t, rec.Header())
}

// TestChatNonSseIoCopyNoPing: a plain application/json upstream with a
// heartbeat interval configured must be a pure io.Copy — no ": ping" ever.
func TestChatNonSseIoCopyNoPing(t *testing.T) {
	fake := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Write([]byte(`{"id":"x-1"}`))
	}))
	defer fake.Close()

	srv := server.NewServer(
		config.LocalConfig{ApiKey: "", MaxBodySizeMb: 100, ModelsCacheTtlMs: 60000, HeartbeatIntervalMs: 10},
		config.UpstreamConfig{ZenAuthToken: zenToken, ChatUrl: fake.URL + "/v1/chat/completions"},
	)

	rec := do(t, srv, http.MethodPost, "/v1/chat/completions")
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d (body %q)", rec.Code, rec.Body.String())
	}
	if got := rec.Body.String(); got != `{"id":"x-1"}` {
		t.Errorf("body = %q, want the raw upstream text", got)
	}
	if strings.Contains(rec.Body.String(), ": ping") {
		t.Error("non-SSE responses must never carry heartbeats")
	}
	assertCORS(t, rec.Header())
}

// TestChatSseWithoutHeartbeatInterval: even with an SSE content-type, a zero
// HeartbeatIntervalMs disables the wrapper — plain io.Copy, no ping.
func TestChatSseWithoutHeartbeatInterval(t *testing.T) {
	fake := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.Write([]byte("data: c\n\n"))
	}))
	defer fake.Close()

	srv := server.NewServer(
		config.LocalConfig{ApiKey: "", MaxBodySizeMb: 100, ModelsCacheTtlMs: 60000, HeartbeatIntervalMs: 0},
		config.UpstreamConfig{ZenAuthToken: zenToken, ChatUrl: fake.URL + "/v1/chat/completions"},
	)

	rec := do(t, srv, http.MethodPost, "/v1/chat/completions")
	if got := rec.Body.String(); got != "data: c\n\n" {
		t.Errorf("body = %q, want the raw SSE text with no injected ping", got)
	}
	if strings.Contains(rec.Body.String(), ": ping") {
		t.Error("HeartbeatIntervalMs=0 must disable heartbeats")
	}
}

// TestChatUpstreamClosed502: a transport-level failure (upstream already
// closed) yields the exact 502 envelope with the Go-native error text
// (D10) and type upstream_error.
func TestChatUpstreamClosed502(t *testing.T) {
	fake := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	chatURL := fake.URL + "/v1/chat/completions"
	fake.Close()

	srv := server.NewServer(
		config.LocalConfig{ApiKey: "", MaxBodySizeMb: 100, ModelsCacheTtlMs: 60000},
		config.UpstreamConfig{ZenAuthToken: zenToken, ChatUrl: chatURL},
	)

	rec := do(t, srv, http.MethodPost, "/v1/chat/completions")
	if rec.Code != http.StatusBadGateway {
		t.Fatalf("expected 502, got %d (body %q)", rec.Code, rec.Body.String())
	}
	body := rec.Body.String()
	if !strings.HasPrefix(body, `{"error":{"message":"Upstream request failed: `) {
		t.Errorf("502 body must carry the Go-native error text, got %q", body)
	}
	if !strings.Contains(body, "upstream_error") {
		t.Errorf("502 body must carry type upstream_error, got %q", body)
	}
	assertCORS(t, rec.Header())
}
