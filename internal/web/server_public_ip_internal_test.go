package web

import (
	"testing"
	"time"
)

func TestPublicIPRefreshTrackerDeliversEachRequestOnce(t *testing.T) {
	var tracker publicIPRefreshTracker

	if tracker.deliver(1) {
		t.Fatal("nothing is waiting for a server that was never requested")
	}
	if _, ok := tracker.refreshedAt(1); ok {
		t.Fatal("no completion is recorded before the agent reports one")
	}

	if !tracker.request(1) {
		t.Fatal("the first request must be queued")
	}
	if tracker.request(1) {
		t.Fatal("a second request while one is waiting must be rejected")
	}
	if !tracker.deliver(1) {
		t.Fatal("the waiting request must be delivered")
	}
	if tracker.deliver(1) {
		t.Fatal("a request must be delivered exactly once")
	}
	if !tracker.request(1) {
		t.Fatal("a delivered request must free the slot for a new one")
	}

	at := time.Now()
	tracker.markRefreshed(1, at)
	if got, ok := tracker.refreshedAt(1); !ok || !got.Equal(at) {
		t.Fatalf("refreshedAt(1)=%v,%v want %v", got, ok, at)
	}
	if _, ok := tracker.refreshedAt(2); ok {
		t.Fatal("a completion must stay with its own server")
	}

	tracker.forget(1)
	if tracker.deliver(1) {
		t.Fatal("forget must drop the waiting request")
	}
	if _, ok := tracker.refreshedAt(1); ok {
		t.Fatal("forget must drop the completion time")
	}
	if !tracker.request(1) {
		t.Fatal("a forgotten server can be requested again")
	}
}
