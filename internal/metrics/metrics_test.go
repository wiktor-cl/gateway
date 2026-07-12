package metrics

import (
	"strings"
	"testing"
)

func TestCounterVec_IncAndAdd(t *testing.T) {
	reg := NewRegistry()
	c := reg.NewCounterVec("test_counter", "a test counter", "route", "status")

	c.Inc("users", "200")
	c.Inc("users", "200")
	c.Add(3, "users", "500")

	if got := c.Value("users", "200"); got != 2 {
		t.Errorf("Value(users,200) = %v, want 2", got)
	}
	if got := c.Value("users", "500"); got != 3 {
		t.Errorf("Value(users,500) = %v, want 3", got)
	}
	if got := c.Value("orders", "200"); got != 0 {
		t.Errorf("Value(orders,200) = %v, want 0 (never observed)", got)
	}
}

func TestGaugeVec_Set(t *testing.T) {
	reg := NewRegistry()
	g := reg.NewGaugeVec("test_gauge", "a test gauge", "backend")

	g.Set(1, "backend-a")
	g.Set(0, "backend-b")
	g.Set(0, "backend-a") // overwrite

	if got := g.Value("backend-a"); got != 0 {
		t.Errorf("Value(backend-a) = %v, want 0 after overwrite", got)
	}
	if got := g.Value("backend-b"); got != 0 {
		t.Errorf("Value(backend-b) = %v, want 0", got)
	}
}

func TestHistogramVec_ObserveAndCount(t *testing.T) {
	reg := NewRegistry()
	h := reg.NewHistogramVec("test_hist", "a test histogram", []float64{0.1, 0.5, 1})

	h.Observe(0.05)
	h.Observe(0.3)
	h.Observe(2.0)

	if got := h.Count(); got != 3 {
		t.Errorf("Count() = %d, want 3", got)
	}
}

func TestRegistry_Expose_ContainsHelpAndType(t *testing.T) {
	reg := NewRegistry()
	c := reg.NewCounterVec("gateway_requests_total", "total requests", "route")
	c.Inc("users")

	out := reg.Expose()

	if !strings.Contains(out, "# HELP gateway_requests_total total requests") {
		t.Errorf("Expose() missing HELP line:\n%s", out)
	}
	if !strings.Contains(out, "# TYPE gateway_requests_total counter") {
		t.Errorf("Expose() missing TYPE line:\n%s", out)
	}
	if !strings.Contains(out, `gateway_requests_total{route="users"} 1`) {
		t.Errorf("Expose() missing expected sample line:\n%s", out)
	}
}

func TestRegistry_Expose_HistogramBucketsAreCumulative(t *testing.T) {
	reg := NewRegistry()
	h := reg.NewHistogramVec("test_hist", "help text", []float64{0.1, 1}, "route")

	h.Observe(0.05, "users") // falls in both buckets (<=0.1 and <=1)
	h.Observe(0.5, "users")  // falls only in the <=1 bucket

	out := reg.Expose()

	if !strings.Contains(out, `test_hist_bucket{route="users",le="0.1"} 1`) {
		t.Errorf("expected le=0.1 bucket count 1, got:\n%s", out)
	}
	if !strings.Contains(out, `test_hist_bucket{route="users",le="1"} 2`) {
		t.Errorf("expected le=1 bucket count 2 (cumulative), got:\n%s", out)
	}
	if !strings.Contains(out, `test_hist_bucket{route="users",le="+Inf"} 2`) {
		t.Errorf("expected +Inf bucket count 2, got:\n%s", out)
	}
	if !strings.Contains(out, `test_hist_count{route="users"} 2`) {
		t.Errorf("expected count 2, got:\n%s", out)
	}
	if !strings.Contains(out, `test_hist_sum{route="users"} 0.55`) {
		t.Errorf("expected sum 0.55, got:\n%s", out)
	}
}

func TestRegistry_Expose_MultipleMetricsAllPresent(t *testing.T) {
	reg := NewRegistry()
	reg.NewCounterVec("counter_a", "help a").Inc()
	reg.NewGaugeVec("gauge_b", "help b").Set(5)

	out := reg.Expose()
	if !strings.Contains(out, "counter_a") {
		t.Error("expected counter_a present in output")
	}
	if !strings.Contains(out, "gauge_b") {
		t.Error("expected gauge_b present in output")
	}
}

func TestCounterVec_NoLabels(t *testing.T) {
	reg := NewRegistry()
	c := reg.NewCounterVec("no_label_counter", "help")
	c.Inc()
	c.Inc()

	out := reg.Expose()
	if !strings.Contains(out, "no_label_counter 2") {
		t.Errorf("expected unlabeled counter line, got:\n%s", out)
	}
}
