package agentruntime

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

	"vps-node/internal/agentclient"
	"vps-node/internal/agentstate"
	"vps-node/internal/config"
)

type stubDetector struct {
	typ   string
	items []agentclient.DetectionItem
	err   error
	delay time.Duration
}

func (d *stubDetector) Type() string { return d.typ }

func (d *stubDetector) Run(ctx context.Context, params json.RawMessage) ([]agentclient.DetectionItem, error) {
	if d.delay > 0 {
		time.Sleep(d.delay)
	}
	if d.err != nil {
		return nil, d.err
	}
	return d.items, nil
}

func ipItems(t *testing.T, items ...agentclient.IPResultItem) []agentclient.DetectionItem {
	t.Helper()
	out := make([]agentclient.DetectionItem, 0, len(items))
	for _, item := range items {
		buf, err := json.Marshal(item)
		if err != nil {
			t.Fatalf("marshal ip item: %v", err)
		}
		out = append(out, buf)
	}
	return out
}

func decodeIPItems(t *testing.T, raw []agentclient.DetectionItem) []agentclient.IPResultItem {
	t.Helper()
	out := make([]agentclient.IPResultItem, 0, len(raw))
	for _, item := range raw {
		var decoded agentclient.IPResultItem
		if err := json.Unmarshal(item, &decoded); err != nil {
			t.Fatalf("decode ip item %s: %v", item, err)
		}
		out = append(out, decoded)
	}
	return out
}

func waitFor(t *testing.T, timeout time.Duration, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("condition not met before timeout")
}

func newDetectionLoop(t *testing.T, srvURL string, state *agentstate.State, reg *DetectorRegistry) *Loop {
	t.Helper()
	client, err := agentclient.New(srvURL)
	if err != nil {
		t.Fatalf("client: %v", err)
	}
	return NewLoop(LoopOptions{
		Config:     &config.Agent{AgentKey: "k", ServerID: 1},
		Client:     client,
		State:      state,
		Detections: reg,
		Logger:     discardLogger(),
	})
}

func TestDetectorRegistry(t *testing.T) {
	reg := NewDetectorRegistry()
	if got := reg.Types(); len(got) != 0 {
		t.Fatalf("new registry must be empty, got %v", got)
	}

	first := &stubDetector{typ: "ip"}
	second := &stubDetector{typ: "back_route"}
	reg.Register(first)
	reg.Register(second)
	replacement := &stubDetector{typ: "ip"} // same type replaces
	reg.Register(replacement)

	got, ok := reg.Get("ip")
	if !ok || got != Detector(replacement) {
		t.Fatalf("register must map by detector type, got %+v ok=%v", got, ok)
	}
	if _, ok := reg.Get("unlock"); ok {
		t.Fatal("unregistered type must miss")
	}
	types := reg.Types()
	if len(types) != 2 || types[0] != "back_route" || types[1] != "ip" {
		t.Fatalf("types must be sorted, got %v", types)
	}
}

func detectionPanel(t *testing.T, pending agentclient.DetectionPendingResponse, reports *[]agentclient.DetectionResultRequest, mu *sync.Mutex, failResults *atomic.Bool) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/agent/detections/pending":
			_ = json.NewEncoder(w).Encode(pending)
		case "/api/agent/detection-results":
			var req agentclient.DetectionResultRequest
			_ = json.NewDecoder(r.Body).Decode(&req)
			if failResults != nil && failResults.Load() {
				w.WriteHeader(http.StatusInternalServerError)
				_, _ = w.Write([]byte(`{"error":{"code":"internal","message":"boom"}}`))
				return
			}
			if mu != nil {
				mu.Lock()
				*reports = append(*reports, req)
				mu.Unlock()
			}
			_ = json.NewEncoder(w).Encode(agentclient.DetectionResultAck{Accepted: true, RunState: "completed"})
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	return srv
}

