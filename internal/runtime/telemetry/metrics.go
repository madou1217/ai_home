// Package telemetry provides low-overhead thread-safe latency histograms,
// throughput/goodput counters, packet loss/jitter gauges, error counters,
// rate limiting, and redacted security audit logging across AIH subsystems.
package telemetry

import (
	"math"
	"sort"
	"strings"
	"sync"
	"time"
)

const (
	DomainRemoteFS      = "remotefs"
	DomainFUSE          = "fuse"
	DomainPTY           = "pty"
	DomainNetworkFabric = "networkfabric"
	DomainProxy         = "proxy"
	DomainClipboard     = "clipboard"

	defaultHistogramWindow = 8192
)

// LatencySnapshot is the JSON-serializable summary of observed latencies.
type LatencySnapshot struct {
	Count   uint64  `json:"count"`
	Sampled int     `json:"sampled"`
	MinMs   float64 `json:"minMs"`
	P50Ms   float64 `json:"p50Ms"`
	P95Ms   float64 `json:"p95Ms"`
	P99Ms   float64 `json:"p99Ms"`
	MaxMs   float64 `json:"maxMs"`
	MeanMs  float64 `json:"meanMs"`
}

// LatencyHistogram computes exact percentiles over observed durations.
// When maxSamples > 0 it retains a bounded ring of the most recent maxSamples
// observations while maintaining exact total count, sum, min, and max.
// When maxSamples <= 0 it retains every sample (exact unbounded benchmark mode).
type LatencyHistogram struct {
	mu         sync.Mutex
	maxSamples int
	samples    []int64
	cursor     int
	full       bool
	count      uint64
	sumNs      int64
	minNs      int64
	maxNs      int64
}

// NewLatencyHistogram creates a bounded sliding-window latency histogram.
func NewLatencyHistogram(maxSamples int) *LatencyHistogram {
	if maxSamples <= 0 {
		maxSamples = defaultHistogramWindow
	}
	return &LatencyHistogram{maxSamples: maxSamples}
}

// NewExactHistogram creates an unbounded histogram retaining every observation.
func NewExactHistogram() *LatencyHistogram {
	return &LatencyHistogram{maxSamples: 0}
}

