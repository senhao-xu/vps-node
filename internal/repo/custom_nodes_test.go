package repo_test

import (
	"context"
	"errors"
	"strings"
	"testing"

	"vps-node/internal/repo"
)

func mustCreateCustomNode(t *testing.T, r *repo.Repo, name, sourceType string) int64 {
	t.Helper()
	id, err := r.CreateCustomNode(context.Background(), repo.NewCustomNode{
		Name: name, SourceType: sourceType, ContentEnc: []byte("ciphertext"),
	})
	if err != nil {
		t.Fatalf("create custom node: %v", err)
	}
	return id
}

func TestCustomNodeCRUD(t *testing.T) {
	r := newTestRepo(t)
	ctx := context.Background()

	id := mustCreateCustomNode(t, r, "ext-1", repo.CustomNodeSourceLinks)

	n, err := r.GetCustomNode(ctx, id)
	if err != nil {
		t.Fatalf("get: %v", err)
	}
	if n.Name != "ext-1" || n.SourceType != repo.CustomNodeSourceLinks || n.Status != repo.CustomNodeStatusActive {
		t.Fatalf("unexpected custom node: %+v", n)
	}
	if n.CachedContent != "" || !n.FetchedAt.IsZero() {
		t.Fatalf("fresh node must have no cache: %+v", n)
	}

	if _, err := r.CreateCustomNode(ctx, repo.NewCustomNode{Name: "ext-1", SourceType: repo.CustomNodeSourceLinks, ContentEnc: []byte("x")}); !errors.Is(err, repo.ErrConflict) {
		t.Fatalf("duplicate name: %v", err)
	}

	if err := r.UpdateCustomNodeCache(ctx, id, "cached-body", "upload=1; download=2; total=10", 123); err != nil {
		t.Fatalf("cache write: %v", err)
	}
	n, _ = r.GetCustomNode(ctx, id)
	if n.CachedContent != "cached-body" || n.CachedUserinfo != "upload=1; download=2; total=10" || n.FetchedAt.Unix() != 123 {
		t.Fatalf("cache not stored: %+v", n)
	}

	// Content change invalidates the cache.
	if err := r.UpdateCustomNode(ctx, id, repo.UpdateCustomNodeParams{
		Name: "ext-1-renamed", ContentEnc: []byte("new-cipher"), Status: repo.CustomNodeStatusDisabled,
	}); err != nil {
		t.Fatalf("update: %v", err)
	}
	n, _ = r.GetCustomNode(ctx, id)
	if n.Name != "ext-1-renamed" || n.Status != repo.CustomNodeStatusDisabled || string(n.ContentEnc) != "new-cipher" {
		t.Fatalf("update not applied: %+v", n)
	}
	if n.CachedContent != "" || n.CachedUserinfo != "" || !n.FetchedAt.IsZero() {
		t.Fatalf("content change must clear cache: %+v", n)
	}

	// nil content keeps the stored content and cache.
	if err := r.UpdateCustomNodeCache(ctx, id, "cached-again", "upload=3; download=4; total=20", 456); err != nil {
		t.Fatalf("cache write: %v", err)
	}
	if err := r.UpdateCustomNode(ctx, id, repo.UpdateCustomNodeParams{
		Name: "ext-1-final", Status: repo.CustomNodeStatusActive,
	}); err != nil {
		t.Fatalf("update without content: %v", err)
	}
	n, _ = r.GetCustomNode(ctx, id)
	if n.Name != "ext-1-final" || string(n.ContentEnc) != "new-cipher" || n.CachedContent != "cached-again" || n.CachedUserinfo != "upload=3; download=4; total=20" {
		t.Fatalf("update without content clobbered fields: %+v", n)
	}

	if err := r.UpdateCustomNode(ctx, 9999, repo.UpdateCustomNodeParams{
		Name: "x", Status: repo.CustomNodeStatusActive,
	}); !errors.Is(err, repo.ErrNotFound) {
		t.Fatalf("update missing: %v", err)
	}
	if err := r.DeleteCustomNode(ctx, id); err != nil {
		t.Fatalf("delete: %v", err)
	}
	if err := r.DeleteCustomNode(ctx, id); !errors.Is(err, repo.ErrNotFound) {
		t.Fatalf("delete missing: %v", err)
	}
}

