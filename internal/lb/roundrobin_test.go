package lb

import (
	"errors"
	"net/url"
	"testing"
)

func mustParse(t *testing.T, raw string) *url.URL {
	t.Helper()
	u, err := url.Parse(raw)
	if err != nil {
		t.Fatalf("url.Parse(%q) failed: %v", raw, err)
	}
	return u
}

func TestBalancer_RoundRobinsInOrder(t *testing.T) {
	b := New([]*url.URL{
		mustParse(t, "http://a"),
		mustParse(t, "http://b"),
		mustParse(t, "http://c"),
	})

	var seen []string
	for i := 0; i < 6; i++ {
		backend, err := b.Next()
		if err != nil {
			t.Fatalf("Next() error: %v", err)
		}
		seen = append(seen, backend.URL.String())
	}

	want := []string{"http://a", "http://b", "http://c", "http://a", "http://b", "http://c"}
	for i, w := range want {
		if seen[i] != w {
			t.Errorf("call %d: got %s, want %s (full sequence: %v)", i, seen[i], w, seen)
			break
		}
	}
}

func TestBalancer_SkipsUnhealthyBackends(t *testing.T) {
	b := New([]*url.URL{
		mustParse(t, "http://a"),
		mustParse(t, "http://b"),
		mustParse(t, "http://c"),
	})
	b.SetHealthy("http://b", false)

	for i := 0; i < 6; i++ {
		backend, err := b.Next()
		if err != nil {
			t.Fatalf("Next() error: %v", err)
		}
		if backend.URL.String() == "http://b" {
			t.Fatal("unhealthy backend b was returned by Next()")
		}
	}
}

func TestBalancer_ErrNoHealthyBackends(t *testing.T) {
	b := New([]*url.URL{mustParse(t, "http://a"), mustParse(t, "http://b")})
	b.SetHealthy("http://a", false)
	b.SetHealthy("http://b", false)

	_, err := b.Next()
	if !errors.Is(err, ErrNoHealthyBackends) {
		t.Fatalf("Next() error = %v, want ErrNoHealthyBackends", err)
	}
}

func TestBalancer_RecoversWhenBackendHealthyAgain(t *testing.T) {
	b := New([]*url.URL{mustParse(t, "http://a"), mustParse(t, "http://b")})
	b.SetHealthy("http://a", false)

	backend, err := b.Next()
	if err != nil {
		t.Fatalf("Next() error: %v", err)
	}
	if backend.URL.String() != "http://b" {
		t.Fatalf("expected only http://b while a is unhealthy, got %s", backend.URL.String())
	}

	b.SetHealthy("http://a", true)
	sawA := false
	for i := 0; i < 4; i++ {
		backend, err := b.Next()
		if err != nil {
			t.Fatalf("Next() error: %v", err)
		}
		if backend.URL.String() == "http://a" {
			sawA = true
		}
	}
	if !sawA {
		t.Fatal("expected http://a to be selected again after recovering")
	}
}

func TestBalancer_EmptyPool(t *testing.T) {
	b := New(nil)
	_, err := b.Next()
	if !errors.Is(err, ErrNoHealthyBackends) {
		t.Fatalf("Next() on empty pool error = %v, want ErrNoHealthyBackends", err)
	}
}