// Observe records a single duration observation.
func (h *LatencyHistogram) Observe(dur time.Duration) {
	ns := dur.Nanoseconds()
	if ns < 0 {
		ns = 0
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.count == 0 {
		h.minNs = ns
		h.maxNs = ns
	} else {
		if ns < h.minNs {
			h.minNs = ns
		}
		if ns > h.maxNs {
			h.maxNs = ns
		}
	}
	h.count++
	h.sumNs += ns
	if h.maxSamples == 0 {
		h.samples = append(h.samples, ns)
		return
	}
	if len(h.samples) < h.maxSamples {
		h.samples = append(h.samples, ns)
		return
	}
	h.samples[h.cursor] = ns
	h.cursor++
	if h.cursor >= h.maxSamples {
		h.cursor = 0
		h.full = true
	}
}

// Snapshot computes exact p50/p95/p99/min/max/mean/count over recorded samples.
func (h *LatencyHistogram) Snapshot() LatencySnapshot {
	h.mu.Lock()
	count := h.count
	if count == 0 {
		h.mu.Unlock()
		return LatencySnapshot{}
	}
	copied := make([]int64, len(h.samples))
	copy(copied, h.samples)
	minNs := h.minNs
	maxNs := h.maxNs
	sumNs := h.sumNs
	h.mu.Unlock()

	sort.Slice(copied, func(i, j int) bool { return copied[i] < copied[j] })
	toMs := func(ns int64) float64 {
		return math.Round((float64(ns)/1e6)*1000) / 1000
	}
	pct := func(q float64) float64 {
		n := len(copied)
		if n == 0 {
			return 0
		}
		idx := int(math.Ceil(q*float64(n))) - 1
		if idx < 0 {
			idx = 0
		}
		if idx >= n {
			idx = n - 1
		}
		return toMs(copied[idx])
	}
	meanMs := math.Round((float64(sumNs)/float64(count)/1e6)*1000) / 1000
	return LatencySnapshot{
		Count:   count,
		Sampled: len(copied),
		MinMs:   toMs(minNs),
		P50Ms:   pct(0.50),
		P95Ms:   pct(0.95),
		P99Ms:   pct(0.99),
		MaxMs:   toMs(maxNs),
		MeanMs:  meanMs,
	}
}

// ThroughputSnapshot reports cumulative bytes and average rate for a domain/op.
type ThroughputSnapshot struct {
	Bytes       int64   `json:"bytes"`
	Ops         uint64  `json:"ops"`
	ElapsedSec  float64 `json:"elapsedSec"`
	BytesPerSec float64 `json:"bytesPerSec"`
	MiBPerSec   float64 `json:"mibPerSec"`
	Mbps        float64 `json:"mbps"`
}

type throughputEntry struct {
	bytes     int64
	ops       uint64
	startedAt time.Time
	updatedAt time.Time
}

// PacketStatsSnapshot reports packet loss and jitter telemetry.
type PacketStatsSnapshot struct {
	Sent        uint64  `json:"sent"`
	Lost        uint64  `json:"lost"`
	LossPercent float64 `json:"lossPercent"`
	JitterMs    float64 `json:"jitterMs"`
	UpdatedAt   int64   `json:"updatedAt"`
}

// ErrorSnapshot reports structured error counts per (domain, op, code).
type ErrorSnapshot struct {
	Domain string `json:"domain"`
	Op     string `json:"op"`
	Code   string `json:"code"`
	Count  uint64 `json:"count"`
	LastAt int64  `json:"lastAt"`
}

type metricKey struct {
	domain string
	op     string
}

type errorKey struct {
	domain string
	op     string
	code   string
}

// RegistrySnapshot is the complete point-in-time telemetry view.
type RegistrySnapshot struct {
	CapturedAt  time.Time                                 `json:"capturedAt"`
	Latencies   map[string]map[string]LatencySnapshot     `json:"latencies"`
	Throughput  map[string]map[string]ThroughputSnapshot  `json:"throughput"`
	PacketStats map[string]map[string]PacketStatsSnapshot `json:"packetStats,omitempty"`
	Gauges      map[string]map[string]float64             `json:"gauges,omitempty"`
	Errors      []ErrorSnapshot                           `json:"errors,omitempty"`
}

// Registry aggregates metrics across all AIH runtime domains.
type Registry struct {
	mu          sync.RWMutex
	latencies   map[metricKey]*LatencyHistogram
	throughput  map[metricKey]*throughputEntry
	packetStats map[metricKey]PacketStatsSnapshot
	gauges      map[metricKey]float64
	errors      map[errorKey]*ErrorSnapshot
}

// NewRegistry creates an isolated telemetry registry.
func NewRegistry() *Registry {
	return &Registry{
		latencies:   make(map[metricKey]*LatencyHistogram),
		throughput:  make(map[metricKey]*throughputEntry),
		packetStats: make(map[metricKey]PacketStatsSnapshot),
		gauges:      make(map[metricKey]float64),
		errors:      make(map[errorKey]*ErrorSnapshot),
	}
}

var defaultRegistry = NewRegistry()

// Default returns the process-wide telemetry registry.
func Default() *Registry { return defaultRegistry }

func sanitizeMetricToken(s, fallback string) string {
	s = strings.TrimSpace(s)
	if s == "" {
		return fallback
	}
	if len(s) > 96 {
		s = s[:96]
	}
	return s
}

// RecordLatency records an operation latency under (domain, op).
func (r *Registry) RecordLatency(domain, op string, dur time.Duration) {
	if r == nil {
		return
	}
	key := metricKey{
		domain: sanitizeMetricToken(domain, "unknown"),
		op:     sanitizeMetricToken(op, "op"),
	}
	r.mu.RLock()
	hist := r.latencies[key]
	r.mu.RUnlock()
	if hist == nil {
		r.mu.Lock()
		hist = r.latencies[key]
		if hist == nil {
			hist = NewLatencyHistogram(defaultHistogramWindow)
			r.latencies[key] = hist
		}
		r.mu.Unlock()
	}
	hist.Observe(dur)
}

// RecordBytes accumulates transferred bytes for throughput/goodput tracking.
func (r *Registry) RecordBytes(domain, op string, n int64) {
	if r == nil || n < 0 {
		return
	}
	key := metricKey{
		domain: sanitizeMetricToken(domain, "unknown"),
		op:     sanitizeMetricToken(op, "bytes"),
	}
	now := time.Now()
	r.mu.Lock()
	entry := r.throughput[key]
	if entry == nil {
		entry = &throughputEntry{startedAt: now}
		r.throughput[key] = entry
	}
	entry.bytes += n
	entry.ops++
	entry.updatedAt = now
	r.mu.Unlock()
}

// RecordPacketStats updates packet loss and jitter telemetry for (domain, op).
func (r *Registry) RecordPacketStats(domain, op string, sent, lost uint64, jitter time.Duration) {
	if r == nil {
		return
	}
	key := metricKey{
		domain: sanitizeMetricToken(domain, "unknown"),
		op:     sanitizeMetricToken(op, "packets"),
	}
	if lost > sent {
		lost = sent
	}
	var lossPct float64
	if sent > 0 {
		lossPct = math.Round((float64(lost)/float64(sent))*10000) / 100
	}
	jitterMs := math.Round((float64(jitter.Nanoseconds())/1e6)*1000) / 1000
	if jitterMs < 0 {
		jitterMs = 0
	}
	r.mu.Lock()
	r.packetStats[key] = PacketStatsSnapshot{
		Sent:        sent,
		Lost:        lost,
		LossPercent: lossPct,
		JitterMs:    jitterMs,
		UpdatedAt:   time.Now().Unix(),
	}
	r.mu.Unlock()
}

// SetGauge sets an arbitrary numeric gauge under (domain, name).
func (r *Registry) SetGauge(domain, name string, value float64) {
	if r == nil || math.IsNaN(value) || math.IsInf(value, 0) {
		return
	}
	key := metricKey{
		domain: sanitizeMetricToken(domain, "unknown"),
		op:     sanitizeMetricToken(name, "gauge"),
	}
	r.mu.Lock()
	r.gauges[key] = value
	r.mu.Unlock()
}

// RecordError increments the structured error counter for (domain, op, code).
func (r *Registry) RecordError(domain, op, code string) {
	if r == nil {
		return
	}
	key := errorKey{
		domain: sanitizeMetricToken(domain, "unknown"),
		op:     sanitizeMetricToken(op, "op"),
		code:   sanitizeMetricToken(code, "error"),
	}
	now := time.Now().Unix()
	r.mu.Lock()
	entry := r.errors[key]
	if entry == nil {
		entry = &ErrorSnapshot{Domain: key.domain, Op: key.op, Code: key.code}
		r.errors[key] = entry
	}
	entry.Count++
	entry.LastAt = now
	r.mu.Unlock()
}

// Snapshot returns an immutable point-in-time snapshot of all recorded metrics.
func (r *Registry) Snapshot() RegistrySnapshot {
	snap := RegistrySnapshot{
		CapturedAt:  time.Now().UTC(),
		Latencies:   make(map[string]map[string]LatencySnapshot),
		Throughput:  make(map[string]map[string]ThroughputSnapshot),
		PacketStats: make(map[string]map[string]PacketStatsSnapshot),
		Gauges:      make(map[string]map[string]float64),
	}
	if r == nil {
		return snap
	}
	r.mu.RLock()
	hists := make(map[metricKey]*LatencyHistogram, len(r.latencies))
	for k, h := range r.latencies {
		hists[k] = h
	}
	now := time.Now()
	for k, e := range r.throughput {
		elapsed := e.updatedAt.Sub(e.startedAt).Seconds()
		if elapsed <= 0 {
			elapsed = now.Sub(e.startedAt).Seconds()
		}
		var bps, mibps, mbps float64
		if elapsed > 0 {
			bps = float64(e.bytes) / elapsed
			mibps = math.Round((bps/(1024*1024))*1000) / 1000
			mbps = math.Round(((bps*8)/1e6)*1000) / 1000
		}
		if snap.Throughput[k.domain] == nil {
			snap.Throughput[k.domain] = make(map[string]ThroughputSnapshot)
		}
		snap.Throughput[k.domain][k.op] = ThroughputSnapshot{
			Bytes:       e.bytes,
			Ops:         e.ops,
			ElapsedSec:  math.Round(elapsed*1000) / 1000,
			BytesPerSec: math.Round(bps*100) / 100,
			MiBPerSec:   mibps,
			Mbps:        mbps,
		}
	}
	for k, ps := range r.packetStats {
		if snap.PacketStats[k.domain] == nil {
			snap.PacketStats[k.domain] = make(map[string]PacketStatsSnapshot)
		}
		snap.PacketStats[k.domain][k.op] = ps
	}
	for k, val := range r.gauges {
		if snap.Gauges[k.domain] == nil {
			snap.Gauges[k.domain] = make(map[string]float64)
		}
		snap.Gauges[k.domain][k.op] = val
	}
	for _, errSnap := range r.errors {
		snap.Errors = append(snap.Errors, *errSnap)
	}
	r.mu.RUnlock()

	for k, h := range hists {
		if snap.Latencies[k.domain] == nil {
			snap.Latencies[k.domain] = make(map[string]LatencySnapshot)
		}
		snap.Latencies[k.domain][k.op] = h.Snapshot()
	}
	sort.Slice(snap.Errors, func(i, j int) bool {
		if snap.Errors[i].Domain != snap.Errors[j].Domain {
			return snap.Errors[i].Domain < snap.Errors[j].Domain
		}
		if snap.Errors[i].Op != snap.Errors[j].Op {
			return snap.Errors[i].Op < snap.Errors[j].Op
		}
		return snap.Errors[i].Code < snap.Errors[j].Code
	})
	return snap
}

// Reset clears all collected metrics in this registry.
func (r *Registry) Reset() {
	if r == nil {
		return
	}
	r.mu.Lock()
	r.latencies = make(map[metricKey]*LatencyHistogram)
	r.throughput = make(map[metricKey]*throughputEntry)
	r.packetStats = make(map[metricKey]PacketStatsSnapshot)
	r.gauges = make(map[metricKey]float64)
	r.errors = make(map[errorKey]*ErrorSnapshot)
	r.mu.Unlock()
}

// Package-level helpers operating on the Default registry.
func RecordLatency(domain, op string, dur time.Duration) {
	defaultRegistry.RecordLatency(domain, op, dur)
}
func RecordBytes(domain, op string, n int64) {
	defaultRegistry.RecordBytes(domain, op, n)
}
func RecordPacketStats(domain, op string, sent, lost uint64, jitter time.Duration) {
	defaultRegistry.RecordPacketStats(domain, op, sent, lost, jitter)
}
func SetGauge(domain, name string, value float64) {
	defaultRegistry.SetGauge(domain, name, value)
}
func RecordError(domain, op, code string) {
	defaultRegistry.RecordError(domain, op, code)
}
func Snapshot() RegistrySnapshot {
	return defaultRegistry.Snapshot()
}
