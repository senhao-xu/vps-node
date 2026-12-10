package web_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"vps-node/internal/repo"
)

type trafficSeriesBody struct {
	TotalUploadBytes   int64 `json:"total_upload_bytes"`
	TotalDownloadBytes int64 `json:"total_download_bytes"`
	Series             []struct {
		BucketStart   string `json:"bucket_start"`
		UploadBytes   int64  `json:"upload_bytes"`
		DownloadBytes int64  `json:"download_bytes"`
	} `json:"series"`
}

var fixedTrafficBase = time.Date(2026, 6, 15, 12, 0, 0, 0, time.UTC)

func decodeTrafficSeries(t *testing.T, body string) trafficSeriesBody {
	t.Helper()
	var parsed trafficSeriesBody
	if err := json.Unmarshal([]byte(body), &parsed); err != nil {
		t.Fatalf("decode traffic series %q: %v", body, err)
	}
	return parsed
}

func seedServerTraffic(t *testing.T, e *testEnv) (server1, server2 int64) {
	t.Helper()
	ctx := context.Background()

	server1 = e.seedServer(t, "hk01")
	server2 = e.seedServer(t, "us01")
	node1 := e.seedNode(t, server1, "n1", 443)
	node2 := e.seedNode(t, server2, "n2", 443)
	user := e.seedUser(t, "tu1")

	if err := e.repo.InsertTrafficRecords(ctx, []repo.NewTrafficRecord{
		{UserID: user, NodeID: node1, ServerID: server1, U: 100, D: 200, CreatedAt: fixedTrafficBase.Add(-2*time.Hour + 10*time.Minute)},
		{UserID: user, NodeID: node1, ServerID: server1, U: 7, D: 8, CreatedAt: fixedTrafficBase.Add(-30 * time.Minute)},
		{UserID: user, NodeID: node2, ServerID: server2, U: 500, D: 900, CreatedAt: fixedTrafficBase.Add(-time.Hour + 5*time.Minute)},
	}); err != nil {
		t.Fatalf("insert traffic: %v", err)
	}
	return server1, server2
}

func TestDashboardTrafficRequiresAdmin(t *testing.T) {
	e := newTestEnv(t)

	resp, body := e.do(t, "GET", "/api/dashboard/traffic", nil, nil)
	if resp.StatusCode != http.StatusUnauthorized || errorCode(t, body) != "unauthorized" {
		t.Fatalf("unauthenticated request must be 401, got %d %s", resp.StatusCode, body)
	}
}

func TestServerTrafficRequiresAdmin(t *testing.T) {
	e := newTestEnv(t)

	resp, body := e.do(t, "GET", "/api/servers/1/traffic", nil, nil)
	if resp.StatusCode != http.StatusUnauthorized || errorCode(t, body) != "unauthorized" {
		t.Fatalf("unauthenticated request must be 401, got %d %s", resp.StatusCode, body)
	}
}

func TestTrafficSeriesInvalidBucket(t *testing.T) {
	e := newTestEnv(t)
	cookie := e.login(t)
	server1, _ := seedServerTraffic(t, e)

	for _, path := range []string{
		"/api/dashboard/traffic?bucket=week",
		fmt.Sprintf("/api/servers/%d/traffic?bucket=week", server1),
	} {
		resp, body := e.do(t, "GET", path, nil, cookie)
		if resp.StatusCode != http.StatusBadRequest || errorCode(t, body) != "invalid_request" {
			t.Fatalf("%s: invalid bucket must be 400 invalid_request, got %d %s", path, resp.StatusCode, body)
		}
	}
}

func TestTrafficSeriesInvalidFrom(t *testing.T) {
	e := newTestEnv(t)
	cookie := e.login(t)

	resp, body := e.do(t, "GET", "/api/dashboard/traffic?from=nope", nil, cookie)
	if resp.StatusCode != http.StatusBadRequest || errorCode(t, body) != "invalid_request" {
		t.Fatalf("invalid from must be 400 invalid_request, got %d %s", resp.StatusCode, body)
	}
}

func TestServerTrafficNotFound(t *testing.T) {
	e := newTestEnv(t)
	cookie := e.login(t)

	resp, body := e.do(t, "GET", "/api/servers/99999/traffic", nil, cookie)
	if resp.StatusCode != http.StatusNotFound || errorCode(t, body) != "not_found" {
		t.Fatalf("missing server must be 404, got %d %s", resp.StatusCode, body)
	}
}