func TestCustomNodeUserAgent(t *testing.T) {
	r := newTestRepo(t)
	ctx := context.Background()

	userID := mustCreateUser(t, r, "ua-user")
	id, err := r.CreateCustomNode(ctx, repo.NewCustomNode{
		Name: "ua-node", SourceType: repo.CustomNodeSourceSubscription,
		UserAgent: "Mihomo/1.18.0", ContentEnc: []byte("cipher"),
	})
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	if err := r.SetUserCustomNodes(ctx, userID, []int64{id}); err != nil {
		t.Fatalf("authorize: %v", err)
	}

	// Every read path carries the new column.
	n, err := r.GetCustomNode(ctx, id)
	if err != nil || n.UserAgent != "Mihomo/1.18.0" {
		t.Fatalf("get user agent: %+v %v", n, err)
	}
	listed, err := r.ListCustomNodes(ctx)
	if err != nil || len(listed) != 1 || listed[0].UserAgent != "Mihomo/1.18.0" {
		t.Fatalf("list user agent: %+v %v", listed, err)
	}
	active, err := r.ListActiveCustomNodesByUser(ctx, userID)
	if err != nil || len(active) != 1 || active[0].UserAgent != "Mihomo/1.18.0" {
		t.Fatalf("active user agent: %+v %v", active, err)
	}

	// A User-Agent change with invalidateCache clears the fetch cache even
	// though the stored content is untouched.
	if err := r.UpdateCustomNodeCache(ctx, id, "cached", "upload=1; download=1; total=10", 123); err != nil {
		t.Fatalf("cache write: %v", err)
	}
	if err := r.UpdateCustomNode(ctx, id, repo.UpdateCustomNodeParams{
		Name: "ua-node", Status: repo.CustomNodeStatusActive, UserAgent: "sing-box/1.10.0", InvalidateCache: true,
	}); err != nil {
		t.Fatalf("update ua: %v", err)
	}
	n, _ = r.GetCustomNode(ctx, id)
	if n.UserAgent != "sing-box/1.10.0" || string(n.ContentEnc) != "cipher" {
		t.Fatalf("update ua clobbered fields: %+v", n)
	}
	if n.CachedContent != "" || n.CachedUserinfo != "" || !n.FetchedAt.IsZero() {
		t.Fatalf("ua change must clear cache: %+v", n)
	}

	// Without invalidation the cache survives.
	if err := r.UpdateCustomNodeCache(ctx, id, "cached-again", "upload=2; download=2; total=10", 456); err != nil {
		t.Fatalf("cache write: %v", err)
	}
	if err := r.UpdateCustomNode(ctx, id, repo.UpdateCustomNodeParams{
		Name: "ua-node", Status: repo.CustomNodeStatusActive, UserAgent: "sing-box/1.10.0",
	}); err != nil {
		t.Fatalf("update without invalidation: %v", err)
	}
	n, _ = r.GetCustomNode(ctx, id)
	if n.CachedContent != "cached-again" || n.CachedUserinfo != "upload=2; download=2; total=10" || n.FetchedAt.Unix() != 456 {
		t.Fatalf("cache must survive: %+v", n)
	}

	// Clearing to the empty string restores the default-UA behavior.
	if err := r.UpdateCustomNode(ctx, id, repo.UpdateCustomNodeParams{
		Name: "ua-node", Status: repo.CustomNodeStatusActive,
	}); err != nil {
		t.Fatalf("clear ua: %v", err)
	}
	n, _ = r.GetCustomNode(ctx, id)
	if n.UserAgent != "" {
		t.Fatalf("expected empty user agent, got %q", n.UserAgent)
	}
}

func TestCustomNodeInsecureSkipVerify(t *testing.T) {
	r := newTestRepo(t)
	ctx := context.Background()

	id, err := r.CreateCustomNode(ctx, repo.NewCustomNode{
		Name: "insecure-node", SourceType: repo.CustomNodeSourceSubscription,
		InsecureSkipVerify: true, ContentEnc: []byte("cipher"),
	})
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	n, err := r.GetCustomNode(ctx, id)
	if err != nil || !n.InsecureSkipVerify {
		t.Fatalf("get insecure flag: %+v %v", n, err)
	}
	if err := r.UpdateCustomNode(ctx, id, repo.UpdateCustomNodeParams{
		Name: "insecure-node", Status: repo.CustomNodeStatusActive,
	}); err != nil {
		t.Fatalf("update insecure flag: %v", err)
	}
	n, _ = r.GetCustomNode(ctx, id)
	if n.InsecureSkipVerify {
		t.Fatalf("expected insecure flag cleared: %+v", n)
	}
}

