package config

import (
	"strings"
	"testing"
	"time"
)

func TestParse_MinimalAppliesDefaults(t *testing.T) {
	yaml := `
routes:
  - name: users
    path_prefix: /api/users
    backends:
      - url: http://localhost:9001
`
	cfg, err := Parse([]byte(yaml))
	if err != nil {
		t.Fatalf("Parse returned error: %v", err)
	}

	if cfg.Listen != ":8080" {
		t.Errorf("Listen = %q, want :8080", cfg.Listen)
	}
	if cfg.Timeouts.Read.Duration() != 5*time.Second {
		t.Errorf("Timeouts.Read = %v, want 5s", cfg.Timeouts.Read.Duration())
	}
	if cfg.RateLimit.RequestsPerSecond != 10 {
		t.Errorf("RateLimit.RequestsPerSecond = %v, want 10", cfg.RateLimit.RequestsPerSecond)
	}
	if cfg.Cache.MaxEntries != 1000 {
		t.Errorf("Cache.MaxEntries = %v, want 1000", cfg.Cache.MaxEntries)
	}

	route := cfg.Routes[0]
	if route.HealthCheck.Path != "/healthz" {
		t.Errorf("HealthCheck.Path = %q, want /healthz", route.HealthCheck.Path)
	}
	if route.HealthCheck.HealthyThreshold != 2 {
		t.Errorf("HealthyThreshold = %d, want 2", route.HealthCheck.HealthyThreshold)
	}
	if route.HealthCheck.UnhealthyThreshold != 3 {
		t.Errorf("UnhealthyThreshold = %d, want 3", route.HealthCheck.UnhealthyThreshold)
	}
}

func TestParse_ExplicitValuesNotOverridden(t *testing.T) {
	yaml := `
listen: ":9090"
timeouts:
  read: 1s
rate_limit:
  requests_per_second: 42
  burst: 100
routes:
  - name: users
    path_prefix: /api/users
    cache_ttl: 15s
    cache_enabled: false
    health_check:
      path: /custom-health
      healthy_threshold: 5
    backends:
      - url: http://localhost:9001
`
	cfg, err := Parse([]byte(yaml))
	if err != nil {
		t.Fatalf("Parse returned error: %v", err)
	}

	if cfg.Listen != ":9090" {
		t.Errorf("Listen = %q, want :9090", cfg.Listen)
	}
	if cfg.Timeouts.Read.Duration() != time.Second {
		t.Errorf("Timeouts.Read = %v, want 1s", cfg.Timeouts.Read.Duration())
	}
	if cfg.RateLimit.RequestsPerSecond != 42 {
		t.Errorf("RequestsPerSecond = %v, want 42", cfg.RateLimit.RequestsPerSecond)
	}

	route := cfg.Routes[0]
	if route.HealthCheck.Path != "/custom-health" {
		t.Errorf("HealthCheck.Path = %q, want /custom-health", route.HealthCheck.Path)
	}
	if route.HealthCheck.HealthyThreshold != 5 {
		t.Errorf("HealthyThreshold = %d, want 5", route.HealthCheck.HealthyThreshold)
	}
	// UnhealthyThreshold wasn't set explicitly, should still get its default.
	if route.HealthCheck.UnhealthyThreshold != 3 {
		t.Errorf("UnhealthyThreshold = %d, want default 3", route.HealthCheck.UnhealthyThreshold)
	}

	if got := route.CacheEnabledFor(true); got != false {
		t.Errorf("CacheEnabledFor(true) = %v, want false (route override)", got)
	}
	if got := route.EffectiveCacheTTL(Duration(30 * time.Second)); got.Duration() != 15*time.Second {
		t.Errorf("EffectiveCacheTTL = %v, want 15s", got.Duration())
	}
}

func TestParse_NoRoutes(t *testing.T) {
	_, err := Parse([]byte(`listen: ":8080"`))
	if err == nil {
		t.Fatal("expected error for config with no routes, got nil")
	}
	if !strings.Contains(err.Error(), "at least one route") {
		t.Errorf("error = %v, want mention of 'at least one route'", err)
	}
}

func TestParse_DuplicateRouteNames(t *testing.T) {
	yaml := `
routes:
  - name: users
    path_prefix: /api/users
    backends: [{url: "http://localhost:9001"}]
  - name: users
    path_prefix: /api/other
    backends: [{url: "http://localhost:9002"}]
`
	_, err := Parse([]byte(yaml))
	if err == nil {
		t.Fatal("expected error for duplicate route names, got nil")
	}
	if !strings.Contains(err.Error(), "duplicate route name") {
		t.Errorf("error = %v, want mention of duplicate route name", err)
	}
}

func TestParse_InvalidBackendURL(t *testing.T) {
	yaml := `
routes:
  - name: users
    path_prefix: /api/users
    backends:
      - url: "not-a-valid-absolute-url"
`
	_, err := Parse([]byte(yaml))
	if err == nil {
		t.Fatal("expected error for invalid backend url, got nil")
	}
}

func TestParse_MissingBackends(t *testing.T) {
	yaml := `
routes:
  - name: users
    path_prefix: /api/users
    backends: []
`
	_, err := Parse([]byte(yaml))
	if err == nil {
		t.Fatal("expected error for route with no backends, got nil")
	}
}

func TestParse_InvalidDuration(t *testing.T) {
	yaml := `
timeouts:
  read: "not-a-duration"
routes:
  - name: users
    path_prefix: /api/users
    backends: [{url: "http://localhost:9001"}]
`
	_, err := Parse([]byte(yaml))
	if err == nil {
		t.Fatal("expected error for invalid duration string, got nil")
	}
}

func TestRouteConfig_CacheEnabledFor_DefaultsToGlobal(t *testing.T) {
	r := RouteConfig{} // CacheEnabled left nil
	if got := r.CacheEnabledFor(true); got != true {
		t.Errorf("CacheEnabledFor(true) = %v, want true", got)
	}
	if got := r.CacheEnabledFor(false); got != false {
		t.Errorf("CacheEnabledFor(false) = %v, want false", got)
	}
}
