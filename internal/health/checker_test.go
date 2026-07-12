package health

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/wiktor-cl/gateway/internal/lb"
)

func newBackend(t *testing.T, rawURL string) *lb.Backend {
	t.Helper()
	u, err := url.Parse(rawURL)
	if err != nil {
		t.Fatalf("url.Parse(%q): %v", rawURL, err)
	}
	return lb.New([]*url.URL{u}).Backends()[0]
}

func TestChecker_FlipsUnhealthyAfterThreshold(t *testing.T) {
	var failing atomic.Bool
	failing.Store(true)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if failing.Load() {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	backend := newBackend(t, srv.URL)
	checker := NewChecker("/healthz", 10*time.Millisecond, time.Second, 2, 3)

	var mu sync.Mutex
	var transitions []bool
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	go checker.Run(ctx, backend, func(healthy bool) {
		mu.Lock()
		transitions = append(transitions, healthy)
		mu.Unlock()
	})

	waitUntil(t, func() bool { return !backend.Healthy() }, 2*time.Second)

	mu.Lock()
	defer mu.Unlock()
	if len(transitions) != 1 || transitions[0] != false {
		t.Fatalf("transitions = %v, want exactly one false transition", transitions)
	}
}

func TestChecker_RecoversAfterHealthyThreshold(t *testing.T) {
	var failing atomic.Bool
	failing.Store(true)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if failing.Load() {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	backend := newBackend(t, srv.URL)
	checker := NewChecker("/healthz", 10*time.Millisecond, time.Second, 2, 2)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go checker.Run(ctx, backend, nil)

	waitUntil(t, func() bool { return !backend.Healthy() }, 2*time.Second)

	failing.Store(false)
	waitUntil(t, func() bool { return backend.Healthy() }, 2*time.Second)
}

func TestChecker_DoesNotFlipBelowThreshold(t *testing.T) {
	var callCount atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := callCount.Add(1)
		// Fail only every 5th call - never 3 in a row, so an
		// UnhealthyThreshold of 3 should never trip.
		if n%5 == 0 {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	backend := newBackend(t, srv.URL)
	checker := NewChecker("/healthz", 5*time.Millisecond, time.Second, 2, 3)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	flipped := make(chan struct{}, 1)
	go checker.Run(ctx, backend, func(healthy bool) {
		if !healthy {
			select {
			case flipped <- struct{}{}:
			default:
			}
		}
	})

	select {
	case <-flipped:
		t.Fatal("backend flipped unhealthy despite never reaching 3 consecutive failures")
	case <-time.After(300 * time.Millisecond):
		// expected: no flip observed
	}
	if !backend.Healthy() {
		t.Fatal("backend ended up unhealthy despite isolated failures below threshold")
	}
}

func TestChecker_Run_StopsOnContextCancel(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	backend := newBackend(t, srv.URL)
	checker := NewChecker("/healthz", 5*time.Millisecond, time.Second, 1, 1)

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		checker.Run(ctx, backend, nil)
		close(done)
	}()

	cancel()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("Run did not return after context cancellation")
	}
}

func waitUntil(t *testing.T, cond func() bool, timeout time.Duration) {
	t.Helper()
	deadline := time.After(timeout)
	for {
		if cond() {
			return
		}
		select {
		case <-deadline:
			t.Fatal("condition not met within timeout")
		case <-time.After(5 * time.Millisecond):
		}
	}
}
