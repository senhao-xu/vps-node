package janitor

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"path/filepath"
	"strconv"
	"sync/atomic"
	"testing"
	"time"

	"vps-node/internal/db"
	"vps-node/internal/repo"
	"vps-node/internal/secrets"
	"vps-node/internal/subscription"
)

func openTestRefresherEnv(t *testing.T) (*repo.Repo, []byte) {
	t.Helper()
	d, err := db.Open(filepath.Join(t.TempDir(), "refresh.db"))
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	t.Cleanup(func() { _ = d.Close() })
	if err := d.Migrate(context.Background()); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	appKey := []byte("0123456789abcdef0123456789abcdef")
	return repo.New(d.DB), appKey
}

func seedCustomSub(t *testing.T, r *repo.Repo, appKey []byte, name, rawURL, status string, enabled bool, intervalMin int) int64 {
	t.Helper()
	enc, err := secrets.Encrypt(appKey, []byte(rawURL))
	if err != nil {
		t.Fatalf("encrypt url: %v", err)
	}
	id, err := r.CreateCustomNode(context.Background(), repo.NewCustomNode{
		Name:                       name,
		SourceType:                 repo.CustomNodeSourceSubscription,
		ContentEnc:                 enc,
		Status:                     status,
		AutoRefreshEnabled:         enabled,
		AutoRefreshIntervalMinutes: intervalMin,
	})
	if err != nil {
		t.Fatalf("create custom node %s: %v", name, err)
	}
	return id
}

