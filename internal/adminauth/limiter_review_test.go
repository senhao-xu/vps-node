package adminauth

import (
	"fmt"
	"testing"
	"time"
)

func TestLimiterPrunePreservesLockedOutEntries(t *testing.T) {
	lim := NewLimiter(2, time.Minute, 10*time.Minute)
	lim.MaxEntries = 4
	now := time.Unix(1_700_000_000, 0)

	// Lock out attacker key first (oldest windowStart).
	for range 2 {
		if !lim.Begin("attacker", now) {
			t.Fatal("expected attacker begin to succeed")
		}
		lim.FailAttempt("attacker", now)
	}
	if !lim.Blocked("attacker", now) {
		t.Fatal("attacker should be locked out")
	}

	// Flood more than MaxEntries fresh keys with newer timestamps.
	for i := range 8 {
		key := fmt.Sprintf("flood-%d", i)
		ts := now.Add(time.Duration(i+1) * time.Second)
		if !lim.Begin(key, ts) {
			t.Fatalf("begin %s failed", key)
		}
		lim.Release(key)
	}

	if !lim.Blocked("attacker", now.Add(10*time.Second)) {
		t.Fatal("locked-out attacker entry was evicted by idle unlocked flood keys")
	}
}
