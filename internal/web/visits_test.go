package web_test

import (
	"context"
	"fmt"
	"net/http"
	"slices"
	"testing"
	"time"

	"vps-node/internal/repo"
)

func TestVisitQueriesAndSettings(t *testing.T) {
	e := newTestEnv(t)
	cookie := e.login(t)
	ctx := context.Background()

	serverID := e.seedServer(t, "s1")
	nodeID := e.seedNode(t, serverID, "n1", 443)
	userID := e.seedUser(t, "v1")
	if err := e.repo.AuthorizeUserNode(ctx, userID, nodeID); err != nil {
		t.Fatalf("authorize: %v", err)
	}
	agentID, err := e.repo.CreateAgent(ctx, serverID, "agent-hash", "1.0.0")
	if err != nil {
		t.Fatalf("create agent: %v", err)
	}

	at := time.Now().UTC().Truncate(time.Second)
	records := []repo.NewVisitRecord{
		{UserID: userID, NodeID: nodeID, ServerID: serverID, DestHost: "a.example.com", DestPort: 443, Network: "tcp", ClientIP: "1.1.1.1", Upload: 100, Download: 200, CreatedAt: at},
		{UserID: userID, NodeID: nodeID, ServerID: serverID, DestHost: "b.example.com", DestPort: 80, Network: "tcp", ClientIP: "2.2.2.2", Upload: 5000, Download: 6000, CreatedAt: at},
	}
	if _, _, err := e.repo.IngestVisitBatch(ctx, agentID, 1, serverID, records); err != nil {
		t.Fatalf("ingest: %v", err)
	}

	resp, body := e.do(t, "GET", "/api/visits?host=a.example", nil, cookie)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("visit list: %d %s", resp.StatusCode, body)
	}
	m := jsonMap(t, body)
	if m["total"].(float64) != 1 {
		t.Fatalf("host filter must narrow results, got %s", body)
	}
	item := m["items"].([]any)[0].(map[string]any)
	if item["upload"].(float64) != 100 || item["download"].(float64) != 200 {
		t.Fatalf("visit DTO must carry per-connection bytes, got %v", item)
	}

	resp, body = e.do(t, "GET", "/api/visits?page_size=1", nil, cookie)
	if resp.StatusCode != http.StatusOK || jsonMap(t, body)["total"].(float64) != 2 {
		t.Fatalf("paged list: %d %s", resp.StatusCode, body)
	}
	if items := jsonMap(t, body)["items"].([]any); len(items) != 1 {
		t.Fatalf("page_size must limit items, got %s", body)
	}

	resp, body = e.do(t, "GET", "/api/visits?user_id=abc", nil, cookie)
	if resp.StatusCode != http.StatusBadRequest || errorCode(t, body) != "invalid_request" {
		t.Fatalf("invalid user_id must be 400, got %d %s", resp.StatusCode, body)
	}
	resp, body = e.do(t, "GET", "/api/visits/top?days=0", nil, cookie)
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("invalid days must be 400, got %d %s", resp.StatusCode, body)
	}
	resp, body = e.do(t, "GET", "/api/visits/top?limit=abc", nil, cookie)
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("invalid limit must be 400, got %d %s", resp.StatusCode, body)
	}
	resp, body = e.do(t, "GET", "/api/visits/top?days=7&metric=bogus", nil, cookie)
	if resp.StatusCode != http.StatusBadRequest || errorCode(t, body) != "invalid_request" {
		t.Fatalf("invalid metric must be 400, got %d %s", resp.StatusCode, body)
	}

	// Default metric ranks by hits (tie → host ascending) and always returns
	// the byte sums.
	resp, body = e.do(t, "GET", "/api/visits/top?days=7", nil, cookie)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("visit top default metric: %d %s", resp.StatusCode, body)
	}
	items := jsonMap(t, body)["items"].([]any)
	if len(items) != 2 || items[0].(map[string]any)["dest_host"] != "a.example.com" {
		t.Fatalf("default metric must rank by hits then host, got %s", body)
	}
	first := items[0].(map[string]any)
	if first["hits"].(float64) != 1 || first["upload"].(float64) != 100 || first["download"].(float64) != 200 || first["total"].(float64) != 300 {
		t.Fatalf("top response must include hits and byte fields, got %v", first)
	}

	// Traffic metric ranks by upload+download (b: 11000 > a: 300).
	resp, body = e.do(t, "GET", "/api/visits/top?days=7&metric=traffic", nil, cookie)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("visit top traffic metric: %d %s", resp.StatusCode, body)
	}
	items = jsonMap(t, body)["items"].([]any)
	if len(items) != 2 || items[0].(map[string]any)["dest_host"] != "b.example.com" {
		t.Fatalf("traffic metric must rank b.example.com first, got %s", body)
	}
	if items[0].(map[string]any)["total"].(float64) != 11000 {
		t.Fatalf("traffic metric response must carry totals, got %v", items[0])
	}

	resp, body = e.do(t, "GET", "/api/users/999999/visits", nil, cookie)
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("missing user must be 404, got %d %s", resp.StatusCode, body)
	}
	resp, body = e.do(t, "GET", "/api/servers/999999/visits", nil, cookie)
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("missing server must be 404, got %d %s", resp.StatusCode, body)
	}

	resp, body = e.do(t, "GET", "/api/settings", nil, cookie)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("settings get: %d %s", resp.StatusCode, body)
	}
	settings := jsonMap(t, body)
	if settings["collection_visits"] != true || settings["retention_visit_days"].(float64) != 30 || settings["retention_visit_aggregate_days"].(float64) != 90 {
		t.Fatalf("unexpected visit settings defaults: %s", body)
	}

	resp, body = e.do(t, "PUT", "/api/settings", map[string]any{
		"collection_visits":              false,
		"retention_visit_days":           3,
		"retention_visit_aggregate_days": 30,
	}, cookie)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("settings put: %d %s", resp.StatusCode, body)
	}
	settings = jsonMap(t, body)
	if settings["collection_visits"] != false || settings["retention_visit_days"].(float64) != 3 || settings["retention_visit_aggregate_days"].(float64) != 30 {
		t.Fatalf("settings put must persist, got %s", body)
	}

	resp, body = e.do(t, "PUT", "/api/settings", map[string]any{"retention_visit_days": 0}, cookie)
	if resp.StatusCode != http.StatusUnprocessableEntity || errorCode(t, body) != "validation" {
		t.Fatalf("out-of-range visit retention must be 422, got %d %s", resp.StatusCode, body)
	}

	resp, body = e.do(t, "GET", fmt.Sprintf("/api/servers/%d/visits?node_id=%d", serverID, nodeID), nil, cookie)
	if resp.StatusCode != http.StatusOK || jsonMap(t, body)["total"].(float64) != 2 {
		t.Fatalf("server visits node filter: %d %s", resp.StatusCode, body)
	}
}

