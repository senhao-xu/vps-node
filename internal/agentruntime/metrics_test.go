//go:build linux

package agentruntime

import (
	"testing"
)

func TestMetricsCollectorSaneValues(t *testing.T) {
	c := NewMetricsCollector()
	m, err := c.Collect()
	if err != nil {
		t.Fatalf("collect: %v", err)
	}
	if m.CPUPercent < 0 || m.CPUPercent > 100 {
		t.Fatalf("cpu percent out of range: %v", m.CPUPercent)
	}
	if m.MemoryPercent < 0 || m.MemoryPercent > 100 {
		t.Fatalf("memory percent out of range: %v", m.MemoryPercent)
	}
	if m.DiskPercent < 0 || m.DiskPercent > 100 {
		t.Fatalf("disk percent out of range: %v", m.DiskPercent)
	}
	if m.UptimeSeconds <= 0 {
		t.Fatalf("uptime must be positive, got %d", m.UptimeSeconds)
	}

	second, err := c.Collect()
	if err != nil {
		t.Fatalf("second collect: %v", err)
	}
	if second.CPUPercent < 0 || second.CPUPercent > 100 {
		t.Fatalf("second cpu percent out of range: %v", second.CPUPercent)
	}
}

func TestParseCPUSampleExcludesGuestTime(t *testing.T) {
	// user nice system idle iowait irq softirq steal guest guest_nice
	sample, err := parseCPUSample("cpu  100 20 30 400 50 6 7 8 90 45\ncpu0 1 2 3 4 5 6 7 8 9 10\n")
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if sample.total != 621 {
		t.Fatalf("guest and guest_nice are already inside user and nice, total=%v want 621", sample.total)
	}
	if sample.idle != 450 {
		t.Fatalf("idle must count idle plus iowait, got %v want 450", sample.idle)
	}
	if _, err := parseCPUSample("cpu 1 2\n"); err == nil {
		t.Fatal("a truncated cpu line must be rejected")
	}
	if _, err := parseCPUSample("cpu0 1 2 3 4 5\n"); err == nil {
		t.Fatal("a missing aggregate cpu line must be rejected")
	}
}
