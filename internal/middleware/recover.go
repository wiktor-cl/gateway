package middleware

import (
	"log/slog"
	"net/http"
)

// Recover wraps next with middleware that catches panics from downstream
// handlers, logs them with the request id, and responds with 500 instead of
// crashing the serving goroutine or leaving the connection abruptly closed.
func Recover(logger *slog.Logger) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			defer func() {
				if rec := recover(); rec != nil {
					logger.Error("panic recovered",
						"request_id", RequestIDFromContext(r.Context()),
						"panic", rec,
						"path", r.URL.Path,
					)
					w.WriteHeader(http.StatusInternalServerError)
				}
			}()
			next.ServeHTTP(w, r)
		})
	}
}
