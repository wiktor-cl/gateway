// Package health implements periodic backend health checking with
// hysteresis (consecutive success/failure thresholds), so a single
// transient failure or success doesn't flip a backend's routability.
package health

import (
	"context"
	"net/http"
	"time"

	"github.com/wiktor-cl/gateway/internal/lb"
)

// Checker periodically probes a backend's health endpoint and reports state
// transitions via a callback.
type Checker struct {
	Client             *http.Client
	Path               string
	Interval           time.Duration
	Timeout            time.Duration
	HealthyThreshold   int
	UnhealthyThreshold int
}

// NewChecker builds a Checker, applying sane minimums to the thresholds.
func NewChecker(path string, interval, timeout time.Duration, healthyThreshold, unhealthyThreshold int) *Checker {
	if healthyThreshold < 1 {
		healthyThreshold = 1
	}
	if unhealthyThreshold < 1 {
		unhealthyThreshold = 1
	}
	return &Checker{
		Client:             &http.Client{},
		Path:               path,
		Interval:           interval,
		Timeout:            timeout,
		HealthyThreshold:   healthyThreshold,
		UnhealthyThreshold: unhealthyThreshold,
	}
}

// Run probes backend.URL+Path every Interval until ctx is cancelled,
// invoking onChange whenever the backend's health state flips after
// crossing the relevant consecutive-result threshold. The first probe runs
// immediately rather than waiting a full interval, so a backend that's down
// at startup is excluded promptly.
func (c *Checker) Run(ctx context.Context, backend *lb.Backend, onChange func(healthy bool)) {
	ticker := time.NewTicker(c.Interval)
	defer ticker.Stop()

	consecutiveSuccess := 0
	consecutiveFailure := 0

	probe := func() {
		if c.probeOnce(ctx, backend) {
			consecutiveSuccess++
			consecutiveFailure = 0
			if !backend.Healthy() && consecutiveSuccess >= c.HealthyThreshold {
				backend.SetHealthy(true)
				if onChange != nil {
					onChange(true)
				}
			}
			return
		}

		consecutiveFailure++
		consecutiveSuccess = 0
		if backend.Healthy() && consecutiveFailure >= c.UnhealthyThreshold {
			backend.SetHealthy(false)
			if onChange != nil {
				onChange(false)
			}
		}
	}

	probe()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			probe()
		}
	}
}

func (c *Checker) probeOnce(ctx context.Context, backend *lb.Backend) bool {
	reqCtx, cancel := context.WithTimeout(ctx, c.Timeout)
	defer cancel()

	target := backend.URL.String() + c.Path
	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, target, nil)
	if err != nil {
		return false
	}

	resp, err := c.Client.Do(req)
	if err != nil {
		return false
	}
	defer func() { _ = resp.Body.Close() }()

	return resp.StatusCode >= 200 && resp.StatusCode < 300
}
