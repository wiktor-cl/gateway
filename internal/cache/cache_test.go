package cache

import (
	"context"
	"testing"
	"time"
)

func TestCache_SetGetRoundTrip(t *testing.T) {
	c := New(10)
	entry := Entry{StatusCode: 200, Body: []byte("hello")}
	c.Set("/foo", entry, time.Minute)

	got, ok := c.Get("/foo")
	if !ok {
		t.Fatal("expected cache hit")
	}
	if got.StatusCode != 200 || string(got.Body) != "hello" {
		t.Errorf("got %+v, want StatusCode=200 Body=hello", got)
	}
}

func TestCache_GetMiss(t *testing.T) {
	c := New(10)
	if _, ok := c.Get("/missing"); ok {
		t.Fatal("expected cache miss for unknown key")
	}
}

func TestCache_ExpiresAfterTTL(t *testing.T) {
	now := time.Now()
	c := newWithClock(10, func() time.Time { return now })
	c.Set("/foo", Entry{StatusCode: 200}, 5*time.Second)

	if _, ok := c.Get("/foo"); !ok {
		t.Fatal("expected hit before expiry")
	}

	now = now.Add(6 * time.Second)
	if _, ok := c.Get("/foo"); ok {
		t.Fatal("expected miss after TTL elapsed")
	}
}

func TestCache_EvictsAtCapacity(t *testing.T) {
	c := New(2)
	c.Set("/a", Entry{StatusCode: 200}, time.Minute)
	c.Set("/b", Entry{StatusCode: 200}, time.Minute)
	if c.Len() != 2 {
		t.Fatalf("Len() = %d, want 2", c.Len())
	}

	c.Set("/c", Entry{StatusCode: 200}, time.Minute)
	if c.Len() != 2 {
		t.Fatalf("Len() after over-capacity insert = %d, want 2 (one evicted)", c.Len())
	}
	if _, ok := c.Get("/c"); !ok {
		t.Fatal("newly inserted entry should always be present after eviction")
	}
}

func TestCache_EvictsExpiredEntryBeforeLive(t *testing.T) {
	now := time.Now()
	c := newWithClock(1, func() time.Time { return now })
	c.Set("/expired", Entry{StatusCode: 200}, time.Second)

	now = now.Add(2 * time.Second) // "/expired" is now stale but not yet purged
	c.Set("/fresh", Entry{StatusCode: 200}, time.Minute)

	if _, ok := c.Get("/expired"); ok {
		t.Error("expired entry should have been evicted to make room, not survived")
	}
	if _, ok := c.Get("/fresh"); !ok {
		t.Error("fresh entry should be present")
	}
}

func TestCache_Invalidate(t *testing.T) {
	c := New(10)
	c.Set("/foo", Entry{StatusCode: 200}, time.Minute)
	c.Invalidate("/foo")
	if _, ok := c.Get("/foo"); ok {
		t.Fatal("expected miss after explicit invalidation")
	}
}

func TestCache_InvalidatePrefix(t *testing.T) {
	c := New(10)
	c.Set("/api/users?page=1", Entry{StatusCode: 200}, time.Minute)
	c.Set("/api/users?page=2", Entry{StatusCode: 200}, time.Minute)
	c.Set("/api/orders", Entry{StatusCode: 200}, time.Minute)

	c.InvalidatePrefix("/api/users")

	if _, ok := c.Get("/api/users?page=1"); ok {
		t.Error("expected /api/users?page=1 invalidated")
	}
	if _, ok := c.Get("/api/users?page=2"); ok {
		t.Error("expected /api/users?page=2 invalidated")
	}
	if _, ok := c.Get("/api/orders"); !ok {
		t.Error("expected /api/orders to survive an unrelated prefix invalidation")
	}
}

func TestCache_PurgeExpired(t *testing.T) {
	now := time.Now()
	c := newWithClock(10, func() time.Time { return now })
	c.Set("/a", Entry{StatusCode: 200}, time.Second)
	c.Set("/b", Entry{StatusCode: 200}, time.Minute)

	now = now.Add(2 * time.Second)
	c.PurgeExpired()

	if c.Len() != 1 {
		t.Fatalf("Len() after purge = %d, want 1", c.Len())
	}
	if _, ok := c.Get("/b"); !ok {
		t.Error("expected /b (not expired) to survive purge")
	}
}

func TestCache_Run_StopsOnContextCancel(t *testing.T) {
	c := New(10)
	ctx, cancel := context.WithCancel(context.Background())

	done := make(chan struct{})
	go func() {
		c.Run(ctx, time.Millisecond)
		close(done)
	}()

	cancel()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("Run did not return after context cancellation")
	}
}
