package web_test

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"vps-node/internal/adminauth"
	"vps-node/internal/db"
	"vps-node/internal/repo"
	"vps-node/internal/web"
)

// subscriptionCacheTestTTL is longer than the cache's maximum 25-30s expiry
// window, so advancing the fake clock by it forces a re-render.
const subscriptionCacheTestTTL = 35 * time.Second

type fakeClock struct {
	mu  sync.Mutex
	now time.Time
}

func newFakeClock() *fakeClock {
	return &fakeClock{now: time.Now()}
}

func (c *fakeClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *fakeClock) advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.now = c.now.Add(d)
}

func newSubscriptionCacheTestEnv(t *testing.T, clock *fakeClock) *testEnv {
	t.Helper()
	d, err := db.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	t.Cleanup(func() { _ = d.Close() })
	if err := d.Migrate(context.Background()); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	key := make([]byte, 32)
	if _, err := rand.Read(key); err != nil {
		t.Fatalf("app key: %v", err)
	}
	handler, err := web.New(web.Options{
		DB:            d.DB,
		Repo:          repo.New(d.DB),
		Sessions:      adminauth.NewSessions(d.DB, time.Hour, false),
		Limiter:       adminauth.NewLimiter(3, time.Minute, time.Minute),
		AppKey:        key,
		Logger:        slog.New(slog.NewTextHandler(io.Discard, nil)),
		AdminUsername: testAdminUser,
		AdminPassword: testAdminPass,
		Now:           clock.Now,
	})
	if err != nil {
		t.Fatalf("build handler: %v", err)
	}
	ts := httptest.NewServer(handler)
	t.Cleanup(ts.Close)
	return &testEnv{ts: ts, repo: repo.New(d.DB), db: d, appKey: key}
}

// seedSubscriptionNode seeds one active server with one renderable
// shadowsocks node authorized for the user.
func seedSubscriptionNode(t *testing.T, e *testEnv, userID int64, name string) int64 {
	t.Helper()
	ctx := context.Background()
	server := e.seedServer(t, name)
	node, err := e.repo.CreateNode(ctx, repo.NewNode{
		ServerID: server, Address: name + ".example.com", Name: name,
		Protocol: repo.ProtocolShadowsocks, Port: 443,
		ProtocolSettings: `{"cipher":"2022-blake3-aes-128-gcm"}`,
	})
	if err != nil {
		t.Fatalf("seed node: %v", err)
	}
	if err := e.repo.AuthorizeUserNode(ctx, userID, node); err != nil {
		t.Fatalf("authorize node: %v", err)
	}
	return node
}

func createSubscriptionLink(t *testing.T, e *testEnv, userID int64) string {
	t.Helper()
	cookie := e.login(t)
	resp, body := e.do(t, "POST", "/api/users/"+formatID(userID)+"/subscription", nil, cookie)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("create subscription: %d %s", resp.StatusCode, body)
	}
	return extractPath(subscriptionURL(t, body))
}

func fetchSubscription(t *testing.T, e *testEnv, link, flag, ifNoneMatch string) (*http.Response, string) {
	t.Helper()
	req, err := http.NewRequest("GET", e.ts.URL+link+"?flag="+flag, nil)
	if err != nil {
		t.Fatalf("new request: %v", err)
	}
	if ifNoneMatch != "" {
		req.Header.Set("If-None-Match", ifNoneMatch)
	}
	resp, err := e.ts.Client().Do(req)
	if err != nil {
		t.Fatalf("GET %s: %v", link, err)
	}
	defer resp.Body.Close()
	raw := make([]byte, 0, 4096)
	buf := make([]byte, 4096)
	for {
		n, err := resp.Body.Read(buf)
		raw = append(raw, buf[:n]...)
		if err != nil {
			break
		}
	}
	return resp, string(raw)
}