func visitItems(t *testing.T, e *testEnv, cookie *http.Cookie, path string) ([]map[string]any, map[string]any) {
	t.Helper()
	resp, body := e.do(t, "GET", path, nil, cookie)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET %s: %d %s", path, resp.StatusCode, body)
	}
	m := jsonMap(t, body)
	raw := m["items"].([]any)
	items := make([]map[string]any, 0, len(raw))
	for _, it := range raw {
		items = append(items, it.(map[string]any))
	}
	return items, m
}

func assertVisitService(t *testing.T, item map[string]any, name, key string) {
	t.Helper()
	if item["service"] != name || item["service_key"] != key {
		t.Fatalf("dest_host %v carries service=%v service_key=%v, want %q/%q", item["dest_host"], item["service"], item["service_key"], name, key)
	}
}

func assertVisitNoService(t *testing.T, item map[string]any) {
	t.Helper()
	if _, ok := item["service"]; ok {
		t.Fatalf("dest_host %v must stay unlabeled: %v", item["dest_host"], item)
	}
	if _, ok := item["service_key"]; ok {
		t.Fatalf("dest_host %v must stay unlabeled: %v", item["dest_host"], item)
	}
}

func TestVisitServiceLabelsAndFilter(t *testing.T) {
	e := newTestEnv(t)
	cookie := e.login(t)
	ctx := context.Background()

	serverID := e.seedServer(t, "s1")
	nodeID := e.seedNode(t, serverID, "n1", 443)
	userID := e.seedUser(t, "v1")
	otherID := e.seedUser(t, "v2")
	agentID, err := e.repo.CreateAgent(ctx, serverID, "agent-hash", "1.0.0")
	if err != nil {
		t.Fatalf("create agent: %v", err)
	}

	at := time.Now().UTC().Truncate(time.Second)
	record := func(user int64, host string, offset int) repo.NewVisitRecord {
		return repo.NewVisitRecord{UserID: user, NodeID: nodeID, ServerID: serverID, DestHost: host, DestPort: 443, Network: "tcp", ClientIP: "1.1.1.1", CreatedAt: at.Add(time.Duration(offset) * time.Second)}
	}
	records := []repo.NewVisitRecord{
		record(userID, "149.154.167.51", 0),
		record(userID, "2001:b28:f23d::5", 1),
		record(userID, "10.0.0.1", 2),
		record(userID, "a.example.com", 3),
		record(userID, "2001:db8::1", 4),
		record(otherID, "149.154.167.51", 5),
		record(otherID, "b.example.com", 6),
	}
	if _, _, err := e.repo.IngestVisitBatch(ctx, agentID, 1, serverID, records); err != nil {
		t.Fatalf("ingest: %v", err)
	}

	labels := map[string][2]string{
		"149.154.167.51":   {"Telegram", "telegram"},
		"2001:b28:f23d::5": {"Telegram", "telegram"},
		"10.0.0.1":         {"内网", "private"},
	}
	for _, tc := range []struct {
		path    string
		total   float64
		labeled int
	}{
		{path: "/api/visits?page_size=50", total: 7, labeled: 4},
		{path: fmt.Sprintf("/api/users/%d/visits?page_size=50", userID), total: 5, labeled: 3},
		{path: fmt.Sprintf("/api/servers/%d/visits?page_size=50", serverID), total: 7, labeled: 4},
	} {
		items, m := visitItems(t, e, cookie, tc.path)
		if m["total"] != tc.total || len(items) != int(tc.total) {
			t.Fatalf("%s: total=%v len=%d, want %v rows", tc.path, m["total"], len(items), tc.total)
		}
		labeled := 0
		for _, item := range items {
			if label, ok := labels[item["dest_host"].(string)]; ok {
				assertVisitService(t, item, label[0], label[1])
				labeled++
			} else {
				assertVisitNoService(t, item)
			}
		}
		if labeled != tc.labeled {
			t.Fatalf("%s: %d labeled rows, want %d", tc.path, labeled, tc.labeled)
		}
	}

	userPath := fmt.Sprintf("/api/users/%d/visits", userID)
	serverPath := fmt.Sprintf("/api/servers/%d/visits", serverID)

	assertRows := func(path string, wantTotal, wantRows int) []map[string]any {
		t.Helper()
		items, m := visitItems(t, e, cookie, path)
		if m["total"] != float64(wantTotal) || len(items) != wantRows {
			t.Fatalf("%s: total=%v len=%d, want total %d and %d rows", path, m["total"], len(items), wantTotal, wantRows)
		}
		return items
	}

	for _, item := range assertRows("/api/visits?service=telegram&page_size=50", 3, 3) {
		assertVisitService(t, item, "Telegram", "telegram")
	}
	for _, item := range assertRows(userPath+"?service=telegram", 2, 2) {
		assertVisitService(t, item, "Telegram", "telegram")
	}
	assertVisitService(t, assertRows(userPath+"?service=private", 1, 1)[0], "内网", "private")
	assertRows(fmt.Sprintf("/api/users/%d/visits?service=private", otherID), 0, 0)
	for _, item := range assertRows(serverPath+"?service=telegram", 3, 3) {
		assertVisitService(t, item, "Telegram", "telegram")
	}

	// The service filter is ANDed with the other scope conditions.
	items := assertRows(fmt.Sprintf("/api/visits?service=telegram&user_id=%d", otherID), 1, 1)
	if items[0]["user_id"] != float64(otherID) || items[0]["dest_host"] != "149.154.167.51" {
		t.Fatalf("service must stack with user_id, got %v", items[0])
	}
	from := at.Add(time.Second).Format(time.RFC3339)
	to := at.Add(5 * time.Second).Format(time.RFC3339)
	items = assertRows("/api/visits?service=telegram&from="+from+"&to="+to, 1, 1)
	if items[0]["dest_host"] != "2001:b28:f23d::5" {
		t.Fatalf("service must stack with from/to, got %v", items[0])
	}
	assertRows("/api/visits?from="+from+"&to="+to, 4, 4)
	items = assertRows("/api/visits?service=telegram&host=2001", 1, 1)
	if items[0]["dest_host"] != "2001:b28:f23d::5" {
		t.Fatalf("service must be ANDed with host, got %v", items[0])
	}

	// server_id and node_id narrow the scope the service IPs are collected from.
	assertRows(fmt.Sprintf("/api/visits?service=telegram&server_id=%d&node_id=%d", serverID, nodeID), 3, 3)
	assertRows(fmt.Sprintf("/api/visits?service=telegram&server_id=%d", serverID+99), 0, 0)
	assertRows(fmt.Sprintf("/api/visits?service=telegram&node_id=%d", nodeID+99), 0, 0)
	assertRows(fmt.Sprintf(userPath+"?service=telegram&node_id=%d", nodeID), 2, 2)
	assertRows(fmt.Sprintf(userPath+"?service=telegram&node_id=%d", nodeID+99), 0, 0)
	assertRows(fmt.Sprintf(serverPath+"?service=telegram&node_id=%d", nodeID), 3, 3)
	assertRows(fmt.Sprintf(serverPath+"?service=telegram&node_id=%d", nodeID+99), 0, 0)

	assertRows("/api/visits?service=telegram&page_size=2", 3, 2)
	assertRows("/api/visits?service=telegram&page_size=2&page=2", 3, 1)

	// A service without records in range yields an empty page, not the unfiltered list.
	assertRows("/api/visits?service=netflix", 0, 0)

	for _, path := range []string{"/api/visits?service=nope", userPath + "?service=nope", serverPath + "?service=nope"} {
		resp, body := e.do(t, "GET", path, nil, cookie)
		if resp.StatusCode != http.StatusBadRequest || errorCode(t, body) != "invalid_request" {
			t.Fatalf("unknown service must be 400 invalid_request, got %d %s", resp.StatusCode, body)
		}
	}
}

