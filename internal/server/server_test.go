package server

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/wiktor-cl/gateway/internal/config"
)

func testLogger() *slog.Logger {
	return slog.New(slog.NewTextHandler(io.Discard, nil))
}

func minimalConfig(t *testing.T, backendURL string) *config.Config {
	t.Helper()
	yaml := fmt.Sprintf(`
listen: "127.0.0.1:0"
timeouts:
  shutdown: 2s
routes:
  - name: users
    path_prefix: /api/users
    health_check:
      interval: 50ms
      timeout: 200ms
    backends:
      - url: %q
`, backendURL)
	cfg, err := config.Parse([]byte(yaml))
	if err != nil {
		t.Fatalf("config.Parse: %v", err)
	}
	return cfg
}

// startServer starts srv.Run in the background and arranges for it to be
// stopped (and its error channel drained) at test cleanup.
func startServer(t *testing.T, srv *Server) (cancel context.CancelFunc, runErr chan error) {
	t.Helper()
	ctx, cancelFn := context.WithCancel(context.Background())
	runErr = make(chan error, 1)
	go func() { runErr <- srv.Run(ctx) }()
	t.Cleanup(func() {
		cancelFn()
		<-runErr
	})
	waitForServer(t, srv.Addr())
	return cancelFn, runErr
}

// waitForServer polls /metrics (always fast - never proxied to a backend)
// until the server is accepting connections.
func waitForServer(t *testing.T, addr string) {
	t.Helper()
	url := "http://" + addr + "/metrics"
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		resp, err := http.Get(url)
		if err == nil {
			_ = resp.Body.Close()
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("server at %s never became reachable", addr)
}

func TestServer_ServesProxiedRequests(t *testing.T) {
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("backend response"))
	}))
	defer backend.Close()

	cfg := minimalConfig(t, backend.URL)
	srv, err := New(cfg, testLogger())
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	startServer(t, srv)

	resp, err := http.Get("http://" + srv.Addr() + "/api/users/1")
	if err != nil {
		t.Fatalf("GET: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()
	body, _ := io.ReadAll(resp.Body)

	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, want 200", resp.StatusCode)
	}
	if string(body) != "backend response" {
		t.Fatalf("body = %q, want backend response", body)
	}
}

func TestServer_MetricsEndpoint(t *testing.T) {
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	defer backend.Close()

	cfg := minimalConfig(t, backend.URL)
	srv, err := New(cfg, testLogger())
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	startServer(t, srv)

	resp, err := http.Get("http://" + srv.Addr() + "/metrics")
	if err != nil {
		t.Fatalf("GET /metrics: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()
	body, _ := io.ReadAll(resp.Body)
	if !strings.Contains(string(body), "gateway_backend_healthy") {
		t.Errorf("expected gateway_backend_healthy in /metrics output, got:\n%s", body)
	}
}

func TestServer_GracefulShutdown_WaitsForInFlightRequest(t *testing.T) {
	release := make(chan struct{})
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/healthz" {
			w.WriteHeader(http.StatusOK)
			return
		}
		<-release
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("done"))
	}))
	defer backend.Close()

	cfg := minimalConfig(t, backend.URL)
	srv, err := New(cfg, testLogger())
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	runErr := make(chan error, 1)
	go func() { runErr <- srv.Run(ctx) }()
	waitForServer(t, srv.Addr())

	url := "http://" + srv.Addr() + "/api/users/1"
	reqDone := make(chan struct{})
	var statusCode int
	go func() {
		resp, getErr := http.Get(url)
		if getErr == nil {
			statusCode = resp.StatusCode
			_ = resp.Body.Close()
		}
		close(reqDone)
	}()

	time.Sleep(50 * time.Millisecond) // let the request reach the handler and block on `release`

	shutdownStarted := time.Now()
	cancel() // triggers graceful shutdown

	time.Sleep(50 * time.Millisecond) // shutdown should still be waiting on the in-flight request
	select {
	case <-reqDone:
		t.Fatal("in-flight request completed before it was released - shutdown didn't wait for it")
	default:
	}

	close(release) // let the handler finish

	select {
	case <-reqDone:
	case <-time.After(2 * time.Second):
		t.Fatal("in-flight request never completed")
	}
	if statusCode != http.StatusOK {
		t.Fatalf("in-flight request status = %d, want 200", statusCode)
	}

	select {
	case runErr := <-runErr:
		if runErr != nil {
			t.Fatalf("Run returned error: %v", runErr)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Run did not return after shutdown completed")
	}

	if time.Since(shutdownStarted) < 40*time.Millisecond {
		t.Error("shutdown returned suspiciously fast - suspect it didn't actually wait for the in-flight request")
	}
}
