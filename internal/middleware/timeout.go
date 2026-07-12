package middleware

import (
	"net/http"
	"time"
)

// Timeout wraps next with a hard ceiling on total handling time, using the
// stdlib's http.TimeoutHandler to respond with 503 and msg if next hasn't
// finished within d.
func Timeout(d time.Duration, msg string) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.TimeoutHandler(next, d, msg)
	}
}
