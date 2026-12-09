package repo_test

import (
	"context"
	"testing"
	"time"
)

func TestRecordHeartbeatStoresLastApplyError(t *testing.T) {
	r := newTestRepo(t)
	ctx := context.Background()

	serverID := mustCreateServer(t, r, "hb")
	agentID, err := r.CreateAgent(ctx, serverID, "hash", "")
	if err != nil {
		t.Fatalf("create agent: %v", err)
	}

	err = r.RecordHeartbeat(ctx, agentID, serverID, "1.0.0", 1, 2, 3, 10, time.Now(), "203.0.113.7", "", "apply failed: start reality")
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

	err = r.RecordHeartbeat(ctx, agentID, serverID, "1.0.0", 1, 2, 3, 12, time.Now(), "203.0.113.7", "", "")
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
