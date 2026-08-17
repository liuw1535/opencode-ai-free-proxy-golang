package httputil_test

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"opencode-ai-free-proxy-golang/internal/httputil"
)

func TestCORSHeaders(t *testing.T) {
	h := httputil.CORSHeaders()
	if len(h) != 3 {
		t.Fatalf("want exactly 3 keys, got %d: %v", len(h), h)
	}
	want := map[string]string{
		"Access-Control-Allow-Origin":  "*",
		"Access-Control-Allow-Methods": "GET, POST, OPTIONS",
		"Access-Control-Allow-Headers": "*",
	}
	for k, v := range want {
		if got := h.Get(k); got != v {
			t.Errorf("%s: got %q, want %q", k, got, v)
		}
	}
}

func TestJSONResponseCreated(t *testing.T) {
	rec := httptest.NewRecorder()
	if err := httputil.JSONResponse(rec, http.StatusCreated, map[string]any{"a": 1}); err != nil {
		t.Fatal(err)
	}
	if rec.Code != http.StatusCreated {
		t.Errorf("status: got %d, want %d", rec.Code, http.StatusCreated)
	}
	h := rec.Header()
	if got := h.Get("Content-Type"); got != "application/json" {
		t.Errorf("Content-Type: got %q, want %q", got, "application/json")
	}
	if got := h.Get("Access-Control-Allow-Origin"); got != "*" {
		t.Errorf("Access-Control-Allow-Origin: got %q, want %q", got, "*")
	}
	if got := h.Get("Access-Control-Allow-Methods"); got != "GET, POST, OPTIONS" {
		t.Errorf("Access-Control-Allow-Methods: got %q, want %q", got, "GET, POST, OPTIONS")
	}
	if got := h.Get("Access-Control-Allow-Headers"); got != "*" {
		t.Errorf("Access-Control-Allow-Headers: got %q, want %q", got, "*")
	}
	if n := len(h); n != 4 {
		t.Errorf("want exactly 4 keys (Content-Type + 3 CORS), got %d: %v", n, h)
	}
	if got, want := rec.Body.String(), `{"a":1}`; got != want {
		t.Errorf("body: got %q, want %q", got, want)
	}
}

func TestJSONResponseDefaultStatus(t *testing.T) {
	rec := httptest.NewRecorder()
	if err := httputil.JSONResponse(rec, http.StatusOK, map[string]any{"a": 1}); err != nil {
		t.Fatal(err)
	}
	if rec.Code != http.StatusOK {
		t.Errorf("status: got %d, want %d", rec.Code, http.StatusOK)
	}
}

func TestReadBodyWithLimitUnderLimit(t *testing.T) {
	req := httptest.NewRequest(http.MethodPost, "http://x", strings.NewReader("ab"))
	buf, ok := httputil.ReadBodyWithLimit(req, 100)
	if !ok {
		t.Fatal("want ok=true")
	}
	if string(buf) != "ab" {
		t.Errorf("body: got %q, want %q", buf, "ab")
	}
}

// countingReader tracks how many times Read was invoked on the underlying
// reader, used to prove the Content-Length precheck short-circuits without
// consuming the body.
type countingReader struct {
	r     io.Reader
	reads int
}

func (c *countingReader) Read(p []byte) (int, error) {
	c.reads++
	return c.r.Read(p)
}

func TestReadBodyWithLimitContentLengthAboveLimit(t *testing.T) {
	cr := &countingReader{r: strings.NewReader(strings.Repeat("a", 101))}
	req := httptest.NewRequest(http.MethodPost, "http://x", cr)
	req.ContentLength = 101
	buf, ok := httputil.ReadBodyWithLimit(req, 100)
	if ok || buf != nil {
		t.Fatalf("want (nil, false), got (%v, %v)", buf, ok)
	}
	if cr.reads != 0 {
		t.Fatalf("body reader was consumed: %d reads; want precheck short-circuit", cr.reads)
	}
}

func TestReadBodyWithLimitChunkedAcrossChunks(t *testing.T) {
	// Chunked-style: no Content-Length, two 60-byte chunks totalling 120
	// bytes across reads; limit 100 must trip mid-stream.
	body := io.MultiReader(
		strings.NewReader(strings.Repeat("a", 60)),
		strings.NewReader(strings.Repeat("b", 60)),
	)
	req := httptest.NewRequest(http.MethodPost, "http://x", body)
	req.ContentLength = -1
	buf, ok := httputil.ReadBodyWithLimit(req, 100)
	if ok || buf != nil {
		t.Fatalf("want (nil, false), got (%v, %v)", buf, ok)
	}
}

func TestReadBodyWithLimitNoBody(t *testing.T) {
	req := httptest.NewRequest(http.MethodPost, "http://x", nil)
	buf, ok := httputil.ReadBodyWithLimit(req, 100)
	if !ok {
		t.Fatal("want ok=true")
	}
	if len(buf) != 0 {
		t.Fatalf("want empty body, got %d bytes", len(buf))
	}
}
