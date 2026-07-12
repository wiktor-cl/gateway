// Package cache implements a small in-memory TTL cache for HTTP responses,
// with capacity-bounded eviction and prefix-based invalidation.
package cache

import (
	"context"
	"net/http"
	"strings"
	"sync"
	"time"
)

// Entry is a cached HTTP response.
type Entry struct {
	StatusCode int
	Header     http.Header
	Body       []byte
	expiresAt  time.Time
}

// Cache is a fixed-capacity, TTL-based response cache. It is safe for
// concurrent use.
type Cache struct {
	mu         sync.RWMutex
	entries    map[string]Entry
	maxEntries int
	now        func() time.Time
}

// New creates a Cache holding at most maxEntries entries.
func New(maxEntries int) *Cache {
	if maxEntries < 1 {
		maxEntries = 1
	}
	return &Cache{
		entries:    make(map[string]Entry),
		maxEntries: maxEntries,
		now:        time.Now,
	}
}

// newWithClock is used by tests to control the passage of time deterministically.
func newWithClock(maxEntries int, now func() time.Time) *Cache {
	c := New(maxEntries)
	c.now = now
	return c
}

// Get returns the cached entry for key if present and not expired.
func (c *Cache) Get(key string) (Entry, bool) {
	c.mu.RLock()
	e, ok := c.entries[key]
	c.mu.RUnlock()
	if !ok {
		return Entry{}, false
	}
	if c.now().After(e.expiresAt) {
		c.mu.Lock()
		delete(c.entries, key) // lazy eviction of the now-expired entry
		c.mu.Unlock()
		return Entry{}, false
	}
	return e, true
}

// Set stores an entry under key with the given TTL. If the cache is at
// capacity and key is new, one existing entry is evicted first (an expired
// one if any exists, otherwise an arbitrary one).
func (c *Cache) Set(key string, e Entry, ttl time.Duration) {
	e.expiresAt = c.now().Add(ttl)
	c.mu.Lock()
	defer c.mu.Unlock()
	if _, exists := c.entries[key]; !exists && len(c.entries) >= c.maxEntries {
		c.evictOneLocked()
	}
	c.entries[key] = e
}

// evictOneLocked removes a single entry. Callers must hold c.mu.
//
// This is not a true LRU: it prefers an already-expired entry (a free
// correctness win), and otherwise falls back to Go's randomized map
// iteration order as a cheap stand-in for random eviction. A production
// system handling many distinct cache keys would want a real LRU/LFU
// policy; for this gateway's scope, bounding memory took priority over
// optimal hit rate under eviction pressure.
func (c *Cache) evictOneLocked() {
	now := c.now()
	for k, e := range c.entries {
		if now.After(e.expiresAt) {
			delete(c.entries, k)
			return
		}
	}
	for k := range c.entries {
		delete(c.entries, k)
		return
	}
}

// Invalidate removes a single key.
func (c *Cache) Invalidate(key string) {
	c.mu.Lock()
	delete(c.entries, key)
	c.mu.Unlock()
}

// InvalidatePrefix removes all keys sharing the given prefix. Used so a
// mutating request (POST/PUT/PATCH/DELETE) to a path can invalidate any
// cached GET responses for that same path, including query-string variants.
func (c *Cache) InvalidatePrefix(prefix string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for k := range c.entries {
		if strings.HasPrefix(k, prefix) {
			delete(c.entries, k)
		}
	}
}

// PurgeExpired removes all currently-expired entries, independent of Get
// being called on them.
func (c *Cache) PurgeExpired() {
	c.mu.Lock()
	defer c.mu.Unlock()
	now := c.now()
	for k, e := range c.entries {
		if now.After(e.expiresAt) {
			delete(c.entries, k)
		}
	}
}

// Run periodically purges expired entries until ctx is cancelled. Intended
// to be started as a goroutine alongside the gateway server.
func (c *Cache) Run(ctx context.Context, interval time.Duration) {
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			c.PurgeExpired()
		}
	}
}

// Len reports the number of entries currently stored.
func (c *Cache) Len() int {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return len(c.entries)
}