func TestUserCustomNodeAuthorization(t *testing.T) {
	r := newTestRepo(t)
	ctx := context.Background()

	userID := mustCreateUser(t, r, "custom-auth")
	otherUserID := mustCreateUser(t, r, "custom-other")
	cn1 := mustCreateCustomNode(t, r, "cn-a", repo.CustomNodeSourceLinks)
	cn2 := mustCreateCustomNode(t, r, "cn-b", repo.CustomNodeSourceSubscription)

	// Default: nobody sees anything.
	if nodes, err := r.ListActiveCustomNodesByUser(ctx, userID); err != nil || len(nodes) != 0 {
		t.Fatalf("default visibility: %v %v", nodes, err)
	}

	if err := r.SetUserCustomNodes(ctx, userID, []int64{cn1, cn2, cn1}); err != nil {
		t.Fatalf("set: %v", err)
	}
	ids, err := r.ListCustomNodeIDsByUser(ctx, userID)
	if err != nil || len(ids) != 2 || ids[0] != cn1 || ids[1] != cn2 {
		t.Fatalf("ids: %v %v", ids, err)
	}

	// Disabled custom nodes are filtered out of subscription listings.
	if err := r.UpdateCustomNode(ctx, cn2, repo.UpdateCustomNodeParams{
		Name: "cn-b", Status: repo.CustomNodeStatusDisabled,
	}); err != nil {
		t.Fatalf("disable: %v", err)
	}
	nodes, err := r.ListActiveCustomNodesByUser(ctx, userID)
	if err != nil || len(nodes) != 1 || nodes[0].ID != cn1 {
		t.Fatalf("active filter: %v %v", nodes, err)
	}
	if err := r.UpdateCustomNode(ctx, cn2, repo.UpdateCustomNodeParams{
		Name: "cn-b", Status: repo.CustomNodeStatusActive,
	}); err != nil {
		t.Fatalf("enable: %v", err)
	}

	// Revoke / authorize individually.
	if err := r.RevokeUserCustomNode(ctx, userID, cn1); err != nil {
		t.Fatalf("revoke: %v", err)
	}
	ids, _ = r.ListCustomNodeIDsByUser(ctx, userID)
	if len(ids) != 1 || ids[0] != cn2 {
		t.Fatalf("after revoke: %v", ids)
	}
	if err := r.AuthorizeUserCustomNode(ctx, userID, cn1); err != nil {
		t.Fatalf("authorize: %v", err)
	}
	if err := r.AuthorizeUserCustomNode(ctx, userID, cn1); err != nil {
		t.Fatalf("re-authorize must be idempotent: %v", err)
	}
	ids, _ = r.ListCustomNodeIDsByUser(ctx, userID)
	if len(ids) != 2 {
		t.Fatalf("after authorize: %v", ids)
	}

	// Set replaces the whole set.
	if err := r.SetUserCustomNodes(ctx, userID, []int64{}); err != nil {
		t.Fatalf("clear: %v", err)
	}
	ids, _ = r.ListCustomNodeIDsByUser(ctx, userID)
	if len(ids) != 0 {
		t.Fatalf("after clear: %v", ids)
	}

	// Deleting a custom node cascades its authorizations; other users' rows
	// survive.
	if err := r.AuthorizeUserCustomNode(ctx, userID, cn1); err != nil {
		t.Fatalf("authorize: %v", err)
	}
	if err := r.AuthorizeUserCustomNode(ctx, otherUserID, cn1); err != nil {
		t.Fatalf("authorize other: %v", err)
	}
	if err := r.DeleteCustomNode(ctx, cn1); err != nil {
		t.Fatalf("delete: %v", err)
	}
	for _, uid := range []int64{userID, otherUserID} {
		ids, _ = r.ListCustomNodeIDsByUser(ctx, uid)
		if len(ids) != 0 {
			t.Fatalf("cascade for user %d: %v", uid, ids)
		}
	}

	// Deleting a user cascades its authorizations.
	if err := r.AuthorizeUserCustomNode(ctx, userID, cn2); err != nil {
		t.Fatalf("authorize: %v", err)
	}
	if err := r.DeleteUserAndBump(ctx, userID); err != nil {
		t.Fatalf("delete user: %v", err)
	}
	ids, _ = r.ListCustomNodeIDsByUser(ctx, userID)
	if len(ids) != 0 {
		t.Fatalf("user cascade: %v", ids)
	}
}

