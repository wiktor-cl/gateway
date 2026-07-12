// Package config loads and validates the gateway's YAML configuration:
// listen address, timeouts, rate limiting, caching, and the set of routes
// (each mapping a host/path match to a pool of backends with health checks).
package config

import (
	"fmt"
	"net/url"
	"os"

	"gopkg.in/yaml.v3"
)

type Config struct {
	Listen    string          `yaml:"listen"`
	Timeouts  TimeoutsConfig  `yaml:"timeouts"`
	RateLimit RateLimitConfig `yaml:"rate_limit"`
	Cache     CacheConfig     `yaml:"cache"`
	Routes    []RouteConfig   `yaml:"routes"`
}

type TimeoutsConfig struct {
	Read     Duration `yaml:"read"`
	Write    Duration `yaml:"write"`
	Idle     Duration `yaml:"idle"`
	Shutdown Duration `yaml:"shutdown"`
}

type RateLimitConfig struct {
	RequestsPerSecond float64 `yaml:"requests_per_second"`
	Burst             int     `yaml:"burst"`
}

type CacheConfig struct {
	Enabled    bool     `yaml:"enabled"`
	DefaultTTL Duration `yaml:"default_ttl"`
	MaxEntries int      `yaml:"max_entries"`
}

type BackendConfig struct {
	URL string `yaml:"url"`
}

type HealthCheckConfig struct {
	Path               string   `yaml:"path"`
	Interval           Duration `yaml:"interval"`
	Timeout            Duration `yaml:"timeout"`
	HealthyThreshold   int      `yaml:"healthy_threshold"`
	UnhealthyThreshold int      `yaml:"unhealthy_threshold"`
}

// RouteConfig describes one logical service: how requests are matched to it
// (host + path prefix) and the pool of backends that serve it.
type RouteConfig struct {
	Name        string            `yaml:"name"`
	Host        string            `yaml:"host"`
	PathPrefix  string            `yaml:"path_prefix"`
	Backends    []BackendConfig   `yaml:"backends"`
	HealthCheck HealthCheckConfig `yaml:"health_check"`
	// CacheTTL overrides the global cache.default_ttl for this route; zero
	// means "use the global default". Caching can be disabled per-route by
	// setting cache_enabled: false explicitly.
	CacheTTL     Duration `yaml:"cache_ttl"`
	CacheEnabled *bool    `yaml:"cache_enabled"`
}

// Load reads, parses, defaults, and validates the configuration file at path.
func Load(path string) (*Config, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("reading config file: %w", err)
	}
	return Parse(data)
}

// Parse parses raw YAML bytes into a validated Config. Exposed separately
// from Load so tests can exercise it without touching the filesystem.
func Parse(data []byte) (*Config, error) {
	var cfg Config
	if err := yaml.Unmarshal(data, &cfg); err != nil {
		return nil, fmt.Errorf("parsing config yaml: %w", err)
	}
	applyDefaults(&cfg)
	if err := cfg.Validate(); err != nil {
		return nil, fmt.Errorf("validating config: %w", err)
	}
	return &cfg, nil
}

func applyDefaults(cfg *Config) {
	if cfg.Listen == "" {
		cfg.Listen = ":8080"
	}
	if cfg.Timeouts.Read == 0 {
		cfg.Timeouts.Read = Duration(secondsDefault(5))
	}
	if cfg.Timeouts.Write == 0 {
		cfg.Timeouts.Write = Duration(secondsDefault(10))
	}
	if cfg.Timeouts.Idle == 0 {
		cfg.Timeouts.Idle = Duration(secondsDefault(60))
	}
	if cfg.Timeouts.Shutdown == 0 {
		cfg.Timeouts.Shutdown = Duration(secondsDefault(15))
	}
	if cfg.RateLimit.RequestsPerSecond == 0 {
		cfg.RateLimit.RequestsPerSecond = 10
	}
	if cfg.RateLimit.Burst == 0 {
		cfg.RateLimit.Burst = 20
	}
	if cfg.Cache.DefaultTTL == 0 {
		cfg.Cache.DefaultTTL = Duration(secondsDefault(30))
	}
	if cfg.Cache.MaxEntries == 0 {
		cfg.Cache.MaxEntries = 1000
	}
	for i := range cfg.Routes {
		r := &cfg.Routes[i]
		if r.HealthCheck.Path == "" {
			r.HealthCheck.Path = "/healthz"
		}
		if r.HealthCheck.Interval == 0 {
			r.HealthCheck.Interval = Duration(secondsDefault(5))
		}
		if r.HealthCheck.Timeout == 0 {
			r.HealthCheck.Timeout = Duration(secondsDefault(2))
		}
		if r.HealthCheck.HealthyThreshold == 0 {
			r.HealthCheck.HealthyThreshold = 2
		}
		if r.HealthCheck.UnhealthyThreshold == 0 {
			r.HealthCheck.UnhealthyThreshold = 3
		}
	}
}

func secondsDefault(n int) int64 {
	return int64(n) * 1_000_000_000
}

// Validate checks structural invariants that YAML unmarshalling alone can't
// enforce: at least one route, unique route names, well-formed backend URLs.
func (c *Config) Validate() error {
	if len(c.Routes) == 0 {
		return fmt.Errorf("at least one route must be configured")
	}
	seen := make(map[string]bool, len(c.Routes))
	for _, r := range c.Routes {
		if r.Name == "" {
			return fmt.Errorf("route name is required")
		}
		if seen[r.Name] {
			return fmt.Errorf("duplicate route name %q", r.Name)
		}
		seen[r.Name] = true

		if r.PathPrefix == "" {
			return fmt.Errorf("route %q: path_prefix is required", r.Name)
		}
		if len(r.Backends) == 0 {
			return fmt.Errorf("route %q: at least one backend is required", r.Name)
		}
		for _, b := range r.Backends {
			if b.URL == "" {
				return fmt.Errorf("route %q: backend url must not be empty", r.Name)
			}
			parsed, err := url.Parse(b.URL)
			if err != nil {
				return fmt.Errorf("route %q: invalid backend url %q: %w", r.Name, b.URL, err)
			}
			if parsed.Scheme == "" || parsed.Host == "" {
				return fmt.Errorf("route %q: backend url %q must be absolute", r.Name, b.URL)
			}
		}
	}
	return nil
}

// CacheEnabledFor reports whether responses for this route should be
// cached, resolving the route-level override against the global setting.
func (r RouteConfig) CacheEnabledFor(globalEnabled bool) bool {
	if r.CacheEnabled != nil {
		return *r.CacheEnabled
	}
	return globalEnabled
}

// EffectiveCacheTTL resolves the route's cache TTL against the global default.
func (r RouteConfig) EffectiveCacheTTL(globalDefault Duration) Duration {
	if r.CacheTTL != 0 {
		return r.CacheTTL
	}
	return globalDefault
}
