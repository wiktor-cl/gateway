package proxy

import (
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sync/atomic"
	"testing"
	"time"

	"github.com/wiktor-cl/gateway/internal/cache"
	"github.com/wiktor-cl/gateway/internal/lb"
	"github.com/wiktor-cl/gateway/internal/middleware"
	"github.com/wiktor-cl/gateway/internal/ratelimit"
)

func testLogger() *slog.Logger {
	return slog.New(slog.NewTextHandler(io.Discard, nil))
}

func newBackendServer(t *testing.T, body string) (*httptest.Server, *int32) {
	t.Helper()
	var calls int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&calls, 1)
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(srv.Close)
	return srv, &calls
}

func mustParseURL(t *testing.T, raw string) *url.URL {
	t.Helper()
	u, err := url.Parse(raw)
	if err != nil {
		t.Fatalf("url.Parse: %v", err)
	}
	return u
}

func TestGateway_ProxiesToMatchedBackend(t *testing.T) {
	backend, calls := newBackendServer(t, "hello from backend")

	balancer := lb.New([]*url.URL{mustParseURL(t, backend.URL)})
	router := NewRouter([]*Route{{Name: "users", PathPrefix: "/api/users", Balancer: balancer}})
	gw := &Gateway{Router: router, Logger: testLogger(), Metrics: middleware.NewMetrics()}

	req := httptest.NewRequest(http.MethodGet, "/api/users/1", nil)
	rw := httptest.NewRecorder()
	gw.ServeHTTP(rw, req)

	if rw.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rw.Code)
	}
	if rw.Body.String() != "hello from backend" {
		t.Fatalf("body = %q, want backend response", rw.Body.String())
	}
	if got := atomic.LoadInt32(calls); got != 1 {
		t.Fatalf("backend calls = %d, want 1", got)
	}
}

func TestGateway_NoMatchingRoute404(t *testing.T) {
	router := NewRouter([]*Route{{Name: "users", PathPrefix: "/api/users"}})
	gw := &Gateway{Router: router, Logger: testLogger(), Metrics: middleware.NewMetrics()}

	req := httptest.NewRequest(http.MethodGet, "/nope", nil)
	rw := httptest.NewRecorder()
	gw.ServeHTTP(rw, req)

	if rw.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want 404", rw.Code)
	}
}

func TestGateway_RateLimitsPerClient(t *testing.T) {
	backend, _ := newBackendServer(t, "ok")
	balancer := lb.New([]*url.URL{mustParseURL(t, backend.URL)})
	router := NewRouter([]*Route{{Name: "users", PathPrefix: "/api/users", Balancer: balancer}})

	gw := &Gateway{
		Router:  router,
		Limiter: ratelimit.New(1, 1), // burst of 1
		Logger:  testLogger(),
		Metrics: middleware.NewMetrics(),
	}

	newReq := func() *http.Request {
		r := httptest.NewRequest(http.MethodGet, "/api/users/1", nil)
		r.RemoteAddr = "1.2.3.4:5555"
		return r
	}

	rw1 := httptest.NewRecorder()
	gw.ServeHTTP(rw1, newReq())
	if rw1.Code != http.StatusOK {
		t.Fatalf("first request status = %d, want 200", rw1.Code)
	}

	rw2 := httptest.NewRecorder()
	gw.ServeHTTP(rw2, newReq())
	if rw2.Code != http.StatusTooManyRequests {
		t.Fatalf("second immediate request status = %d, want 429", rw2.Code)
	}
}

func TestGateway_RateLimitIsPerClientIP(t *testing.T) {
	backend, _ := newBackendServer(t, "ok")
	balancer := lb.New([]*url.URL{mustParseURL(t, backend.URL)})
	router := NewRouter([]*Route{{Name: "users", PathPrefix: "/api/users", Balancer: balancer}})

	gw := &Gateway{
		Router:  router,
		Limiter: ratelimit.New(1, 1),
		Logger:  testLogger(),
		Metrics: middleware.NewMetrics(),
	}

	reqFrom := func(ip string) *http.Request {
		r := httptest.NewRequest(http.MethodGet, "/api/users/1", nil)
		r.RemoteAddr = ip + ":5555"
		return r
	}

	rw1 := httptest.NewRecorder()
	gw.ServeHTTP(rw1, reqFrom("1.1.1.1"))
	rw2 := httptest.NewRecorder()
	gw.ServeHTTP(rw2, reqFrom("2.2.2.2"))

	if rw1.Code != http.StatusOK || rw2.Code != http.StatusOK {
		t.Fatalf("expected both distinct clients' first requests to succeed, got %d and %d", rw1.Code, rw2.Code)
	}
}