func TestUserCustomNodeEntryAuthorization(t *testing.T) {
	r := newTestRepo(t)
	ctx := context.Background()

	userID := mustCreateUser(t, r, "entry-auth")
	otherUserID := mustCreateUser(t, r, "entry-other")
	cn1 := mustCreateCustomNode(t, r, "cn-entry-a", repo.CustomNodeSourceLinks)
	cn2 := mustCreateCustomNode(t, r, "cn-entry-b", repo.CustomNodeSourceLinks)
	cn3 := mustCreateCustomNode(t, r, "cn-entry-c", repo.CustomNodeSourceLinks)

	// Default: no authorizations, no whitelists.
	if entries, err := r.ListCustomNodeEntryKeysByUser(ctx, userID); err != nil || len(entries) != 0 {
		t.Fatalf("default whitelists: %v %v", entries, err)
	}

	// Set writes sources plus non-empty whitelists; duplicates collapse and
	// blank whitelists (and unauthorized ids) are omitted.
	if err := r.SetUserCustomNodesAndEntries(ctx, userID, []int64{cn1, cn2}, map[int64][]string{
		cn1: {"key-a", "key-b", "key-a"},
		cn2: {},
		cn3: {"orphan-key"},
	}); err != nil {
		t.Fatalf("set: %v", err)
	}
	ids, err := r.ListCustomNodeIDsByUser(ctx, userID)
	if err != nil || len(ids) != 2 || ids[0] != cn1 || ids[1] != cn2 {
		t.Fatalf("ids: %v %v", ids, err)
	}
	entries, err := r.ListCustomNodeEntryKeysByUser(ctx, userID)
	if err != nil {
		t.Fatalf("whitelists: %v", err)
	}
	if len(entries) != 1 || len(entries[cn1]) != 2 {
		t.Fatalf("whitelists must only carry non-empty sources: %v", entries)
	}
	if _, ok := entries[cn1]["key-a"]; !ok {
		t.Fatalf("key-a missing: %v", entries)
	}
	if _, ok := entries[cn1]["key-b"]; !ok {
		t.Fatalf("key-b missing: %v", entries)
	}
	if _, ok := entries[cn2]; ok {
		t.Fatalf("empty whitelist must be omitted: %v", entries)
	}
	if _, ok := entries[cn3]; ok {
		t.Fatalf("unauthorized source whitelist must be ignored: %v", entries)
	}

	// The set replaces both the sources and the whitelists.
	if err := r.SetUserCustomNodesAndEntries(ctx, userID, []int64{cn2}, map[int64][]string{cn2: {"key-c"}}); err != nil {
		t.Fatalf("replace: %v", err)
	}
	ids, _ = r.ListCustomNodeIDsByUser(ctx, userID)
	if len(ids) != 1 || ids[0] != cn2 {
		t.Fatalf("after replace ids: %v", ids)
	}
	entries, _ = r.ListCustomNodeEntryKeysByUser(ctx, userID)
	if len(entries) != 1 || len(entries[cn2]) != 1 {
		t.Fatalf("after replace whitelists: %v", entries)
	}

	// Clearing the authorized set clears every whitelist row.
	if err := r.SetUserCustomNodesAndEntries(ctx, userID, []int64{}, nil); err != nil {
		t.Fatalf("clear: %v", err)
	}
	if entries, _ := r.ListCustomNodeEntryKeysByUser(ctx, userID); len(entries) != 0 {
		t.Fatalf("after clear whitelists: %v", entries)
	}

	// Other users' whitelists are independent.
	if err := r.SetUserCustomNodesAndEntries(ctx, otherUserID, []int64{cn1}, map[int64][]string{cn1: {"other-key"}}); err != nil {
		t.Fatalf("other set: %v", err)
	}
	if entries, _ := r.ListCustomNodeEntryKeysByUser(ctx, otherUserID); len(entries[cn1]) != 1 {
		t.Fatalf("other whitelist: %v", entries)
	}
	if entries, _ := r.ListCustomNodeEntryKeysByUser(ctx, userID); len(entries) != 0 {
		t.Fatalf("user whitelist must stay empty: %v", entries)
	}

	// Deleting a custom node cascades the whitelist.
	if err := r.DeleteCustomNode(ctx, cn1); err != nil {
		t.Fatalf("delete custom node: %v", err)
	}
	if entries, _ := r.ListCustomNodeEntryKeysByUser(ctx, otherUserID); len(entries) != 0 {
		t.Fatalf("custom node cascade: %v", entries)
	}

	// Deleting a user cascades the whitelist.
	if err := r.SetUserCustomNodesAndEntries(ctx, userID, []int64{cn2}, map[int64][]string{cn2: {"key-d"}}); err != nil {
		t.Fatalf("re-set: %v", err)
	}
	if err := r.DeleteUserAndBump(ctx, userID); err != nil {
		t.Fatalf("delete user: %v", err)
	}
	if entries, _ := r.ListCustomNodeEntryKeysByUser(ctx, userID); len(entries) != 0 {
		t.Fatalf("user cascade: %v", entries)
	}
}

