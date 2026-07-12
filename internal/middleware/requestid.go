// Package middleware provides composable net/http middleware for the
// gateway: request id assignment, structured request logging, a
// Prometheus-format /metrics handler, request timeouts, and panic recovery.
package middleware

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"net/http"
)

type contextKey int

const requestIDKey contextKey = iota

// RequestIDHeader is the header used to propagate the request id, both
// inbound (a caller-supplied id is honored) and outbound (echoed back).
const RequestIDHeader = "X-Request-Id"

// NewRequestID generates a random 16-character hex request identifier.
func NewRequestID() string {
	var b [8]byte
	if _, err := rand.Read(b[:]); err != nil {
		// crypto/rand failing indicates a broken OS entropy source; that's
		// not something a single request should crash over, so fall back
		// to a fixed placeholder rather than panicking.
		return "unknown"
	}
	return hex.EncodeToString(b[:])
}

// RequestID wraps next with middleware that assigns each request a unique
// id (reusing an incoming X-Request-Id header if present), stores it in the
// request context, and echoes it back in the response header.
func RequestID(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		id := r.Header.Get(RequestIDHeader)
		if id == "" {
			id = NewRequestID()
		}
		w.Header().Set(RequestIDHeader, id)
		ctx := context.WithValue(r.Context(), requestIDKey, id)
		next.ServeHTTP(w, r.WithContext(ctx))
	})
}

// RequestIDFromContext extracts the request id set by RequestID, returning
// "" if none is present.
func RequestIDFromContext(ctx context.Context) string {
	id, _ := ctx.Value(requestIDKey).(string)
	return id
}
