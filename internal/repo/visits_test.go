package repo_test

import (
	"context"
	"testing"
	"time"

	"vps-node/internal/repo"
)

func TestIngestVisitBatchIdempotentAndAggregates(t *testing.T) {
	r := newTestRepo(t)
	ctx := context.Background()

	serverID := mustCreateServer(t, r, "s1")
	nodeID := mustCreateNode(t, r, serverID, "n1", 443)
	userID := mustCreateUser(t, r, "uuid-visit")
	agentID, err := r.CreateAgent(ctx, serverID, "agent-hash", "")
	if err != nil {
		t.Fatalf("create agent: %v", err)
	}

	first := time.Date(2026, 9, 21, 23, 59, 0, 0, time.UTC)
	second := time.Date(2026, 9, 22, 0, 1, 0, 0, time.UTC)
	records := []repo.NewVisitRecord{
		{UserID: userID, NodeID: nodeID, ServerID: serverID, DestHost: "a.example.com", DestPort: 443, Network: "tcp", ClientIP: "1.1.1.1", Upload: 100, Download: 900, CreatedAt: first},
		{UserID: userID, NodeID: nodeID, ServerID: serverID, DestHost: "a.example.com", DestPort: 443, Network: "tcp", ClientIP: "1.1.1.1", Upload: 40, Download: 300, CreatedAt: first},
		{UserID: userID, NodeID: nodeID, ServerID: serverID, DestHost: "b.example.com", DestPort: 80, Network: "tcp", ClientIP: "2.2.2.2", Upload: 0, Download: 0, CreatedAt: second},
	}

	count, dup, err := r.IngestVisitBatch(ctx, agentID, 1, serverID, records)
	if err != nil || dup || count != 3 {
		t.Fatalf("ingest count=%d dup=%v err=%v", count, dup, err)
	}

	count, dup, err = r.IngestVisitBatch(ctx, agentID, 1, serverID, records)
	if err != nil || !dup || count != 3 {
		t.Fatalf("duplicate count=%d dup=%v err=%v", count, dup, err)
	}

	items, total, err := r.ListVisits(ctx, repo.VisitFilter{})
	if err != nil || total != 3 || len(items) != 3 {
		t.Fatalf("list total=%d len=%d err=%v", total, len(items), err)
	}
	if items[0].Username != "user-uuid-visit" || items[0].NodeName != "n1" || items[0].ServerName != "s1" {
		t.Fatalf("visit must join display names, got %+v", items[0])
	}
	// Each stored record carries its own byte counts.
	for _, item := range items {
		if item.DestHost == "a.example.com" && item.Upload == 100 && item.Download == 900 {
			continue
		}
		if item.DestHost == "a.example.com" && item.Upload == 40 && item.Download == 300 {
			continue
		}
		if item.DestHost == "b.example.com" && item.Upload == 0 && item.Download == 0 {
			continue
		}
		t.Fatalf("unexpected stored byte counts on %+v", item)
	}

	filtered, filteredTotal, err := r.ListVisits(ctx, repo.VisitFilter{Host: "a."})
	if err != nil || filteredTotal != 2 || len(filtered) != 2 {
		t.Fatalf("host filter total=%d len=%d err=%v", filteredTotal, len(filtered), err)
	}

	paged, pagedTotal, err := r.ListVisits(ctx, repo.VisitFilter{Page: 1, PageSize: 1})
	if err != nil || pagedTotal != 3 || len(paged) != 1 {
		t.Fatalf("pagination total=%d len=%d err=%v", pagedTotal, len(paged), err)
	}

	all, err := r.TopVisitHosts(ctx, repo.VisitFilter{}, 0, 10, repo.TopMetricHits)
	if err != nil || len(all) != 2 {
		t.Fatalf("top hosts len=%d err=%v", len(all), err)
	}
	if all[0].DestHost != "a.example.com" || all[0].Hits != 2 {
		t.Fatalf("expected a.example.com hits 2, got %+v", all[0])
	}
	if all[1].DestHost != "b.example.com" || all[1].Hits != 1 {
		t.Fatalf("expected b.example.com hits 1, got %+v", all[1])
	}
	// Daily aggregate accumulated the per-connection bytes (a: 140/1200).
	if all[0].Upload != 140 || all[0].Download != 1200 || all[1].Upload != 0 || all[1].Download != 0 {
		t.Fatalf("daily aggregate must accumulate bytes, got %+v", all)
	}

	// Traffic metric ranks by upload+download; both sums are still selected.
	byTraffic, err := r.TopVisitHosts(ctx, repo.VisitFilter{}, 0, 10, repo.TopMetricTraffic)
	if err != nil || len(byTraffic) != 2 || byTraffic[0].DestHost != "a.example.com" {
		t.Fatalf("traffic metric must rank a.example.com first, got %+v err=%v", byTraffic, err)
	}

	day := time.Date(2026, 9, 22, 0, 0, 0, 0, time.UTC).Unix()
	sinceNextDay, err := r.TopVisitHosts(ctx, repo.VisitFilter{}, day, 10, repo.TopMetricHits)
	if err != nil || len(sinceNextDay) != 1 || sinceNextDay[0].DestHost != "b.example.com" {
		t.Fatalf("day cutoff must exclude prior days, got %+v err=%v", sinceNextDay, err)
	}

	foreign, err := r.TopVisitHosts(ctx, repo.VisitFilter{UserID: userID + 1}, 0, 10, repo.TopMetricHits)
	if err != nil || len(foreign) != 0 {
		t.Fatalf("user filter must exclude other users, got %+v err=%v", foreign, err)
	}
}
