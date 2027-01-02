package repo_test

import (
	"context"
	"slices"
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

func TestVisitFiltersEscapeLikeWildcards(t *testing.T) {
	r := newTestRepo(t)
	ctx := context.Background()

	serverID := mustCreateServer(t, r, "s1")
	nodeID := mustCreateNode(t, r, serverID, "n1", 443)
	userID := mustCreateUser(t, r, "uuid-visit-like")
	agentID, err := r.CreateAgent(ctx, serverID, "agent-hash", "")
	if err != nil {
		t.Fatalf("create agent: %v", err)
	}
	at := time.Date(2026, 9, 22, 10, 0, 0, 0, time.UTC)
	records := []repo.NewVisitRecord{
		{UserID: userID, NodeID: nodeID, ServerID: serverID, DestHost: "a%b.example.com", DestPort: 443, Network: "tcp", ClientIP: "10.0.0.1", CreatedAt: at},
		{UserID: userID, NodeID: nodeID, ServerID: serverID, DestHost: "a_b.example.com", DestPort: 443, Network: "tcp", ClientIP: "10.0.0.2", CreatedAt: at},
		{UserID: userID, NodeID: nodeID, ServerID: serverID, DestHost: "plain.example.com", DestPort: 443, Network: "tcp", ClientIP: "192.0.2.1", CreatedAt: at},
	}
	if _, dup, err := r.IngestVisitBatch(ctx, agentID, 1, serverID, records); err != nil || dup {
		t.Fatalf("ingest: dup=%v err=%v", dup, err)
	}

	// A bare % wildcard filter must only match hosts containing a literal %.
	visits, total, err := r.ListVisits(ctx, repo.VisitFilter{Host: "%"})
	if err != nil {
		t.Fatalf("percent filter: %v", err)
	}
	if total != 1 || len(visits) != 1 || visits[0].DestHost != "a%b.example.com" {
		t.Fatalf("%% must be matched literally, got %d rows %+v", total, visits)
	}

	// _ must not act as a single-char wildcard.
	_, total, err = r.ListVisits(ctx, repo.VisitFilter{Host: "a_b"})
	if err != nil {
		t.Fatalf("underscore filter: %v", err)
	}
	if total != 1 {
		t.Fatalf("a_b must match only the literal a_b host, got %d rows", total)
	}

	visits, total, err = r.ListVisits(ctx, repo.VisitFilter{Host: "a%b.example"})
	if err != nil || total != 1 || len(visits) != 1 || visits[0].DestHost != "a%b.example.com" {
		t.Fatalf("literal %% host filter: %d %+v %v", total, visits, err)
	}

	visits, total, err = r.ListVisits(ctx, repo.VisitFilter{ClientIP: "10.0.0._"})
	if err != nil || total != 0 {
		t.Fatalf("client ip underscore filter must be literal: %d %v", total, err)
	}
	visits, total, err = r.ListVisits(ctx, repo.VisitFilter{ClientIP: "10.0.0."})
	if err != nil || total != 2 {
		t.Fatalf("client ip prefix filter: %d %+v %v", total, visits, err)
	}

	hosts, err := r.TopVisitHosts(ctx, repo.VisitFilter{Host: "a%b"}, 0, 10, repo.TopMetricHits)
	if err != nil || len(hosts) != 1 || hosts[0].DestHost != "a%b.example.com" {
		t.Fatalf("top hosts literal %% filter: %+v %v", hosts, err)
	}
	hosts, err = r.TopVisitHosts(ctx, repo.VisitFilter{Host: "zzz-no-match%"}, 0, 10, repo.TopMetricHits)
	if err != nil || len(hosts) != 0 {
		t.Fatalf("top hosts non-matching literal %% filter must be empty: %+v %v", hosts, err)
	}
}

func TestIngestVisitBatchPreAggregatesAndPreservesFirstServerID(t *testing.T) {
	r := newTestRepo(t)
	ctx := context.Background()

	s1 := mustCreateServer(t, r, "s1")
	s2 := mustCreateServer(t, r, "s2")
	nodeID := mustCreateNode(t, r, s1, "n1", 443)
	userID := mustCreateUser(t, r, "uuid-visit-agg")
	agent1, err := r.CreateAgent(ctx, s1, "agent-hash-1", "")
	if err != nil {
		t.Fatalf("create agent 1: %v", err)
	}
	agent2, err := r.CreateAgent(ctx, s2, "agent-hash-2", "")
	if err != nil {
		t.Fatalf("create agent 2: %v", err)
	}

	at := time.Date(2026, 10, 1, 12, 0, 0, 0, time.UTC)
	batch1 := make([]repo.NewVisitRecord, 0, 50)
	for i := 0; i < 50; i++ {
		batch1 = append(batch1, repo.NewVisitRecord{
			UserID: userID, NodeID: nodeID, ServerID: s1,
			DestHost: "agg.example.com", DestPort: 443, Network: "tcp", ClientIP: "1.1.1.1",
			Upload: 10, Download: 20, CreatedAt: at.Add(time.Duration(i) * time.Second),
		})
	}
	count, dup, err := r.IngestVisitBatch(ctx, agent1, 1, s1, batch1)
	if err != nil || dup || count != 50 {
		t.Fatalf("batch1: count=%d dup=%v err=%v", count, dup, err)
	}

	// Second batch for same (day, user_id, node_id, dest_host) from s2 must
	// accumulate hits/bytes while keeping the first-inserted server_id (s1).
	batch2 := []repo.NewVisitRecord{
		{UserID: userID, NodeID: nodeID, ServerID: s2, DestHost: "agg.example.com", DestPort: 443, Network: "tcp", ClientIP: "1.1.1.1", Upload: 5, Download: 15, CreatedAt: at},
	}
	count, dup, err = r.IngestVisitBatch(ctx, agent2, 1, s2, batch2)
	if err != nil || dup || count != 1 {
		t.Fatalf("batch2: count=%d dup=%v err=%v", count, dup, err)
	}

	var storedServerID, hits, up, down int64
	if err := r.DB.QueryRowContext(ctx,
		`SELECT server_id, hits, upload, download FROM visit_daily_domains WHERE user_id = ? AND node_id = ? AND dest_host = 'agg.example.com'`,
		userID, nodeID).Scan(&storedServerID, &hits, &up, &down); err != nil {
		t.Fatalf("read daily rollup: %v", err)
	}
	if storedServerID != s1 || hits != 51 || up != 505 || down != 1015 {
		t.Fatalf("unexpected daily rollup: server_id=%d hits=%d up=%d down=%d", storedServerID, hits, up, down)
	}
}

func TestVisitHostsFilterAndDistinctHosts(t *testing.T) {
	r := newTestRepo(t)
	ctx := context.Background()

	serverID := mustCreateServer(t, r, "s1")
	nodeID := mustCreateNode(t, r, serverID, "n1", 443)
	userA := mustCreateUser(t, r, "uuid-visit-hosts-a")
	userB := mustCreateUser(t, r, "uuid-visit-hosts-b")
	agentID, err := r.CreateAgent(ctx, serverID, "agent-hash", "")
	if err != nil {
		t.Fatalf("create agent: %v", err)
	}

	at := time.Date(2026, 10, 2, 12, 0, 0, 0, time.UTC)
	record := func(user int64, host string, offset int) repo.NewVisitRecord {
		return repo.NewVisitRecord{UserID: user, NodeID: nodeID, ServerID: serverID, DestHost: host, DestPort: 443, Network: "tcp", ClientIP: "1.1.1.1", CreatedAt: at.Add(time.Duration(offset) * time.Second)}
	}
	records := []repo.NewVisitRecord{
		record(userA, "a.example.com", 0),
		record(userA, "149.154.167.51", 1),
		record(userA, "149.154.167.51", 2),
		record(userB, "149.154.167.51", 3),
		record(userB, "b.example.com", 4),
	}
	if _, dup, err := r.IngestVisitBatch(ctx, agentID, 1, serverID, records); err != nil || dup {
		t.Fatalf("ingest: dup=%v err=%v", dup, err)
	}
	from := at.Add(time.Second)

	assertHosts := func(want []string, f repo.VisitFilter) {
		t.Helper()
		hosts, err := r.ListDistinctVisitHosts(ctx, f)
		if err != nil {
			t.Fatalf("list distinct hosts: %v", err)
		}
		if hosts == nil {
			t.Fatal("ListDistinctVisitHosts must return a non-nil slice")
		}
		slices.Sort(hosts)
		if !slices.Equal(hosts, want) {
			t.Fatalf("distinct hosts = %v, want %v", hosts, want)
		}
	}
	assertHosts([]string{"149.154.167.51", "a.example.com", "b.example.com"}, repo.VisitFilter{})
	assertHosts([]string{"149.154.167.51", "a.example.com"}, repo.VisitFilter{UserID: userA})
	assertHosts([]string{"149.154.167.51"}, repo.VisitFilter{UserID: userA, From: &from})
	assertHosts([]string{"a.example.com", "b.example.com"}, repo.VisitFilter{Host: "example"})
	assertHosts([]string{"a.example.com", "b.example.com"}, repo.VisitFilter{Hosts: []string{"a.example.com", "b.example.com", "zzz"}})
	assertHosts([]string{}, repo.VisitFilter{UserID: userB + 99})
	assertHosts([]string{}, repo.VisitFilter{Hosts: []string{}})

	assertTotal := func(want int64, f repo.VisitFilter) {
		t.Helper()
		if _, total, err := r.ListVisits(ctx, f); err != nil || total != want {
			t.Fatalf("ListVisits total=%d err=%v, want %d", total, err, want)
		}
	}
	assertTotal(5, repo.VisitFilter{})
	assertTotal(4, repo.VisitFilter{Hosts: []string{"149.154.167.51", "a.example.com"}})
	assertTotal(1, repo.VisitFilter{Hosts: []string{"b.example.com"}})
	assertTotal(0, repo.VisitFilter{Hosts: []string{"zzz"}})
	assertTotal(1, repo.VisitFilter{Hosts: []string{"149.154.167.51"}, UserID: userB})
	assertTotal(1, repo.VisitFilter{Hosts: []string{"149.154.167.51", "a.example.com"}, Host: "example"})
	assertTotal(1, repo.VisitFilter{Hosts: []string{"a.example.com", "b.example.com"}, From: &from})
	assertTotal(0, repo.VisitFilter{Hosts: []string{}})
}

func TestIngestVisitBatchRejectsReplayBelowHighWater(t *testing.T) {
	r := newTestRepo(t)
	ctx := context.Background()

	serverID := mustCreateServer(t, r, "s-hw")
	nodeID := mustCreateNode(t, r, serverID, "n-hw", 443)
	userID := mustCreateUser(t, r, "uuid-visit-hw")
	agentID, err := r.CreateAgent(ctx, serverID, "agent-hw", "")
	if err != nil {
		t.Fatalf("create agent: %v", err)
	}
	at := time.Date(2026, 9, 22, 10, 0, 0, 0, time.UTC)
	rec := func(host string) []repo.NewVisitRecord {
		return []repo.NewVisitRecord{{
			UserID: userID, NodeID: nodeID, ServerID: serverID, DestHost: host,
			DestPort: 443, Network: "tcp", ClientIP: "1.1.1.1", Upload: 10, Download: 20, CreatedAt: at,
		}}
	}

	if _, dup, err := r.IngestVisitBatch(ctx, agentID, 1, serverID, rec("first.example.com")); err != nil || dup {
		t.Fatalf("seq 1: dup=%v err=%v", dup, err)
	}
	if _, dup, err := r.IngestVisitBatch(ctx, agentID, 2, serverID, rec("second.example.com")); err != nil || dup {
		t.Fatalf("seq 2: dup=%v err=%v", dup, err)
	}

	// Retention keeps only each agent's highest sequence, so the ACK row for
	// seq 1 is gone while the panel has already moved past it.
	if _, err := r.DB.Exec(`DELETE FROM visit_batches WHERE agent_id = ? AND seq = 1`, agentID); err != nil {
		t.Fatalf("prune seq 1: %v", err)
	}

	count, dup, err := r.IngestVisitBatch(ctx, agentID, 1, serverID, rec("first.example.com"))
	if err != nil || !dup || count != 0 {
		t.Fatalf("replay below the high water: count=%d dup=%v err=%v", count, dup, err)
	}
	if count, ok, err := r.VisitBatchCount(ctx, agentID, 1); err != nil || !ok || count != 0 {
		t.Fatalf("VisitBatchCount below the high water: count=%d ok=%v err=%v", count, ok, err)
	}
	if _, total, err := r.ListVisits(ctx, repo.VisitFilter{}); err != nil || total != 2 {
		t.Fatalf("the replay must not store records again: total=%d err=%v", total, err)
	}

	// An exact row still reports its own count, and a sequence above the
	// high water is still accepted.
	if count, ok, err := r.VisitBatchCount(ctx, agentID, 2); err != nil || !ok || count != 1 {
		t.Fatalf("VisitBatchCount at the high water: count=%d ok=%v err=%v", count, ok, err)
	}
	if _, dup, err := r.IngestVisitBatch(ctx, agentID, 3, serverID, rec("third.example.com")); err != nil || dup {
		t.Fatalf("seq 3: dup=%v err=%v", dup, err)
	}
}