func TestDashboardTrafficEmptyReturnsEmptySeries(t *testing.T) {
	e := newTestEnv(t)
	cookie := e.login(t)

	from := fixedTrafficBase.Add(-24 * time.Hour).Format(time.RFC3339)
	to := fixedTrafficBase.Format(time.RFC3339)
	resp, body := e.do(t, "GET", "/api/dashboard/traffic?from="+from+"&to="+to, nil, cookie)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("empty dashboard traffic: %d %s", resp.StatusCode, body)
	}
	series := decodeTrafficSeries(t, body)
	if series.TotalUploadBytes != 0 || series.TotalDownloadBytes != 0 {
		t.Fatalf("empty range must zero totals: %s", body)
	}
	if len(series.Series) != 2 {
		t.Fatalf("day buckets must be zero-filled across the range, got %d buckets: %s", len(series.Series), body)
	}
	if !strings.Contains(body, `"series":[`) {
		t.Fatalf("series must serialize as a JSON array: %s", body)
	}

	resp, body = e.do(t, "GET", "/api/dashboard/traffic", nil, cookie)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("default query: %d %s", resp.StatusCode, body)
	}
	if !strings.Contains(body, `"series":[]`) {
		t.Fatalf("series must serialize as [] when empty: %s", body)
	}
	series = decodeTrafficSeries(t, body)
	if len(series.Series) != 0 {
		t.Fatalf("no from/to must skip zero-fill, got %d buckets", len(series.Series))
	}
}

func TestServerTrafficEmptyReturnsEmptySeries(t *testing.T) {
	e := newTestEnv(t)
	cookie := e.login(t)
	empty := e.seedServer(t, "empty01")

	resp, body := e.do(t, "GET", fmt.Sprintf("/api/servers/%d/traffic", empty), nil, cookie)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("empty server traffic: %d %s", resp.StatusCode, body)
	}
	if !strings.Contains(body, `"series":[]`) {
		t.Fatalf("series must serialize as [] when empty: %s", body)
	}
	series := decodeTrafficSeries(t, body)
	if series.TotalUploadBytes != 0 || series.TotalDownloadBytes != 0 || len(series.Series) != 0 {
		t.Fatalf("server without traffic must zero everything: %s", body)
	}
}

func TestDashboardTrafficHourAggregation(t *testing.T) {
	e := newTestEnv(t)
	cookie := e.login(t)
	ctx := context.Background()

	server1 := e.seedServer(t, "hk01")
	node1 := e.seedNode(t, server1, "n1", 443)
	user := e.seedUser(t, "th1")

	base := fixedTrafficBase
	if err := e.repo.InsertTrafficRecords(ctx, []repo.NewTrafficRecord{
		{UserID: user, NodeID: node1, ServerID: server1, U: 100, D: 200, CreatedAt: base.Add(-2*time.Hour + 5*time.Minute)},
		{UserID: user, NodeID: node1, ServerID: server1, U: 500, D: 900, CreatedAt: base.Add(-time.Hour + 5*time.Minute)},
		{UserID: user, NodeID: node1, ServerID: server1, U: 7, D: 8, CreatedAt: base.Add(5 * time.Minute)},
	}); err != nil {
		t.Fatalf("insert traffic: %v", err)
	}

	from := base.Add(-2 * time.Hour).Format(time.RFC3339)
	to := base.Add(2*time.Hour + 30*time.Minute).Format(time.RFC3339)
	resp, body := e.do(t, "GET", "/api/dashboard/traffic?bucket=hour&from="+from+"&to="+to, nil, cookie)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("hourly dashboard traffic: %d %s", resp.StatusCode, body)
	}
	series := decodeTrafficSeries(t, body)
	if series.TotalUploadBytes != 607 || series.TotalDownloadBytes != 1108 {
		t.Fatalf("totals must sum every server: %s", body)
	}
	if len(series.Series) != 5 {
		t.Fatalf("from..to must zero-fill to 5 hour buckets, got %d: %s", len(series.Series), body)
	}
	want := map[string][2]int64{
		base.Add(-2 * time.Hour).Format(time.RFC3339): {100, 200},
		base.Add(-time.Hour).Format(time.RFC3339):     {500, 900},
		base.Format(time.RFC3339):                     {7, 8},
		base.Add(time.Hour).Format(time.RFC3339):      {0, 0},
		base.Add(2 * time.Hour).Format(time.RFC3339):  {0, 0},
	}
	for _, point := range series.Series {
		expected, ok := want[point.BucketStart]
		if !ok {
			t.Fatalf("unexpected bucket %s in %s", point.BucketStart, body)
		}
		if point.UploadBytes != expected[0] || point.DownloadBytes != expected[1] {
			t.Fatalf("bucket %s = %d/%d, want %v", point.BucketStart, point.UploadBytes, point.DownloadBytes, expected)
		}
	}
}

