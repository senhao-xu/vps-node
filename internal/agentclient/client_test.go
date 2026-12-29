package agentclient

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
	"unicode/utf8"
)

func fastDelays(c *Client) {
	c.baseDelay = time.Nanosecond
	c.maxDelay = 2 * time.Nanosecond
}

func TestHeartbeatSendsAgentKeyAndDecodesResumeSeqs(t *testing.T) {
	var gotAuth string
	var gotBody map[string]any
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth = r.Header.Get("Authorization")
		_ = json.NewDecoder(r.Body).Decode(&gotBody)
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"ok": true, "server_id": 3, "server_revision": 5, "heartbeat_interval_seconds": 30,
			"traffic_seq": 7, "device_seq": 8, "visit_seq": 9,
		})
	}))
	defer ts.Close()

	c, err := New(ts.URL)
	if err != nil {
		t.Fatalf("new client: %v", err)
	}
	fastDelays(c)
	c.SetKey("agent-key")

	resp, err := c.Heartbeat(context.Background(), HeartbeatRequest{Version: "0.1.0", CPUPercent: 1, MemoryPercent: 2, DiskPercent: 3, UptimeSeconds: 4})
	if err != nil {
		t.Fatalf("heartbeat: %v", err)
	}
	if gotAuth != "Bearer agent-key" {
		t.Fatalf("heartbeat must send the agent key as bearer, got %q", gotAuth)
	}
	if gotBody["version"] != "0.1.0" {
		t.Fatalf("unexpected heartbeat body %v", gotBody)
	}
	if resp.ServerID != 3 || resp.TrafficSeq != 7 || resp.DeviceSeq != 8 || resp.VisitSeq != 9 {
		t.Fatalf("unexpected heartbeat response %+v", resp)
	}
}

func TestNoRetryOnClientErrors(t *testing.T) {
	var calls atomic.Int32
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusUnauthorized)
		_ = json.NewEncoder(w).Encode(map[string]any{"error": map[string]string{"code": "unauthorized", "message": "bad token"}})
	}))
	defer ts.Close()

	c, _ := New(ts.URL)
	fastDelays(c)

	_, err := c.Heartbeat(context.Background(), HeartbeatRequest{Version: "0.1.0"})
	var apiErr *APIError
	if !errors.As(err, &apiErr) {
		t.Fatalf("expected APIError, got %v", err)
	}
	if apiErr.Status != http.StatusUnauthorized || apiErr.Code != "unauthorized" {
		t.Fatalf("unexpected api error %+v", apiErr)
	}
	if calls.Load() != 1 {
		t.Fatalf("4xx must not be retried, got %d calls", calls.Load())
	}
}

func TestRetryOnServerErrorAndRateLimit(t *testing.T) {
	var calls atomic.Int32
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := calls.Add(1)
		w.Header().Set("Content-Type", "application/json")
		switch n {
		case 1:
			w.WriteHeader(http.StatusInternalServerError)
			_ = json.NewEncoder(w).Encode(map[string]any{"error": map[string]string{"code": "internal", "message": "boom"}})
		case 2:
			w.WriteHeader(http.StatusTooManyRequests)
			_ = json.NewEncoder(w).Encode(map[string]any{})
		default:
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "server_revision": 12, "heartbeat_interval_seconds": 30})
		}
	}))
	defer ts.Close()

	c, _ := New(ts.URL)
	fastDelays(c)

	resp, err := c.Heartbeat(context.Background(), HeartbeatRequest{Version: "0.1.0", CPUPercent: 1, MemoryPercent: 2, DiskPercent: 3, UptimeSeconds: 4})
	if err != nil {
		t.Fatalf("heartbeat: %v", err)
	}
	if !resp.OK || resp.ServerRevision != 12 {
		t.Fatalf("unexpected heartbeat response %+v", resp)
	}
	if calls.Load() != 3 {
		t.Fatalf("expected 3 attempts, got %d", calls.Load())
	}
}