func TestGateway_CachesGETResponses(t *testing.T) {
	backend, calls := newBackendServer(t, "cached body")
	balancer := lb.New([]*url.URL{mustParseURL(t, backend.URL)})
	route := &Route{Name: "users", PathPrefix: "/api/users", Balancer: balancer, CacheEnabled: true, CacheTTL: time.Minute}
	router := NewRouter([]*Route{route})

	gw := &Gateway{Router: router, Cache: cache.New(100), Logger: testLogger(), Metrics: middleware.NewMetrics()}

	for i := 0; i < 3; i++ {
		req := httptest.NewRequest(http.MethodGet, "/api/users/1", nil)
		rw := httptest.NewRecorder()
		gw.ServeHTTP(rw, req)
		if rw.Code != http.StatusOK || rw.Body.String() != "cached body" {
			t.Fatalf("iteration %d: status=%d body=%q", i, rw.Code, rw.Body.String())
		}
	}

	if got := atomic.LoadInt32(calls); got != 1 {
		t.Fatalf("backend calls = %d, want 1 (subsequent requests should be served from cache)", got)
	}
}

func TestGateway_MutationInvalidatesCache(t *testing.T) {
	backend, calls := newBackendServer(t, "body")
	balancer := lb.New([]*url.URL{mustParseURL(t, backend.URL)})
	route := &Route{Name: "users", PathPrefix: "/api/users", Balancer: balancer, CacheEnabled: true, CacheTTL: time.Minute}
	router := NewRouter([]*Route{route})

	gw := &Gateway{Router: router, Cache: cache.New(100), Logger: testLogger(), Metrics: middleware.NewMetrics()}

	get := func() *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodGet, "/api/users/1", nil)
		rw := httptest.NewRecorder()
		gw.ServeHTTP(rw, req)
		return rw
	}

	get() // populates cache
	get() // should hit cache
	if got := atomic.LoadInt32(calls); got != 1 {
		t.Fatalf("backend calls after 2 GETs = %d, want 1 (cached)", got)
	}

	post := httptest.NewRequest(http.MethodPost, "/api/users/1", nil)
	rw := httptest.NewRecorder()
	gw.ServeHTTP(rw, post)
	if rw.Code != http.StatusOK {
		t.Fatalf("POST status = %d, want 200", rw.Code)
	}

	get() // cache should have been invalidated by the POST
	if got := atomic.LoadInt32(calls); got != 3 {
		t.Fatalf("backend calls after POST+GET = %d, want 3 (POST + fresh GET, cache invalidated)", got)
	}
}

func TestGateway_ExcludesUnhealthyBackendViaLoadBalancer(t *testing.T) {
	healthyBackend, healthyCalls := newBackendServer(t, "healthy")
	unhealthyBackend, unhealthyCalls := newBackendServer(t, "should not be called")

	balancer := lb.New([]*url.URL{mustParseURL(t, unhealthyBackend.URL), mustParseURL(t, healthyBackend.URL)})
	balancer.SetHealthy(unhealthyBackend.URL, false)

	router := NewRouter([]*Route{{Name: "users", PathPrefix: "/api/users", Balancer: balancer}})
	gw := &Gateway{Router: router, Logger: testLogger(), Metrics: middleware.NewMetrics()}

	for i := 0; i < 4; i++ {
		req := httptest.NewRequest(http.MethodGet, "/api/users/1", nil)
		rw := httptest.NewRecorder()
		gw.ServeHTTP(rw, req)
		if rw.Code != http.StatusOK {
			t.Fatalf("iteration %d: status = %d, want 200", i, rw.Code)
		}
	}

	if got := atomic.LoadInt32(unhealthyCalls); got != 0 {
		t.Fatalf("unhealthy backend was called %d times, want 0", got)
	}
	if got := atomic.LoadInt32(healthyCalls); got != 4 {
		t.Fatalf("healthy backend was called %d times, want 4", got)
	}
}

func TestGateway_NoHealthyBackends502(t *testing.T) {
	backend, _ := newBackendServer(t, "unused")
	balancer := lb.New([]*url.URL{mustParseURL(t, backend.URL)})
	balancer.SetHealthy(backend.URL, false)

	router := NewRouter([]*Route{{Name: "users", PathPrefix: "/api/users", Balancer: balancer}})
	gw := &Gateway{Router: router, Logger: testLogger(), Metrics: middleware.NewMetrics()}

	req := httptest.NewRequest(http.MethodGet, "/api/users/1", nil)
	rw := httptest.NewRecorder()
	gw.ServeHTTP(rw, req)

	if rw.Code != http.StatusBadGateway {
		t.Fatalf("status = %d, want 502", rw.Code)
	}
}
