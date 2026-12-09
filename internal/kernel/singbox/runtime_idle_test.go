package singbox

import (
	"context"
	"net"
	"testing"

	M "github.com/sagernet/sing/common/metadata"
)

// TrackersIdle must report false while a retired tracker still holds a live
// connection and true once every connection releases, so the shutdown flush
// knows when the final DrainVisits captures every straggler record.
func TestRuntimeTrackersIdleTracksRetiredLiveConns(t *testing.T) {
	if !NewRuntime().TrackersIdle() {
		t.Fatal("runtime without trackers must be idle")
	}

	runtime := NewRuntime()
	tracker := testTracker()
	client, server := net.Pipe()
	defer func() { _ = client.Close() }()
	defer func() { _ = server.Close() }()

	meta := testMetadata("u-1", "vless-7", "203.0.113.9")
	meta.Destination = M.Socksaddr{Fqdn: "idle.example.com", Port: 443}
	meta.Network = "tcp"
	tracked := tracker.RoutedConnection(context.Background(), client, meta, nil, nil).(*trackedConn)

	runtime.mu.Lock()
	runtime.pendingTrackers = append(runtime.pendingTrackers, tracker)
	runtime.mu.Unlock()

	if runtime.TrackersIdle() {
		t.Fatal("runtime with a live tracked connection must not be idle")
	}

	if err := tracked.Close(); err != nil {
		t.Fatalf("close: %v", err)
	}
	if !runtime.TrackersIdle() {
		t.Fatal("runtime must be idle once every tracked connection releases")
	}

	visits := runtime.DrainVisits()
	if len(visits) != 1 || visits[0].DestHost != "idle.example.com" {
		t.Fatalf("final drain must return the tail record, got %+v", visits)
	}
	if again := runtime.DrainVisits(); len(again) != 0 {
		t.Fatalf("tail must be cleared after drain, got %d visits", len(again))
	}
}
