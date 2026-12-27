package singbox

import (
	"fmt"
	"sync/atomic"
	"testing"

	"github.com/sagernet/sing-box/adapter"
	M "github.com/sagernet/sing/common/metadata"
)

func TestTrackerAttachClosesConcurrentlyRevokedEntry(t *testing.T) {
	tracker := NewConnTracker([]UserRef{{
		ID:    1,
		Nodes: []NodeRef{{ID: 10, Protocol: "vless"}},
	}})
	meta := adapter.InboundContext{
		Inbound:     "vless-10",
		User:        "u-1",
		Network:     "tcp",
		Source:      M.ParseSocksaddr("203.0.113.10:12345"),
		Destination: M.ParseSocksaddr("example.com:443"),
	}
	e, status := tracker.entry(meta)
	if status != admissionTracked || e == nil {
		t.Fatalf("entry status=%v e=%v, want tracked", status, e)
	}

	// Simulate UpdateUsers revoking the grant in the window between entry() and attach().
	tracker.UpdateUsers(nil, []revokedGrant{{user: "u-1", inbound: "vless-10"}})

	var closed atomic.Bool
	tracker.attach(e, func() error {
		closed.Store(true)
		tracker.release(e)
		return nil
	})
	if !closed.Load() {
		t.Fatal("attach must immediately close a connection revoked before attach completed")
	}
	if tracker.hasLive() {
		t.Fatal("tracker must have no live connections after immediate close")
	}
}

func TestTrackerVisitRingBufferOrderAndDropCount(t *testing.T) {
	tracker := NewConnTracker(nil)
	total := maxVisits + 25
	for i := range total {
		tracker.recordVisit(&connEntry{
			userID:   1,
			nodeID:   2,
			destHost: fmt.Sprintf("host-%d.example", i),
			destPort: 443,
			network:  "tcp",
			ip:       "203.0.113.1",
		})
	}
	if got := tracker.droppedVisits(); got != 25 {
		t.Fatalf("droppedVisits=%d, want 25", got)
	}
	visits := tracker.drainVisits()
	if len(visits) != maxVisits {
		t.Fatalf("len(visits)=%d, want %d", len(visits), maxVisits)
	}
	if visits[0].DestHost != "host-25.example" {
		t.Fatalf("first visit=%q, want host-25.example", visits[0].DestHost)
	}
	if visits[len(visits)-1].DestHost != fmt.Sprintf("host-%d.example", total-1) {
		t.Fatalf("last visit=%q, want host-%d.example", visits[len(visits)-1].DestHost, total-1)
	}
}
