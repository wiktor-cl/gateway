# gateway

[![CI](https://github.com/wiktor-cl/gateway/actions/workflows/ci.yml/badge.svg)](https://github.com/wiktor-cl/gateway/actions/workflows/ci.yml)

A production-shaped API gateway / reverse proxy written in idiomatic Go,
using only the standard library for HTTP handling (`net/http` +
`net/http/httputil`) - no web framework. It routes requests to backend pools
by host/path, load-balances across them, excludes unhealthy instances
automatically, rate-limits and caches responses, and exposes Prometheus
metrics - all wired together with `context.Context` for cancellation and
graceful shutdown.

```bash
docker compose up --build
```

| Service            | URL                          |
| ------------------ | ------------------------------ |
| Gateway            | http://localhost:8080          |
| Gateway metrics    | http://localhost:8080/metrics  |
| users-1 (direct)   | http://localhost:9001          |
| users-2 (direct, flaky) | http://localhost:9002     |
| orders-1 (direct)  | http://localhost:9003          |

## Why this exists

A reverse proxy is a small enough surface to implement honestly from
scratch, which makes it a good vehicle for demonstrating the parts of Go
that matter in backend infra work: composing `net/http` middleware,
threading `context.Context` through everything for cancellation, and
building the concurrency-safe primitives (rate limiter, cache, load
balancer) a gateway actually needs, rather than importing them.

## Architecture

```mermaid
flowchart LR
    C[Client]

    subgraph GW["gateway (net/http)"]
        MW["Middleware chain:<br/>RequestID -> Logging -> Recover -> Timeout"]
        RT[Router<br/>host + longest path-prefix match]
        RL[Rate limiter<br/>token bucket, per client IP]
        CA[Response cache<br/>TTL + invalidation]
        LB[Load balancer<br/>round-robin, health-aware]
        RP[httputil.ReverseProxy]
        MX["/metrics<br/>hand-rolled Prometheus exporter"]
    end

    subgraph HC["Health checkers (1 goroutine per backend)"]
        H1[GET /healthz on interval]
    end

    B1[(backend A)]
    B2[(backend B)]

    C --> MW --> RT
    RT --> RL
    RL -->|429 if exceeded| C
    RL --> CA
    CA -->|cache hit| C
    CA --> LB
    LB -->|502 if none healthy| C
    LB --> RP
    RP --> B1
    RP --> B2
    H1 -.->|SetHealthy true/false| LB
    H1 -.-> B1
    H1 -.-> B2
    C -.->|scrape| MX
```

**Why doesn't the diagram show the mock backends as part of "the gateway"?**
Because they aren't - `cmd/mockbackend` is a standalone demo service that
exists only so `docker compose up` has something realistic to route to and
load-balance across, including one instance configured to fail its health
check some percentage of the time so the exclusion behavior is visible
without needing a real flaky dependency.

## What each package does, and why it's shaped that way

| Package | Responsibility | Design note |
| ------- | --------------- | ------------ |
| `internal/config` | Load, default, and validate the YAML config | Durations are a custom `Duration` type so `read: 5s` works, rather than requiring raw nanosecond integers |
| `internal/ratelimit` | Per-key token bucket | Clock is injectable (unexported constructor) so refill math is tested without real sleeps |
| `internal/cache` | TTL response cache with capacity eviction | Prefers evicting an already-expired entry over an arbitrary live one - a free correctness win before falling back to Go's randomized map iteration as a cheap stand-in for LRU |
| `internal/lb` | Round-robin over a backend pool | Backends start **healthy** by assumption, not unknown/unhealthy - avoids an artificial "no healthy backends" window before the first health probe completes |
| `internal/health` | Periodic health probes with hysteresis | Consecutive success/failure *thresholds* (not single-probe flips) prevent a backend from flapping in and out of rotation on transient blips |
| `internal/metrics` | Prometheus-format counters/gauges/histograms | Hand-rolled rather than `client_golang` - the exposition format is simple enough to implement directly, and doing so keeps the dependency graph to exactly one library (see below) |
| `internal/middleware` | Request ID, structured logging, timeout, panic recovery, `/metrics` handler | Plain `func(http.Handler) http.Handler` composition - the stdlib idiom, no router/framework needed |
| `internal/proxy` | Routing + the actual reverse-proxy handler | Ties rate limiting, caching, and load balancing together in front of `httputil.ReverseProxy` |
| `internal/server` | Wires everything from `*config.Config`, owns the listener and every background goroutine | Binds the listen address in `New`, not `Run` - a bad address fails fast, and tests can read back the actual port when configured with `:0` |

### Idiomatic-Go choices worth calling out

- **One external dependency, on purpose**: `gopkg.in/yaml.v3`. There's no
  YAML parser in the standard library, and hand-writing one would be pure
  busywork rather than a demonstration of anything. Everything else -
  routing, the reverse proxy itself, rate limiting, caching, load balancing,
  health checking, metrics, structured logging - is `net/http` and the rest
  of the standard library.
- **Concrete types over interfaces, except where there's a real second
  implementation.** `Gateway` takes a `*lb.Balancer`, `*cache.Cache`, and
  `*ratelimit.Limiter` directly rather than interfaces wrapping them -
  there's exactly one implementation of each, and Go's own guidance is that
  an interface earns its keep when there's a second implementation or a
  genuine seam to substitute at, not by default. Where an interface *is* the
  right tool - `http.Handler` for middleware composition, `http.Flusher` so
  streamed responses aren't silently buffered by the caching layer, `error`
  with `errors.Is` for `ErrNoHealthyBackends` - it's used the way the
  standard library itself uses it.
- **`context.Context` everywhere it can matter**: every background loop
  (health checkers, cache/limiter cleanup) takes a `ctx` and exits on
  cancellation; `signal.NotifyContext` in `main` turns SIGINT/SIGTERM into
  that same cancellation; `httputil.ReverseProxy` picks up the inbound
  request's context automatically, so a client disconnect or the `Timeout`
  middleware's deadline propagates all the way to the outbound backend
  request for free.

### Reliability behaviors, and how each is actually tested

- **Idempotent-safe caching**: only `GET` responses are cached; a
  successful mutating request (`POST`/`PUT`/`PATCH`/`DELETE`) invalidates
  every cached variant of that path (including different query strings).
  Tested end-to-end in `internal/proxy/gateway_test.go` by counting real
  backend calls across a GET → GET → POST → GET sequence.
- **Load balancing excludes unhealthy backends automatically**: the health
  checker flips a backend's state only after crossing a consecutive
  success/failure threshold, and the balancer's `Next()` simply skips
  anything currently marked unhealthy. Tested with a real backend that
  starts unhealthy, recovers, and is routed to again.
- **Graceful shutdown doesn't drop in-flight requests**: `Server.Run` calls
  `http.Server.Shutdown`, which waits for active handlers to finish before
  returning. Tested directly in `internal/server/server_test.go`: a request
  is sent to a handler that blocks until released, shutdown is triggered
  while it's still in flight, and the test asserts shutdown does *not*
  return until the request completes and gets its response.
- **Rate limiting is per-client**: keyed by remote IP (not
  `X-Forwarded-For`, which would be trivially spoofable without a
  trusted-proxy allowlist gateway doesn't have). Tested for both the
  429-after-burst behavior and independence between distinct client IPs.

## API surface

The gateway itself has no fixed API - routes are entirely config-driven
(see `config/gateway.yaml`). The one gateway-owned endpoint is:

| Method | Path | Notes |
| ------ | ---- | ----- |
| GET | `/metrics` | Prometheus exposition format: request counts/duration by route, cache hits/misses, rate-limit rejections, backend health |

Everything else is proxied according to the configured routes' host/path
match.

## Running it

```bash
docker compose up --build
```

This starts three mock backends (`users-1`, `users-2` - the latter
deliberately flaky at a 30% failure rate on its health check - and
`orders-1`) plus the gateway in front of them, using the example config at
`config/gateway.yaml`. No environment variables or API keys are required.

Try it:

```bash
# Load-balanced across users-1 and users-2 (watch the "backend" field rotate,
# and users-2 eventually drop out of rotation as its health check fails):
curl http://localhost:8080/api/users/1

# Cached for 5s - the "timestamp" field won't change on an immediate repeat:
curl http://localhost:8080/api/users/1
curl http://localhost:8080/api/users/1

# orders has caching disabled per-route - timestamp changes every time:
curl http://localhost:8080/api/orders/1

# Gateway's own metrics:
curl http://localhost:8080/metrics
```

## Testing

Every package is tested with plain `go test` - no Docker or external
services required, since the reverse proxy, health checks, and caching are
all exercised against real `httptest.Server` instances rather than mocks.

```bash
go vet ./...
go test ./...          # unit + integration tests, all packages
go test -race ./...    # race detector (needs a C toolchain; see note below)
```

`go test -race` requires cgo, which in turn needs a C compiler - it runs in
CI (`ubuntu-latest` ships one) but may not work out of the box on a bare
Windows machine without MinGW installed.

## What I'd change for a real production deployment

- The cache's eviction policy is capacity-bounded but not a true LRU
  (expired entries are preferred for eviction, then Go's randomized map
  iteration order stands in for "pick something"). Fine at this scale; a
  real LRU/LFU would matter once hit rate under eviction pressure starts to
  matter.
- Rate limiting is in-process/per-instance. A gateway running as more than
  one replica would need a shared store (Redis token buckets, or similar)
  for the limit to be enforced across instances rather than per-instance.
- `X-Forwarded-For`-based client identification, gated behind an explicit
  trusted-proxy allowlist, for deployments that sit behind a real load
  balancer or CDN.
- TLS termination and mTLS to backends aren't handled here; this gateway
  assumes it sits behind something else that terminates TLS, or is only
  ever deployed on a private network.
