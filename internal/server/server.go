// Package server wires the gateway's components together from
// configuration (routing, rate limiting, caching, health checking, metrics)
// and manages the HTTP server's lifecycle, including graceful shutdown.
package server

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"sync"
	"time"

	"github.com/wiktor-cl/gateway/internal/cache"
	"github.com/wiktor-cl/gateway/internal/config"
	"github.com/wiktor-cl/gateway/internal/health"
	"github.com/wiktor-cl/gateway/internal/lb"
	"github.com/wiktor-cl/gateway/internal/middleware"
	"github.com/wiktor-cl/gateway/internal/proxy"
	"github.com/wiktor-cl/gateway/internal/ratelimit"
)

// Server owns the gateway's listener, HTTP server, and every background
// goroutine (health checkers, rate limiter/cache cleanup), so all of it can
// be brought down together on shutdown.
type Server struct {
	httpServer      *http.Server
	listener        net.Listener
	logger          *slog.Logger
	shutdownTimeout time.Duration

	cancelBackground context.CancelFunc
	wg               sync.WaitGroup
}

// New builds a fully-wired Server from cfg: a Balancer and health Checker
// per route, the rate limiter, cache, metrics registry, and proxy Gateway
// handler, composed with the middleware chain. The listen address is bound
// immediately (not deferred to Run) so a bad address fails fast and tests
// can discover the actual bound port when Listen is ":0".
func New(cfg *config.Config, logger *slog.Logger) (*Server, error) {
	listener, err := net.Listen("tcp", cfg.Listen)
	if err != nil {
		return nil, fmt.Errorf("binding listen address %q: %w", cfg.Listen, err)
	}

	backgroundCtx, cancel := context.WithCancel(context.Background())
	srv := &Server{
		listener:         listener,
		logger:           logger,
		shutdownTimeout:  cfg.Timeouts.Shutdown.Duration(),
		cancelBackground: cancel,
	}

	metrics := middleware.NewMetrics()
	limiter := ratelimit.New(cfg.RateLimit.RequestsPerSecond, cfg.RateLimit.Burst)

	var responseCache *cache.Cache
	if cfg.Cache.Enabled {
		responseCache = cache.New(cfg.Cache.MaxEntries)
	}

	routes, err := srv.buildRoutes(backgroundCtx, cfg, responseCache, metrics)
	if err != nil {
		cancel()
		_ = listener.Close()
		return nil, err
	}

	srv.startBackground(backgroundCtx, limiter, responseCache)

	gateway := &proxy.Gateway{
		Router:  proxy.NewRouter(routes),
		Limiter: limiter,
		Cache:   responseCache,
		Metrics: metrics,
		Logger:  logger,
	}

	mux := http.NewServeMux()
	mux.Handle("/metrics", metrics.Handler())
	mux.Handle("/", gateway)

	var handler http.Handler = mux
	handler = middleware.Timeout(cfg.Timeouts.Write.Duration(), "gateway timeout")(handler)
	handler = middleware.Recover(logger)(handler)
	handler = middleware.Logging(logger)(handler)
	handler = middleware.RequestID(handler)

	srv.httpServer = &http.Server{
		Handler:      handler,
		ReadTimeout:  cfg.Timeouts.Read.Duration(),
		WriteTimeout: cfg.Timeouts.Write.Duration(),
		IdleTimeout:  cfg.Timeouts.Idle.Duration(),
	}

	return srv, nil
}

func (s *Server) buildRoutes(ctx context.Context, cfg *config.Config, responseCache *cache.Cache, metrics *middleware.Metrics) ([]*proxy.Route, error) {
	routes := make([]*proxy.Route, 0, len(cfg.Routes))

	for _, rc := range cfg.Routes {
		urls := make([]*url.URL, 0, len(rc.Backends))
		for _, b := range rc.Backends {
			u, err := url.Parse(b.URL)
			if err != nil {
				return nil, fmt.Errorf("route %q: parsing backend url %q: %w", rc.Name, b.URL, err)
			}
			urls = append(urls, u)
		}

		balancer := lb.New(urls)
		routes = append(routes, &proxy.Route{
			Name:         rc.Name,
			Host:         rc.Host,
			PathPrefix:   rc.PathPrefix,
			Balancer:     balancer,
			CacheEnabled: responseCache != nil && rc.CacheEnabledFor(cfg.Cache.Enabled),
			CacheTTL:     rc.EffectiveCacheTTL(cfg.Cache.DefaultTTL).Duration(),
		})

		s.startHealthChecks(ctx, rc, balancer, metrics)
	}

	return routes, nil
}

func (s *Server) startHealthChecks(ctx context.Context, rc config.RouteConfig, balancer *lb.Balancer, metrics *middleware.Metrics) {
	checker := health.NewChecker(
		rc.HealthCheck.Path,
		rc.HealthCheck.Interval.Duration(),
		rc.HealthCheck.Timeout.Duration(),
		rc.HealthCheck.HealthyThreshold,
		rc.HealthCheck.UnhealthyThreshold,
	)

	for _, backend := range balancer.Backends() {
		backend := backend
		routeName := rc.Name
		metrics.BackendHealth.Set(1, routeName, backend.URL.String())

		s.wg.Add(1)
		go func() {
			defer s.wg.Done()
			checker.Run(ctx, backend, func(healthy bool) {
				state := 0.0
				if healthy {
					state = 1
				}
				metrics.BackendHealth.Set(state, routeName, backend.URL.String())
				s.logger.Info("backend health changed",
					"route", routeName, "backend", backend.URL.String(), "healthy", healthy)
			})
		}()
	}
}

func (s *Server) startBackground(ctx context.Context, limiter *ratelimit.Limiter, responseCache *cache.Cache) {
	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		limiter.Run(ctx, time.Minute)
	}()

	if responseCache != nil {
		s.wg.Add(1)
		go func() {
			defer s.wg.Done()
			responseCache.Run(ctx, time.Minute)
		}()
	}
}

// Addr returns the actual bound listen address (useful in tests when the
// configured address is "127.0.0.1:0").
func (s *Server) Addr() string {
	return s.listener.Addr().String()
}

// Run serves HTTP until ctx is cancelled, then performs a graceful
// shutdown: stop accepting new connections, let in-flight requests finish
// (up to the configured shutdown timeout), and stop all background
// goroutines (health checkers, cache/limiter cleanup).
func (s *Server) Run(ctx context.Context) error {
	serveErr := make(chan error, 1)
	go func() {
		s.logger.Info("gateway listening", "addr", s.Addr())
		err := s.httpServer.Serve(s.listener)
		if err != nil && !errors.Is(err, http.ErrServerClosed) {
			serveErr <- err
			return
		}
		serveErr <- nil
	}()

	select {
	case err := <-serveErr:
		s.cancelBackground()
		s.wg.Wait()
		return err
	case <-ctx.Done():
	}

	s.logger.Info("shutting down gateway", "timeout", s.shutdownTimeout)
	shutdownCtx, cancel := context.WithTimeout(context.Background(), s.shutdownTimeout)
	defer cancel()

	err := s.httpServer.Shutdown(shutdownCtx)
	s.cancelBackground()
	s.wg.Wait()
	if err != nil {
		return fmt.Errorf("server shutdown: %w", err)
	}
	return nil
}
