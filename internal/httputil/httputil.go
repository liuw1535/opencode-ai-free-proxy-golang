// Package httputil provides HTTP helpers: CORS headers, JSON responses, and
// bounded request body reading.
package httputil

import (
	"encoding/json"
	"io"
	"net/http"
)

// CORSHeaders returns the CORS headers applied to every response.
// Exactly three keys: Access-Control-Allow-Origin, Access-Control-Allow-Methods,
// and Access-Control-Allow-Headers.
func CORSHeaders() http.Header {
	return http.Header{
		"Access-Control-Allow-Origin":  {"*"},
		"Access-Control-Allow-Methods": {"GET, POST, OPTIONS"},
		"Access-Control-Allow-Headers": {"*"},
	}
}

// JSONResponse writes body as JSON to w with the given status code plus the
// CORS headers. Content-Type is always explicitly set to application/json —
// never relying on Go's content sniffing.
func JSONResponse(w http.ResponseWriter, status int, body any) error {
	buf, err := json.Marshal(body)
	if err != nil {
		return err
	}
	h := w.Header()
	h.Set("Content-Type", "application/json")
	for k, vv := range CORSHeaders() {
		h[k] = vv
	}
	w.WriteHeader(status)
	_, err = w.Write(buf)
	return err
}

// ReadBodyWithLimit reads the request body while enforcing a size cap (works
// for chunked bodies without a Content-Length header too). It returns
// (buf, true) on success and (nil, false) when the limit is hit.
//
// When Content-Length is known and greater than maxBytes it returns
// (nil, false) without reading the body at all; otherwise it reads at most
// maxBytes+1 bytes, so the 413 path never consumes more than the cap.
func ReadBodyWithLimit(r *http.Request, maxBytes int64) ([]byte, bool) {
	if r.ContentLength > maxBytes {
		return nil, false
	}
	buf, err := io.ReadAll(io.LimitReader(r.Body, maxBytes+1))
	if err != nil {
		return nil, false
	}
	if int64(len(buf)) > maxBytes {
		return nil, false
	}
	return buf, true
}
