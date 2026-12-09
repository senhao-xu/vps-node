package repo_test

import (
	"context"
	"testing"
	"time"

	"vps-node/internal/repo"
)

func TestLastOnlineAtDoesNotRegressOnStaleBatch(t *testing.T) {
	r := newTestRepo(t)
	ctx := context.Background()

	serverID := mustCreateServer(t, r, "s1")
	nodeID := mustCreateNode(t, r, serverID, "n1", 443)
	userID := mustCreateUser(t, r, "uuid-online")
	agentID, err := r.CreateAgent(ctx, serverID, "agent-hash", "")
	if err != nil {
		t.Fatalf("create agent: %v", err)
	}

	now := time.Now().Truncate(time.Second).UTC()
	stale := now.Add(-time.Hour)

	if _, _, err := r.IngestDeviceBatch(ctx, agentID, 1, serverID, []repo.NewOnlineDevice{
		{UserID: userID, NodeID: nodeID, IP: "1.1.1.1", Online: 1},
	}, map[int64]int{userID: 1}, now.Unix()); err != nil {
		t.Fatalf("ingest fresh batch: %v", err)
	}

	// A retried stale batch (older seen_at, new seq) must not roll the
	// user's last_online_at backwards.
	if _, _, err := r.IngestDeviceBatch(ctx, agentID, 2, serverID, []repo.NewOnlineDevice{
		{UserID: userID, NodeID: nodeID, IP: "2.2.2.2", Online: 1},
	}, map[int64]int{userID: 1}, stale.Unix()); err != nil {
		t.Fatalf("ingest stale batch: %v", err)
	}

	u, err := r.GetUser(ctx, userID)
	if err != nil {
		t.Fatalf("get user: %v", err)
	}
	if u.LastOnlineAt == nil || !u.LastOnlineAt.Equal(now) {
		t.Fatalf("last_online_at must stay at the freshest report, got %v want %v", u.LastOnlineAt, now)
	}
}
