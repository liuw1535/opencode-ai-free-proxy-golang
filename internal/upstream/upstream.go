package upstream

import "net/http"

// UserAgent is the verbatim opencode CLI fingerprint sent on every upstream
// call; the Zen endpoint recognizes the client by this exact string. It must
// stay byte-identical, including the runtime/bun token (D1 fingerprint
// fidelity).
const UserAgent = "opencode/1.17.9 ai-sdk/provider-utils/4.0.23 runtime/bun/1.2.13"

// UpstreamHeaders builds the opencode CLI client headers shared by all
// upstream calls. http.Header.Set canonicalizes key names, so the wire
// header set is exactly these 5 keys.
func UpstreamHeaders(zenAuthToken string) http.Header {
	headers := http.Header{}
	headers.Set("Authorization", "Bearer "+zenAuthToken)
	headers.Set("Content-Type", "application/json")
	headers.Set("User-Agent", UserAgent)
	headers.Set("X-Opencode-Client", "cli")
	headers.Set("X-Opencode-Project", "global")
	return headers
}
