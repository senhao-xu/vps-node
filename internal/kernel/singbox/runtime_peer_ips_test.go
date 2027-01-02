package singbox

import (
	"context"
	"net"
	"testing"
	"time"
)

func TestSetPeerDeviceIPsAtKeepsSnapshotAge(t *testing.T) {
	now := time.Unix(1_700_000_000, 0)
	tracker := NewConnTracker([]UserRef{{
		ID:          1,
		DeviceLimit: 1,
		Nodes:       []NodeRef{{ID: 7, Protocol: "vless", Port: 443}},
	}})
	tracker.now = func() time.Time { return now }

	// A tracker rebuilt from a remembered snapshot must keep that snapshot's
	// age; stamping it as observed now would let an already expired remote IP
	// occupy a device slot again.
	tracker.SetPeerDeviceIPsAt(map[int64][]string{1: {"10.0.0.1"}}, now.Add(-peerDeviceTTL-time.Second))

	c, s := net.Pipe()
	defer s.Close()
	if _, ok := tracker.RoutedConnection(context.Background(), c, testMetadata("u-1", "vless-7", "10.0.0.2"), nil, nil).(*trackedConn); !ok {
		t.Fatal("an expired peer snapshot must not occupy a device slot")
	}
}

func TestRuntimeSetVisitsEnabledReachesRetiredTrackers(t *testing.T) {
	r := NewRuntime()
	active := testTracker()
	retired := testTracker()
	r.tracker = active
	r.pendingTrackers = []*ConnTracker{retired}

	r.SetVisitsEnabled(false)

	if !active.visitsDisabled.Load() {
		t.Fatal("the active tracker must stop recording")
	}
	if !retired.visitsDisabled.Load() {
		t.Fatal("a retired tracker still draining connections must stop recording too")
	}
}