func TestDetectPassRunsPendingAndAdvancesEpoch(t *testing.T) {
	var mu sync.Mutex
	var reports []agentclient.DetectionResultRequest
	pending := agentclient.DetectionPendingResponse{
		Epoch: 7,
		Runs: []agentclient.DetectionRunOffer{
			{ID: 42, Type: "ip", Params: json.RawMessage(`{"source":"ip.net.coffee"}`)},
		},
	}
	srv := detectionPanel(t, pending, &reports, &mu, nil)

	reg := NewDetectorRegistry()
	reg.Register(&stubDetector{typ: "ip", items: ipItems(t, agentclient.IPResultItem{
		Source: IPSourceNetCoffee, IPVersion: "v4", IP: "203.0.113.7", ASN: "AS4837", Country: "CN", IPType: "isp", Native: "native",
	})})
	state := &agentstate.State{}
	loop := newDetectionLoop(t, srv.URL, state, reg)
	ctx := context.Background()

	loop.detectPass(ctx)
	if len(reports) != 0 {
		t.Fatalf("detectPass without an observed epoch must do nothing, got %d reports", len(reports))
	}

	loop.observeDetectionEpoch(7)
	loop.detectPass(ctx)

	mu.Lock()
	defer mu.Unlock()
	if len(reports) != 1 {
		t.Fatalf("expected one report, got %d", len(reports))
	}
	req := reports[0]
	if req.RunID != 42 || req.Type != "ip" || !req.OK || len(req.Results) != 1 {
		t.Fatalf("unexpected report %+v", req)
	}
	items := decodeIPItems(t, req.Results)
	if items[0].IP != "203.0.113.7" {
		t.Fatalf("detector items must be forwarded: %+v", items[0])
	}
	if req.StartedAt.IsZero() || req.FinishedAt.IsZero() || req.FinishedAt.Before(req.StartedAt) {
		t.Fatalf("report must carry a sane time window: %+v", req)
	}
	if state.AppliedDetectionEpoch != 7 {
		t.Fatalf("applied epoch = %d, want 7", state.AppliedDetectionEpoch)
	}

	loop.detectPass(ctx)
	if len(reports) != 1 {
		t.Fatalf("unchanged epoch must not refetch, got %d reports", len(reports))
	}
}

func TestDetectPassUnknownTypeReportedAsFailure(t *testing.T) {
	var mu sync.Mutex
	var reports []agentclient.DetectionResultRequest
	srv := detectionPanel(t, agentclient.DetectionPendingResponse{
		Epoch: 3,
		Runs:  []agentclient.DetectionRunOffer{{ID: 9, Type: "mystery"}},
	}, &reports, &mu, nil)

	reg := NewDetectorRegistry()
	reg.Register(&stubDetector{typ: "ip"})
	state := &agentstate.State{}
	loop := newDetectionLoop(t, srv.URL, state, reg)
	ctx := context.Background()

	loop.observeDetectionEpoch(3)
	loop.detectPass(ctx)

	mu.Lock()
	defer mu.Unlock()
	if len(reports) != 1 {
		t.Fatalf("unknown type must still be reported once, got %d reports", len(reports))
	}
	if reports[0].OK || len(reports[0].Results) != 0 {
		t.Fatalf("unknown type must fail without results: %+v", reports[0])
	}
	if !strings.Contains(reports[0].Error, "unknown detection type") {
		t.Fatalf("error must name the problem, got %q", reports[0].Error)
	}
	if state.AppliedDetectionEpoch != 3 {
		t.Fatalf("consumed run must advance the epoch, got %d", state.AppliedDetectionEpoch)
	}
}

func TestDetectPassDetectorErrorReportedAsFailure(t *testing.T) {
	var mu sync.Mutex
	var reports []agentclient.DetectionResultRequest
	srv := detectionPanel(t, agentclient.DetectionPendingResponse{
		Epoch: 2,
		Runs:  []agentclient.DetectionRunOffer{{ID: 5, Type: "ip"}},
	}, &reports, &mu, nil)

	reg := NewDetectorRegistry()
	reg.Register(&stubDetector{typ: "ip", err: errors.New("source down")})
	state := &agentstate.State{}
	loop := newDetectionLoop(t, srv.URL, state, reg)
	ctx := context.Background()

	loop.observeDetectionEpoch(2)
	loop.detectPass(ctx)

	mu.Lock()
	defer mu.Unlock()
	if len(reports) != 1 || reports[0].OK {
		t.Fatalf("detector failure must be reported as failed: %+v", reports)
	}
	if !strings.Contains(reports[0].Error, "source down") || len(reports[0].Results) != 0 {
		t.Fatalf("error must be forwarded without snapshots: %+v", reports[0])
	}
	if state.AppliedDetectionEpoch != 2 {
		t.Fatalf("failed run is still consumed, applied epoch = %d", state.AppliedDetectionEpoch)
	}
}

