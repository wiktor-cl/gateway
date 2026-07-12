// Package metrics implements a minimal Prometheus-compatible metrics
// registry (counters, gauges, histograms) with hand-rolled text exposition,
// avoiding a dependency on the official client_golang library.
package metrics

import (
	"fmt"
	"sort"
	"strconv"
	"strings"
	"sync"
)

const labelSep = "\x1f" // unit separator; won't collide with real label values

func labelKey(values []string) string {
	return strings.Join(values, labelSep)
}

func decodeLabelKey(key string) []string {
	if key == "" {
		return nil
	}
	return strings.Split(key, labelSep)
}

func formatFloat(f float64) string {
	return strconv.FormatFloat(f, 'g', -1, 64)
}

// formatLabels renders `{name="value",...}` for the given label names and
// values, in order. Returns "" if there are no labels.
func formatLabels(names, values []string) string {
	if len(names) == 0 {
		return ""
	}
	parts := make([]string, len(names))
	for i, n := range names {
		v := ""
		if i < len(values) {
			v = values[i]
		}
		parts[i] = fmt.Sprintf("%s=%q", n, v)
	}
	return "{" + strings.Join(parts, ",") + "}"
}

// CounterVec is a family of monotonically increasing counters, one per
// distinct combination of label values.
type CounterVec struct {
	mu         sync.Mutex
	labelNames []string
	values     map[string]float64
}

func newCounterVec(labelNames ...string) *CounterVec {
	return &CounterVec{labelNames: labelNames, values: make(map[string]float64)}
}

// Inc increments the counter for the given label values by 1.
func (c *CounterVec) Inc(labelValues ...string) {
	c.Add(1, labelValues...)
}

// Add increments the counter for the given label values by delta.
func (c *CounterVec) Add(delta float64, labelValues ...string) {
	key := labelKey(labelValues)
	c.mu.Lock()
	c.values[key] += delta
	c.mu.Unlock()
}

// Value returns the current value for the given label values (0 if unset);
// mostly useful for tests.
func (c *CounterVec) Value(labelValues ...string) float64 {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.values[labelKey(labelValues)]
}

func (c *CounterVec) expose(name string) string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return renderVec(name, c.labelNames, c.values)
}

// GaugeVec is a family of values that can move up or down, one per distinct
// combination of label values (e.g. backend health: 1 = healthy, 0 = not).
type GaugeVec struct {
	mu         sync.Mutex
	labelNames []string
	values     map[string]float64
}

func newGaugeVec(labelNames ...string) *GaugeVec {
	return &GaugeVec{labelNames: labelNames, values: make(map[string]float64)}
}

// Set sets the gauge's value for the given label values.
func (g *GaugeVec) Set(value float64, labelValues ...string) {
	key := labelKey(labelValues)
	g.mu.Lock()
	g.values[key] = value
	g.mu.Unlock()
}

func (g *GaugeVec) Value(labelValues ...string) float64 {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.values[labelKey(labelValues)]
}

func (g *GaugeVec) expose(name string) string {
	g.mu.Lock()
	defer g.mu.Unlock()
	return renderVec(name, g.labelNames, g.values)
}

func renderVec(name string, labelNames []string, values map[string]float64) string {
	keys := make([]string, 0, len(values))
	for k := range values {
		keys = append(keys, k)
	}
	sort.Strings(keys)

	var sb strings.Builder
	for _, key := range keys {
		labelValues := decodeLabelKey(key)
		fmt.Fprintf(&sb, "%s%s %s\n", name, formatLabels(labelNames, labelValues), formatFloat(values[key]))
	}
	return sb.String()
}

type histogramValue struct {
	// bucketCounts[i] is the cumulative count of observations <= buckets[i],
	// matching Prometheus's cumulative histogram bucket semantics directly -
	// each Observe() increments every bucket whose boundary the value falls
	// under, so no further summation is needed at exposition time.
	bucketCounts []uint64
	sum          float64
	count        uint64
}

// HistogramVec is a family of fixed-bucket histograms, one per distinct
// combination of label values.
type HistogramVec struct {
	mu         sync.Mutex
	labelNames []string
	buckets    []float64
	values     map[string]*histogramValue
}

func newHistogramVec(buckets []float64, labelNames ...string) *HistogramVec {
	sorted := append([]float64(nil), buckets...)
	sort.Float64s(sorted)
	return &HistogramVec{
		labelNames: labelNames,
		buckets:    sorted,
		values:     make(map[string]*histogramValue),
	}
}

