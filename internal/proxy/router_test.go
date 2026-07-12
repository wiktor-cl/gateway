package proxy

import (
	"net/http/httptest"
	"testing"
)

func TestRouter_MatchesByPathPrefix(t *testing.T) {
	users := &Route{Name: "users", PathPrefix: "/api/users"}
	orders := &Route{Name: "orders", PathPrefix: "/api/orders"}
	router := NewRouter([]*Route{users, orders})

	req := httptest.NewRequest("GET", "/api/users/42", nil)
	got := router.Match(req)
	if got == nil || got.Name != "users" {
		t.Fatalf("Match() = %v, want users route", got)
	}
}

func TestRouter_NoMatchReturnsNil(t *testing.T) {
	router := NewRouter([]*Route{{Name: "users", PathPrefix: "/api/users"}})
	req := httptest.NewRequest("GET", "/api/unknown", nil)
	if got := router.Match(req); got != nil {
		t.Fatalf("Match() = %v, want nil", got)
	}
}

func TestRouter_LongestPrefixWins(t *testing.T) {
	general := &Route{Name: "general", PathPrefix: "/api"}
	specific := &Route{Name: "specific", PathPrefix: "/api/users/admin"}
	router := NewRouter([]*Route{general, specific})

	req := httptest.NewRequest("GET", "/api/users/admin/42", nil)
	got := router.Match(req)
	if got == nil || got.Name != "specific" {
		t.Fatalf("Match() = %v, want the more specific route to win", got)
	}

	req2 := httptest.NewRequest("GET", "/api/users/other", nil)
	got2 := router.Match(req2)
	if got2 == nil || got2.Name != "general" {
		t.Fatalf("Match() = %v, want general route for a path the specific one doesn't cover", got2)
	}
}

func TestRouter_HostRestriction(t *testing.T) {
	restricted := &Route{Name: "restricted", Host: "api.example.com", PathPrefix: "/"}
	router := NewRouter([]*Route{restricted})

	matching := httptest.NewRequest("GET", "/anything", nil)
	matching.Host = "api.example.com"
	if got := router.Match(matching); got == nil {
		t.Fatal("expected match for the configured host")
	}

	other := httptest.NewRequest("GET", "/anything", nil)
	other.Host = "other.example.com"
	if got := router.Match(other); got != nil {
		t.Fatalf("Match() = %v, want nil for a non-matching host", got)
	}
}

func TestRouter_HostRestrictionIgnoresPort(t *testing.T) {
	restricted := &Route{Name: "restricted", Host: "api.example.com", PathPrefix: "/"}
	router := NewRouter([]*Route{restricted})

	req := httptest.NewRequest("GET", "/anything", nil)
	req.Host = "api.example.com:8443"
	if got := router.Match(req); got == nil {
		t.Fatal("expected match even when the request host includes a port")
	}
}

func TestRouter_EmptyHostMatchesAnyHost(t *testing.T) {
	route := &Route{Name: "any", PathPrefix: "/"}
	router := NewRouter([]*Route{route})

	req := httptest.NewRequest("GET", "/whatever", nil)
	req.Host = "totally.random.host"
	if got := router.Match(req); got == nil || got.Name != "any" {
		t.Fatalf("Match() = %v, want the host-agnostic route", got)
	}
}