func TestDetectPassDetectorPanicIsContained(t *testing.T) {
	var mu sync.Mutex
	var reports []agentclient.DetectionResultRequest
	srv := detectionPanel(t, agentclient.DetectionPendingResponse{
		Epoch: 4,
		Runs:  []agentclient.DetectionRunOffer{{ID: 6, Type: "ip"}},
	}, &reports, &mu, nil)

	reg := NewDetectorRegistry()
	reg.Register(panicDetector{})
	state := &agentstate.State{}
	loop := newDetectionLoop(t, srv.URL, state, reg)
	ctx := context.Background()

	loop.observeDetectionEpoch(4)
	loop.detectPass(ctx)

	mu.Lock()
	defer mu.Unlock()
	if len(reports) != 1 || reports[0].OK || !strings.Contains(reports[0].Error, "panicked") {
		t.Fatalf("panic must be reported as a failed run, got %+v", reports)
	}
	if state.AppliedDetectionEpoch != 4 {
		t.Fatalf("applied epoch = %d, want 4", state.AppliedDetectionEpoch)
	}
}

type panicDetector struct{}

func (panicDetector) Type() string { return "ip" }

func (panicDetector) Run(ctx context.Context, params json.RawMessage) ([]agentclient.DetectionItem, error) {
	panic("boom")
}

func TestDetectPassRetryableReportFailureKeepsEpoch(t *testing.T) {
	var mu sync.Mutex
	var reports []agentclient.DetectionResultRequest
	failResults := &atomic.Bool{}
	failResults.Store(true)
	srv := detectionPanel(t, agentclient.DetectionPendingResponse{
		Epoch: 8,
		Runs:  []agentclient.DetectionRunOffer{{ID: 3, Type: "ip"}},
	}, &reports, &mu, failResults)

	reg := NewDetectorRegistry()
	reg.Register(&stubDetector{typ: "ip", items: ipItems(t, agentclient.IPResultItem{Source: "s", IP: "1.2.3.4"})})
	state := &agentstate.State{}
	loop := newDetectionLoop(t, srv.URL, state, reg)
	ctx := context.Background()

	loop.observeDetectionEpoch(8)
	loop.detectPass(ctx)
	if state.AppliedDetectionEpoch != 0 {
		t.Fatalf("retryable report failure must keep the run pending, applied epoch = %d", state.AppliedDetectionEpoch)
	}

	failResults.Store(false)
	loop.detectPass(ctx)
	if state.AppliedDetectionEpoch != 8 {
		t.Fatalf("epoch must advance once the report succeeds, got %d", state.AppliedDetectionEpoch)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(reports) != 1 {
		t.Fatalf("expected one accepted report, got %d", len(reports))
	}
}

func TestNilRegistryDisablesDetections(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"ok": true, "server_id": 1, "server_revision": 1, "heartbeat_interval_seconds": 30,
			"detection_epoch": 9,
		})
	}))
	t.Cleanup(srv.Close)

	client, err := agentclient.New(srv.URL)
	if err != nil {
		t.Fatalf("client: %v", err)
	}
	state := &agentstate.State{}
	loop := NewLoop(LoopOptions{
		Config:  &config.Agent{AgentKey: "k", ServerID: 1},
		Client:  client,
		State:   state,
		Kernel:  &stubKernel{},
		Metrics: stubMetrics{},
		Logger:  discardLogger(),
	})
	if err := loop.EnsureIdentity(context.Background()); err != nil {
		t.Fatalf("identity: %v", err)
	}

	if _, err := loop.heartbeatPass(context.Background(), func() {}); err != nil {
		t.Fatalf("heartbeat: %v", err)
	}
	loop.detectPass(context.Background())

	if hits.Load() != 1 {
		t.Fatalf("only the heartbeat must be sent, got %d requests", hits.Load())
	}
	if state.AppliedDetectionEpoch != 0 {
		t.Fatalf("nil registry must not track detection epochs, got %d", state.AppliedDetectionEpoch)
	}
}

