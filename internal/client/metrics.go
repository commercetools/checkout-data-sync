package client

import (
	"fmt"
	"io"
	"math"
	"sort"
	"sync"
	"sync/atomic"
	"time"
)

// Metrics collects HTTP observability data for a single Client. All counters
// are safe for concurrent use; latency samples are appended under a mutex and
// sorted on demand for percentile calculation.
type Metrics struct {
	requests  atomic.Int64
	s2xx      atomic.Int64
	s4xx      atomic.Int64
	s5xx      atomic.Int64
	other     atomic.Int64 // 1xx / 3xx / unclassified
	netErrors atomic.Int64
	bytesIn   atomic.Int64

	start time.Time

	mu      sync.Mutex
	samples []time.Duration
}

func newMetrics() *Metrics {
	return &Metrics{
		start:   time.Now(),
		samples: make([]time.Duration, 0, 512),
	}
}

// record captures a single HTTP round-trip. netErr=true means the request
// never got a response (connection reset, DNS error, timeout, ...); status
// is meaningless in that case.
func (m *Metrics) record(status int, latency time.Duration, netErr bool, bytesIn int) {
	m.requests.Add(1)
	if bytesIn > 0 {
		m.bytesIn.Add(int64(bytesIn))
	}
	switch {
	case netErr:
		m.netErrors.Add(1)
	case status >= 200 && status < 300:
		m.s2xx.Add(1)
	case status >= 400 && status < 500:
		m.s4xx.Add(1)
	case status >= 500:
		m.s5xx.Add(1)
	default:
		m.other.Add(1)
	}

	m.mu.Lock()
	m.samples = append(m.samples, latency)
	m.mu.Unlock()
}

// Snapshot is a point-in-time view of the metrics suitable for printing.
type Snapshot struct {
	Elapsed   time.Duration
	Requests  int64
	Status2xx int64
	Status4xx int64
	Status5xx int64
	Other     int64
	NetErrors int64
	BytesIn   int64
	RPS       float64
	P50       time.Duration
	P95       time.Duration
	P99       time.Duration
}

// Snapshot captures current counters and percentiles in one call.
func (m *Metrics) Snapshot() Snapshot {
	elapsed := time.Since(m.start)
	reqs := m.requests.Load()
	rps := 0.0
	if elapsed > 0 {
		rps = float64(reqs) / elapsed.Seconds()
	}
	return Snapshot{
		Elapsed:   elapsed,
		Requests:  reqs,
		Status2xx: m.s2xx.Load(),
		Status4xx: m.s4xx.Load(),
		Status5xx: m.s5xx.Load(),
		Other:     m.other.Load(),
		NetErrors: m.netErrors.Load(),
		BytesIn:   m.bytesIn.Load(),
		RPS:       rps,
		P50:       m.percentile(50),
		P95:       m.percentile(95),
		P99:       m.percentile(99),
	}
}

func (m *Metrics) percentile(p float64) time.Duration {
	m.mu.Lock()
	n := len(m.samples)
	if n == 0 {
		m.mu.Unlock()
		return 0
	}
	sorted := make([]time.Duration, n)
	copy(sorted, m.samples)
	m.mu.Unlock()

	sort.Slice(sorted, func(i, j int) bool { return sorted[i] < sorted[j] })

	idx := int(math.Ceil(p/100*float64(n))) - 1
	if idx < 0 {
		idx = 0
	}
	if idx >= n {
		idx = n - 1
	}
	return sorted[idx]
}

// Write emits a human-readable summary of a snapshot. label is printed in
// the section header (typically "source" or "target").
func (s Snapshot) Write(w io.Writer, label string) {
	fmt.Fprintf(w, "\n=== %s HTTP metrics ===\n", label)
	fmt.Fprintf(w, "  %d requests (%.1f req/s over %s)\n",
		s.Requests, s.RPS, s.Elapsed.Round(10*time.Millisecond))
	fmt.Fprintf(w, "  2xx=%d  4xx=%d  5xx=%d  other=%d  net-errors=%d\n",
		s.Status2xx, s.Status4xx, s.Status5xx, s.Other, s.NetErrors)
	fmt.Fprintf(w, "  latency p50=%s  p95=%s  p99=%s\n",
		s.P50.Round(time.Millisecond),
		s.P95.Round(time.Millisecond),
		s.P99.Round(time.Millisecond))
	fmt.Fprintf(w, "  bytes-in=%s\n", humanBytes(s.BytesIn))
}

// humanBytes formats a byte count as a short human-readable string.
func humanBytes(n int64) string {
	const unit = 1024
	if n < unit {
		return fmt.Sprintf("%d B", n)
	}
	div, exp := int64(unit), 0
	for x := n / unit; x >= unit; x /= unit {
		div *= unit
		exp++
	}
	return fmt.Sprintf("%.1f %ciB", float64(n)/float64(div), "KMGTPE"[exp])
}
