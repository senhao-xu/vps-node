package repo_test

import (
	"context"
	"testing"
	"time"
)

func strPtr(v string) *string { return &v }

func TestRecordHeartbeatStoresLastApplyError(t *testing.T) {
	r := newTestRepo(t)
	ctx := context.Background()

	serverID := mustCreateServer(t, r, "hb")
	agentID, err := r.CreateAgent(ctx, serverID, "hash", "")
	if err != nil {
		t.Fatalf("create agent: %v", err)
	}

	err = r.RecordHeartbeat(ctx, agentID, serverID, "1.0.0", 1, 2, 3, 10, time.Now(), "203.0.113.7", strPtr(""), "apply failed: start reality")
	if err != nil {
		t.Fatalf("heartbeat: %v", err)
	}
	s, err := r.GetServer(ctx, serverID)
	if err != nil {
		t.Fatal(err)
	}
	if s.LastApplyError != "apply failed: start reality" {
		t.Fatalf("last_apply_error = %q", s.LastApplyError)
	}

	err = r.RecordHeartbeat(ctx, agentID, serverID, "1.0.0", 1, 2, 3, 12, time.Now(), "203.0.113.7", strPtr(""), "")
	if err != nil {
		t.Fatalf("heartbeat clear: %v", err)
	}
	s, err = r.GetServer(ctx, serverID)
	if err != nil {
		t.Fatal(err)
	}
	if s.LastApplyError != "" {
		t.Fatalf("empty report must clear last_apply_error, got %q", s.LastApplyError)
	}
}

func TestMigratedServerRowsDefaultLastApplyError(t *testing.T) {
	r := newTestRepo(t)
	s, err := r.GetServer(context.Background(), mustCreateServer(t, r, "fresh"))
	if err != nil {
		t.Fatal(err)
	}
	if s.LastApplyError != "" {
		t.Fatalf("fresh server must default to empty last_apply_error, got %q", s.LastApplyError)
	}
}

func TestRecordHeartbeatObservedIPv6(t *testing.T) {
	r := newTestRepo(t)
	ctx := context.Background()

	serverID := mustCreateServer(t, r, "hb-v6")
	agentID, err := r.CreateAgent(ctx, serverID, "hash", "")
	if err != nil {
		t.Fatalf("create agent: %v", err)
	}
	beat := func(observedIPv6 *string) {
		t.Helper()
		if err := r.RecordHeartbeat(ctx, agentID, serverID, "1.0.0", 1, 2, 3, 10, time.Now(), "203.0.113.7", observedIPv6, ""); err != nil {
			t.Fatalf("heartbeat: %v", err)
		}
	}
	observed := func() string {
		t.Helper()
		s, err := r.GetServer(ctx, serverID)
		if err != nil {
			t.Fatal(err)
		}
		return s.ObservedIPv6
	}

	beat(strPtr("2001:db8::1"))
	if got := observed(); got != "2001:db8::1" {
		t.Fatalf("observed_ipv6 = %q", got)
	}

	// nil = the agent's probe was inconclusive: the stored value is kept.
	beat(nil)
	if got := observed(); got != "2001:db8::1" {
		t.Fatalf("an inconclusive probe must keep observed_ipv6, got %q", got)
	}

	beat(strPtr("2001:db8::2"))
	if got := observed(); got != "2001:db8::2" {
		t.Fatalf("observed_ipv6 = %q want the newly reported address", got)
	}

	// An explicit empty report = the host has no IPv6: cleared.
	beat(strPtr(""))
	if got := observed(); got != "" {
		t.Fatalf("an explicit no-IPv6 report must clear observed_ipv6, got %q", got)
	}
}