func TestRetriesExhausted(t *testing.T) {
	var calls atomic.Int32
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		w.WriteHeader(http.StatusBadGateway)
	}))
	defer ts.Close()

	c, _ := New(ts.URL)
	fastDelays(c)

	_, err := c.Heartbeat(context.Background(), HeartbeatRequest{Version: "0.1.0"})
	if err == nil {
		t.Fatal("expected error")
	}
	if calls.Load() != 4 {
		t.Fatalf("expected 4 attempts, got %d", calls.Load())
	}
	var apiErr *APIError
	if !errors.As(err, &apiErr) || apiErr.Status != http.StatusBadGateway {
		t.Fatalf("last error should be the final APIError, got %v", err)
	}
}

func TestNonJSONErrorBodyIsCompactedAndTruncated(t *testing.T) {
	page := "<html>\n" + strings.Repeat("<p>service temporarily unavailable </p>\n", 300) + "</html>"
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		w.WriteHeader(http.StatusBadGateway)
		_, _ = w.Write([]byte(page))
	}))
	defer ts.Close()

	c, _ := New(ts.URL)
	fastDelays(c)

	_, err := c.Heartbeat(context.Background(), HeartbeatRequest{Version: "0.1.0"})
	var apiErr *APIError
	if !errors.As(err, &apiErr) {
		t.Fatalf("expected APIError, got %v", err)
	}
	if apiErr.Message == "" {
		t.Fatal("error message must not be empty")
	}
	if len(apiErr.Message) > 512 {
		t.Fatalf("error message must be truncated to 512 bytes, got %d", len(apiErr.Message))
	}
	if strings.Contains(apiErr.Message, "\n") || strings.Contains(apiErr.Message, "  ") {
		t.Fatalf("error message must be whitespace-compacted: %q", apiErr.Message[:100])
	}
	if !strings.HasPrefix(apiErr.Message, "<html>") {
		t.Fatalf("unexpected compacted message start: %q", apiErr.Message[:20])
	}
}

func TestCompactErrorBodyPreservesRuneBoundary(t *testing.T) {
	s := strings.Repeat("中", 400) // 1200 bytes of 3-byte runes
	got := compactErrorBody([]byte(s))
	if len(got) != 510 { // 170 whole runes fit in 512 bytes
		t.Fatalf("compaction must keep whole runes within 512 bytes, got %d bytes", len(got))
	}
	if !utf8.ValidString(got) {
		t.Fatal("compacted message must stay valid UTF-8")
	}
}

func TestNetworkErrorsRetry(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	url := ts.URL
	ts.Close()

	c, _ := New(url)
	fastDelays(c)

	_, err := c.Traffic(context.Background(), TrafficBatch{BatchSeq: 1})
	if err == nil || !strings.Contains(err.Error(), "giving up after 4 attempts") {
		t.Fatalf("expected exhausted retries over network errors, got %v", err)
	}
}

// dropConnection simulates a panel that processed the request but whose ACK
// never reached the agent (connection reset after commit).
func dropConnection(w http.ResponseWriter) {
	hj, ok := w.(http.Hijacker)
	if !ok {
		panic("test server does not support hijacking")
	}
	conn, _, err := hj.Hijack()
	if err != nil {
		panic(err)
	}
	_ = conn.Close()
}

const tooLargeBody = `{"error":{"code":"payload_too_large","message":"request body too large"}}`

func TestRejectionAfterUnknownOutcomeAttemptIsUncertain(t *testing.T) {
	var calls atomic.Int32
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if calls.Add(1) == 1 {
			dropConnection(w)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusRequestEntityTooLarge)
		_, _ = w.Write([]byte(tooLargeBody))
	}))
	defer ts.Close()

	c, _ := New(ts.URL)
	fastDelays(c)

	_, err := c.Visits(context.Background(), VisitBatch{BatchSeq: 7, Records: []VisitRecord{{DestHost: "a.example"}}})
	var uncertain *UncertainError
	if !errors.As(err, &uncertain) {
		t.Fatalf("a 413 after a lost ACK must be reported as uncertain, got %v", err)
	}
	var apiErr *APIError
	if !errors.As(err, &apiErr) || apiErr.Status != http.StatusRequestEntityTooLarge || apiErr.Code != "payload_too_large" {
		t.Fatalf("the wrapped rejection must stay reachable, got %v", err)
	}
	if Retryable(err) {
		t.Fatal("an uncertain rejection is final for the client; it must not be retried blindly")
	}
	if calls.Load() != 2 {
		t.Fatalf("expected the one internal retry only, got %d attempts", calls.Load())
	}
}

