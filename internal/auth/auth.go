// Package auth enforces the local API key on incoming /v1/* requests.
package auth

import (
	"net/http"

	"opencode-ai-free-proxy-golang/internal/httputil"
)

// errorDetail mirrors the fixed key order of the 401 JSON payload:
// message, then type, then code (matching the source's object literal).
type errorDetail struct {
	Message string `json:"message"`
	Type    string `json:"type"`
	Code    string `json:"code"`
}

// errorBody is the exact 401 response body. The struct guarantees key order
// so the marshalled bytes match the source byte for byte.
type errorBody struct {
	Error errorDetail `json:"error"`
}

// RequireAuth enforces the local API key. It returns true when the request is
// authorized — or when apiKey is empty (auth disabled). Otherwise it writes a
// 401 response and returns false.
func RequireAuth(w http.ResponseWriter, r *http.Request, apiKey string) bool {
	if apiKey == "" {
		return true
	}
	// Header.Get is case-insensitive, matching the source's header lookup.
	if r.Header.Get("Authorization") == "Bearer "+apiKey {
		return true
	}
	w.Header().Set("WWW-Authenticate", "Bearer")
	httputil.JSONResponse(w, http.StatusUnauthorized, errorBody{
		Error: errorDetail{
			Message: "Invalid API key provided",
			Type:    "invalid_request_error",
			Code:    "invalid_api_key",
		},
	})
	return false
}