func TestCustomNodeRefresherDueSkipAndContentDiffRevisionBump(t *testing.T) {
	store, appKey := openTestRefresherEnv(t)
	ctx := context.Background()

	// Create a server + node chaining through sub1 to verify revision bumps.
	serverID, err := store.CreateServer(ctx, "chain-srv", repo.ServerStatusActive)
	if err != nil {
		t.Fatalf("create server: %v", err)
	}
	subDue := seedCustomSub(t, store, appKey, "due-sub", "https://sub.example.com/a", repo.CustomNodeStatusActive, true, 30)
	subDisabled := seedCustomSub(t, store, appKey, "disabled-sub", "https://sub.example.com/b", repo.CustomNodeStatusDisabled, true, 30)
	subOff := seedCustomSub(t, store, appKey, "off-sub", "https://sub.example.com/c", repo.CustomNodeStatusActive, false, 30)

	nodeID, err := store.CreateNodeAndBump(ctx, repo.NewNode{
		ServerID: serverID, Address: "a.example.com", Name: "entry-1", Protocol: repo.ProtocolShadowsocks,
		Port: 8388, ProtocolSettings: `{"cipher":"2022-blake3-aes-128-gcm"}`, Rate: 1, Tags: "[]",
	})
	if err != nil {
		t.Fatalf("create entry node: %v", err)
	}
	entryKey := "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	rules := `[{"exit":{"type":"custom","custom_node_id":` + strconv.FormatInt(subDue, 10) + `,"entry_key":"` + entryKey + `"},"rule_sets":["cn"]}]`
	if _, err := store.CreateRuleSetAndBump(ctx, repo.NewRuleSet{
		Name: "refresh-rs", Enabled: true, DefaultExit: `{"type":"direct"}`, Rules: rules, NodeIDs: []int64{nodeID},
	}); err != nil {
		t.Fatalf("create routing ruleset: %v", err)
	}
	revStart, err := store.GetServerRevision(ctx, serverID)
	if err != nil {
		t.Fatalf("get rev: %v", err)
	}
	epochStart := repo.ContentEpoch()

	currentTime := time.Unix(1_700_000_000, 0).UTC()
	var payload atomic.Value
	payload.Store("ss://body-v1")
	var fetchCalls atomic.Int32
	var fetchedURL string

	refresher := NewCustomNodeRefresher(store, appKey, time.Minute, slog.New(slog.NewTextHandler(io.Discard, nil)))
	refresher.now = func() time.Time { return currentTime }
	refresher.fetch = func(ctx context.Context, rawURL, userAgent string, insecureSkipVerify bool) (subscription.FetchResult, error) {
		fetchCalls.Add(1)
		fetchedURL = rawURL
		exp := int64(1800000000)
		return subscription.FetchResult{
			Content:  payload.Load().(string),
			Userinfo: &subscription.Userinfo{Upload: 10, Download: 20, Total: 100, Expire: &exp},
		}, nil
	}

	// First tick: never-fetched enabled active sub is refreshed; disabled/off are skipped.
	if err := refresher.RefreshDue(ctx); err != nil {
		t.Fatalf("first RefreshDue: %v", err)
	}
	if fetchCalls.Load() != 1 || fetchedURL != "https://sub.example.com/a" {
		t.Fatalf("expected 1 fetch for due-sub, got calls=%d url=%q", fetchCalls.Load(), fetchedURL)
	}
	gotDue, _ := store.GetCustomNode(ctx, subDue)
	if gotDue.CachedContent != "ss://body-v1" || gotDue.CachedUserinfo != "upload=10; download=20; total=100; expire=1800000000" || gotDue.FetchedAt.Unix() != currentTime.Unix() {
		t.Fatalf("due sub cache mismatch: %+v", gotDue)
	}
	gotDisabled, _ := store.GetCustomNode(ctx, subDisabled)
	gotOff, _ := store.GetCustomNode(ctx, subOff)
	if gotDisabled.CachedContent != "" || gotOff.CachedContent != "" {
		t.Fatalf("disabled/off nodes must not refresh: disabled=%+v off=%+v", gotDisabled, gotOff)
	}
	revAfterV1, _ := store.GetServerRevision(ctx, serverID)
	if revAfterV1 != revStart+1 {
		t.Fatalf("content change must bump chained server revision: start=%d after=%d", revStart, revAfterV1)
	}
	epochAfterV1 := repo.ContentEpoch()
	if epochAfterV1 == epochStart {
		t.Fatalf("content change must bump the content epoch: start=%d after=%d", epochStart, epochAfterV1)
	}

	// 15 minutes later (< 30m): must skip.
	currentTime = currentTime.Add(15 * time.Minute)
	if err := refresher.RefreshDue(ctx); err != nil {
		t.Fatalf("mid-interval RefreshDue: %v", err)
	}
	if fetchCalls.Load() != 1 {
		t.Fatalf("not-yet-due node must be skipped, calls=%d", fetchCalls.Load())
	}

	// 30 minutes after first fetch, same content: refreshes cache/fetched_at but does NOT bump server revision.
	currentTime = currentTime.Add(15 * time.Minute)
	if err := refresher.RefreshDue(ctx); err != nil {
		t.Fatalf("same-content RefreshDue: %v", err)
	}
	if fetchCalls.Load() != 2 {
		t.Fatalf("due node should refresh, calls=%d", fetchCalls.Load())
	}
	revAfterSame, _ := store.GetServerRevision(ctx, serverID)
	if revAfterSame != revAfterV1 {
		t.Fatalf("unchanged content must not bump revision: before=%d after=%d", revAfterV1, revAfterSame)
	}
	if epoch := repo.ContentEpoch(); epoch != epochAfterV1 {
		t.Fatalf("unchanged content must not bump the content epoch: before=%d after=%d", epochAfterV1, epoch)
	}

	// Another 30 minutes later, content changes: MUST bump server revision.
	currentTime = currentTime.Add(30 * time.Minute)
	payload.Store("ss://body-v2")
	if err := refresher.RefreshDue(ctx); err != nil {
		t.Fatalf("changed-content RefreshDue: %v", err)
	}
	revAfterV2, _ := store.GetServerRevision(ctx, serverID)
	if revAfterV2 != revAfterV1+1 {
		t.Fatalf("changed content must bump revision: before=%d after=%d", revAfterV1, revAfterV2)
	}
	if epoch := repo.ContentEpoch(); epoch != epochAfterV1+1 {
		t.Fatalf("changed content must bump the content epoch exactly once: before=%d after=%d", epochAfterV1, epoch)
	}
}

