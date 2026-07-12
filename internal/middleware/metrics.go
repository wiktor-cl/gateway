package middleware

import (
	"net/http"

	"github.com/wiktor-cl/gateway/internal/metrics"
)

// Metrics holds the gateway's Prometheus metric set. Route-aware metrics
// (requests, duration, cache hits/misses, rate-limit rejections) are
// recorded directly by the proxy handler once it knows which route matched,
// rather than via a generic wrapping middleware - the route isn't known
// until routing happens, so there's nothing a "before routing" middleware
// could usefully label them with.
type Metrics struct {
	Registry        *metrics.Registry
	RequestsTotal   *metrics.CounterVec
	RequestDuration *metrics.HistogramVec
	CacheHits       *metrics.CounterVec
	CacheMisses     *metrics.CounterVec
	RateLimited     *metrics.CounterVec
	BackendHealth   *metrics.GaugeVec
}

// NewMetrics creates and registers the gateway's standard metric set.
func NewMetrics() *Metrics {
	reg := metrics.NewRegistry()
	return &Metrics{
		Registry: reg,
		RequestsTotal: reg.NewCounterVec(
			"gateway_http_requests_total",
			"Total number of HTTP requests processed by the gateway.",
			"route", "method", "status",
		),
		RequestDuration: reg.NewHistogramVec(
			"gateway_http_request_duration_seconds",
			"HTTP request duration in seconds, from route match to response written.",
			[]float64{0.005, 0.01, 0.025, 0.05, 0.1, 0.25, 0.5, 1, 2.5, 5},
			"route", "method",
		),
		CacheHits: reg.NewCounterVec(
			"gateway_cache_hits_total",
			"Total number of responses served from cache.",
			"route",
		),
		CacheMisses: reg.NewCounterVec(
			"gateway_cache_misses_total",
			"Total number of cacheable requests that missed the cache.",
			"route",
		),
		RateLimited: reg.NewCounterVec(
			"gateway_rate_limited_total",
			"Total number of requests rejected by the rate limiter.",
			"route",
		),
		BackendHealth: reg.NewGaugeVec(
			"gateway_backend_healthy",
			"Backend health state as last observed by the health checker (1 = healthy, 0 = unhealthy).",
			"route", "backend",
		),
	}
}

// Handler returns the http.Handler that serves /metrics in Prometheus text
// exposition format.
func (m *Metrics) Handler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/plain; version=0.0.4; charset=utf-8")
		_, _ = w.Write([]byte(m.Registry.Expose()))
	})
}