func TestHeartbeatNudgesDetectionWorker(t *testing.T) {
	var mu sync.Mutex
	var reports []agentclient.DetectionResultRequest
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/agent/heartbeat":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"ok": true, "server_id": 1, "server_revision": 1, "heartbeat_interval_seconds": 30,
				"detection_epoch": 3,
			})
		case "/api/agent/detections/pending":
			_ = json.NewEncoder(w).Encode(agentclient.DetectionPendingResponse{
				Epoch: 3,
				Runs:  []agentclient.DetectionRunOffer{{ID: 11, Type: "ip"}},
			})
		case "/api/agent/detection-results":
			var req agentclient.DetectionResultRequest
			_ = json.NewDecoder(r.Body).Decode(&req)
			mu.Lock()
			reports = append(reports, req)
			mu.Unlock()
			_ = json.NewEncoder(w).Encode(agentclient.DetectionResultAck{Accepted: true, RunState: "completed"})
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)

	client, err := agentclient.New(srv.URL)
	if err != nil {
		t.Fatalf("client: %v", err)
	}
	reg := NewDetectorRegistry()
	reg.Register(&stubDetector{typ: "ip", items: ipItems(t, agentclient.IPResultItem{Source: "s", IP: "9.9.9.9"})})
	state := &agentstate.State{}
	loop := NewLoop(LoopOptions{
		Config:     &config.Agent{AgentKey: "k", ServerID: 1},
		Client:     client,
		State:      state,
		Kernel:     &stubKernel{},
		Metrics:    stubMetrics{},
		Detections: reg,
		Logger:     discardLogger(),
	})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	if err := loop.EnsureIdentity(ctx); err != nil {
		t.Fatalf("identity: %v", err)
	}
	loop.startDetectionWorker(ctx, nil)

	if _, err := loop.heartbeatPass(ctx, func() {}); err != nil {
		t.Fatalf("heartbeat: %v", err)
	}

	waitFor(t, 3*time.Second, func() bool {
		loop.mu.Lock()
		defer loop.mu.Unlock()
		return state.AppliedDetectionEpoch == 3
	})
	mu.Lock()
	defer mu.Unlock()
	if len(reports) != 1 || reports[0].RunID != 11 || !reports[0].OK {
		t.Fatalf("worker must process the nudged run, got %+v", reports)
	}
}

type blockingDetector struct {
	entered   chan struct{}
	release   chan struct{}
	active    atomic.Int32
	maxActive atomic.Int32
}

func (d *blockingDetector) Type() string { return "ip" }

func (d *blockingDetector) Run(ctx context.Context, params json.RawMessage) ([]agentclient.DetectionItem, error) {
	cur := d.active.Add(1)
	for {
		old := d.maxActive.Load()
		if cur <= old || d.maxActive.CompareAndSwap(old, cur) {
			break
		}
	}
	d.entered <- struct{}{}
	<-d.release
	d.active.Add(-1)
	return []agentclient.DetectionItem{json.RawMessage(`{"source":"s"}`)}, nil
}