// Observe records value against the histogram for the given label values.
func (h *HistogramVec) Observe(value float64, labelValues ...string) {
	key := labelKey(labelValues)
	h.mu.Lock()
	defer h.mu.Unlock()

	v, ok := h.values[key]
	if !ok {
		v = &histogramValue{bucketCounts: make([]uint64, len(h.buckets))}
		h.values[key] = v
	}
	for i, boundary := range h.buckets {
		if value <= boundary {
			v.bucketCounts[i]++
		}
	}
	v.sum += value
	v.count++
}

// Count returns the number of observations recorded for the given label
// values (0 if unset); mostly useful for tests.
func (h *HistogramVec) Count(labelValues ...string) uint64 {
	h.mu.Lock()
	defer h.mu.Unlock()
	v, ok := h.values[labelKey(labelValues)]
	if !ok {
		return 0
	}
	return v.count
}

func (h *HistogramVec) expose(name string) string {
	h.mu.Lock()
	defer h.mu.Unlock()

	keys := make([]string, 0, len(h.values))
	for k := range h.values {
		keys = append(keys, k)
	}
	sort.Strings(keys)

	bucketLabelNames := append(append([]string{}, h.labelNames...), "le")

	var sb strings.Builder
	for _, key := range keys {
		v := h.values[key]
		baseValues := decodeLabelKey(key)

		for i, boundary := range h.buckets {
			bucketValues := append(append([]string{}, baseValues...), formatFloat(boundary))
			fmt.Fprintf(&sb, "%s_bucket%s %s\n", name, formatLabels(bucketLabelNames, bucketValues), formatFloat(float64(v.bucketCounts[i])))
		}
		infValues := append(append([]string{}, baseValues...), "+Inf")
		fmt.Fprintf(&sb, "%s_bucket%s %s\n", name, formatLabels(bucketLabelNames, infValues), formatFloat(float64(v.count)))

		fmt.Fprintf(&sb, "%s_sum%s %s\n", name, formatLabels(h.labelNames, baseValues), formatFloat(v.sum))
		fmt.Fprintf(&sb, "%s_count%s %d\n", name, formatLabels(h.labelNames, baseValues), v.count)
	}
	return sb.String()
}

type namedMetric struct {
	name       string
	help       string
	metricType string
	expose     func() string
}

// Registry holds a set of named metrics and renders them all in Prometheus
// text exposition format.
type Registry struct {
	mu      sync.Mutex
	metrics []namedMetric
}

// NewRegistry creates an empty Registry.
func NewRegistry() *Registry {
	return &Registry{}
}

func (r *Registry) add(name, help, metricType string, expose func() string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.metrics = append(r.metrics, namedMetric{name: name, help: help, metricType: metricType, expose: expose})
}

// NewCounterVec creates and registers a new CounterVec.
func (r *Registry) NewCounterVec(name, help string, labelNames ...string) *CounterVec {
	c := newCounterVec(labelNames...)
	r.add(name, help, "counter", func() string { return c.expose(name) })
	return c
}

// NewGaugeVec creates and registers a new GaugeVec.
func (r *Registry) NewGaugeVec(name, help string, labelNames ...string) *GaugeVec {
	g := newGaugeVec(labelNames...)
	r.add(name, help, "gauge", func() string { return g.expose(name) })
	return g
}

// NewHistogramVec creates and registers a new HistogramVec with the given
// (unsorted-ok) bucket boundaries.
func (r *Registry) NewHistogramVec(name, help string, buckets []float64, labelNames ...string) *HistogramVec {
	h := newHistogramVec(buckets, labelNames...)
	r.add(name, help, "histogram", func() string { return h.expose(name) })
	return h
}

// Expose renders every registered metric in Prometheus text exposition format.
func (r *Registry) Expose() string {
	r.mu.Lock()
	metricsCopy := append([]namedMetric(nil), r.metrics...)
	r.mu.Unlock()

	var sb strings.Builder
	for _, m := range metricsCopy {
		fmt.Fprintf(&sb, "# HELP %s %s\n", m.name, m.help)
		fmt.Fprintf(&sb, "# TYPE %s %s\n", m.name, m.metricType)
		sb.WriteString(m.expose())
	}
	return sb.String()
}
