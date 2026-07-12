// Package lb implements a round-robin load balancer over a pool of
// backends, automatically skipping any backend currently marked unhealthy.
package lb

import (
	"errors"
	"net/url"
	"sync"
	"sync/atomic"
)

// ErrNoHealthyBackends is returned by Next when every backend in the pool
// is currently marked unhealthy.
var ErrNoHealthyBackends = errors.New("lb: no healthy backends available")

// Backend is a single upstream target the balancer can route to.
type Backend struct {
	URL *url.URL

	healthy atomic.Bool
}

// Healthy reports the backend's current health state.
func (b *Backend) Healthy() bool {
	return b.healthy.Load()
}

// SetHealthy updates the backend's health state.
func (b *Backend) SetHealthy(healthy bool) {
	b.healthy.Store(healthy)
}

// Balancer selects backends in round-robin order, skipping any currently
// marked unhealthy. It is safe for concurrent use.
type Balancer struct {
	mu       sync.RWMutex
	backends []*Backend
	counter  uint64
}

// New creates a Balancer over the given backend URLs. All backends start
// healthy - a health checker is expected to update their state over time.
// Assuming healthy-until-proven-otherwise (rather than the reverse) avoids
// an artificial "no healthy backends" outage window at startup, before the
// first health check probe has had a chance to run.
func New(urls []*url.URL) *Balancer {
	backends := make([]*Backend, len(urls))
	for i, u := range urls {
		b := &Backend{URL: u}
		b.SetHealthy(true)
		backends[i] = b
	}
	return &Balancer{backends: backends}
}

// Next returns the next healthy backend in round-robin order. It returns
// ErrNoHealthyBackends if every backend is currently unhealthy.
func (b *Balancer) Next() (*Backend, error) {
	b.mu.RLock()
	defer b.mu.RUnlock()

	n := len(b.backends)
	if n == 0 {
		return nil, ErrNoHealthyBackends
	}

	start := atomic.AddUint64(&b.counter, 1) - 1
	for i := 0; i < n; i++ {
		idx := (start + uint64(i)) % uint64(n)
		candidate := b.backends[idx]
		if candidate.Healthy() {
			return candidate, nil
		}
	}
	return nil, ErrNoHealthyBackends
}

// Backends returns the full backend pool, healthy or not (used by the
// health checker and by introspection/metrics).
func (b *Balancer) Backends() []*Backend {
	b.mu.RLock()
	defer b.mu.RUnlock()
	out := make([]*Backend, len(b.backends))
	copy(out, b.backends)
	return out
}

// SetHealthy updates the health state of the backend with the given URL, if
// one is present in the pool.
func (b *Balancer) SetHealthy(rawURL string, healthy bool) {
	b.mu.RLock()
	defer b.mu.RUnlock()
	for _, backend := range b.backends {
		if backend.URL.String() == rawURL {
			backend.SetHealthy(healthy)
			return
		}
	}
}