func TestCustomNodeEntryOverrides(t *testing.T) {
	r := newTestRepo(t)
	ctx := context.Background()

	cn1 := mustCreateCustomNode(t, r, "ov-a", repo.CustomNodeSourceSubscription)
	cn2 := mustCreateCustomNode(t, r, "ov-b", repo.CustomNodeSourceLinks)

	if got, err := r.ListCustomNodeEntryOverrides(ctx, cn1); err != nil || len(got) != 0 {
		t.Fatalf("empty overrides: %v %v", got, err)
	}
	if got, err := r.ListCustomNodeEntryOverridesByIDs(ctx, nil); err != nil || len(got) != 0 {
		t.Fatalf("empty ids: %v %v", got, err)
	}

	if err := r.UpsertCustomNodeEntryOverride(ctx, cn1, "key-1", "HK Opt", "1.2.3.4"); err != nil {
		t.Fatalf("upsert 1: %v", err)
	}
	if err := r.UpsertCustomNodeEntryOverride(ctx, cn2, "key-2", "", "2001:db8::1"); err != nil {
		t.Fatalf("upsert 2: %v", err)
	}

	got1, err := r.ListCustomNodeEntryOverrides(ctx, cn1)
	if err != nil || len(got1) != 1 || got1["key-1"].NameOverride != "HK Opt" || got1["key-1"].ServerOverride != "1.2.3.4" {
		t.Fatalf("list single: %+v %v", got1, err)
	}

	byIDs, err := r.ListCustomNodeEntryOverridesByIDs(ctx, []int64{cn1, cn2, cn1})
	if err != nil || len(byIDs) != 2 || byIDs[cn2]["key-2"].ServerOverride != "2001:db8::1" {
		t.Fatalf("list batch: %+v %v", byIDs, err)
	}

	if err := r.UpsertCustomNodeEntryOverride(ctx, cn1, "key-1", "HK Opt 2", ""); err != nil {
		t.Fatalf("update existing: %v", err)
	}
	got1, _ = r.ListCustomNodeEntryOverrides(ctx, cn1)
	if got1["key-1"].NameOverride != "HK Opt 2" || got1["key-1"].ServerOverride != "" {
		t.Fatalf("updated override: %+v", got1["key-1"])
	}

	// Empty values delete the row instead of storing a no-op.
	if err := r.UpsertCustomNodeEntryOverride(ctx, cn1, "key-1", "", ""); err != nil {
		t.Fatalf("clear via upsert: %v", err)
	}
	got1, _ = r.ListCustomNodeEntryOverrides(ctx, cn1)
	if len(got1) != 0 {
		t.Fatalf("expected empty override to delete row: %+v", got1)
	}

	// Deleting a custom node cascades its overrides.
	if err := r.DeleteCustomNode(ctx, cn2); err != nil {
		t.Fatalf("delete custom node: %v", err)
	}
	got2, err := r.ListCustomNodeEntryOverrides(ctx, cn2)
	if err != nil || len(got2) != 0 {
		t.Fatalf("cascade delete failed: %+v %v", got2, err)
	}
}

