package client

import (
	"bytes"
	"strings"
	"testing"
	"time"
)

func TestMetrics_RecordCountsAndPercentiles(t *testing.T) {
	m := newMetrics()

	// Record a mix of 2xx, 4xx, 5xx, and a net error.
	m.record(200, 10*time.Millisecond, false, 100)
	m.record(201, 20*time.Millisecond, false, 50)
	m.record(404, 30*time.Millisecond, false, 10)
	m.record(500, 40*time.Millisecond, false, 0)
	m.record(0, 50*time.Millisecond, true, 0) // net error

	snap := m.Snapshot()

	if snap.Requests != 5 {
		t.Errorf("Requests = %d, want 5", snap.Requests)
	}
	if snap.Status2xx != 2 {
		t.Errorf("Status2xx = %d, want 2", snap.Status2xx)
	}
	if snap.Status4xx != 1 {
		t.Errorf("Status4xx = %d, want 1", snap.Status4xx)
	}
	if snap.Status5xx != 1 {
		t.Errorf("Status5xx = %d, want 1", snap.Status5xx)
	}
	if snap.NetErrors != 1 {
		t.Errorf("NetErrors = %d, want 1", snap.NetErrors)
	}
	if snap.BytesIn != 160 {
		t.Errorf("BytesIn = %d, want 160", snap.BytesIn)
	}

	// Percentiles over [10,20,30,40,50] ms.
	if snap.P50 < 20*time.Millisecond || snap.P50 > 30*time.Millisecond {
		t.Errorf("P50 = %s, want in [20ms,30ms]", snap.P50)
	}
	if snap.P95 != 50*time.Millisecond {
		t.Errorf("P95 = %s, want 50ms", snap.P95)
	}
}

func TestMetrics_WriteSummary(t *testing.T) {
	m := newMetrics()
	m.record(200, 5*time.Millisecond, false, 0)
	m.record(500, 10*time.Millisecond, false, 0)

	var buf bytes.Buffer
	m.Snapshot().Write(&buf, "test")

	out := buf.String()
	for _, want := range []string{"test HTTP metrics", "2xx=1", "5xx=1", "latency p50", "p95", "p99"} {
		if !strings.Contains(out, want) {
			t.Errorf("summary missing %q:\n%s", want, out)
		}
	}
}

func TestMetrics_EmptySnapshotSafe(t *testing.T) {
	// Percentile queries with zero samples must not panic and must return 0.
	m := newMetrics()
	snap := m.Snapshot()
	if snap.P50 != 0 || snap.P95 != 0 || snap.P99 != 0 {
		t.Errorf("empty metrics must return zero percentiles, got P50=%s P95=%s P99=%s",
			snap.P50, snap.P95, snap.P99)
	}
}