func TestRejectionOnFirstAttemptIsCertain(t *testing.T) {
	var calls atomic.Int32
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusUnprocessableEntity)
		_, _ = w.Write([]byte(`{"error":{"code":"validation","message":"records[0] user is not authorized on this node"}}`))
	}))
	defer ts.Close()

	c, _ := New(ts.URL)
	fastDelays(c)

	_, err := c.Visits(context.Background(), VisitBatch{BatchSeq: 7})
	var uncertain *UncertainError
	if errors.As(err, &uncertain) {
		t.Fatalf("a 4xx on the first attempt is a certain rejection, got %v", err)
	}
	var apiErr *APIError
	if !errors.As(err, &apiErr) || apiErr.Status != http.StatusUnprocessableEntity {
		t.Fatalf("expected the plain APIError, got %v", err)
	}
	if calls.Load() != 1 {
		t.Fatalf("a first-attempt 4xx must not be retried, got %d attempts", calls.Load())
	}
}

func TestServerIDTravelsWithTheHeartbeat(t *testing.T) {
	var got float64
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		got, _ = body["server_id"].(float64)
		_, _ = w.Write([]byte(`{"ok":true,"server_id":3}`))
	}))
	defer ts.Close()

	c, _ := New(ts.URL)
	if _, err := c.Heartbeat(context.Background(), HeartbeatRequest{Version: "0.1.0", ServerID: 3}); err != nil {
		t.Fatal(err)
	}
	if got != 3 {
		t.Fatalf("heartbeat must carry the configured server_id, got %v", got)
	}
}

func TestBackoffDelayGrowth(t *testing.T) {
	c, _ := New("https://panel.example.com")
	c.randomize = func(int) int { return 0 }

	cases := []struct {
		failed int
		want   time.Duration
	}{
		{1, 500 * time.Millisecond},
		{2, time.Second},
		{3, 2 * time.Second},
		{4, 4 * time.Second},
		{10, 8 * time.Second},
	}
	for _, tc := range cases {
		if got := c.backoffDelay(tc.failed); got != tc.want {
			t.Fatalf("failed attempts %d: got %s, want %s", tc.failed, got, tc.want)
		}
	}
}

func TestNewRejectsInvalidBaseURL(t *testing.T) {
	if _, err := New(""); err == nil {
		t.Fatal("expected error for empty base URL")
	}
	if _, err := New("not a url://x y"); err == nil {
		t.Fatal("expected error for invalid base URL")
	}
}