// decodeGeneralBody decodes the Base64-encoded flag=general subscription
// body so tests can assert on the rendered links.
func decodeGeneralBody(t *testing.T, body string) string {
	t.Helper()
	decoded, err := base64.StdEncoding.DecodeString(strings.TrimSpace(body))
	if err != nil {
		t.Fatalf("decode general body: %v", err)
	}
	return string(decoded)
}

func TestSubscriptionCacheServesCachedBodyWithinTTL(t *testing.T) {
	clock := newFakeClock()
	e := newSubscriptionCacheTestEnv(t, clock)
	user := e.seedUser(t, "cache-hit")
	seedSubscriptionNode(t, e, user, "cache-hit")
	link := createSubscriptionLink(t, e, user)

	resp1, body1 := fetchSubscription(t, e, link, "general", "")
	if resp1.StatusCode != http.StatusOK || !strings.Contains(decodeGeneralBody(t, body1), "cache-hit.example.com") {
		t.Fatalf("first render: %d %s", resp1.StatusCode, body1)
	}
	etag1 := resp1.Header.Get("ETag")
	if etag1 == "" {
		t.Fatal("ETag must be set on a 200 response")
	}

	// Traffic ingest is not subscription-visible: the rendered body must stay
	// cached (quota moves only in the recomputed Subscription-Userinfo header).
	if err := e.repo.AddUserUsedBytes(context.Background(), user, 0, 321); err != nil {
		t.Fatal(err)
	}
	resp2, body2 := fetchSubscription(t, e, link, "general", "")
	if resp2.StatusCode != http.StatusOK {
		t.Fatalf("cached status: %d", resp2.StatusCode)
	}
	if body2 != body1 {
		t.Fatalf("body must be served from cache within TTL:\nfirst: %s\nsecond: %s", body1, body2)
	}
	if resp2.Header.Get("ETag") != etag1 {
		t.Fatalf("etag changed within TTL: %q != %q", resp2.Header.Get("ETag"), etag1)
	}
}

