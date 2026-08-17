package upstream_test

import (
	"testing"

	"opencode-ai-free-proxy-golang/internal/upstream"
)

// testHeaderValues maps the canonicalized wire keys to their expected values.
var testHeaderValues = map[string]string{
	"Authorization":      "Bearer abc",
	"Content-Type":       "application/json",
	"User-Agent":         upstream.UserAgent,
	"X-Opencode-Client":  "cli",
	"X-Opencode-Project": "global",
}

// TestUpstreamHeadersAllFiveKeys ensures the exact 5 wire keys are present
// with the exact expected values.
func TestUpstreamHeadersAllFiveKeys(t *testing.T) {
	headers := upstream.UpstreamHeaders("abc")
	if len(headers) != 5 {
		t.Fatalf("expected exactly 5 header keys, got %d: %v", len(headers), headers)
	}
	for key, want := range testHeaderValues {
		got := headers.Get(key)
		if got != want {
			t.Errorf("header %q = %q, want %q", key, got, want)
		}
	}
}

// TestUpstreamHeadersBearerTokenInterpolation ensures the Authorization
// header interpolates the token via the Bearer template.
func TestUpstreamHeadersBearerTokenInterpolation(t *testing.T) {
	headers := upstream.UpstreamHeaders("zen-token-123")
	if got, want := headers.Get("Authorization"), "Bearer zen-token-123"; got != want {
		t.Errorf("Authorization = %q, want %q", got, want)
	}
}

// TestUpstreamHeadersOpencodeValues ensures the x-opencode-* static values
// match the CLI fingerprint.
func TestUpstreamHeadersOpencodeValues(t *testing.T) {
	headers := upstream.UpstreamHeaders("abc")
	if got := headers.Get("X-Opencode-Client"); got != "cli" {
		t.Errorf("X-Opencode-Client = %q, want %q", got, "cli")
	}
	if got := headers.Get("X-Opencode-Project"); got != "global" {
		t.Errorf("X-Opencode-Project = %q, want %q", got, "global")
	}
}

// TestUpstreamHeadersEmptyToken keeps the JS template-string behavior:
// an empty token still yields "Bearer " (with trailing space).
func TestUpstreamHeadersEmptyToken(t *testing.T) {
	headers := upstream.UpstreamHeaders("")
	if got, want := headers.Get("Authorization"), "Bearer "; got != want {
		t.Errorf("Authorization = %q, want %q", got, want)
	}
}

// TestUserAgentByteExact guards the verbatim UA fingerprint constant.
func TestUserAgentByteExact(t *testing.T) {
	const want = "opencode/1.17.9 ai-sdk/provider-utils/4.0.23 runtime/bun/1.2.13"
	if upstream.UserAgent != want {
		t.Errorf("UserAgent = %q, want %q", upstream.UserAgent, want)
	}
}