func TestDashboardTrafficMinuteAggregation(t *testing.T) {
	e := newTestEnv(t)
	cookie := e.login(t)
	ctx := context.Background()

	server1 := e.seedServer(t, "hk01")
	node1 := e.seedNode(t, server1, "n1", 443)
	user := e.seedUser(t, "tm1")

	base := fixedTrafficBase
	if err := e.repo.InsertTrafficRecords(ctx, []repo.NewTrafficRecord{
		{UserID: user, NodeID: node1, ServerID: server1, U: 12, D: 24, CreatedAt: base.Add(-5 * time.Minute)},
		{UserID: user, NodeID: node1, ServerID: server1, U: 6, D: 7, CreatedAt: base.Add(-5*time.Minute + 20*time.Second)},
		{UserID: user, NodeID: node1, ServerID: server1, U: 40, D: 80, CreatedAt: base.Add(-90 * time.Second)},
	}); err != nil {
		t.Fatalf("insert traffic: %v", err)
	}

	from := base.Add(-5 * time.Minute).Format(time.RFC3339)
	to := base.Format(time.RFC3339)
	resp, body := e.do(t, "GET", "/api/dashboard/traffic?bucket=minute&from="+from+"&to="+to, nil, cookie)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("minute dashboard traffic: %d %s", resp.StatusCode, body)
	}
	series := decodeTrafficSeries(t, body)
	if series.TotalUploadBytes != 58 || series.TotalDownloadBytes != 111 {
		t.Fatalf("totals must cover every record: %s", body)
	}
	if len(series.Series) != 5 {
		t.Fatalf("from..to must zero-fill to 5 minute buckets, got %d: %s", len(series.Series), body)
	}
	want := map[string][2]int64{
		base.Add(-5 * time.Minute).Format(time.RFC3339): {18, 31},
		base.Add(-4 * time.Minute).Format(time.RFC3339): {0, 0},
		base.Add(-3 * time.Minute).Format(time.RFC3339): {0, 0},
		base.Add(-2 * time.Minute).Format(time.RFC3339): {40, 80},
		base.Add(-time.Minute).Format(time.RFC3339):     {0, 0},
	}
	for _, point := range series.Series {
		expected, ok := want[point.BucketStart]
		if !ok {
			t.Fatalf("unexpected bucket %s in %s", point.BucketStart, body)
		}
		if point.UploadBytes != expected[0] || point.DownloadBytes != expected[1] {
			t.Fatalf("bucket %s = %d/%d, want %v", point.BucketStart, point.UploadBytes, point.DownloadBytes, expected)
		}
	}
}

func TestDashboardTrafficDayAggregation(t *testing.T) {
	e := newTestEnv(t)
	cookie := e.login(t)
	ctx := context.Background()

	server1 := e.seedServer(t, "hk01")
	node1 := e.seedNode(t, server1, "n1", 443)
	user := e.seedUser(t, "td1")

	today := fixedTrafficBase.Truncate(24 * time.Hour)
	if err := e.repo.InsertTrafficRecords(ctx, []repo.NewTrafficRecord{
		{UserID: user, NodeID: node1, ServerID: server1, U: 11, D: 22, CreatedAt: today.Add(-3 * time.Hour)},
		{UserID: user, NodeID: node1, ServerID: server1, U: 30, D: 40, CreatedAt: today.Add(5 * time.Hour)},
		{UserID: user, NodeID: node1, ServerID: server1, U: 5, D: 6, CreatedAt: today.Add(26 * time.Hour)},
	}); err != nil {
		t.Fatalf("insert traffic: %v", err)
	}

	from := today.Add(-24 * time.Hour).Format(time.RFC3339)
	to := today.Add(48 * time.Hour).Format(time.RFC3339)
	resp, body := e.do(t, "GET", "/api/dashboard/traffic?bucket=day&from="+from+"&to="+to, nil, cookie)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("daily dashboard traffic: %d %s", resp.StatusCode, body)
	}
	series := decodeTrafficSeries(t, body)
	if series.TotalUploadBytes != 46 || series.TotalDownloadBytes != 68 {
		t.Fatalf("totals must cover the whole range: %s", body)
	}
	if len(series.Series) != 3 {
		t.Fatalf("day buckets must be zero-filled to 3 entries, got %d: %s", len(series.Series), body)
	}
	want := map[string][2]int64{
		today.Add(-24 * time.Hour).Format(time.RFC3339): {11, 22},
		today.Format(time.RFC3339):                      {30, 40},
		today.Add(24 * time.Hour).Format(time.RFC3339):  {5, 6},
	}
	for _, point := range series.Series {
		expected, ok := want[point.BucketStart]
		if !ok {
			t.Fatalf("unexpected bucket %s in %s", point.BucketStart, body)
		}
		if point.UploadBytes != expected[0] || point.DownloadBytes != expected[1] {
			t.Fatalf("bucket %s = %d/%d, want %v", point.BucketStart, point.UploadBytes, point.DownloadBytes, expected)
		}
	}
}

