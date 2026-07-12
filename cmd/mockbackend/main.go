// Command mockbackend is a tiny configurable HTTP service used as a
// backend behind the gateway in the docker-compose demo. It identifies
// itself in every response (so load balancing across replicas is visible)
// and can simulate flakiness so the gateway's health-check-driven exclusion
// is visible too, without needing any real external dependency.
package main

import (
	"encoding/json"
	"log"
	"math/rand"
	"net/http"
	"os"
	"strconv"
	"time"
)

func main() {
	port := getEnv("PORT", "9000")
	name := getEnv("NAME", "backend")
	failureRate := getEnvFloat("FAILURE_RATE", 0)
	latency := getEnvDuration("LATENCY_MS", 0)

	mux := http.NewServeMux()

	mux.HandleFunc("/healthz", func(w http.ResponseWriter, r *http.Request) {
		if rand.Float64() < failureRate {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		w.WriteHeader(http.StatusOK)
	})

	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		if latency > 0 {
			time.Sleep(latency)
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"backend":   name,
			"path":      r.URL.Path,
			"method":    r.Method,
			"timestamp": time.Now().UTC().Format(time.RFC3339Nano),
		})
	})

	addr := ":" + port
	log.Printf("mockbackend %q listening on %s (failure_rate=%.2f)", name, addr, failureRate)
	if err := http.ListenAndServe(addr, mux); err != nil { //nolint:gosec // demo-only service, no need for timeouts here
		log.Fatal(err)
	}
}

func getEnv(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}

func getEnvFloat(key string, fallback float64) float64 {
	v := os.Getenv(key)
	if v == "" {
		return fallback
	}
	f, err := strconv.ParseFloat(v, 64)
	if err != nil {
		return fallback
	}
	return f
}

func getEnvDuration(key string, fallbackMs int) time.Duration {
	v := os.Getenv(key)
	if v == "" {
		return time.Duration(fallbackMs) * time.Millisecond
	}
	ms, err := strconv.Atoi(v)
	if err != nil {
		return time.Duration(fallbackMs) * time.Millisecond
	}
	return time.Duration(ms) * time.Millisecond
}
