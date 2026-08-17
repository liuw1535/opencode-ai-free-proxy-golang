package auth_test

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"opencode-ai-free-proxy-golang/internal/auth"
)

// want401Body is the authoritative 401 payload, asserted byte for byte.
const want401Body = `{"error":{"message":"Invalid API key provided","type":"invalid_request_error","code":"invalid_api_key"}}`

func TestEmptyAPIKeyDisablesAuthEntirely(t *testing.T) {
	req := httptest.NewRequest(http.MethodGet, "/v1/models", nil)
	rec := httptest.NewRecorder()
	if !auth.RequireAuth(rec, req, "") {
		t.Fatal("empty apiKey must disable auth (requireAuth returns null)")
	}
	if rec.Code != http.StatusOK {
		t.Fatalf("no 401 may be written when auth is disabled, got code %d", rec.Code)
	}
	if rec.Body.Len() != 0 {
		t.Fatalf("no response body expected, got %q", rec.Body.String())
	}
	if rec.Header().Get("WWW-Authenticate") != "" {
		t.Fatal("WWW-Authenticate must not be set when auth is disabled")
	}
}

func TestExactBearerMatchIsAuthorized(t *testing.T) {
	// Header key written lowercase to prove lookup is case-insensitive.
	req := httptest.NewRequest(http.MethodGet, "/v1/models", nil)
	req.Header.Set("authorization", "Bearer secret")
	rec := httptest.NewRecorder()
	if !auth.RequireAuth(rec, req, "secret") {
		t.Fatal("exact `Bearer secret` with apiKey `secret` must be authorized")
	}
	if rec.Body.Len() != 0 {
		t.Fatalf("no response body expected, got %q", rec.Body.String())
	}
}

func TestMissingAuthorizationHeaderYields401(t *testing.T) {
	req := httptest.NewRequest(http.MethodGet, "/v1/models", nil)
	rec := httptest.NewRecorder()
	if auth.RequireAuth(rec, req, "secret") {
		t.Fatal("missing authorization header must yield 401")
	}
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401, got %d", rec.Code)
	}
}

func TestWrongKeyYields401(t *testing.T) {
	req := httptest.NewRequest(http.MethodGet, "/v1/models", nil)
	req.Header.Set("Authorization", "Bearer wrong")
	rec := httptest.NewRecorder()
	if auth.RequireAuth(rec, req, "secret") {
		t.Fatal("wrong key must yield 401")
	}
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401, got %d", rec.Code)
	}
}

func Test401ResponseCarriesOpenAIStyleErrorJSON(t *testing.T) {
	req := httptest.NewRequest(http.MethodGet, "/v1/models", nil)
	req.Header.Set("Authorization", "Bearer wrong")
	rec := httptest.NewRecorder()
	if auth.RequireAuth(rec, req, "secret") {
		t.Fatal("wrong key must yield 401")
	}

	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401, got %d", rec.Code)
	}

	h := rec.Header()
	if got := h.Get("Content-Type"); got != "application/json" {
		t.Fatalf("content-type: expected %q, got %q", "application/json", got)
	}
	if got := h.Get("WWW-Authenticate"); got != "Bearer" {
		t.Fatalf("www-authenticate: expected %q, got %q", "Bearer", got)
	}
	if got := h.Get("Access-Control-Allow-Origin"); got != "*" {
		t.Fatalf("access-control-allow-origin: expected %q, got %q", "*", got)
	}
	if got := h.Get("Access-Control-Allow-Methods"); got != "GET, POST, OPTIONS" {
		t.Fatalf("access-control-allow-methods: expected %q, got %q", "GET, POST, OPTIONS", got)
	}
	if got := h.Get("Access-Control-Allow-Headers"); got != "*" {
		t.Fatalf("access-control-allow-headers: expected %q, got %q", "*", got)
	}

	// Byte-exact body (fixed key order, no charset, no trailing whitespace).
	if got := rec.Body.String(); got != want401Body {
		t.Fatalf("401 body mismatch:\n  want %q\n  got  %q", want401Body, got)
	}
}