func TestExecuteDetectionRunsCapsConcurrency(t *testing.T) {
	det := &blockingDetector{
		entered: make(chan struct{}, 8),
		release: make(chan struct{}),
	}
	reg := NewDetectorRegistry()
	reg.Register(det)

	var mu sync.Mutex
	var reports []agentclient.DetectionResultRequest
	srv := detectionPanel(t, agentclient.DetectionPendingResponse{}, &reports, &mu, nil)
	loop := newDetectionLoop(t, srv.URL, &agentstate.State{}, reg)

	runs := make([]agentclient.DetectionRunOffer, 4)
	for i := range runs {
		runs[i] = agentclient.DetectionRunOffer{ID: int64(i + 1), Type: "ip"}
	}

	done := make(chan bool, 1)
	go func() {
		done <- loop.executeDetectionRuns(context.Background(), runs)
	}()

	<-det.entered
	<-det.entered
	if got := det.maxActive.Load(); got != 2 {
		t.Fatalf("concurrency must be capped at 2, got %d", got)
	}

	select {
	case <-det.entered:
		t.Fatal("more than 2 detectors must not start while slots are held")
	case <-time.After(50 * time.Millisecond):
	}

	close(det.release)
	if consumed := <-done; !consumed {
		t.Fatal("all runs must be consumed")
	}
	if got := det.maxActive.Load(); got != 2 {
		t.Fatalf("concurrency must never exceed 2, got %d", got)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(reports) != 4 {
		t.Fatalf("expected 4 reports, got %d", len(reports))
	}
}

type generationPanel struct {
	mu         sync.Mutex
	generation string
	epoch      int64
	pending    agentclient.DetectionPendingResponse
	reports    []agentclient.DetectionResultRequest
}

func newGenerationPanel(t *testing.T, panel *generationPanel) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/agent/heartbeat":
			panel.mu.Lock()
			body := map[string]any{
				"ok": true, "server_id": 1, "server_revision": 1,
				"heartbeat_interval_seconds": 30,
				"detection_epoch":            panel.epoch,
			}
			if panel.generation != "" {
				body["generation"] = panel.generation
			}
			panel.mu.Unlock()
			_ = json.NewEncoder(w).Encode(body)
		case "/api/agent/detections/pending":
			panel.mu.Lock()
			pending := panel.pending
			panel.mu.Unlock()
			_ = json.NewEncoder(w).Encode(pending)
		case "/api/agent/detection-results":
			var req agentclient.DetectionResultRequest
			_ = json.NewDecoder(r.Body).Decode(&req)
			panel.mu.Lock()
			panel.reports = append(panel.reports, req)
			panel.mu.Unlock()
			_ = json.NewEncoder(w).Encode(agentclient.DetectionResultAck{Accepted: true, RunState: "completed"})
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	return srv
}

func (p *generationPanel) set(generation string, epoch int64, pending agentclient.DetectionPendingResponse) {
	p.mu.Lock()
	p.generation = generation
	p.epoch = epoch
	p.pending = pending
	p.mu.Unlock()
}

func (p *generationPanel) reportedRunIDs() []int64 {
	p.mu.Lock()
	defer p.mu.Unlock()
	ids := make([]int64, 0, len(p.reports))
	for _, req := range p.reports {
		ids = append(ids, req.RunID)
	}
	return ids
}

func TestDetectPassIsolatesProgressByHeartbeatGeneration(t *testing.T) {
	panel := &generationPanel{}
	panel.set("gen-old", 10, agentclient.DetectionPendingResponse{
		Epoch: 10,
		Runs:  []agentclient.DetectionRunOffer{{ID: 1, Type: "ip"}},
	})
	srv := newGenerationPanel(t, panel)
	reg := NewDetectorRegistry()
	reg.Register(&stubDetector{typ: "ip", items: ipItems(t, agentclient.IPResultItem{Source: "s", IP: "1.1.1.1"})})
	state := &agentstate.State{}
	loop := newDetectionLoop(t, srv.URL, state, reg)
	ctx := context.Background()

	if _, err := loop.heartbeatPass(ctx, func() {}); err != nil {
		t.Fatalf("heartbeat: %v", err)
	}
	loop.detectPass(ctx)
	if state.AppliedDetectionEpoch != 10 || state.AppliedDetectionGeneration != "gen-old" {
		t.Fatalf("old generation progress = %d/%q, want 10/gen-old", state.AppliedDetectionEpoch, state.AppliedDetectionGeneration)
	}

	// Restoring an old backup changes generation and moves detection_epoch
	// backwards; the new generation must start its own progress.
	panel.set("gen-restored", 3, agentclient.DetectionPendingResponse{Epoch: 3})
	if _, err := loop.heartbeatPass(ctx, func() {}); err != nil {
		t.Fatalf("heartbeat after restore: %v", err)
	}
	loop.detectPass(ctx)
	if state.AppliedDetectionEpoch != 3 || state.AppliedDetectionGeneration != "gen-restored" {
		t.Fatalf("restored generation progress = %d/%q, want 3/gen-restored", state.AppliedDetectionEpoch, state.AppliedDetectionGeneration)
	}

	panel.set("gen-restored", 4, agentclient.DetectionPendingResponse{
		Epoch: 4,
		Runs:  []agentclient.DetectionRunOffer{{ID: 2, Type: "ip"}},
	})
	if _, err := loop.heartbeatPass(ctx, func() {}); err != nil {
		t.Fatalf("heartbeat for new task: %v", err)
	}
	loop.detectPass(ctx)
	if state.AppliedDetectionEpoch != 4 {
		t.Fatalf("new generation epoch 4 must be processed, applied epoch = %d", state.AppliedDetectionEpoch)
	}
	ids := panel.reportedRunIDs()
	if len(ids) != 2 || ids[0] != 1 || ids[1] != 2 {
		t.Fatalf("reported runs = %v, want [1 2]", ids)
	}
}