func TestSubscriptionCacheNodeRenameInvalidatesImmediately(t *testing.T) {
	clock := newFakeClock()
	e := newSubscriptionCacheTestEnv(t, clock)
	ctx := context.Background()
	user := e.seedUser(t, "rename-epoch")
	server := e.seedServer(t, "rename-epoch-srv")
	node, err := e.repo.CreateNode(ctx, repo.NewNode{
		ServerID: server, Address: "rename-host.example.com", Name: "old-node-name",
		Protocol: repo.ProtocolShadowsocks, Port: 443,
		ProtocolSettings: `{"cipher":"2022-blake3-aes-128-gcm"}`,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := e.repo.AuthorizeUserNode(ctx, user, node); err != nil {
		t.Fatal(err)
	}
	link := createSubscriptionLink(t, e, user)

	resp1, body1 := fetchSubscription(t, e, link, "general", "")
	if !strings.Contains(decodeGeneralBody(t, body1), "old-node-name") {
		t.Fatalf("first render must carry the node: %s", body1)
	}
	etag1 := resp1.Header.Get("ETag")

	// Admin rename via the production mutation path: the epoch bump must
	// invalidate immediately, without advancing the fake clock.
	current, err := e.repo.GetNode(ctx, node)
	if err != nil {
		t.Fatal(err)
	}
	if err := e.repo.UpdateNodeAndBump(ctx,
		current.ID, current.ServerID, current.Address, "fresh-node-name", current.Protocol,
		current.IPv6Address, current.IPv6Enabled, current.Port, current.ProtocolSettings,
		current.SecretEnc, current.Rate, current.Tags, current.ChainNodeID,
		current.ChainCustomNodeID, current.ChainCustomEntryKey, nil, nil); err != nil {
		t.Fatal(err)
	}

	resp2, body2 := fetchSubscription(t, e, link, "general", "")
	if resp2.StatusCode != http.StatusOK {
		t.Fatalf("post-rename status: %d", resp2.StatusCode)
	}
	decoded := decodeGeneralBody(t, body2)
	if !strings.Contains(decoded, "fresh-node-name") || strings.Contains(decoded, "old-node-name") {
		t.Fatalf("rename must appear immediately without clock advance: %s", decoded)
	}
	etag2 := resp2.Header.Get("ETag")
	if etag2 == etag1 {
		t.Fatal("changed body must produce a new ETag")
	}
	if resp3, _ := fetchSubscription(t, e, link, "general", etag1); resp3.StatusCode != http.StatusOK {
		t.Fatalf("stale etag must re-render the new body: %d", resp3.StatusCode)
	}
	if resp4, body4 := fetchSubscription(t, e, link, "general", etag2); resp4.StatusCode != http.StatusNotModified || body4 != "" {
		t.Fatalf("current etag must 304: %d %q", resp4.StatusCode, body4)
	}
}

func TestSubscriptionCacheNodeRevokeInvalidatesImmediately(t *testing.T) {
	clock := newFakeClock()
	e := newSubscriptionCacheTestEnv(t, clock)
	user := e.seedUser(t, "revoke-epoch")
	node := seedSubscriptionNode(t, e, user, "revoke-me")
	link := createSubscriptionLink(t, e, user)

	_, body1 := fetchSubscription(t, e, link, "general", "")
	if !strings.Contains(decodeGeneralBody(t, body1), "revoke-me.example.com") {
		t.Fatalf("first render must carry the node: %s", body1)
	}

	// Revoking the user↔node grant must drop the node on the next pull.
	if err := e.repo.RevokeUserNode(context.Background(), user, node); err != nil {
		t.Fatal(err)
	}
	_, body2 := fetchSubscription(t, e, link, "general", "")
	if decoded := decodeGeneralBody(t, body2); strings.Contains(decoded, "revoke-me.example.com") {
		t.Fatalf("revoked node must disappear immediately without clock advance: %s", decoded)
	}
}

func TestSubscriptionCacheServerRenameKeepsBodyCached(t *testing.T) {
	clock := newFakeClock()
	e := newSubscriptionCacheTestEnv(t, clock)
	ctx := context.Background()
	user := e.seedUser(t, "srv-rename")
	server := e.seedServer(t, "srv-rename-a")
	node, err := e.repo.CreateNode(ctx, repo.NewNode{
		ServerID: server, Address: "srv-rename.example.com", Name: "srv-rename-node",
		Protocol: repo.ProtocolShadowsocks, Port: 443,
		ProtocolSettings: `{"cipher":"2022-blake3-aes-128-gcm"}`,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := e.repo.AuthorizeUserNode(ctx, user, node); err != nil {
		t.Fatal(err)
	}
	link := createSubscriptionLink(t, e, user)

	resp1, body1 := fetchSubscription(t, e, link, "general", "")
	etag1 := resp1.Header.Get("ETag")

	// Server renames never reach the rendered body (nodes carry their own
	// names), so they must not bust the cache.
	if _, err := e.repo.UpdateServerAndBump(ctx, server, "srv-rename-b", repo.ServerStatusActive, repo.ServerInventory{}); err != nil {
		t.Fatal(err)
	}
	resp2, body2 := fetchSubscription(t, e, link, "general", "")
	if body2 != body1 {
		t.Fatalf("server rename must keep the cached body:\nfirst: %s\nsecond: %s", body1, body2)
	}
	if resp2.Header.Get("ETag") != etag1 {
		t.Fatalf("server rename must not rotate the etag: %q != %q", resp2.Header.Get("ETag"), etag1)
	}
}

func TestSubscriptionCacheNotModified(t *testing.T) {
	e := newTestEnv(t)
	user := e.seedUser(t, "cache-304")
	seedSubscriptionNode(t, e, user, "cache-304")
	link := createSubscriptionLink(t, e, user)

	resp1, body1 := fetchSubscription(t, e, link, "general", "")
	etag := resp1.Header.Get("ETag")

	resp2, body2 := fetchSubscription(t, e, link, "general", etag)
	if resp2.StatusCode != http.StatusNotModified || body2 != "" {
		t.Fatalf("If-None-Match: %d %q", resp2.StatusCode, body2)
	}
	if got := resp2.Header.Get("Subscription-Userinfo"); got == "" {
		t.Fatal("304 must carry Subscription-Userinfo")
	}
	// Go's net/http strips entity headers (Content-Type) from wire-level 304
	// responses; the handler still sets it alongside ETag before WriteHeader.
	if got := resp2.Header.Get("ETag"); got != etag {
		t.Fatalf("304 etag: %q", got)
	}

	for _, tc := range []struct{ header, name string }{
		{`"nope"`, "non-matching etag"},
		{"W/" + etag, "weak etag prefix"},
		{"*", "wildcard"},
		{etag + `, "other"`, "list"},
	} {
		resp, body := fetchSubscription(t, e, link, "general", tc.header)
		want := http.StatusOK
		if tc.name != "non-matching etag" {
			want = http.StatusNotModified
		}
		if resp.StatusCode != want {
			t.Fatalf("%s: status %d, want %d", tc.name, resp.StatusCode, want)
		}
		if want == http.StatusOK && body != body1 {
			t.Fatalf("%s: body mismatch", tc.name)
		}
	}
}

func TestSubscriptionCacheReRendersAfterTTLWithNewETag(t *testing.T) {
	clock := newFakeClock()
	e := newSubscriptionCacheTestEnv(t, clock)
	user := e.seedUser(t, "cache-expiry")
	node := seedSubscriptionNode(t, e, user, "cache-expiry")
	link := createSubscriptionLink(t, e, user)

	resp1, _ := fetchSubscription(t, e, link, "general", "")
	etag1 := resp1.Header.Get("ETag")

	if err := e.repo.SetNodeStatus(context.Background(), node, repo.NodeStatusDisabled); err != nil {
		t.Fatal(err)
	}
	clock.advance(subscriptionCacheTestTTL)
	resp2, body2 := fetchSubscription(t, e, link, "general", "")
	if resp2.StatusCode != http.StatusOK {
		t.Fatalf("re-render status: %d", resp2.StatusCode)
	}
	if strings.Contains(decodeGeneralBody(t, body2), "cache-expiry.example.com") {
		t.Fatalf("expired cache must re-render without the disabled node: %s", body2)
	}
	etag2 := resp2.Header.Get("ETag")
	if etag2 == etag1 {
		t.Fatal("changed content must produce a new ETag")
	}

	resp3, body3 := fetchSubscription(t, e, link, "general", etag1)
	if resp3.StatusCode != http.StatusOK || body3 != body2 {
		t.Fatalf("old etag must compare against the new body: %d", resp3.StatusCode)
	}
	resp4, body4 := fetchSubscription(t, e, link, "general", etag2)
	if resp4.StatusCode != http.StatusNotModified || body4 != "" {
		t.Fatalf("new etag: %d %q", resp4.StatusCode, body4)
	}
}

func TestSubscriptionCacheFormatSeparation(t *testing.T) {
	clock := newFakeClock()
	e := newSubscriptionCacheTestEnv(t, clock)
	user := e.seedUser(t, "cache-format")
	node := seedSubscriptionNode(t, e, user, "cache-format")
	link := createSubscriptionLink(t, e, user)

	_, general1 := fetchSubscription(t, e, link, "general", "")
	if !strings.Contains(decodeGeneralBody(t, general1), "cache-format.example.com") {
		t.Fatalf("general render: %s", general1)
	}

	// clash-meta was never cached: it renders fresh (still carrying the node)
	// as raw YAML, proving it does not share the general format's cached
	// Base64 entry.
	respClash, clashBody := fetchSubscription(t, e, link, "clash-meta", "")
	if respClash.StatusCode != http.StatusOK || respClash.Header.Get("Content-Type") != "text/yaml; charset=utf-8" {
		t.Fatalf("clash response: %d %q", respClash.StatusCode, respClash.Header.Get("Content-Type"))
	}
	if !strings.Contains(clashBody, "cache-format.example.com") {
		t.Fatalf("clash-meta must render independently of the general cache: %s", clashBody)
	}

	// Disabling the node bumps the content epoch: both formats must drop it
	// immediately, without advancing the fake clock.
	if err := e.repo.SetNodeStatus(context.Background(), node, repo.NodeStatusDisabled); err != nil {
		t.Fatal(err)
	}
	_, general2 := fetchSubscription(t, e, link, "general", "")
	if strings.Contains(decodeGeneralBody(t, general2), "cache-format.example.com") {
		t.Fatalf("epoch bump must invalidate the cached general entry: %s", general2)
	}
	_, clash2 := fetchSubscription(t, e, link, "clash-meta", "")
	if strings.Contains(clash2, "cache-format.example.com") {
		t.Fatalf("fresh clash render must drop the disabled node: %s", clash2)
	}
}

func TestSubscriptionCacheForbiddenNotCached(t *testing.T) {
	e := newTestEnv(t)
	ctx := context.Background()
	user := e.seedUser(t, "cache-403")
	seedSubscriptionNode(t, e, user, "cache-403")
	link := createSubscriptionLink(t, e, user)

	resp, body := fetchSubscription(t, e, link, "general", "")
	if resp.StatusCode != http.StatusOK || body == "" {
		t.Fatalf("initial: %d", resp.StatusCode)
	}

	if err := e.repo.SetUserStatus(ctx, user, repo.UserStatusDisabled); err != nil {
		t.Fatal(err)
	}
	resp, body = fetchSubscription(t, e, link, "general", "")
	if resp.StatusCode != http.StatusForbidden || errorCode(t, body) != "forbidden" {
		t.Fatalf("disabled user: %d %s", resp.StatusCode, body)
	}

	if err := e.repo.SetUserStatus(ctx, user, repo.UserStatusActive); err != nil {
		t.Fatal(err)
	}
	resp, body = fetchSubscription(t, e, link, "general", "")
	if resp.StatusCode != http.StatusOK || body == "" {
		t.Fatalf("re-enabled user must not stay forbidden: %d %q", resp.StatusCode, body)
	}
}

func TestSubscriptionCacheUserinfoStaysFreshWhileBodyCached(t *testing.T) {
	e := newTestEnv(t)
	ctx := context.Background()
	user := e.seedUser(t, "cache-quota")
	seedSubscriptionNode(t, e, user, "cache-quota")
	link := createSubscriptionLink(t, e, user)

	resp1, body1 := fetchSubscription(t, e, link, "general", "")
	if got := resp1.Header.Get("Subscription-Userinfo"); got != "upload=0; download=0; total=1000" {
		t.Fatalf("initial userinfo: %q", got)
	}
	etag := resp1.Header.Get("ETag")

	if err := e.repo.AddUserUsedBytes(ctx, user, 0, 321); err != nil {
		t.Fatal(err)
	}
	resp2, body2 := fetchSubscription(t, e, link, "general", "")
	if resp2.StatusCode != http.StatusOK || body2 != body1 {
		t.Fatalf("body must be served from cache: %d", resp2.StatusCode)
	}
	if got := resp2.Header.Get("Subscription-Userinfo"); got != "upload=0; download=321; total=1000" {
		t.Fatalf("userinfo must be recomputed on cache hits: %q", got)
	}
	resp3, body3 := fetchSubscription(t, e, link, "general", etag)
	if resp3.StatusCode != http.StatusNotModified || body3 != "" {
		t.Fatalf("304: %d %q", resp3.StatusCode, body3)
	}
	if got := resp3.Header.Get("Subscription-Userinfo"); got != "upload=0; download=321; total=1000" {
		t.Fatalf("304 userinfo must be fresh: %q", got)
	}
}