func TestCustomNodeAutoRefreshRepo(t *testing.T) {
	r := newTestRepo(t)
	ctx := context.Background()

	// Enabled active subscription.
	subEnabled, err := r.CreateCustomNode(ctx, repo.NewCustomNode{
		Name: "sub-auto", SourceType: repo.CustomNodeSourceSubscription,
		ContentEnc: []byte("c1"), AutoRefreshEnabled: true, AutoRefreshIntervalMinutes: 90,
	})
	if err != nil {
		t.Fatalf("create sub-auto: %v", err)
	}
	// Disabled auto-refresh subscription (defaults interval to 360).
	subOff, err := r.CreateCustomNode(ctx, repo.NewCustomNode{
		Name: "sub-off", SourceType: repo.CustomNodeSourceSubscription, ContentEnc: []byte("c2"),
	})
	if err != nil {
		t.Fatalf("create sub-off: %v", err)
	}
	// Disabled status subscription with auto-refresh enabled.
	if _, err := r.CreateCustomNode(ctx, repo.NewCustomNode{
		Name: "sub-disabled", SourceType: repo.CustomNodeSourceSubscription,
		ContentEnc: []byte("c3"), Status: repo.CustomNodeStatusDisabled,
		AutoRefreshEnabled: true, AutoRefreshIntervalMinutes: 30,
	}); err != nil {
		t.Fatalf("create sub-disabled: %v", err)
	}
	// Links source (never returned by ListAutoRefreshCustomNodes).
	if _, err := r.CreateCustomNode(ctx, repo.NewCustomNode{
		Name: "links-node", SourceType: repo.CustomNodeSourceLinks,
		ContentEnc: []byte("c4"), AutoRefreshEnabled: true, AutoRefreshIntervalMinutes: 30,
	}); err != nil {
		t.Fatalf("create links: %v", err)
	}

	gotOff, err := r.GetCustomNode(ctx, subOff)
	if err != nil || gotOff.AutoRefreshEnabled || gotOff.AutoRefreshIntervalMinutes != repo.DefaultCustomNodeAutoRefreshMinutes {
		t.Fatalf("default auto refresh fields: %+v %v", gotOff, err)
	}

	due, err := r.ListAutoRefreshCustomNodes(ctx)
	if err != nil || len(due) != 1 || due[0].ID != subEnabled || due[0].AutoRefreshIntervalMinutes != 90 {
		t.Fatalf("ListAutoRefreshCustomNodes: %+v %v", due, err)
	}

	// Updating auto-refresh config preserves cache.
	if err := r.UpdateCustomNodeCache(ctx, subEnabled, "body", "upload=1; download=1; total=10", 500); err != nil {
		t.Fatalf("cache write: %v", err)
	}
	if err := r.UpdateCustomNode(ctx, subEnabled, repo.UpdateCustomNodeParams{
		Name: "sub-auto", Status: repo.CustomNodeStatusActive,
		AutoRefreshEnabled: true, AutoRefreshIntervalMinutes: 120,
	}); err != nil {
		t.Fatalf("update interval: %v", err)
	}
	gotOn, _ := r.GetCustomNode(ctx, subEnabled)
	if !gotOn.AutoRefreshEnabled || gotOn.AutoRefreshIntervalMinutes != 120 || gotOn.CachedContent != "body" || gotOn.CachedUserinfo != "upload=1; download=1; total=10" {
		t.Fatalf("auto refresh update should preserve cache: %+v", gotOn)
	}
}

// seedChainedServer returns a server owning one node bound to a ruleset that
// exits through the given custom node, so revision bumps can be observed.
func seedChainedServer(t *testing.T, r *repo.Repo, customNodeID int64, name string) int64 {
	t.Helper()
	ctx := context.Background()
	serverID, err := r.CreateServer(ctx, name, repo.ServerStatusActive)
	if err != nil {
		t.Fatalf("create server %s: %v", name, err)
	}
	entryKey := strings.Repeat("ab", 32)
	nodeID, err := r.CreateNodeAndBump(ctx, repo.NewNode{
		ServerID: serverID, Address: "entry.example.com", Name: name + "-entry", Protocol: repo.ProtocolShadowsocks,
		Port: 8388, ProtocolSettings: `{"cipher":"2022-blake3-aes-128-gcm"}`, Rate: 1, Tags: "[]",
	})
	if err != nil {
		t.Fatalf("create node for %s: %v", name, err)
	}
	rules := `[{"exit":{"type":"custom","custom_node_id":` + itoa64(customNodeID) + `,"entry_key":"` + entryKey + `"},"rule_sets":["cn"]}]`
	if _, err := r.CreateRuleSetAndBump(ctx, repo.NewRuleSet{
		Name: name + "-rs", Enabled: true, DefaultExit: `{"type":"direct"}`, Rules: rules, NodeIDs: []int64{nodeID},
	}); err != nil {
		t.Fatalf("create ruleset for %s: %v", name, err)
	}
	return serverID
}

func TestRefreshCustomExitRevisionsOnce(t *testing.T) {
	r := newTestRepo(t)
	ctx := t.Context()
	source := mustCreateCustomNode(t, r, "links", repo.CustomNodeSourceLinks)
	bound := seedChainedServer(t, r, source, "bound")
	other := mustCreateServer(t, r, "other")
	before, err := r.GetServerRevision(ctx, bound)
	if err != nil {
		t.Fatal(err)
	}
	unrelated, err := r.GetServerRevision(ctx, other)
	if err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := r.RefreshCustomExitRevisions(ctx); err != nil {
			t.Fatal(err)
		}
		if got, err := r.GetServerRevision(ctx, bound); err != nil || got != before+1 {
			t.Fatalf("bound server revision = %d, want %d: %v", got, before+1, err)
		}
		if got, err := r.GetServerRevision(ctx, other); err != nil || got != unrelated {
			t.Fatalf("unrelated server revision = %d, want %d: %v", got, unrelated, err)
		}
	}
}

