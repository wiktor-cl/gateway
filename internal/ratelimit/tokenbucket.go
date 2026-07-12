// Package ratelimit implements a per-key token bucket rate limiter, used to
// limit requests per client (typically keyed by IP address).
package ratelimit

import (
	"context"
	"sync"
	"time"
)

type bucket struct {
	tokens     float64
	lastRefill time.Time
	lastSeen   time.Time
}

// Limiter is a per-key token bucket rate limiter. It is safe for concurrent use.
type Limiter struct {
	mu      sync.Mutex
	rate    float64 // tokens added per second
	burst   float64 // maximum bucket capacity
	now     func() time.Time
	buckets map[string]*bucket
	idleTTL time.Duration
}

// New creates a Limiter allowing `rate` requests per second per key, with
// bursts up to `burst` tokens. Keys are independent of one another.
func New(rate float64, burst int) *Limiter {
	if burst < 1 {
		burst = 1
	}
	return &Limiter{
		rate:    rate,
		burst:   float64(burst),
		now:     time.Now,
		buckets: make(map[string]*bucket),
		idleTTL: 10 * time.Minute,
	}
}

// newWithClock is used by tests to control the passage of time deterministically.
func newWithClock(rate float64, burst int, now func() time.Time) *Limiter {
	l := New(rate, burst)
	l.now = now
	return l
}

// Allow reports whether a request identified by key is permitted right now,
// consuming one token from its bucket if so.
func (l *Limiter) Allow(key string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()

	now := l.now()
	b, ok := l.buckets[key]
	if !ok {
		// A brand new key starts with a full bucket minus the token this
		// call consumes, so the very first request is always allowed.
		l.buckets[key] = &bucket{tokens: l.burst - 1, lastRefill: now, lastSeen: now}
		return true
	}

	elapsed := now.Sub(b.lastRefill).Seconds()
	b.tokens = min(l.burst, b.tokens+elapsed*l.rate)
	b.lastRefill = now
	b.lastSeen = now

	if b.tokens < 1 {
		return false
	}
	b.tokens--
	return true
}

// Cleanup removes buckets that haven't been used since idleTTL, bounding
// memory growth for a gateway that sees many distinct client keys over time.
func (l *Limiter) Cleanup() {
	l.mu.Lock()
	defer l.mu.Unlock()
	now := l.now()
	for k, b := range l.buckets {
		if now.Sub(b.lastSeen) > l.idleTTL {
			delete(l.buckets, k)
		}
	}
}

// Run periodically evicts idle buckets until ctx is cancelled. Intended to
// be started as a goroutine alongside the gateway server.
func (l *Limiter) Run(ctx context.Context, interval time.Duration) {
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			l.Cleanup()
		}
	}
}

// Len reports the number of currently tracked keys.
func (l *Limiter) Len() int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return len(l.buckets)
}
