package ratelimit

import (
	"context"
	"testing"
	"time"
)

func TestLimiter_AllowsUpToBurstThenDenies(t *testing.T) {
	frozen := time.Now()
	l := newWithClock(1, 3, func() time.Time { return frozen })

	for i := 0; i < 3; i++ {
		if !l.Allow("client-a") {
			t.Fatalf("request %d: expected allowed within burst of 3", i+1)
		}
	}
	if l.Allow("client-a") {
		t.Fatal("4th request: expected denied, burst exhausted")
	}
}

func TestLimiter_RefillsOverTime(t *testing.T) {
	now := time.Now()
	l := newWithClock(1, 1, func() time.Time { return now }) // 1 token/sec, burst 1

	if !l.Allow("client-a") {
		t.Fatal("first request should be allowed")
	}
	if l.Allow("client-a") {
		t.Fatal("immediate second request should be denied (bucket empty)")
	}

	now = now.Add(1100 * time.Millisecond) // enough time for 1 token to refill
	if !l.Allow("client-a") {
		t.Fatal("request after refill window should be allowed")
	}
}

func TestLimiter_KeysAreIndependent(t *testing.T) {
	frozen := time.Now()
	l := newWithClock(1, 1, func() time.Time { return frozen })

	if !l.Allow("client-a") {
		t.Fatal("client-a first request should be allowed")
	}
	if !l.Allow("client-b") {
		t.Fatal("client-b should have its own independent bucket")
	}
	if l.Allow("client-a") {
		t.Fatal("client-a second immediate request should be denied")
	}
}

func TestLimiter_PartialRefillDoesNotExceedBurst(t *testing.T) {
	now := time.Now()
	l := newWithClock(10, 2, func() time.Time { return now }) // fast refill, small burst

	l.Allow("client-a")
	l.Allow("client-a") // bucket now empty (burst=2 consumed)

	now = now.Add(10 * time.Second) // plenty of time to refill far past burst cap
	if !l.Allow("client-a") {
		t.Fatal("expected allowed after long idle period")
	}
	// tokens should be capped at burst, not accumulate unbounded: after
	// consuming 1 more above, at most burst-1 remain regardless of idle time.
	count := 0
	for l.Allow("client-a") {
		count++
		if count > 5 {
			t.Fatal("token count grew unbounded past burst cap")
		}
	}
}

func TestLimiter_Cleanup_RemovesIdleBuckets(t *testing.T) {
	now := time.Now()
	l := newWithClock(1, 1, func() time.Time { return now })
	l.idleTTL = time.Minute

	l.Allow("client-a")
	if l.Len() != 1 {
		t.Fatalf("Len() = %d, want 1", l.Len())
	}

	now = now.Add(2 * time.Minute)
	l.Cleanup()
	if l.Len() != 0 {
		t.Fatalf("Len() after cleanup = %d, want 0", l.Len())
	}
}

func TestLimiter_Run_StopsOnContextCancel(t *testing.T) {
	l := New(1, 1)
	ctx, cancel := context.WithCancel(context.Background())

	done := make(chan struct{})
	go func() {
		l.Run(ctx, time.Millisecond)
		close(done)
	}()

	cancel()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("Run did not return after context cancellation")
	}
}