func TestUpdateCustomNodeCacheAndBumpOptimisticTransaction(t *testing.T) {
	r := newTestRepo(t)
	ctx := context.Background()

	sub := mustCreateCustomNode(t, r, "cache-bump-sub", repo.CustomNodeSourceSubscription)
	serverID := seedChainedServer(t, r, sub, "cache-bump-srv")
	revision := func() int64 {
		rev, err := r.GetServerRevision(ctx, serverID)
		if err != nil {
			t.Fatalf("get revision: %v", err)
		}
		return rev
	}

	snap, err := r.GetCustomNode(ctx, sub)
	if err != nil {
		t.Fatalf("get custom node: %v", err)
	}

	// Changed content: cache stored and chained revision bumped in one commit.
	if err := r.UpdateCustomNodeCacheAndBump(ctx, sub, snap, "body-v1", "upload=1; download=2; total=10", 1_000); err != nil {
		t.Fatalf("first cache write: %v", err)
	}
	revV1 := revision()
	got, _ := r.GetCustomNode(ctx, sub)
	if got.CachedContent != "body-v1" || got.CachedUserinfo != "upload=1; download=2; total=10" || got.FetchedAt.Unix() != 1_000 {
		t.Fatalf("cache not stored: %+v", got)
	}
	if revV1 == 0 {
		t.Fatalf("content change must bump the chained server revision")
	}

	// An in-flight fetch that finished BEFORE the stored cache (older
	// fetched_at) must be rejected without touching the row: the background
	// refresher must never swallow a fresher lazy/manual write.
	if err := r.UpdateCustomNodeCacheAndBump(ctx, sub, snap, "body-v2", "", 999); !errors.Is(err, repo.ErrStaleCustomNodeCache) {
		t.Fatalf("older fetched_at write must be skipped, got %v", err)
	}
	got, _ = r.GetCustomNode(ctx, sub)
	if got.CachedContent != "body-v1" || got.FetchedAt.Unix() != 1_000 {
		t.Fatalf("stale write must not clobber the row: %+v", got)
	}
	if revision() != revV1 {
		t.Fatalf("rejected write must not bump the revision")
	}

	// Fresh snapshot, unchanged content: cache/fetched_at advance, no bump.
	fresh, _ := r.GetCustomNode(ctx, sub)
	if err := r.UpdateCustomNodeCacheAndBump(ctx, sub, fresh, "body-v1", "", 2_000); err != nil {
		t.Fatalf("unchanged-content write: %v", err)
	}
	if rev := revision(); rev != revV1 {
		t.Fatalf("unchanged content must not bump the revision: %d -> %d", revV1, rev)
	}
	got, _ = r.GetCustomNode(ctx, sub)
	if got.CachedContent != "body-v1" || got.CachedUserinfo != "" || got.FetchedAt.Unix() != 2_000 {
		t.Fatalf("unchanged-content write must still update the cache: %+v", got)
	}

	// Slow-fetch vs fast-fetch race: the fast writer's CAS (old snapshot,
	// changed content) lands first; the slow writer still holds the same old
	// snapshot, so its compare-and-swap misses and the row stays untouched.
	staleSnapshot, _ := r.GetCustomNode(ctx, sub)
	if err := r.UpdateCustomNodeCacheAndBump(ctx, sub, staleSnapshot, "body-v3", "", 3_000); err != nil {
		t.Fatalf("fast writer with a current snapshot must win: %v", err)
	}
	if rev := revision(); rev != revV1+1 {
		t.Fatalf("changed content must bump the revision: %d -> %d", revV1, rev)
	}
	if err := r.UpdateCustomNodeCacheAndBump(ctx, sub, staleSnapshot, "body-v4", "", 3_100); !errors.Is(err, repo.ErrStaleCustomNodeCache) {
		t.Fatalf("late slow write must lose the race, got %v", err)
	}
	if got, _ = r.GetCustomNode(ctx, sub); got.CachedContent != "body-v3" || got.FetchedAt.Unix() != 3_000 {
		t.Fatalf("slow write must not clobber the winning row: %+v", got)
	}
	if revision() != revV1+1 {
		t.Fatalf("rejected slow write must not bump the revision")
	}

	// An admin edit advances updated_at: the pre-edit snapshot loses the race.
	// (updated_at has second granularity, so the edit is applied directly to
	// avoid a same-second tie between fixture writes.)
	preEdit, _ := r.GetCustomNode(ctx, sub)
	if _, err := r.DB.ExecContext(ctx, `UPDATE custom_nodes SET updated_at = updated_at + 10 WHERE id = ?`, sub); err != nil {
		t.Fatalf("advance updated_at: %v", err)
	}
	revAfterEdit := revision()
	if err := r.UpdateCustomNodeCacheAndBump(ctx, sub, preEdit, "body-v5", "", 4_000); !errors.Is(err, repo.ErrStaleCustomNodeCache) {
		t.Fatalf("pre-edit snapshot must be rejected after an admin edit, got %v", err)
	}
	if got, _ = r.GetCustomNode(ctx, sub); got.CachedContent != "body-v3" {
		t.Fatalf("admin edit must survive an in-flight stale fetch: %+v", got)
	}
	if revision() != revAfterEdit {
		t.Fatalf("rejected write must not bump the revision after an edit")
	}

	// The optimistic guard is subscription-only: links sources never match.
	links := mustCreateCustomNode(t, r, "cache-bump-links", repo.CustomNodeSourceLinks)
	linksSnap, _ := r.GetCustomNode(ctx, links)
	if err := r.UpdateCustomNodeCacheAndBump(ctx, links, linksSnap, "x", "", 1); !errors.Is(err, repo.ErrStaleCustomNodeCache) {
		t.Fatalf("links source must be rejected by the source_type guard, got %v", err)
	}

	// A concurrently deleted node also lands on the stale sentinel.
	orphan := mustCreateCustomNode(t, r, "cache-bump-orphan", repo.CustomNodeSourceSubscription)
	orphanSnap, _ := r.GetCustomNode(ctx, orphan)
	if err := r.DeleteCustomNode(ctx, orphan); err != nil {
		t.Fatalf("delete custom node: %v", err)
	}
	if err := r.UpdateCustomNodeCacheAndBump(ctx, orphan, orphanSnap, "body-v5", "", 4_000); !errors.Is(err, repo.ErrStaleCustomNodeCache) {
		t.Fatalf("write to a deleted node must be skipped, got %v", err)
	}
}

