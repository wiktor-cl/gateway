package proxy

import (
	"bytes"
	"log/slog"
	"net"
	"net/http"
	"net/http/httputil"
	"strconv"
	"time"

	"github.com/wiktor-cl/gateway/internal/cache"
	"github.com/wiktor-cl/gateway/internal/middleware"
	"github.com/wiktor-cl/gateway/internal/ratelimit"
)

const unmatchedRouteLabel = "unmatched"

// Gateway is the top-level http.Handler implementing the reverse proxy:
// route matching, rate limiting, response caching, and load-balanced
// backend forwarding, in that order.
type Gateway struct {
	Router  *Router
	Limiter *ratelimit.Limiter
	Cache   *cache.Cache
	Metrics *middleware.Metrics
	Logger  *slog.Logger
}

func (g *Gateway) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	start := time.Now()

	route := g.Router.Match(r)
	if route == nil {
		http.Error(w, "no matching route", http.StatusNotFound)
		g.record(unmatchedRouteLabel, r.Method, http.StatusNotFound, start)
		return
	}

	if g.Limiter != nil && !g.Limiter.Allow(clientIP(r)) {
		if g.Metrics != nil {
			g.Metrics.RateLimited.Inc(route.Name)
		}
		http.Error(w, "rate limit exceeded", http.StatusTooManyRequests)
		g.record(route.Name, r.Method, http.StatusTooManyRequests, start)
		return
	}

	cacheable := route.CacheEnabled && g.Cache != nil && r.Method == http.MethodGet
	if cacheable {
		if entry, ok := g.Cache.Get(cacheKey(r)); ok {
			if g.Metrics != nil {
				g.Metrics.CacheHits.Inc(route.Name)
			}
			writeCachedEntry(w, entry)
			g.record(route.Name, r.Method, entry.StatusCode, start)
			return
		}
		if g.Metrics != nil {
			g.Metrics.CacheMisses.Inc(route.Name)
		}
	}

	backend, err := route.Balancer.Next()
	if err != nil {
		g.Logger.Error("no healthy backend", "route", route.Name, "error", err)
		http.Error(w, "no healthy backend available", http.StatusBadGateway)
		g.record(route.Name, r.Method, http.StatusBadGateway, start)
		return
	}

	rp := &httputil.ReverseProxy{
		Rewrite: func(pr *httputil.ProxyRequest) {
			pr.SetURL(backend.URL)
			pr.Out.Host = backend.URL.Host
		},
		ErrorHandler: func(w http.ResponseWriter, r *http.Request, err error) {
			g.Logger.Error("proxy error",
				"route", route.Name,
				"backend", backend.URL.String(),
				"request_id", middleware.RequestIDFromContext(r.Context()),
				"error", err,
			)
			w.WriteHeader(http.StatusBadGateway)
		},
	}

	status := g.forward(rp, w, r, route, cacheable)

	if !isSafeMethod(r.Method) && g.Cache != nil && status >= 200 && status < 300 {
		// A successful mutation invalidates any cached GET responses for
		// this same path (across all of its query-string variants).
		g.Cache.InvalidatePrefix(cacheKeyPrefix(r))
	}

	g.record(route.Name, r.Method, status, start)
}

// forward runs the reverse proxy for one request, capturing (and, if
// cacheable, storing) the response as it streams to the real client.
func (g *Gateway) forward(rp *httputil.ReverseProxy, w http.ResponseWriter, r *http.Request, route *Route, cacheable bool) int {
	if !cacheable {
		rec := &statusRecorder{ResponseWriter: w}
		rp.ServeHTTP(rec, r)
		return rec.status()
	}

	rec := &teeRecorder{ResponseWriter: w}
	rp.ServeHTTP(rec, r)
	status := rec.status()
	if status >= 200 && status < 300 {
		g.Cache.Set(cacheKey(r), cache.Entry{
			StatusCode: status,
			Header:     rec.Header().Clone(),
			Body:       append([]byte(nil), rec.buf.Bytes()...),
		}, route.CacheTTL)
	}
	return status
}

func (g *Gateway) record(route, method string, status int, start time.Time) {
	if g.Metrics == nil {
		return
	}
	g.Metrics.RequestsTotal.Inc(route, method, strconv.Itoa(status))
	g.Metrics.RequestDuration.Observe(time.Since(start).Seconds(), route, method)
}

func writeCachedEntry(w http.ResponseWriter, e cache.Entry) {
	dst := w.Header()
	for k, values := range e.Header {
		for _, v := range values {
			dst.Add(k, v)
		}
	}
	w.WriteHeader(e.StatusCode)
	_, _ = w.Write(e.Body)
}

func cacheKeyPrefix(r *http.Request) string {
	return "GET " + r.Host + r.URL.Path
}

func cacheKey(r *http.Request) string {
	return cacheKeyPrefix(r) + "?" + r.URL.RawQuery
}

func isSafeMethod(method string) bool {
	switch method {
	case http.MethodGet, http.MethodHead, http.MethodOptions:
		return true
	default:
		return false
	}
}

// clientIP extracts the request's remote IP (without port) for use as the
// rate limiter key. X-Forwarded-For is deliberately not consulted here: in
// the absence of a trusted-proxy allowlist, honoring it would let any
// client trivially bypass the rate limit by setting its own value.
func clientIP(r *http.Request) string {
	if host, _, err := net.SplitHostPort(r.RemoteAddr); err == nil {
		return host
	}
	return r.RemoteAddr
}

// statusRecorder captures the response status code without buffering the
// body, for the common (non-cached) request path.
type statusRecorder struct {
	http.ResponseWriter
	statusCode int
}

func (s *statusRecorder) WriteHeader(code int) {
	if s.statusCode == 0 {
		s.statusCode = code
	}
	s.ResponseWriter.WriteHeader(code)
}

func (s *statusRecorder) Write(b []byte) (int, error) {
	if s.statusCode == 0 {
		s.statusCode = http.StatusOK
	}
	return s.ResponseWriter.Write(b)
}

func (s *statusRecorder) status() int {
	if s.statusCode == 0 {
		return http.StatusOK
	}
	return s.statusCode
}

func (s *statusRecorder) Flush() {
	if f, ok := s.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}

// teeRecorder captures the response status, headers, and body while still
// streaming every write through to the real client - used only for
// cacheable requests, where the captured body becomes the cache entry.
type teeRecorder struct {
	http.ResponseWriter
	statusCode int
	buf        bytes.Buffer
}

func (t *teeRecorder) WriteHeader(code int) {
	if t.statusCode == 0 {
		t.statusCode = code
	}
	t.ResponseWriter.WriteHeader(code)
}

func (t *teeRecorder) Write(b []byte) (int, error) {
	if t.statusCode == 0 {
		t.statusCode = http.StatusOK
	}
	t.buf.Write(b)
	return t.ResponseWriter.Write(b)
}

func (t *teeRecorder) status() int {
	if t.statusCode == 0 {
		return http.StatusOK
	}
	return t.statusCode
}

func (t *teeRecorder) Flush() {
	if f, ok := t.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}