func TestVisitTopMergesServiceHosts(t *testing.T) {
	e := newTestEnv(t)
	cookie := e.login(t)
	ctx := context.Background()

	serverID := e.seedServer(t, "s1")
	nodeID := e.seedNode(t, serverID, "n1", 443)
	userID := e.seedUser(t, "v1")
	agentID, err := e.repo.CreateAgent(ctx, serverID, "agent-hash", "1.0.0")
	if err != nil {
		t.Fatalf("create agent: %v", err)
	}

	at := time.Now().UTC().Truncate(time.Second)
	var records []repo.NewVisitRecord
	add := func(host string, hits int, upload, download int64) {
		for range hits {
			records = append(records, repo.NewVisitRecord{
				UserID: userID, NodeID: nodeID, ServerID: serverID, DestHost: host, DestPort: 443, Network: "tcp", ClientIP: "1.1.1.1",
				Upload: upload, Download: download, CreatedAt: at.Add(time.Duration(len(records)) * time.Second),
			})
		}
	}
	add("149.154.167.51", 2, 100, 200)
	add("91.108.16.1", 2, 5000, 6000)
	add("2001:b28:f23d::5", 1, 10, 20)
	add("203.0.113.10", 5, 1000, 2000)
	add("a.example.com", 4, 10, 20)
	if _, _, err := e.repo.IngestVisitBatch(ctx, agentID, 1, serverID, records); err != nil {
		t.Fatalf("ingest: %v", err)
	}

	type row struct {
		host             string
		hits             int64
		upload, download int64
		service, key     string
		hosts            []string
	}
	telegram := row{host: "service:telegram", hits: 5, upload: 10210, download: 12420, service: "Telegram", key: "telegram", hosts: []string{"149.154.167.51", "91.108.16.1", "2001:b28:f23d::5"}}
	telegramByTraffic := telegram
	telegramByTraffic.hosts = []string{"91.108.16.1", "149.154.167.51", "2001:b28:f23d::5"}
	unlistedIP := row{host: "203.0.113.10", hits: 5, upload: 5000, download: 10000}
	unlistedDomain := row{host: "a.example.com", hits: 4, upload: 40, download: 80}
	byHits := []row{unlistedIP, telegram, unlistedDomain}
	byTraffic := []row{telegramByTraffic, unlistedIP, unlistedDomain}

	top := func(query string) []map[string]any {
		t.Helper()
		items, m := visitItems(t, e, cookie, "/api/visits/top?days=7"+query)
		if m["total"] != float64(len(items)) {
			t.Fatalf("top total=%v must equal the merged row count %d", m["total"], len(items))
		}
		return items
	}
	assertRows := func(got []map[string]any, want []row) {
		t.Helper()
		if len(got) != len(want) {
			t.Fatalf("got %d rows, want %d: %v", len(got), len(want), got)
		}
		for i, w := range want {
			item := got[i]
			number := func(key string) float64 {
				v, _ := item[key].(float64)
				return v
			}
			if item["dest_host"] != w.host || number("hits") != float64(w.hits) || number("upload") != float64(w.upload) || number("download") != float64(w.download) || number("total") != float64(w.upload+w.download) {
				t.Fatalf("row %d = %v, want %+v", i, item, w)
			}
			var hosts []string
			if raw, ok := item["hosts"].([]any); ok {
				for _, h := range raw {
					hosts = append(hosts, h.(string))
				}
			}
			if !slices.Equal(hosts, w.hosts) {
				t.Fatalf("row %d hosts = %v, want %v", i, hosts, w.hosts)
			}
			if w.key == "" {
				assertVisitNoService(t, item)
				continue
			}
			assertVisitService(t, item, w.service, w.key)
		}
	}

	assertRows(top(""), byHits)
	assertRows(top("&metric=hits"), byHits)
	assertRows(top("&metric=traffic"), byTraffic)

	// Rows merge before the limit applies: without merging, the top 2 by hits
	// would be 203.0.113.10 and a.example.com.
	assertRows(top("&limit=2"), byHits[:2])
	assertRows(top("&limit=2&metric=traffic"), byTraffic[:2])
	assertRows(top("&limit=1&metric=traffic"), byTraffic[:1])

	// The ranking does not filter by service; an unknown key is still rejected
	// by the shared query parser.
	assertRows(top("&service=telegram"), byHits)
	resp, body := e.do(t, "GET", "/api/visits/top?service=nope", nil, cookie)
	if resp.StatusCode != http.StatusBadRequest || errorCode(t, body) != "invalid_request" {
		t.Fatalf("unknown service must be 400 invalid_request, got %d %s", resp.StatusCode, body)
	}
}
