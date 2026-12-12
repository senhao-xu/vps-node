package repo_test

import (
	"context"
	"fmt"
	"path/filepath"
	"testing"
	"time"

	"vps-node/internal/db"
	"vps-node/internal/repo"
)

// BenchmarkIngestTrafficBatch1000 measures the agent traffic-report hot path
// at the API's maximum batch size (1000 records, 25 users x 4 nodes). Each
// iteration ingests a fresh seq against the same database, mirroring the
// steady-state workload of one server reporting every 60s. Benchmarks are not
// run by `go test`, so no timing assertions exist here.
func BenchmarkIngestTrafficBatch1000(b *testing.B) {
	d, err := db.Open(filepath.Join(b.TempDir(), "bench.db"))
	if err != nil {
		b.Fatalf("open db: %v", err)
	}
	defer func() { _ = d.Close() }()
	ctx := context.Background()
	if err := d.Migrate(ctx); err != nil {
		b.Fatalf("migrate: %v", err)
	}
	r := repo.New(d.DB)

	server, err := r.CreateServer(ctx, "bench", repo.ServerStatusActive)
	if err != nil {
		b.Fatalf("create server: %v", err)
	}
	nodes := make([]int64, 4)
	for i := range nodes {
		nodes[i], err = r.CreateNode(ctx, repo.NewNode{ServerID: server, Name: "node-" + string(rune('a'+i)), Protocol: repo.ProtocolVLESS, Port: 7000 + i})
		if err != nil {
			b.Fatalf("create node: %v", err)
		}
	}
	users := make([]int64, 25)
	for i := range users {
		users[i], err = r.CreateUser(ctx, repo.NewUser{UUID: benchUUID(i), Username: benchUUID(i), TokenHash: benchUUID(i), Status: repo.UserStatusActive, TransferEnable: 1 << 62})
		if err != nil {
			b.Fatalf("create user: %v", err)
		}
	}
	agent, err := r.CreateAgent(ctx, server, "agent-hash", "")
	if err != nil {
		b.Fatalf("create agent: %v", err)
	}

	at := time.Date(2026, time.June, 15, 10, 30, 0, 0, time.UTC)
	records := make([]repo.NewTrafficRecord, 1000)
	for i := range records {
		records[i] = repo.NewTrafficRecord{
			UserID:    users[i%len(users)],
			NodeID:    nodes[(i/len(users))%len(nodes)],
			ServerID:  server,
			U:         int64(100 + i),
			D:         int64(200 + i),
			CreatedAt: at,
		}
	}

	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, dup, err := r.IngestTrafficBatch(ctx, agent, int64(i+1), records); err != nil || dup {
			b.Fatalf("ingest seq %d: dup=%v err=%v", i+1, dup, err)
		}
	}
}

func benchUUID(i int) string {
	return fmt.Sprintf("bench-uuid-%03d", i)
}
