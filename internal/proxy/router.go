// Package proxy implements the gateway's reverse proxy: routing requests to
// backend pools by host/path, rate limiting, response caching, and
// load-balanced forwarding via httputil.ReverseProxy.
package proxy

import (
	"net"
	"net/http"
	"sort"
	"strings"
	"time"

	"github.com/wiktor-cl/gateway/internal/lb"
)

// Route pairs a matcher (host + path prefix) with the backend pool and
// caching configuration that serves it.
type Route struct {
	Name         string
	Host         string // "" matches any host
	PathPrefix   string
	Balancer     *lb.Balancer
	CacheEnabled bool
	CacheTTL     time.Duration
}

// Router matches incoming requests to a Route by host (if the route
// specifies one) and longest path-prefix.
type Router struct {
	routes []*Route
}

// NewRouter builds a Router. Routes are matched longest-path-prefix-first,
// so a more specific route always wins over a broader one that also matches.
func NewRouter(routes []*Route) *Router {
	sorted := append([]*Route(nil), routes...)
	sort.SliceStable(sorted, func(i, j int) bool {
		return len(sorted[i].PathPrefix) > len(sorted[j].PathPrefix)
	})
	return &Router{routes: sorted}
}

// Match finds the best route for r, or nil if none matches.
func (rt *Router) Match(r *http.Request) *Route {
	host := stripPort(r.Host)
	for _, route := range rt.routes {
		if route.Host != "" && route.Host != host {
			continue
		}
		if strings.HasPrefix(r.URL.Path, route.PathPrefix) {
			return route
		}
	}
	return nil
}

func stripPort(host string) string {
	if h, _, err := net.SplitHostPort(host); err == nil {
		return h
	}
	return host
}