func TestDetectPassOldGenerationResultDoesNotAdvanceNewGeneration(t *testing.T) {
	panel := &generationPanel{}
	panel.set("gen-old", 10, agentclient.DetectionPendingResponse{
		Epoch: 10,
		Runs:  []agentclient.DetectionRunOffer{{ID: 11, Type: "ip"}},
	})
	srv := newGenerationPanel(t, panel)
	det := &blockingDetector{
		entered: make(chan struct{}, 4),
		release: make(chan struct{}),
	}
	reg := NewDetectorRegistry()
	reg.Register(det)
	state := &agentstate.State{}
	loop := newDetectionLoop(t, srv.URL, state, reg)
	ctx := context.Background()

	if _, err := loop.heartbeatPass(ctx, func() {}); err != nil {
		t.Fatalf("heartbeat: %v", err)
	}
	finished := make(chan struct{})
	go func() {
		loop.detectPass(ctx)
		close(finished)
	}()
	<-det.entered

	// The panel is restored while the old generation's detector is still
	// running. Its eventual result must not advance the restored generation.
	panel.set("gen-new", 3, agentclient.DetectionPendingResponse{Epoch: 3})
	if _, err := loop.heartbeatPass(ctx, func() {}); err != nil {
		t.Fatalf("heartbeat after restore: %v", err)
	}
	close(det.release)
	<-finished

	if state.AppliedDetectionEpoch == 10 {
		t.Fatal("old generation detection result advanced restored generation progress")
	}
	if state.AppliedDetectionEpoch != 0 || state.AppliedDetectionGeneration != "gen-new" {
		t.Fatalf("restored progress = %d/%q, want 0/gen-new", state.AppliedDetectionEpoch, state.AppliedDetectionGeneration)
	}

	panel.set("gen-new", 4, agentclient.DetectionPendingResponse{
		Epoch: 4,
		Runs:  []agentclient.DetectionRunOffer{{ID: 12, Type: "ip"}},
	})
	if _, err := loop.heartbeatPass(ctx, func() {}); err != nil {
		t.Fatalf("heartbeat for new task: %v", err)
	}
	loop.detectPass(ctx)
	if state.AppliedDetectionEpoch != 4 {
		t.Fatalf("new generation epoch 4 must be processed, applied epoch = %d", state.AppliedDetectionEpoch)
	}
	ids := panel.reportedRunIDs()
	found := false
	for _, id := range ids {
		if id == 12 {
			found = true
		}
	}
	if !found {
		t.Fatalf("new generation run 12 was not reported, got %v", ids)
	}
}

func TestDetectPassLegacyPanelWithoutGeneration(t *testing.T) {
	panel := &generationPanel{}
	panel.set("", 5, agentclient.DetectionPendingResponse{
		Epoch: 5,
		Runs:  []agentclient.DetectionRunOffer{{ID: 21, Type: "ip"}},
	})
	srv := newGenerationPanel(t, panel)
	reg := NewDetectorRegistry()
	reg.Register(&stubDetector{typ: "ip", items: ipItems(t, agentclient.IPResultItem{Source: "s", IP: "2.2.2.2"})})
	state := &agentstate.State{}
	loop := newDetectionLoop(t, srv.URL, state, reg)
	ctx := context.Background()

	if _, err := loop.heartbeatPass(ctx, func() {}); err != nil {
		t.Fatalf("heartbeat: %v", err)
	}
	loop.detectPass(ctx)
	if state.AppliedDetectionEpoch != 5 || state.AppliedDetectionGeneration != "" {
		t.Fatalf("legacy progress = %d/%q, want 5/empty", state.AppliedDetectionEpoch, state.AppliedDetectionGeneration)
	}
	if ids := panel.reportedRunIDs(); len(ids) != 1 || ids[0] != 21 {
		t.Fatalf("legacy reported runs = %v, want [21]", ids)
	}
}