func TestCustomNodeOverrideAndBumpTransaction(t *testing.T) {
	r := newTestRepo(t)
	ctx := context.Background()

	sub := mustCreateCustomNode(t, r, "ov-bump-sub", repo.CustomNodeSourceSubscription)
	serverID := seedChainedServer(t, r, sub, "ov-bump-srv")
	revision := func() int64 {
		rev, err := r.GetServerRevision(ctx, serverID)
		if err != nil {
			t.Fatalf("get revision: %v", err)
		}
		return rev
	}

	revBefore := revision()
	if err := r.UpsertCustomNodeEntryOverrideAndBump(ctx, sub, "key-1", "HK Opt", "1.2.3.4"); err != nil {
		t.Fatalf("upsert and bump: %v", err)
	}
	if revision() != revBefore+1 {
		t.Fatalf("override write must bump the chained server revision: %d -> %d", revBefore, revision())
	}
	overrides, err := r.ListCustomNodeEntryOverrides(ctx, sub)
	if err != nil || overrides["key-1"].NameOverride != "HK Opt" || overrides["key-1"].ServerOverride != "1.2.3.4" {
		t.Fatalf("override not stored: %+v %v", overrides, err)
	}

	if err := r.DeleteCustomNodeEntryOverrideAndBump(ctx, sub, "key-1"); err != nil {
		t.Fatalf("delete and bump: %v", err)
	}
	if overrides, _ = r.ListCustomNodeEntryOverrides(ctx, sub); len(overrides) != 0 {
		t.Fatalf("override not removed: %+v", overrides)
	}

	// Unknown parent id → ErrNotFound (404), never a raw FK 500.
	if err := r.UpsertCustomNodeEntryOverrideAndBump(ctx, 9999, "key-1", "n", "1.2.3.4"); !errors.Is(err, repo.ErrNotFound) {
		t.Fatalf("unknown parent must be not_found, got %v", err)
	}

	// Parent deleted concurrently (row gone) → ErrNotFound as well.
	other := mustCreateCustomNode(t, r, "ov-bump-other", repo.CustomNodeSourceSubscription)
	if err := r.DeleteCustomNode(ctx, other); err != nil {
		t.Fatalf("delete parent: %v", err)
	}
	if err := r.UpsertCustomNodeEntryOverrideAndBump(ctx, other, "key-2", "", "1.2.3.4"); !errors.Is(err, repo.ErrNotFound) {
		t.Fatalf("deleted parent must be not_found, got %v", err)
	}
}