func TestDashboardTrafficDefaultBucketIsDay(t *testing.T) {
	e := newTestEnv(t)
	cookie := e.login(t)
	ctx := context.Background()

	server1 := e.seedServer(t, "hk01")
	node1 := e.seedNode(t, server1, "n1", 443)
	user := e.seedUser(t, "td2")

	today := fixedTrafficBase.Truncate(24 * time.Hour)
	if err := e.repo.InsertTrafficRecords(ctx, []repo.NewTrafficRecord{
		{UserID: user, NodeID: node1, ServerID: server1, U: 3, D: 4, CreatedAt: today.Add(time.Hour)},
	}); err != nil {
		t.Fatalf("insert traffic: %v", err)
	}

	from := today.Format(time.RFC3339)
	to := today.Add(24 * time.Hour).Format(time.RFC3339)
	resp, body := e.do(t, "GET", "/api/dashboard/traffic?from="+from+"&to="+to, nil, cookie)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("default bucket: %d %s", resp.StatusCode, body)
	}
	series := decodeTrafficSeries(t, body)
	if len(series.Series) != 1 {
		t.Fatalf("default bucket must be day, got %d buckets: %s", len(series.Series), body)
	}
	if series.Series[0].UploadBytes != 3 || series.Series[0].DownloadBytes != 4 {
		t.Fatalf("daily bucket payload: %s", body)
	}
}

func TestServerTrafficScopesToServer(t *testing.T) {
	e := newTestEnv(t)
	cookie := e.login(t)
	server1, server2 := seedServerTraffic(t, e)

	from := fixedTrafficBase.Add(-2 * time.Hour).Format(time.RFC3339)
	to := fixedTrafficBase.Add(time.Hour).Format(time.RFC3339)

	resp, body := e.do(t, "GET", fmt.Sprintf("/api/servers/%d/traffic?bucket=hour&from=%s&to=%s", server1, from, to), nil, cookie)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("server1 traffic: %d %s", resp.StatusCode, body)
	}
	series := decodeTrafficSeries(t, body)
	if series.TotalUploadBytes != 107 || series.TotalDownloadBytes != 208 {
		t.Fatalf("server1 must only count its own records: %s", body)
	}
	if len(series.Series) != 3 {
		t.Fatalf("server1 hour buckets must be zero-filled to 3 entries, got %d: %s", len(series.Series), body)
	}

	resp, body = e.do(t, "GET", fmt.Sprintf("/api/servers/%d/traffic", server2), nil, cookie)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("server2 traffic: %d %s", resp.StatusCode, body)
	}
	series = decodeTrafficSeries(t, body)
	if series.TotalUploadBytes != 500 || series.TotalDownloadBytes != 900 {
		t.Fatalf("server2 must only count its own records: %s", body)
	}
}

func TestTrafficSeriesSkipsZeroFillForHugeRange(t *testing.T) {
	e := newTestEnv(t)
	cookie := e.login(t)
	seedServerTraffic(t, e)

	from := "2006-01-02T15:04:05Z"
	to := fixedTrafficBase.Add(24 * time.Hour).Format(time.RFC3339)
	resp, body := e.do(t, "GET", "/api/dashboard/traffic?bucket=hour&from="+from+"&to="+to, nil, cookie)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("huge range: %d %s", resp.StatusCode, body)
	}
	series := decodeTrafficSeries(t, body)
	if len(series.Series) > 3 {
		t.Fatalf("huge range must skip zero-fill and return observed buckets only, got %d: %s", len(series.Series), body)
	}
	if series.TotalUploadBytes != 607 || series.TotalDownloadBytes != 1108 {
		t.Fatalf("totals must be unaffected by fill cap: %s", body)
	}
}