func TestDetectionPendingAndResults(t *testing.T) {
	var mu sync.Mutex
	var pendingAuth, resultsAuth string
	var pendingMethod, resultsMethod string
	var gotReq DetectionResultRequest
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/agent/detections/pending":
			mu.Lock()
			pendingAuth = r.Header.Get("Authorization")
			pendingMethod = r.Method
			mu.Unlock()
			_ = json.NewEncoder(w).Encode(DetectionPendingResponse{
				Epoch: 7,
				Runs: []DetectionRunOffer{
					{ID: 42, Type: "ip", Params: json.RawMessage(`{"source":"ip.net.coffee"}`)},
					{ID: 43, Type: "ip"},
				},
			})
		case "/api/agent/detection-results":
			mu.Lock()
			resultsAuth = r.Header.Get("Authorization")
			resultsMethod = r.Method
			_ = json.NewDecoder(r.Body).Decode(&gotReq)
			mu.Unlock()
			_ = json.NewEncoder(w).Encode(DetectionResultAck{Accepted: true, RunState: "completed"})
		default:
			http.NotFound(w, r)
		}
	}))
	defer ts.Close()

	c, err := New(ts.URL)
	if err != nil {
		t.Fatalf("new client: %v", err)
	}
	fastDelays(c)
	c.SetKey("agent-key")

	pending, err := c.DetectionPending(context.Background())
	if err != nil {
		t.Fatalf("pending: %v", err)
	}
	if pending.Epoch != 7 || len(pending.Runs) != 2 {
		t.Fatalf("unexpected pending response %+v", pending)
	}
	if pending.Runs[0].ID != 42 || pending.Runs[0].Type != "ip" || string(pending.Runs[0].Params) != `{"source":"ip.net.coffee"}` {
		t.Fatalf("unexpected run offer %+v", pending.Runs[0])
	}
	if len(pending.Runs[1].Params) != 0 {
		t.Fatalf("params must stay absent when omitted, got %s", pending.Runs[1].Params)
	}

	started := time.Now().UTC().Add(-5 * time.Second)
	ipItem, err := json.Marshal(IPResultItem{
		Source: "ip.net.coffee", IPVersion: "v4", IP: "203.0.113.7", ASN: "AS4837",
		Country: "CN", City: "Shanghai", IPType: "isp", Native: "native",
		Latitude: 31.22, Longitude: 121.45,
	})
	if err != nil {
		t.Fatalf("marshal ip item: %v", err)
	}
	ack, err := c.DetectionResults(context.Background(), DetectionResultRequest{
		RunID:      42,
		Type:       "ip",
		OK:         true,
		StartedAt:  started,
		FinishedAt: time.Now().UTC(),
		Results:    []DetectionItem{ipItem},
	})
	if err != nil {
		t.Fatalf("results: %v", err)
	}
	if !ack.Accepted || ack.RunState != "completed" {
		t.Fatalf("unexpected ack %+v", ack)
	}

	mu.Lock()
	defer mu.Unlock()
	if pendingMethod != http.MethodGet || resultsMethod != http.MethodPost {
		t.Fatalf("unexpected methods %s/%s", pendingMethod, resultsMethod)
	}
	if pendingAuth != "Bearer agent-key" || resultsAuth != "Bearer agent-key" {
		t.Fatalf("detection endpoints must send the agent bearer key, got %q %q", pendingAuth, resultsAuth)
	}
	if gotReq.RunID != 42 || gotReq.Type != "ip" || !gotReq.OK || len(gotReq.Results) != 1 {
		t.Fatalf("unexpected result request %+v", gotReq)
	}
	var gotItem IPResultItem
	if err := json.Unmarshal(gotReq.Results[0], &gotItem); err != nil {
		t.Fatalf("decode result item: %v", err)
	}
	if gotItem.Native != "native" || gotItem.Longitude != 121.45 {
		t.Fatalf("result item round-trip lost fields: %+v", gotItem)
	}
	if _, err := time.Parse(time.RFC3339, started.Format(time.RFC3339)); err != nil {
		t.Fatalf("timestamps must serialize as RFC3339: %v", err)
	}
}

func TestHeartbeatDecodesDetectionEpoch(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"ok":true,"server_id":1,"server_revision":2,"heartbeat_interval_seconds":30,"traffic_seq":0,"device_seq":0,"visit_seq":0,"detection_epoch":9}`))
	}))
	defer ts.Close()

	c, _ := New(ts.URL)
	fastDelays(c)
	resp, err := c.Heartbeat(context.Background(), HeartbeatRequest{Version: "0.1.0", CPUPercent: 1, MemoryPercent: 2, DiskPercent: 3, UptimeSeconds: 4})
	if err != nil {
		t.Fatalf("heartbeat: %v", err)
	}
	if resp.DetectionEpoch != 9 {
		t.Fatalf("detection_epoch = %d, want 9", resp.DetectionEpoch)
	}
}