func TestCustomNodeRefresherFailureBackoffAndEditReset(t *testing.T) {
	store, appKey := openTestRefresherEnv(t)
	ctx := context.Background()

	subID := seedCustomSub(t, store, appKey, "flaky-sub", "https://sub.example.com/flaky", repo.CustomNodeStatusActive, true, 60)
	if err := store.UpdateCustomNodeCache(ctx, subID, "stale-body", "upload=1; download=2; total=10", 1_699_000_000); err != nil {
		t.Fatalf("seed stale cache: %v", err)
	}

	currentTime := time.Unix(1_700_000_000, 0).UTC()
	var fail atomic.Bool
	fail.Store(true)
	var calls atomic.Int32

	refresher := NewCustomNodeRefresher(store, appKey, time.Minute, slog.New(slog.NewTextHandler(io.Discard, nil)))
	refresher.now = func() time.Time { return currentTime }
	refresher.fetch = func(ctx context.Context, rawURL, userAgent string, insecureSkipVerify bool) (subscription.FetchResult, error) {
		calls.Add(1)
		if fail.Load() {
			return subscription.FetchResult{}, errors.New("upstream 502")
		}
		return subscription.FetchResult{Content: "recovered-body"}, nil
	}

	// First attempt fails -> stale cache and fetched_at stay intact.
	if err := refresher.RefreshDue(ctx); err != nil {
		t.Fatalf("first RefreshDue: %v", err)
	}
	if calls.Load() != 1 {
		t.Fatalf("expected 1 failed attempt, got %d", calls.Load())
	}
	got, _ := store.GetCustomNode(ctx, subID)
	if got.CachedContent != "stale-body" || got.CachedUserinfo != "upload=1; download=2; total=10" || got.FetchedAt.Unix() != 1_699_000_000 {
		t.Fatalf("failed refresh must preserve stale cache: %+v", got)
	}

	// 10 minutes later (< 60m): backed off, must not hammer upstream.
	currentTime = currentTime.Add(10 * time.Minute)
	if err := refresher.RefreshDue(ctx); err != nil {
		t.Fatalf("backed-off RefreshDue: %v", err)
	}
	if calls.Load() != 1 {
		t.Fatalf("failed node must be backed off, got calls=%d", calls.Load())
	}

	// Admin edits the node (advancing updated_at): backoff clears immediately!
	if _, err := store.DB.ExecContext(ctx, `UPDATE custom_nodes SET updated_at = updated_at + 10 WHERE id = ?`, subID); err != nil {
		t.Fatalf("bump updated_at: %v", err)
	}
	fail.Store(false)
	if err := refresher.RefreshDue(ctx); err != nil {
		t.Fatalf("post-edit RefreshDue: %v", err)
	}
	if calls.Load() != 2 {
		t.Fatalf("node edit must clear failure backoff, got calls=%d", calls.Load())
	}
	got, _ = store.GetCustomNode(ctx, subID)
	if got.CachedContent != "recovered-body" || got.FetchedAt.Unix() != currentTime.Unix() {
		t.Fatalf("recovery cache not saved: %+v", got)
	}
}

func TestCustomNodeRefresherRecomputesReloadedInterval(t *testing.T) {
	store, appKey := openTestRefresherEnv(t)
	ctx := context.Background()

	subID := seedCustomSub(t, store, appKey, "reloaded-interval", "https://sub.example.com/i", repo.CustomNodeStatusActive, true, 30)
	base := time.Unix(1_700_000_000, 0).UTC()
	if err := store.UpdateCustomNodeCache(ctx, subID, "cached-v1", "", base.Unix()); err != nil {
		t.Fatalf("seed cache: %v", err)
	}
	listed, err := store.GetCustomNode(ctx, subID)
	if err != nil {
		t.Fatalf("get listed snapshot: %v", err)
	}

	// Admin lengthens the interval to 120 minutes after the listing snapshot was taken.
	if _, err := store.DB.ExecContext(ctx, `UPDATE custom_nodes SET auto_refresh_interval_minutes = 120 WHERE id = ?`, subID); err != nil {
		t.Fatalf("update interval: %v", err)
	}

	var calls atomic.Int32
	refresher := NewCustomNodeRefresher(store, appKey, time.Minute, slog.New(slog.NewTextHandler(io.Discard, nil)))
	refresher.now = func() time.Time { return base.Add(45 * time.Minute) }
	refresher.fetch = func(ctx context.Context, rawURL, userAgent string, insecureSkipVerify bool) (subscription.FetchResult, error) {
		calls.Add(1)
		return subscription.FetchResult{Content: "should-not-fetch"}, nil
	}

	// 45m elapsed: due under stale 30m snapshot, but NOT due under reloaded 120m interval.
	refresher.refreshOneIfDue(ctx, listed)
	if calls.Load() != 0 {
		t.Fatalf("expected skip under reloaded 120m interval, got %d fetch calls", calls.Load())
	}

	// Setting interval <= 0 in DB after listing must also skip.
	if _, err := store.DB.ExecContext(ctx, `UPDATE custom_nodes SET auto_refresh_interval_minutes = 0 WHERE id = ?`, subID); err != nil {
		t.Fatalf("zero interval: %v", err)
	}
	refresher.now = func() time.Time { return base.Add(24 * time.Hour) }
	refresher.refreshOneIfDue(ctx, listed)
	if calls.Load() != 0 {
		t.Fatalf("expected skip when reloaded interval <= 0, got %d fetch calls", calls.Load())
	}
}
