package agentruntime

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
	"unicode/utf8"

	"vps-node/internal/agentclient"
	"vps-node/internal/agentstate"
	"vps-node/internal/config"
	kernelsingbox "vps-node/internal/kernel/singbox"
)

type stubKernel struct {
	mu        sync.Mutex
	starts    [][]byte
	users     [][]kernelsingbox.UserRef
	failTimes int
	snapshot  kernelsingbox.Snapshot
	visits    []kernelsingbox.Visit
	stopped   bool
	// trackersBusy simulates retired trackers still holding live connections;
	// zero value means idle.
	trackersBusy bool
	// stoppedAtDrain records whether the kernel had been stopped when the
	// most recent DrainVisits ran; shutdownFlush must drain after Stop so
	// close-time records buffered by Stop are captured.
	stoppedAtDrain bool
}

func (k *stubKernel) Start(configJSON []byte, users []kernelsingbox.UserRef) error {
	k.mu.Lock()
	defer k.mu.Unlock()
	if k.failTimes > 0 {
		k.failTimes--
		return errors.New("stub start failure")
	}
	k.starts = append(k.starts, append([]byte(nil), configJSON...))
	k.users = append(k.users, users)
	return nil
}

func (k *stubKernel) Stop() error {
	k.mu.Lock()
	defer k.mu.Unlock()
	k.stopped = true
	return nil
}

func (k *stubKernel) Snapshot() kernelsingbox.Snapshot {
	k.mu.Lock()
	defer k.mu.Unlock()
	if k.snapshot.Traffic == nil {
		return kernelsingbox.Snapshot{Traffic: map[kernelsingbox.Pair]kernelsingbox.Traffic{}}
	}
	return k.snapshot
}

func (k *stubKernel) setSnapshot(snap kernelsingbox.Snapshot) {
	k.mu.Lock()
	k.snapshot = snap
	k.mu.Unlock()
}

func (k *stubKernel) TrackersIdle() bool {
	k.mu.Lock()
	defer k.mu.Unlock()
	return !k.trackersBusy
}

func (k *stubKernel) setTrackersBusy(busy bool) {
	k.mu.Lock()
	k.trackersBusy = busy
	k.mu.Unlock()
}

func (k *stubKernel) DrainVisits() []kernelsingbox.Visit {
	k.mu.Lock()
	defer k.mu.Unlock()
	k.stoppedAtDrain = k.stopped
	visits := k.visits
	k.visits = nil
	return visits
}

func (k *stubKernel) wasStoppedAtDrain() bool {
	k.mu.Lock()
	defer k.mu.Unlock()
	return k.stoppedAtDrain
}

func (k *stubKernel) setVisits(visits []kernelsingbox.Visit) {
	k.mu.Lock()
	k.visits = visits
	k.mu.Unlock()
}

func (k *stubKernel) startCount() int {
	k.mu.Lock()
	defer k.mu.Unlock()
	return len(k.starts)
}

func newTestLoop(t *testing.T, client *agentclient.Client, kernel Kernel, state *agentstate.State) *Loop {
	t.Helper()
	if state == nil {
		state = &agentstate.State{}
	}
	return NewLoop(LoopOptions{
		Config: &config.Agent{Collection: config.Collection{Traffic: true}},
		Client: client,
		State:  state,
		Kernel: kernel,
		Logger: slog.New(slog.NewTextHandler(io.Discard, nil)),
	})
}

func TestDisableStopsKernelAndResumesWithFullConfig(t *testing.T) {
	var disabled, stopped bool
	var status int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/agent/heartbeat" {
			var hb agentclient.HeartbeatRequest
			if err := json.NewDecoder(r.Body).Decode(&hb); err != nil {
				t.Error(err)
			}
			stopped = hb.Stopped && hb.AppliedRevision == nil && hb.LastSyncError == ""
			_ = json.NewEncoder(w).Encode(agentclient.HeartbeatResponse{OK: true, ServerRevision: 5, Disabled: disabled})
			return
		}
		if disabled {
			w.WriteHeader(http.StatusForbidden)
			_, _ = io.WriteString(w, `{"error":{"code":"forbidden","message":"disabled"}}`)
			return
		}
		if status != 0 {
			w.WriteHeader(status)
			return
		}
		if r.URL.Query().Has("version") {
			t.Error("expected a full configuration poll")
		}
		_, _ = io.WriteString(w, `{"status":"updated","revision":5,"config":{"singbox":{"inbounds":[]}}}`)
	}))
	defer srv.Close()
	client, err := agentclient.New(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	kernel := &stubKernel{}
	loop := newTestLoop(t, client, kernel, nil)
	loop.hops.sync = func(context.Context, int64, agentclient.HopConfig) agentclient.HopStatus {
		return agentclient.HopStatus{}
	}
	loop.syncPass(t.Context())
	status = http.StatusBadRequest
	loop.syncPass(t.Context())
	if kernel.stopped || loop.state.AppliedRevision != 5 {
		t.Fatal("ordinary poll failure stopped the running proxy")
	}
	disabled = true
	loop.syncPass(t.Context())
	loop.syncPass(t.Context())
	if _, err := loop.heartbeatPass(t.Context(), nil); err != nil || !stopped || !kernel.stopped {
		t.Fatalf("missing stop acknowledgement: %+v, %v", loop.state, err)
	}
	disabled, status = false, 0
	syncRequested := false
	if _, err := loop.heartbeatPass(t.Context(), func() { syncRequested = true }); err != nil || !syncRequested {
		t.Fatalf("missing resume signal: %v", err)
	}
	loop.syncPass(t.Context())
	if loop.stopped || kernel.startCount() != 2 || loop.state.AppliedRevision != 5 || loop.forceApply {
		t.Fatalf("resume failed: %+v", loop.state)
	}
}

func TestSyncPassForcesApplyOnStartup(t *testing.T) {
	const revision = 5
	var mu sync.Mutex
	var gotVersions []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/agent/config" {
			http.NotFound(w, r)
			return
		}
		version := r.URL.Query().Get("version")
		mu.Lock()
		gotVersions = append(gotVersions, version)
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		if version == strconv.Itoa(revision) {
			if r.URL.Query().Get("generation") != "restored" {
				t.Error("steady-state request omitted the applied restore generation")
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"status": "current", "revision": revision})
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"status":     "updated",
			"revision":   revision,
			"generation": "restored",
			"config":     map[string]any{"singbox": json.RawMessage(`{"inbounds":[]}`)},
		})
	}))
	defer srv.Close()

	client, err := agentclient.New(srv.URL)
	if err != nil {
		t.Fatalf("client: %v", err)
	}
	kernel := &stubKernel{}
	state := &agentstate.State{AppliedRevision: revision}
	loop := newTestLoop(t, client, kernel, state)

	loop.syncPass(context.Background())

	mu.Lock()
	versions := append([]string(nil), gotVersions...)
	mu.Unlock()
	if len(versions) != 1 || versions[0] != "" {
		t.Fatalf("startup sync must request the full config (no version), got %v", versions)
	}
	if kernel.startCount() != 1 {
		t.Fatalf("startup sync must start the kernel once, got %d", kernel.startCount())
	}
	if got := string(kernel.starts[0]); got != `{"inbounds":[]}` {
		t.Fatalf("unexpected applied config: %s", got)
	}
	if state.AppliedRevision != revision {
		t.Fatalf("applied revision = %d, want %d", state.AppliedRevision, revision)
	}

	loop.syncPass(context.Background())

	mu.Lock()
	versions = append([]string(nil), gotVersions...)
	mu.Unlock()
	if len(versions) != 2 || versions[1] != strconv.Itoa(revision) {
		t.Fatalf("steady-state sync must send the applied revision, got %v", versions)
	}
	if kernel.startCount() != 1 {
		t.Fatalf("current revision must not restart the kernel, got %d starts", kernel.startCount())
	}
}

func TestSyncPassRetriesForceUntilApplySucceeds(t *testing.T) {
	const revision = 3
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Query().Get("version") == strconv.Itoa(revision) {
			_ = json.NewEncoder(w).Encode(map[string]any{"status": "current", "revision": revision})
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"status":   "updated",
			"revision": revision,
			"config":   map[string]any{"singbox": json.RawMessage(`{"inbounds":[]}`)},
		})
	}))
	defer srv.Close()

	client, err := agentclient.New(srv.URL)
	if err != nil {
		t.Fatalf("client: %v", err)
	}
	kernel := &stubKernel{failTimes: 1}
	state := &agentstate.State{AppliedRevision: revision}
	loop := newTestLoop(t, client, kernel, state)
	now := time.Date(2026, 12, 13, 12, 0, 0, 0, time.UTC)
	loop.now = func() time.Time { return now }

	loop.syncPass(context.Background())
	if !loop.forceApply {
		t.Fatal("failed startup apply must keep forcing on subsequent syncs")
	}
	if kernel.startCount() != 0 {
		t.Fatalf("expected no successful starts, got %d", kernel.startCount())
	}

	// Within the backoff window, the failing revision must not retry immediately.
	now = now.Add(failedApplyInitialBackoff - time.Second)
	loop.syncPass(context.Background())
	if kernel.startCount() != 0 {
		t.Fatalf("expected backoff to suppress immediate retry, got %d starts", kernel.startCount())
	}

	// Once backoff elapses, forceApply retries and succeeds.
	now = now.Add(2 * time.Second)
	loop.syncPass(context.Background())
	if loop.forceApply {
		t.Fatal("successful apply must clear the force flag")
	}
	if state.AppliedRevision != revision {
		t.Fatalf("applied revision = %d, want %d", state.AppliedRevision, revision)
	}
	if kernel.startCount() != 1 {
		t.Fatalf("expected 1 successful start, got %d", kernel.startCount())
	}
}

func TestTelemetryDeltasAndReplay(t *testing.T) {
	var mu sync.Mutex
	var batches []agentclient.TrafficBatch
	failTraffic := false
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/agent/traffic":
			mu.Lock()
			fail := failTraffic
			mu.Unlock()
			if fail {
				w.WriteHeader(http.StatusInternalServerError)
				_, _ = w.Write([]byte(`{"error":{"code":"internal","message":"boom"}}`))
				return
			}
			var batch agentclient.TrafficBatch
			_ = json.NewDecoder(r.Body).Decode(&batch)
			mu.Lock()
			batches = append(batches, batch)
			mu.Unlock()
			_ = json.NewEncoder(w).Encode(agentclient.TrafficAck{Accepted: true, BatchSeq: batch.BatchSeq, Records: int64(len(batch.Records))})
		case "/api/agent/devices":
			var batch agentclient.DeviceBatch
			_ = json.NewDecoder(r.Body).Decode(&batch)
			_ = json.NewEncoder(w).Encode(agentclient.DeviceAck{Accepted: true, BatchSeq: batch.BatchSeq, Devices: int64(len(batch.Devices))})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	client, err := agentclient.New(srv.URL)
	if err != nil {
		t.Fatalf("client: %v", err)
	}
	kernel := &stubKernel{}
	state := &agentstate.State{}
	loop := newTestLoop(t, client, kernel, state)
	pair := kernelsingbox.Pair{UserID: 1, NodeID: 7}

	kernel.setSnapshot(kernelsingbox.Snapshot{Traffic: map[kernelsingbox.Pair]kernelsingbox.Traffic{
		pair: {Upload: 100, Download: 200},
	}})
	loop.telemetryPass(context.Background())

	mu.Lock()
	if len(batches) != 1 || batches[0].BatchSeq != 1 {
		mu.Unlock()
		t.Fatalf("expected batch seq 1, got %+v", batches)
	}
	if len(batches[0].Records) != 1 || batches[0].Records[0].U != 100 || batches[0].Records[0].D != 200 {
		mu.Unlock()
		t.Fatalf("unexpected first batch records %+v", batches[0].Records)
	}
	mu.Unlock()
	if state.TrafficBatchSeq != 1 {
		t.Fatalf("batch seq not persisted: %d", state.TrafficBatchSeq)
	}

	kernel.setSnapshot(kernelsingbox.Snapshot{Traffic: map[kernelsingbox.Pair]kernelsingbox.Traffic{
		pair: {Upload: 150, Download: 260},
	}})
	loop.telemetryPass(context.Background())
	mu.Lock()
	if len(batches) != 2 || batches[1].BatchSeq != 2 {
		mu.Unlock()
		t.Fatalf("expected batch seq 2, got %+v", batches)
	}
	if batches[1].Records[0].U != 50 || batches[1].Records[0].D != 60 {
		mu.Unlock()
		t.Fatalf("expected deltas 50/60, got %+v", batches[1].Records[0])
	}
	mu.Unlock()

	mu.Lock()
	failTraffic = true
	mu.Unlock()
	kernel.setSnapshot(kernelsingbox.Snapshot{Traffic: map[kernelsingbox.Pair]kernelsingbox.Traffic{
		pair: {Upload: 175, Download: 300},
	}})
	loop.telemetryPass(context.Background())
	if state.TrafficBatchSeq != 2 {
		t.Fatalf("failed report must not advance the batch seq, got %d", state.TrafficBatchSeq)
	}

	mu.Lock()
	failTraffic = false
	mu.Unlock()
	loop.telemetryPass(context.Background())
	mu.Lock()
	last := batches[len(batches)-1]
	mu.Unlock()
	if last.BatchSeq != 3 {
		t.Fatalf("replayed batch must reuse seq 3, got %d", last.BatchSeq)
	}
	if last.Records[0].U != 25 || last.Records[0].D != 40 {
		t.Fatalf("expected replayed deltas 25/40, got %+v", last.Records[0])
	}
}

func TestTelemetryReplayKeepsFrozenBatch(t *testing.T) {
	var mu sync.Mutex
	applied := map[int64][]agentclient.TrafficRecord{}
	var sent []agentclient.TrafficBatch
	failTraffic := false

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/agent/traffic":
			var batch agentclient.TrafficBatch
			_ = json.NewDecoder(r.Body).Decode(&batch)
			mu.Lock()
			defer mu.Unlock()
			sent = append(sent, batch)
			if failTraffic {
				w.WriteHeader(http.StatusInternalServerError)
				_, _ = w.Write([]byte(`{"error":{"code":"internal","message":"boom"}}`))
				return
			}
			if prior, duplicate := applied[batch.BatchSeq]; duplicate {
				_ = json.NewEncoder(w).Encode(agentclient.TrafficAck{Accepted: true, BatchSeq: batch.BatchSeq, Records: int64(len(prior))})
				return
			}
			applied[batch.BatchSeq] = batch.Records
			_ = json.NewEncoder(w).Encode(agentclient.TrafficAck{Accepted: true, BatchSeq: batch.BatchSeq, Records: int64(len(batch.Records))})
		case "/api/agent/devices":
			var batch agentclient.DeviceBatch
			_ = json.NewDecoder(r.Body).Decode(&batch)
			_ = json.NewEncoder(w).Encode(agentclient.DeviceAck{Accepted: true, BatchSeq: batch.BatchSeq, Devices: int64(len(batch.Devices))})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	client, err := agentclient.New(srv.URL)
	if err != nil {
		t.Fatalf("client: %v", err)
	}
	kernel := &stubKernel{}
	state := &agentstate.State{}
	loop := newTestLoop(t, client, kernel, state)
	pair := kernelsingbox.Pair{UserID: 1, NodeID: 7}
	ctx := context.Background()

	kernel.setSnapshot(kernelsingbox.Snapshot{Traffic: map[kernelsingbox.Pair]kernelsingbox.Traffic{pair: {Upload: 100, Download: 200}}})
	loop.telemetryPass(ctx)

	mu.Lock()
	failTraffic = true
	mu.Unlock()
	kernel.setSnapshot(kernelsingbox.Snapshot{Traffic: map[kernelsingbox.Pair]kernelsingbox.Traffic{pair: {Upload: 150, Download: 260}}})
	loop.telemetryPass(ctx)

	kernel.setSnapshot(kernelsingbox.Snapshot{Traffic: map[kernelsingbox.Pair]kernelsingbox.Traffic{pair: {Upload: 200, Download: 400}}})
	loop.telemetryPass(ctx)

	mu.Lock()
	failTraffic = false
	mu.Unlock()
	loop.telemetryPass(ctx)
	loop.telemetryPass(ctx)

	mu.Lock()
	defer mu.Unlock()
	var up, down int64
	for _, records := range applied {
		for _, record := range records {
			up += record.U
			down += record.D
		}
	}
	if up != 200 || down != 400 {
		t.Fatalf("replay lost deltas: applied upload=%d download=%d, want 200/400", up, down)
	}
	if state.TrafficBatchSeq != 3 {
		t.Fatalf("batch seq = %d, want 3", state.TrafficBatchSeq)
	}
	var seq2 [][]agentclient.TrafficRecord
	for _, batch := range sent {
		if batch.BatchSeq == 2 {
			seq2 = append(seq2, batch.Records)
		}
	}
	if len(seq2) < 2 {
		t.Fatalf("expected repeated seq 2 attempts, got %d", len(seq2))
	}
	if seq2[0][0].U != seq2[1][0].U || seq2[0][0].D != seq2[1][0].D {
		t.Fatalf("duplicate batch_seq must replay an identical payload, got %+v then %+v", seq2[0], seq2[1])
	}
}

func TestTelemetryDeviceSnapshot(t *testing.T) {
	var mu sync.Mutex
	var got agentclient.DeviceBatch
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/agent/devices" {
			http.NotFound(w, r)
			return
		}
		var batch agentclient.DeviceBatch
		_ = json.NewDecoder(r.Body).Decode(&batch)
		mu.Lock()
		got = batch
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(agentclient.DeviceAck{Accepted: true, BatchSeq: batch.BatchSeq, Devices: int64(len(batch.Devices))})
	}))
	defer srv.Close()

	client, err := agentclient.New(srv.URL)
	if err != nil {
		t.Fatalf("client: %v", err)
	}
	kernel := &stubKernel{}
	kernel.setSnapshot(kernelsingbox.Snapshot{
		Traffic: map[kernelsingbox.Pair]kernelsingbox.Traffic{},
		Devices: []kernelsingbox.Device{{
			UserID: 1, NodeID: 7, IPs: []string{"203.0.113.9"}, Online: 2,
		}},
	})
	loop := newTestLoop(t, client, kernel, &agentstate.State{})
	loop.telemetryPass(context.Background())

	mu.Lock()
	defer mu.Unlock()
	if len(got.Devices) != 1 {
		t.Fatalf("expected 1 device report, got %+v", got.Devices)
	}
	if got.Devices[0].UserID != 1 || got.Devices[0].NodeID != 7 || got.Devices[0].Online != 2 {
		t.Fatalf("unexpected device payload %+v", got.Devices[0])
	}
	if len(got.Devices[0].IPs) != 1 || got.Devices[0].IPs[0] != "203.0.113.9" {
		t.Fatalf("unexpected device ips %+v", got.Devices[0].IPs)
	}
}

func TestCollectDeltasIgnoresCounterReset(t *testing.T) {
	loop := newTestLoop(t, nil, &stubKernel{}, &agentstate.State{})
	pair := kernelsingbox.Pair{UserID: 1, NodeID: 7}
	loop.collectDeltas(map[kernelsingbox.Pair]kernelsingbox.Traffic{pair: {Upload: 100, Download: 100}})
	loop.collectDeltas(map[kernelsingbox.Pair]kernelsingbox.Traffic{pair: {Upload: 5, Download: 5}})
	loop.mu.Lock()
	defer loop.mu.Unlock()
	pending := loop.pending[pair]
	if pending.Upload != 100 || pending.Download != 100 {
		t.Fatalf("counter reset must not add negative traffic, got %+v", pending)
	}
}

func TestTelemetryPermanentRejectionRequeuesTraffic(t *testing.T) {
	var mu sync.Mutex
	var applied []agentclient.TrafficRecord
	rejectSeq := int64(1)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/agent/traffic":
			var batch agentclient.TrafficBatch
			_ = json.NewDecoder(r.Body).Decode(&batch)
			mu.Lock()
			reject := batch.BatchSeq == rejectSeq
			if !reject {
				applied = append(applied, batch.Records...)
			}
			mu.Unlock()
			if reject {
				w.WriteHeader(http.StatusUnprocessableEntity)
				_, _ = w.Write([]byte(`{"error":{"code":"validation","message":"recorded_at is outside the acceptance window"}}`))
				return
			}
			_ = json.NewEncoder(w).Encode(agentclient.TrafficAck{Accepted: true, BatchSeq: batch.BatchSeq, Records: int64(len(batch.Records))})
		case "/api/agent/devices":
			var batch agentclient.DeviceBatch
			_ = json.NewDecoder(r.Body).Decode(&batch)
			_ = json.NewEncoder(w).Encode(agentclient.DeviceAck{Accepted: true, BatchSeq: batch.BatchSeq, Devices: int64(len(batch.Devices))})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	client, err := agentclient.New(srv.URL)
	if err != nil {
		t.Fatalf("client: %v", err)
	}
	kernel := &stubKernel{}
	state := &agentstate.State{}
	loop := newTestLoop(t, client, kernel, state)
	pair := kernelsingbox.Pair{UserID: 1, NodeID: 7}
	ctx := context.Background()

	kernel.setSnapshot(kernelsingbox.Snapshot{Traffic: map[kernelsingbox.Pair]kernelsingbox.Traffic{pair: {Upload: 100, Download: 200}}})
	loop.telemetryPass(ctx)

	kernel.setSnapshot(kernelsingbox.Snapshot{Traffic: map[kernelsingbox.Pair]kernelsingbox.Traffic{pair: {Upload: 150, Download: 260}}})
	loop.telemetryPass(ctx)

	mu.Lock()
	defer mu.Unlock()
	var up, down int64
	for _, rec := range applied {
		up += rec.U
		down += rec.D
	}
	if up != 150 || down != 260 {
		t.Fatalf("permanently rejected deltas must be requeued and applied, got up=%d down=%d", up, down)
	}
	if state.TrafficBatchSeq != 2 {
		t.Fatalf("requeued batch must use a fresh sequence, got %d", state.TrafficBatchSeq)
	}
}

func TestTelemetryPermanentRejectionRebuildsDeviceSnapshot(t *testing.T) {
	var mu sync.Mutex
	var accepted []agentclient.DeviceReport
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path != "/api/agent/devices" {
			http.NotFound(w, r)
			return
		}
		var batch agentclient.DeviceBatch
		_ = json.NewDecoder(r.Body).Decode(&batch)
		if batch.BatchSeq == 1 {
			w.WriteHeader(http.StatusUnprocessableEntity)
			_, _ = w.Write([]byte(`{"error":{"code":"validation","message":"recorded_at is outside the acceptance window"}}`))
			return
		}
		mu.Lock()
		accepted = append(accepted, batch.Devices...)
		mu.Unlock()
		_ = json.NewEncoder(w).Encode(agentclient.DeviceAck{Accepted: true, BatchSeq: batch.BatchSeq, Devices: int64(len(batch.Devices))})
	}))
	defer srv.Close()

	client, err := agentclient.New(srv.URL)
	if err != nil {
		t.Fatalf("client: %v", err)
	}
	kernel := &stubKernel{}
	state := &agentstate.State{}
	loop := newTestLoop(t, client, kernel, state)
	ctx := context.Background()

	kernel.setSnapshot(kernelsingbox.Snapshot{
		Traffic: map[kernelsingbox.Pair]kernelsingbox.Traffic{},
		Devices: []kernelsingbox.Device{{UserID: 1, NodeID: 7, IPs: []string{"1.1.1.1"}, Online: 1}},
	})
	loop.telemetryPass(ctx)

	kernel.setSnapshot(kernelsingbox.Snapshot{
		Traffic: map[kernelsingbox.Pair]kernelsingbox.Traffic{},
		Devices: []kernelsingbox.Device{{UserID: 1, NodeID: 7, IPs: []string{"2.2.2.2"}, Online: 1}},
	})
	loop.telemetryPass(ctx)

	mu.Lock()
	defer mu.Unlock()
	if len(accepted) != 1 || accepted[0].IPs[0] != "2.2.2.2" {
		t.Fatalf("permanently rejected snapshot must be rebuilt from the latest state, got %+v", accepted)
	}
	if state.DeviceBatchSeq != 2 {
		t.Fatalf("rebuilt snapshot must use a fresh sequence, got %d", state.DeviceBatchSeq)
	}
}

func TestTelemetryVisitReplayKeepsNewVisits(t *testing.T) {
	var mu sync.Mutex
	accepted := map[string]int{}
	remainingFailures := 4
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path != "/api/agent/visits" {
			http.NotFound(w, r)
			return
		}
		var batch agentclient.VisitBatch
		_ = json.NewDecoder(r.Body).Decode(&batch)
		mu.Lock()
		fail := remainingFailures > 0
		if fail {
			remainingFailures--
		}
		if fail {
			mu.Unlock()
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = w.Write([]byte(`{"error":{"code":"internal","message":"boom"}}`))
			return
		}
		for _, rec := range batch.Records {
			accepted[rec.DestHost]++
		}
		mu.Unlock()
		_ = json.NewEncoder(w).Encode(agentclient.VisitAck{Accepted: true, BatchSeq: batch.BatchSeq, Records: int64(len(batch.Records))})
	}))
	defer srv.Close()

	client, err := agentclient.New(srv.URL)
	if err != nil {
		t.Fatalf("client: %v", err)
	}
	kernel := &stubKernel{}
	state := &agentstate.State{}
	loop := NewLoop(LoopOptions{
		Config: &config.Agent{Collection: config.Collection{Traffic: true, Visits: true}},
		Client: client,
		State:  state,
		Kernel: kernel,
		Logger: slog.New(slog.NewTextHandler(io.Discard, nil)),
	})
	ctx := context.Background()

	kernel.setVisits([]kernelsingbox.Visit{{
		UserID: 1, NodeID: 7, DestHost: "first.example.com", DestPort: 443, Network: "tcp", At: time.Now().UTC(),
	}})
	loop.telemetryPass(ctx)

	kernel.setVisits([]kernelsingbox.Visit{{
		UserID: 1, NodeID: 7, DestHost: "second.example.com", DestPort: 443, Network: "tcp", At: time.Now().UTC(),
	}})
	loop.telemetryPass(ctx)

	loop.telemetryPass(ctx)

	mu.Lock()
	defer mu.Unlock()
	if accepted["first.example.com"] != 1 || accepted["second.example.com"] != 1 {
		t.Fatalf("retryable replay must not drop newly drained visits, got %v", accepted)
	}
	if state.VisitBatchSeq != 2 {
		t.Fatalf("expected VisitBatchSeq 2, got %d", state.VisitBatchSeq)
	}
}

func TestBuildVisitBatchesSortsAndChunks(t *testing.T) {
	at := time.Date(2026, 9, 22, 10, 0, 0, 0, time.UTC)
	visits := make([]kernelsingbox.Visit, 0, maxBatchRecords+1)
	for i := 0; i < maxBatchRecords; i++ {
		visits = append(visits, kernelsingbox.Visit{
			UserID: 2, NodeID: 7, DestHost: "b.example.com", DestPort: 443,
			Network: "tcp", ClientIP: "1.1.1.1", Upload: 10, Download: 20, At: at,
		})
	}
	visits = append(visits, kernelsingbox.Visit{
		UserID: 1, NodeID: 3, DestHost: "a.example.com", DestPort: 80,
		Network: "tcp", ClientIP: "1.1.1.1", Upload: 1, Download: 2, At: at,
	})

	batches := buildVisitBatches(visits, 5)
	if len(batches) != 2 {
		t.Fatalf("expected 2 batches, got %d", len(batches))
	}
	if batches[0].BatchSeq != 6 || batches[1].BatchSeq != 7 {
		t.Fatalf("unexpected batch seqs %d %d", batches[0].BatchSeq, batches[1].BatchSeq)
	}
	if len(batches[0].Records) != maxBatchRecords || len(batches[1].Records) != 1 {
		t.Fatalf("unexpected chunk sizes %d %d", len(batches[0].Records), len(batches[1].Records))
	}
	first := batches[0].Records[0]
	if first.UserID != 1 || first.DestHost != "a.example.com" {
		t.Fatalf("records must be sorted by user/node/host, got %+v", first)
	}
	if first.Upload != 1 || first.Download != 2 {
		t.Fatalf("visit byte counts must be passed through, got %+v", first)
	}
	if first.RecordedAt != at.Format(time.RFC3339) {
		t.Fatalf("unexpected recorded_at %q", first.RecordedAt)
	}
	if got := buildVisitBatches(nil, 0); got != nil {
		t.Fatalf("empty visits must not produce a batch, got %+v", got)
	}
}

func TestTelemetryReportsVisits(t *testing.T) {
	var mu sync.Mutex
	var accepted []agentclient.VisitRecord
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path != "/api/agent/visits" {
			http.NotFound(w, r)
			return
		}
		var batch agentclient.VisitBatch
		_ = json.NewDecoder(r.Body).Decode(&batch)
		mu.Lock()
		accepted = append(accepted, batch.Records...)
		mu.Unlock()
		_ = json.NewEncoder(w).Encode(agentclient.VisitAck{Accepted: true, BatchSeq: batch.BatchSeq, Records: int64(len(batch.Records))})
	}))
	defer srv.Close()

	client, err := agentclient.New(srv.URL)
	if err != nil {
		t.Fatalf("client: %v", err)
	}
	kernel := &stubKernel{}
	state := &agentstate.State{}
	loop := NewLoop(LoopOptions{
		Config: &config.Agent{Collection: config.Collection{Traffic: true, Visits: true}},
		Client: client,
		State:  state,
		Kernel: kernel,
		Logger: slog.New(slog.NewTextHandler(io.Discard, nil)),
	})
	ctx := context.Background()

	kernel.setVisits([]kernelsingbox.Visit{{
		UserID: 1, NodeID: 7, DestHost: "example.com", DestPort: 443,
		Network: "tcp", ClientIP: "1.1.1.1", Upload: 512, Download: 4096, At: time.Now().UTC(),
	}})
	loop.telemetryPass(ctx)

	mu.Lock()
	defer mu.Unlock()
	if len(accepted) != 1 || accepted[0].DestHost != "example.com" {
		t.Fatalf("expected 1 visit to be reported, got %+v", accepted)
	}
	if accepted[0].Upload != 512 || accepted[0].Download != 4096 {
		t.Fatalf("visit report must carry byte counts, got %+v", accepted[0])
	}
	if state.VisitBatchSeq != 1 {
		t.Fatalf("expected VisitBatchSeq 1, got %d", state.VisitBatchSeq)
	}
	if kernel.DrainVisits() != nil {
		t.Fatal("drained visits must be cleared")
	}
}

func TestShutdownFlushDrainsVisitsAfterStop(t *testing.T) {
	var mu sync.Mutex
	var accepted []agentclient.VisitRecord
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path != "/api/agent/visits" {
			http.NotFound(w, r)
			return
		}
		var batch agentclient.VisitBatch
		_ = json.NewDecoder(r.Body).Decode(&batch)
		mu.Lock()
		accepted = append(accepted, batch.Records...)
		mu.Unlock()
		_ = json.NewEncoder(w).Encode(agentclient.VisitAck{Accepted: true, BatchSeq: batch.BatchSeq, Records: int64(len(batch.Records))})
	}))
	defer srv.Close()

	client, err := agentclient.New(srv.URL)
	if err != nil {
		t.Fatalf("client: %v", err)
	}
	kernel := &stubKernel{}
	loop := NewLoop(LoopOptions{
		Config: &config.Agent{Collection: config.Collection{Traffic: false, Visits: true}},
		Client: client,
		State:  &agentstate.State{},
		Kernel: kernel,
		Logger: slog.New(slog.NewTextHandler(io.Discard, nil)),
	})
	loop.mu.Lock()
	loop.awaitingHeartbeat = false
	loop.mu.Unlock()

	// kernel.Stop() batch-closes connections and buffers their close-time
	// records in its tail, so the flush must drain AFTER Stop to capture them.
	kernel.setVisits([]kernelsingbox.Visit{{
		UserID: 1, NodeID: 7, DestHost: "shutdown.example.com", DestPort: 443,
		Network: "tcp", Upload: 100, Download: 200, At: time.Now().UTC(),
	}})
	loop.shutdownFlush()

	mu.Lock()
	defer mu.Unlock()
	if len(accepted) != 1 || accepted[0].DestHost != "shutdown.example.com" {
		t.Fatalf("shutdown flush must report buffered visits, got %+v", accepted)
	}
	if accepted[0].Upload != 100 || accepted[0].Download != 200 {
		t.Fatalf("shutdown flush must carry byte counts, got %+v", accepted[0])
	}
	if !kernel.wasStoppedAtDrain() {
		t.Fatal("shutdown flush must call DrainVisits after kernel.Stop")
	}
}

func TestShutdownFlushWaitsForRetiredTrackerIdle(t *testing.T) {
	var mu sync.Mutex
	var accepted []agentclient.VisitRecord
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path != "/api/agent/visits" {
			http.NotFound(w, r)
			return
		}
		var batch agentclient.VisitBatch
		_ = json.NewDecoder(r.Body).Decode(&batch)
		mu.Lock()
		accepted = append(accepted, batch.Records...)
		mu.Unlock()
		_ = json.NewEncoder(w).Encode(agentclient.VisitAck{Accepted: true, BatchSeq: batch.BatchSeq, Records: int64(len(batch.Records))})
	}))
	defer srv.Close()

	client, err := agentclient.New(srv.URL)
	if err != nil {
		t.Fatalf("client: %v", err)
	}
	kernel := &stubKernel{}
	loop := NewLoop(LoopOptions{
		Config: &config.Agent{Collection: config.Collection{Visits: true}},
		Client: client,
		State:  &agentstate.State{},
		Kernel: kernel,
		Logger: slog.New(slog.NewTextHandler(io.Discard, nil)),
	})
	loop.mu.Lock()
	loop.awaitingHeartbeat = false
	loop.mu.Unlock()

	// The retired tracker still holds a live connection whose close-time
	// record lands only after Stop(); shutdownFlush must wait for it to wind
	// down before the final drain, or the tail record is lost.
	kernel.setTrackersBusy(true)
	go func() {
		time.Sleep(150 * time.Millisecond)
		kernel.setVisits([]kernelsingbox.Visit{{
			UserID: 1, NodeID: 7, DestHost: "tail.example.com", DestPort: 443,
			Network: "tcp", Upload: 7, Download: 9, At: time.Now().UTC(),
		}})
		kernel.setTrackersBusy(false)
	}()

	loop.shutdownFlush()

	mu.Lock()
	defer mu.Unlock()
	if len(accepted) != 1 || accepted[0].DestHost != "tail.example.com" {
		t.Fatalf("shutdown flush must wait for the retired tracker and drain the tail visit, got %+v", accepted)
	}
	if accepted[0].Upload != 7 || accepted[0].Download != 9 {
		t.Fatalf("tail visit must carry byte counts, got %+v", accepted[0])
	}
	if !kernel.wasStoppedAtDrain() {
		t.Fatal("final drain must run after Stop")
	}
}

func TestWaitTrackersIdleStopsAtDeadline(t *testing.T) {
	kernel := &stubKernel{}
	kernel.setTrackersBusy(true)
	loop := newTestLoop(t, nil, kernel, nil)

	start := time.Now()
	loop.waitTrackersIdle(time.Now().Add(250 * time.Millisecond))
	if elapsed := time.Since(start); elapsed > 2*time.Second {
		t.Fatalf("waitTrackersIdle must stop at the deadline, took %v", elapsed)
	}
}

func TestFlushVisitsIsolatesPoisonRecord(t *testing.T) {
	var mu sync.Mutex
	var accepted []agentclient.VisitRecord
	rejections := 0
	poisonHost := "poison.example.com"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path != "/api/agent/visits" {
			http.NotFound(w, r)
			return
		}
		var batch agentclient.VisitBatch
		_ = json.NewDecoder(r.Body).Decode(&batch)
		mu.Lock()
		poison := false
		for _, rec := range batch.Records {
			if rec.DestHost == poisonHost {
				poison = true
				break
			}
		}
		if poison {
			rejections++
			mu.Unlock()
			w.WriteHeader(http.StatusUnprocessableEntity)
			_, _ = w.Write([]byte(`{"error":{"code":"validation","message":"unknown user on node"}}`))
			return
		}
		accepted = append(accepted, batch.Records...)
		mu.Unlock()
		_ = json.NewEncoder(w).Encode(agentclient.VisitAck{Accepted: true, BatchSeq: batch.BatchSeq, Records: int64(len(batch.Records))})
	}))
	defer srv.Close()

	client, err := agentclient.New(srv.URL)
	if err != nil {
		t.Fatalf("client: %v", err)
	}
	kernel := &stubKernel{}
	state := &agentstate.State{}
	loop := NewLoop(LoopOptions{
		Config: &config.Agent{Collection: config.Collection{Visits: true}},
		Client: client,
		State:  state,
		Kernel: kernel,
		Logger: slog.New(slog.NewTextHandler(io.Discard, nil)),
	})
	ctx := context.Background()

	visits := make([]kernelsingbox.Visit, 0, 8)
	for i := 0; i < 7; i++ {
		visits = append(visits, kernelsingbox.Visit{
			UserID: 1, NodeID: 7, DestHost: fmt.Sprintf("good-%d.example.com", i), DestPort: 443,
			Network: "tcp", Upload: 10, Download: 20, At: time.Now().UTC(),
		})
	}
	visits = append(visits, kernelsingbox.Visit{
		UserID: 1, NodeID: 7, DestHost: poisonHost, DestPort: 443,
		Network: "tcp", Upload: 10, Download: 20, At: time.Now().UTC(),
	})
	kernel.setVisits(visits)
	loop.telemetryPass(ctx)

	mu.Lock()
	delivered := map[string]int{}
	for _, rec := range accepted {
		delivered[rec.DestHost]++
	}
	rejectCount := rejections
	mu.Unlock()
	for i := 0; i < 7; i++ {
		host := fmt.Sprintf("good-%d.example.com", i)
		if delivered[host] != 1 {
			t.Fatalf("good visit %s must be delivered exactly once, got %d", host, delivered[host])
		}
	}
	if delivered[poisonHost] != 0 {
		t.Fatalf("poison record must be dropped, got %d deliveries", delivered[poisonHost])
	}
	if rejectCount > 4 { // initial rejection + log2(8) bisection steps
		t.Fatalf("isolation attempts must stay bounded by log2(batch)+1, got %d rejections", rejectCount)
	}
	if state.VisitBatchSeq == 0 {
		t.Fatal("isolation must advance the batch sequence")
	}

	// The queue must keep working after isolation: a fresh visit is delivered
	// under the next sequence.
	kernel.setVisits([]kernelsingbox.Visit{{
		UserID: 1, NodeID: 7, DestHost: "after.example.com", DestPort: 443,
		Network: "tcp", Upload: 1, Download: 2, At: time.Now().UTC(),
	}})
	loop.telemetryPass(ctx)

	mu.Lock()
	defer mu.Unlock()
	afterCount := 0
	for _, rec := range accepted {
		if rec.DestHost == "after.example.com" {
			afterCount++
		}
	}
	if afterCount != 1 {
		t.Fatalf("visits after isolation must still be delivered, got %d", afterCount)
	}
}

func TestFlushVisitsIsolationPreservesTailBatches(t *testing.T) {
	var mu sync.Mutex
	accepted := map[string]int{}
	rejections := 0
	poisonHost := "z-poison.example.com"
	tailHost := "zz-tail.example.com"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path != "/api/agent/visits" {
			http.NotFound(w, r)
			return
		}
		var batch agentclient.VisitBatch
		_ = json.NewDecoder(r.Body).Decode(&batch)
		mu.Lock()
		defer mu.Unlock()
		for _, rec := range batch.Records {
			if rec.DestHost == poisonHost {
				rejections++
				w.WriteHeader(http.StatusUnprocessableEntity)
				_, _ = w.Write([]byte(`{"error":{"code":"validation","message":"unknown user on node"}}`))
				return
			}
		}
		for _, rec := range batch.Records {
			accepted[rec.DestHost]++
		}
		_ = json.NewEncoder(w).Encode(agentclient.VisitAck{Accepted: true, BatchSeq: batch.BatchSeq, Records: int64(len(batch.Records))})
	}))
	defer srv.Close()

	client, err := agentclient.New(srv.URL)
	if err != nil {
		t.Fatalf("client: %v", err)
	}
	kernel := &stubKernel{}
	loop := NewLoop(LoopOptions{
		Config: &config.Agent{Collection: config.Collection{Visits: true}},
		Client: client,
		State:  &agentstate.State{},
		Kernel: kernel,
		Logger: slog.New(slog.NewTextHandler(io.Discard, nil)),
	})

	// 1001 visits: the first batch (1000 records) carries one poisoned record,
	// the tail batch a good one. Sorting puts g-* < z-poison < zz-tail, so the
	// poison lands in batch 1 and the tail record in batch 2.
	at := time.Now().UTC()
	visits := make([]kernelsingbox.Visit, 0, maxBatchRecords+1)
	for i := 0; i < maxBatchRecords-1; i++ {
		visits = append(visits, kernelsingbox.Visit{
			UserID: 1, NodeID: 7, DestHost: fmt.Sprintf("g-%04d.example.com", i), DestPort: 443,
			Network: "tcp", At: at,
		})
	}
	visits = append(visits, kernelsingbox.Visit{UserID: 1, NodeID: 7, DestHost: poisonHost, DestPort: 443, Network: "tcp", At: at})
	visits = append(visits, kernelsingbox.Visit{UserID: 1, NodeID: 7, DestHost: tailHost, DestPort: 443, Network: "tcp", At: at})
	kernel.setVisits(visits)
	loop.telemetryPass(context.Background())

	mu.Lock()
	defer mu.Unlock()
	for i := 0; i < maxBatchRecords-1; i++ {
		host := fmt.Sprintf("g-%04d.example.com", i)
		if accepted[host] != 1 {
			t.Fatalf("good visit %s must be delivered exactly once, got %d", host, accepted[host])
		}
	}
	if accepted[tailHost] != 1 {
		t.Fatalf("tail batch visit must be delivered exactly once, got %d", accepted[tailHost])
	}
	if accepted[poisonHost] != 0 {
		t.Fatalf("poison record must be dropped, got %d deliveries", accepted[poisonHost])
	}
	if rejections > 13 { // initial rejection + log2(1000)+1 bisection steps
		t.Fatalf("isolation attempts must stay bounded, got %d rejections", rejections)
	}
}

func TestFlushVisitsFrozenSubBatchReplaysSameSeqAndPayload(t *testing.T) {
	var mu sync.Mutex
	poisonHost := "poison.example.com"
	failGoodOnce := true
	var lostSeq int64
	var lostRecords []agentclient.VisitRecord
	requests := map[int64][][]agentclient.VisitRecord{}
	seenSeq := map[int64]bool{}
	delivered := map[string]int{}
	roundCtx, cancelRound := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancelRound()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path != "/api/agent/visits" {
			http.NotFound(w, r)
			return
		}
		var batch agentclient.VisitBatch
		_ = json.NewDecoder(r.Body).Decode(&batch)
		mu.Lock()
		requests[batch.BatchSeq] = append(requests[batch.BatchSeq], append([]agentclient.VisitRecord(nil), batch.Records...))
		poison := false
		for _, rec := range batch.Records {
			if rec.DestHost == poisonHost {
				poison = true
				break
			}
		}
		if poison {
			mu.Unlock()
			w.WriteHeader(http.StatusUnprocessableEntity)
			_, _ = w.Write([]byte(`{"error":{"code":"validation","message":"unknown user on node"}}`))
			return
		}
		if !seenSeq[batch.BatchSeq] {
			seenSeq[batch.BatchSeq] = true
			for _, rec := range batch.Records {
				delivered[rec.DestHost]++
			}
			if failGoodOnce {
				failGoodOnce = false
				lostSeq = batch.BatchSeq
				lostRecords = append([]agentclient.VisitRecord(nil), batch.Records...)
				mu.Unlock()
				cancelRound()
				w.WriteHeader(http.StatusServiceUnavailable)
				_, _ = w.Write([]byte(`{"error":{"code":"unavailable","message":"ack lost"}}`))
				return
			}
		}
		mu.Unlock()
		_ = json.NewEncoder(w).Encode(agentclient.VisitAck{Accepted: true, BatchSeq: batch.BatchSeq, Records: int64(len(batch.Records))})
	}))
	defer srv.Close()

	client, err := agentclient.New(srv.URL)
	if err != nil {
		t.Fatalf("client: %v", err)
	}
	kernel := &stubKernel{}
	loop := NewLoop(LoopOptions{
		Config: &config.Agent{Collection: config.Collection{Visits: true}},
		Client: client,
		State:  &agentstate.State{},
		Kernel: kernel,
		Logger: slog.New(slog.NewTextHandler(io.Discard, nil)),
	})
	at := time.Now().UTC()
	visits := make([]kernelsingbox.Visit, 0, 8)
	for i := 0; i < 7; i++ {
		visits = append(visits, kernelsingbox.Visit{
			UserID: 1, NodeID: 7, DestHost: fmt.Sprintf("good-%d.example.com", i), DestPort: 443,
			Network: "tcp", At: at,
		})
	}
	visits = append(visits, kernelsingbox.Visit{
		UserID: 1, NodeID: 7, DestHost: poisonHost, DestPort: 443, Network: "tcp", At: at,
	})
	kernel.setVisits(visits)

	// Cancel the first round when the accepted sub-batch's ACK is lost so it
	// stays frozen for the next round without depending on precise timing.
	loop.telemetryPass(roundCtx)
	cancelRound()

	mu.Lock()
	if lostSeq == 0 {
		mu.Unlock()
		t.Fatal("expected a valid sub-batch to be accepted before its ACK was lost")
	}
	mu.Unlock()

	loop.telemetryPass(context.Background())

	mu.Lock()
	defer mu.Unlock()
	for i := 0; i < 7; i++ {
		host := fmt.Sprintf("good-%d.example.com", i)
		if delivered[host] != 1 {
			t.Fatalf("good visit %s must be delivered exactly once, got %d", host, delivered[host])
		}
	}
	if delivered[poisonHost] != 0 {
		t.Fatalf("poison record must be dropped, got %d deliveries", delivered[poisonHost])
	}
	replays := requests[lostSeq]
	if len(replays) < 2 {
		t.Fatalf("frozen sub-batch seq %d must be replayed, got %d attempts", lostSeq, len(replays))
	}
	for i, recs := range replays {
		if !reflect.DeepEqual(recs, lostRecords) {
			t.Fatalf("frozen sub-batch replay %d changed payload: got %+v want %+v", i, recs, lostRecords)
		}
	}
}

func TestFlushVisitsFrozenSubBatchRetryCanRejectAgainAndPreservesTail(t *testing.T) {
	var mu sync.Mutex
	poisonHost := "z-poison.example.com"
	tailHost := "zz-tail.example.com"
	poisonRequests := 0
	var transientSeq int64
	var transientRecords []agentclient.VisitRecord
	requests := map[int64][][]agentclient.VisitRecord{}
	seenSeq := map[int64]bool{}
	delivered := map[string]int{}
	deliveredSeq := map[string]int64{}
	roundCtx, cancelRound := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancelRound()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == "/api/agent/heartbeat" {
			// Reports what the panel stored, as the real heartbeat does.
			mu.Lock()
			var highest int64
			for seq := range seenSeq {
				highest = max(highest, seq)
			}
			mu.Unlock()
			fmt.Fprintf(w, `{"ok":true,"visit_seq":%d}`, highest)
			return
		}
		if r.URL.Path != "/api/agent/visits" {
			http.NotFound(w, r)
			return
		}
		var batch agentclient.VisitBatch
		_ = json.NewDecoder(r.Body).Decode(&batch)
		mu.Lock()
		requests[batch.BatchSeq] = append(requests[batch.BatchSeq], append([]agentclient.VisitRecord(nil), batch.Records...))
		poison := false
		for _, rec := range batch.Records {
			if rec.DestHost == poisonHost {
				poison = true
				break
			}
		}
		if poison {
			poisonRequests++
			if poisonRequests == 1 {
				mu.Unlock()
				w.WriteHeader(http.StatusUnprocessableEntity)
				_, _ = w.Write([]byte(`{"error":{"code":"validation","message":"unknown user on node"}}`))
				return
			}
			if poisonRequests == 2 {
				transientSeq = batch.BatchSeq
				transientRecords = append([]agentclient.VisitRecord(nil), batch.Records...)
				mu.Unlock()
				cancelRound()
				w.WriteHeader(http.StatusServiceUnavailable)
				_, _ = w.Write([]byte(`{"error":{"code":"unavailable","message":"temporary"}}`))
				return
			}
			mu.Unlock()
			w.WriteHeader(http.StatusUnprocessableEntity)
			_, _ = w.Write([]byte(`{"error":{"code":"validation","message":"unknown user on node"}}`))
			return
		}
		if !seenSeq[batch.BatchSeq] {
			seenSeq[batch.BatchSeq] = true
			for _, rec := range batch.Records {
				delivered[rec.DestHost]++
				deliveredSeq[rec.DestHost] = batch.BatchSeq
			}
		}
		mu.Unlock()
		_ = json.NewEncoder(w).Encode(agentclient.VisitAck{Accepted: true, BatchSeq: batch.BatchSeq, Records: int64(len(batch.Records))})
	}))
	defer srv.Close()

	client, err := agentclient.New(srv.URL)
	if err != nil {
		t.Fatalf("client: %v", err)
	}
	kernel := &stubKernel{}
	loop := NewLoop(LoopOptions{
		Config: &config.Agent{Collection: config.Collection{Visits: true}},
		Client: client,
		State:  &agentstate.State{},
		Kernel: kernel,
		Logger: slog.New(slog.NewTextHandler(io.Discard, nil)),
	})
	at := time.Now().UTC()
	visits := make([]kernelsingbox.Visit, 0, maxBatchRecords+1)
	for i := 0; i < maxBatchRecords-1; i++ {
		visits = append(visits, kernelsingbox.Visit{
			UserID: 1, NodeID: 7, DestHost: fmt.Sprintf("g-%04d.example.com", i), DestPort: 443,
			Network: "tcp", At: at,
		})
	}
	visits = append(visits, kernelsingbox.Visit{UserID: 1, NodeID: 7, DestHost: poisonHost, DestPort: 443, Network: "tcp", At: at})
	visits = append(visits, kernelsingbox.Visit{UserID: 1, NodeID: 7, DestHost: tailHost, DestPort: 443, Network: "tcp", At: at})
	kernel.setVisits(visits)

	// Cancel the first round when the poisoned sub-batch first hits the
	// transient failure so it stays frozen without relying on precise timing.
	loop.telemetryPass(roundCtx)
	cancelRound()

	mu.Lock()
	if transientSeq == 0 {
		mu.Unlock()
		t.Fatal("expected a poison-containing sub-batch to freeze on a transient failure")
	}
	mu.Unlock()

	// The frozen sub-batch is replayed first and rejected again; isolation
	// must continue without losing or reordering the tail batch. The replay
	// ended in an unknown-outcome failure, so a heartbeat started after it
	// (reporting that the panel never stored the sequence) is what allows the
	// fresh rejection to be acted on — as it would within one heartbeat cycle
	// in production.
	if _, err := loop.heartbeatPass(t.Context(), nil); err != nil {
		t.Fatalf("heartbeat: %v", err)
	}
	loop.telemetryPass(context.Background())

	mu.Lock()
	defer mu.Unlock()
	for i := 0; i < maxBatchRecords-1; i++ {
		host := fmt.Sprintf("g-%04d.example.com", i)
		if delivered[host] != 1 {
			t.Fatalf("good visit %s must be delivered exactly once, got %d", host, delivered[host])
		}
	}
	if delivered[tailHost] != 1 {
		t.Fatalf("tail visit must be delivered exactly once, got %d", delivered[tailHost])
	}
	if delivered[poisonHost] != 0 {
		t.Fatalf("poison visit must be dropped, got %d deliveries", delivered[poisonHost])
	}
	if poisonRequests > 16 { // initial rejection + log2(1000) bisection steps
		t.Fatalf("isolation attempts must stay bounded, got %d rejections", poisonRequests)
	}
	replays := requests[transientSeq]
	if len(replays) < 2 || !reflect.DeepEqual(replays[0], transientRecords) || !reflect.DeepEqual(replays[1], transientRecords) {
		t.Fatalf("frozen sub-batch seq %d must replay unchanged, got %d attempts", transientSeq, len(replays))
	}
	tailSeq := deliveredSeq[tailHost]
	for host, seq := range deliveredSeq {
		if host != tailHost && seq >= tailSeq {
			t.Fatalf("tail batch seq %d must come after %s at seq %d", tailSeq, host, seq)
		}
	}
}

type stubMetrics struct{}

func (stubMetrics) Collect() (Metrics, error) { return Metrics{}, nil }

// onRequest, when given, observes each decoded heartbeat request before the
// stub response is written.
func newHeartbeatTestLoop(t *testing.T, serverID int64, state *agentstate.State, body map[string]any, onRequest ...func(map[string]any)) *Loop {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/agent/heartbeat" {
			http.NotFound(w, r)
			return
		}
		if len(onRequest) > 0 {
			var request map[string]any
			if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
				t.Errorf("decode heartbeat: %v", err)
			} else {
				onRequest[0](request)
			}
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(body)
	}))
	t.Cleanup(srv.Close)

	client, err := agentclient.New(srv.URL)
	if err != nil {
		t.Fatalf("client: %v", err)
	}
	loop := NewLoop(LoopOptions{
		Config:  &config.Agent{AgentKey: "k", ServerID: serverID},
		Client:  client,
		State:   state,
		Kernel:  &stubKernel{},
		Metrics: stubMetrics{},
		Logger:  slog.New(slog.NewTextHandler(io.Discard, nil)),
	})
	if err := loop.EnsureIdentity(context.Background()); err != nil {
		t.Fatalf("ensure identity: %v", err)
	}
	return loop
}

func TestHeartbeatReconcilesResumeSeqs(t *testing.T) {
	state := &agentstate.State{TrafficBatchSeq: 3, DeviceBatchSeq: 25, VisitBatchSeq: 5}
	loop := newHeartbeatTestLoop(t, 4, state, map[string]any{
		"ok": true, "server_id": 4, "server_revision": 2, "heartbeat_interval_seconds": 30,
		"traffic_seq": 10, "device_seq": 20, "visit_seq": 30,
	})

	if _, err := loop.heartbeatPass(context.Background(), func() {}); err != nil {
		t.Fatalf("heartbeat: %v", err)
	}
	if state.TrafficBatchSeq != 10 {
		t.Fatalf("traffic seq must adopt the panel resume point, got %d", state.TrafficBatchSeq)
	}
	if state.DeviceBatchSeq != 25 {
		t.Fatalf("device seq must not regress, got %d", state.DeviceBatchSeq)
	}
	if state.VisitBatchSeq != 30 {
		t.Fatalf("visit seq must adopt the panel resume point, got %d", state.VisitBatchSeq)
	}
}

func TestHeartbeatCarriesIPv6ProbeOutcome(t *testing.T) {
	// The v4 address is static so the heartbeat never leaves the test machine.
	probe := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusGatewayTimeout)
	}))
	t.Cleanup(probe.Close)

	var sent []map[string]any
	loop := newHeartbeatTestLoop(t, 4, &agentstate.State{}, map[string]any{
		"ok": true, "server_id": 4, "server_revision": 1, "heartbeat_interval_seconds": 30,
	}, func(request map[string]any) { sent = append(sent, request) })
	loop.publicIP = NewPublicIPProvider("203.0.113.9", "", "", probe.URL)

	// Without an IPv6 route the agent plainly reports no address.
	withIPv6Route(loop.publicIP, false)
	if _, err := loop.heartbeatPass(context.Background(), func() {}); err != nil {
		t.Fatalf("heartbeat: %v", err)
	}

	// With a route but a failing endpoint the heartbeat must say so instead.
	withIPv6Route(loop.publicIP, true)
	if _, err := loop.heartbeatPass(context.Background(), func() {}); err != nil {
		t.Fatalf("heartbeat: %v", err)
	}

	if got := sent[0]["public_ipv6_probe_failed"]; got != nil {
		t.Fatalf("no route must be a plain empty report, got public_ipv6_probe_failed=%v", got)
	}
	if got := sent[1]["public_ipv6_probe_failed"]; got != true {
		t.Fatalf("failed probe must be flagged, got %v", got)
	}
	if got := sent[1]["public_ipv6"]; got != nil {
		t.Fatalf("an unconfirmed address must be omitted, got %v", got)
	}
}

func TestHeartbeatServerIDMismatchIsFatal(t *testing.T) {
	loop := newHeartbeatTestLoop(t, 4, &agentstate.State{}, map[string]any{
		"ok": true, "server_id": 99, "server_revision": 2, "heartbeat_interval_seconds": 30,
	})

	if _, err := loop.heartbeatPass(context.Background(), func() {}); err == nil {
		t.Fatal("expected a fatal error when heartbeat server_id does not match config")
	}
}

func TestEnsureIdentityRequiresAgentKey(t *testing.T) {
	loop := NewLoop(LoopOptions{Config: &config.Agent{ServerID: 1}})
	if err := loop.EnsureIdentity(context.Background()); err == nil {
		t.Fatal("expected an error when agent_key is missing")
	}
}

func TestAgentRestartResumesFromPanelSeq(t *testing.T) {
	var mu sync.Mutex
	var gotSeqs []int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/agent/heartbeat":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"ok": true, "server_id": 4, "server_revision": 1, "heartbeat_interval_seconds": 30,
				"traffic_seq": 7, "device_seq": 0, "visit_seq": 0,
			})
		case "/api/agent/traffic":
			var batch agentclient.TrafficBatch
			_ = json.NewDecoder(r.Body).Decode(&batch)
			mu.Lock()
			gotSeqs = append(gotSeqs, batch.BatchSeq)
			mu.Unlock()
			_ = json.NewEncoder(w).Encode(agentclient.TrafficAck{Accepted: true, BatchSeq: batch.BatchSeq, Records: int64(len(batch.Records))})
		case "/api/agent/devices":
			var batch agentclient.DeviceBatch
			_ = json.NewDecoder(r.Body).Decode(&batch)
			_ = json.NewEncoder(w).Encode(agentclient.DeviceAck{Accepted: true, BatchSeq: batch.BatchSeq, Devices: int64(len(batch.Devices))})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	client, err := agentclient.New(srv.URL)
	if err != nil {
		t.Fatalf("client: %v", err)
	}
	kernel := &stubKernel{}
	kernel.setSnapshot(kernelsingbox.Snapshot{Traffic: map[kernelsingbox.Pair]kernelsingbox.Traffic{
		{UserID: 1, NodeID: 7}: {Upload: 100, Download: 200},
	}})
	loop := NewLoop(LoopOptions{
		Config:  &config.Agent{AgentKey: "k", ServerID: 4, Collection: config.Collection{Traffic: true}},
		Client:  client,
		State:   &agentstate.State{},
		Kernel:  kernel,
		Metrics: stubMetrics{},
		Logger:  slog.New(slog.NewTextHandler(io.Discard, nil)),
	})
	ctx := context.Background()
	if _, err := loop.heartbeatPass(ctx, func() {}); err != nil {
		t.Fatalf("heartbeat: %v", err)
	}
	loop.telemetryPass(ctx)

	mu.Lock()
	defer mu.Unlock()
	if len(gotSeqs) != 1 || gotSeqs[0] != 8 {
		t.Fatalf("restarted agent must resume above the panel seq, got %v", gotSeqs)
	}
}

func TestTelemetryIsolatesPoisonPillWithoutDeadlockingGoodUsers(t *testing.T) {
	var mu sync.Mutex
	var accepted []agentclient.TrafficRecord
	poisonUserID := int64(999)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/agent/traffic":
			var batch agentclient.TrafficBatch
			_ = json.NewDecoder(r.Body).Decode(&batch)
			for _, rec := range batch.Records {
				if rec.UserID == poisonUserID {
					w.WriteHeader(http.StatusUnprocessableEntity)
					_, _ = w.Write([]byte(`{"error":{"code":"validation","message":"user is not authorized on this node"}}`))
					return
				}
			}
			mu.Lock()
			accepted = append(accepted, batch.Records...)
			mu.Unlock()
			_ = json.NewEncoder(w).Encode(agentclient.TrafficAck{Accepted: true, BatchSeq: batch.BatchSeq, Records: int64(len(batch.Records))})
		case "/api/agent/devices":
			var batch agentclient.DeviceBatch
			_ = json.NewDecoder(r.Body).Decode(&batch)
			_ = json.NewEncoder(w).Encode(agentclient.DeviceAck{Accepted: true, BatchSeq: batch.BatchSeq, Devices: int64(len(batch.Devices))})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	client, err := agentclient.New(srv.URL)
	if err != nil {
		t.Fatalf("client: %v", err)
	}
	kernel := &stubKernel{}
	state := &agentstate.State{}
	loop := newTestLoop(t, client, kernel, state)
	goodPair := kernelsingbox.Pair{UserID: 1, NodeID: 7}
	poisonPair := kernelsingbox.Pair{UserID: poisonUserID, NodeID: 7}
	ctx := context.Background()

	kernel.setSnapshot(kernelsingbox.Snapshot{Traffic: map[kernelsingbox.Pair]kernelsingbox.Traffic{
		goodPair:   {Upload: 100, Download: 200},
		poisonPair: {Upload: 50, Download: 50},
	}})
	loop.telemetryPass(ctx)
	loop.telemetryPass(ctx)

	mu.Lock()
	defer mu.Unlock()
	if len(accepted) != 1 || accepted[0].UserID != 1 || accepted[0].U != 100 || accepted[0].D != 200 {
		t.Fatalf("expected good user's traffic to succeed after isolation, got %+v", accepted)
	}
	if len(loop.pending) != 0 {
		t.Fatalf("poison pair must be dropped after retry cap, pending=%+v", loop.pending)
	}
}

func TestTelemetryWaitsForHeartbeatSeqReconciliation(t *testing.T) {
	var mu sync.Mutex
	var gotSeqs []int64
	hbOK := false

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/agent/heartbeat":
			mu.Lock()
			ok := hbOK
			mu.Unlock()
			if !ok {
				w.WriteHeader(http.StatusInternalServerError)
				_, _ = w.Write([]byte(`{"error":{"code":"internal","message":"down"}}`))
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"ok": true, "server_id": 4, "server_revision": 0, "heartbeat_interval_seconds": 30,
				"traffic_seq": 12, "device_seq": 0, "visit_seq": 0,
			})
		case "/api/agent/traffic":
			var batch agentclient.TrafficBatch
			_ = json.NewDecoder(r.Body).Decode(&batch)
			mu.Lock()
			gotSeqs = append(gotSeqs, batch.BatchSeq)
			mu.Unlock()
			_ = json.NewEncoder(w).Encode(agentclient.TrafficAck{Accepted: true, BatchSeq: batch.BatchSeq, Records: int64(len(batch.Records))})
		case "/api/agent/devices":
			var batch agentclient.DeviceBatch
			_ = json.NewDecoder(r.Body).Decode(&batch)
			_ = json.NewEncoder(w).Encode(agentclient.DeviceAck{Accepted: true, BatchSeq: batch.BatchSeq, Devices: int64(len(batch.Devices))})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	client, err := agentclient.New(srv.URL)
	if err != nil {
		t.Fatalf("client: %v", err)
	}
	kernel := &stubKernel{}
	kernel.setSnapshot(kernelsingbox.Snapshot{Traffic: map[kernelsingbox.Pair]kernelsingbox.Traffic{
		{UserID: 1, NodeID: 7}: {Upload: 42, Download: 84},
	}})
	loop := NewLoop(LoopOptions{
		Config:  &config.Agent{AgentKey: "k", ServerID: 4, Collection: config.Collection{Traffic: true}},
		Client:  client,
		State:   &agentstate.State{},
		Kernel:  kernel,
		Metrics: stubMetrics{},
		Logger:  slog.New(slog.NewTextHandler(io.Discard, nil)),
	})
	loop.awaitingHeartbeat = true
	ctx := context.Background()

	if _, err := loop.heartbeatPass(ctx, func() {}); err != nil {
		t.Fatalf("transient heartbeat error must not be fatal: %v", err)
	}
	loop.telemetryPass(ctx)
	mu.Lock()
	if len(gotSeqs) != 0 {
		mu.Unlock()
		t.Fatalf("must not flush telemetry before first heartbeat reconciles seqs, got %v", gotSeqs)
	}
	hbOK = true
	mu.Unlock()

	if _, err := loop.heartbeatPass(ctx, func() {}); err != nil {
		t.Fatalf("second heartbeat: %v", err)
	}
	loop.telemetryPass(ctx)

	mu.Lock()
	defer mu.Unlock()
	if len(gotSeqs) != 1 || gotSeqs[0] != 13 {
		t.Fatalf("buffered telemetry must flush at panel_seq+1 after heartbeat, got %v", gotSeqs)
	}
}

func TestSyncPassPreservesVisitsAcrossReload(t *testing.T) {
	var mu sync.Mutex
	var accepted []agentclient.VisitRecord

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/agent/config":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"status":   "updated",
				"revision": 2,
				"config":   map[string]any{"singbox": json.RawMessage(`{"inbounds":[]}`)},
			})
		case "/api/agent/visits":
			var batch agentclient.VisitBatch
			_ = json.NewDecoder(r.Body).Decode(&batch)
			mu.Lock()
			accepted = append(accepted, batch.Records...)
			mu.Unlock()
			_ = json.NewEncoder(w).Encode(agentclient.VisitAck{Accepted: true, BatchSeq: batch.BatchSeq, Records: int64(len(batch.Records))})
		case "/api/agent/devices":
			var batch agentclient.DeviceBatch
			_ = json.NewDecoder(r.Body).Decode(&batch)
			_ = json.NewEncoder(w).Encode(agentclient.DeviceAck{Accepted: true, BatchSeq: batch.BatchSeq, Devices: int64(len(batch.Devices))})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	client, err := agentclient.New(srv.URL)
	if err != nil {
		t.Fatalf("client: %v", err)
	}
	kernel := &stubKernel{}
	kernel.setVisits([]kernelsingbox.Visit{{
		UserID: 1, NodeID: 7, DestHost: "before-reload.example.com", DestPort: 443,
		Network: "tcp", ClientIP: "1.1.1.1", At: time.Now().UTC(),
	}})
	loop := NewLoop(LoopOptions{
		Config: &config.Agent{Collection: config.Collection{Traffic: false, Visits: true}},
		Client: client,
		State:  &agentstate.State{},
		Kernel: kernel,
		Logger: slog.New(slog.NewTextHandler(io.Discard, nil)),
	})
	ctx := context.Background()

	loop.syncPass(ctx)
	loop.telemetryPass(ctx)

	mu.Lock()
	defer mu.Unlock()
	if len(accepted) != 1 || accepted[0].DestHost != "before-reload.example.com" {
		t.Fatalf("sync reload must preserve buffered visits, got %+v", accepted)
	}
}

type countingFailKernel struct {
	stubKernel
	attempts int
	fail     bool
}

func (k *countingFailKernel) Start(configJSON []byte, users []kernelsingbox.UserRef) error {
	k.mu.Lock()
	k.attempts++
	fail := k.fail
	k.mu.Unlock()
	if fail {
		return errors.New("bind failed")
	}
	return k.stubKernel.Start(configJSON, users)
}

func (k *countingFailKernel) attemptCount() int {
	k.mu.Lock()
	defer k.mu.Unlock()
	return k.attempts
}

func TestSyncPassAndHeartbeatBackOffFailingRevision(t *testing.T) {
	var mu sync.Mutex
	serverRev := int64(2)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		rev := serverRev
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/agent/heartbeat":
			_ = json.NewEncoder(w).Encode(agentclient.HeartbeatResponse{
				ServerID:       1,
				ServerRevision: rev,
			})
		case "/api/agent/config":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"status":   "updated",
				"revision": rev,
				"config":   map[string]any{"singbox": json.RawMessage(`{"inbounds":[]}`)},
			})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	client, err := agentclient.New(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	kernel := &countingFailKernel{fail: true}
	state := &agentstate.State{AppliedRevision: 1}
	loop := NewLoop(LoopOptions{
		Config: &config.Agent{ServerID: 1, Collection: config.Collection{Traffic: true}},
		Client: client,
		State:  state,
		Kernel: kernel,
		Logger: slog.New(slog.NewTextHandler(io.Discard, nil)),
	})
	loop.forceApply = false
	now := time.Date(2026, 12, 13, 12, 0, 0, 0, time.UTC)
	loop.now = func() time.Time { return now }

	ctx := context.Background()
	// Attempt 1 fails -> backoff 30s.
	loop.syncPass(ctx)
	if kernel.attemptCount() != 1 {
		t.Fatalf("expected 1 start attempt, got %d", kernel.attemptCount())
	}

	// During the 30s backoff, heartbeat must NOT nudge and syncPass must NOT call Start.
	nudges := 0
	nudge := func() { nudges++ }
	now = now.Add(15 * time.Second)
	if _, err := loop.heartbeatPass(ctx, nudge); err != nil {
		t.Fatalf("heartbeatPass: %v", err)
	}
	if nudges != 0 {
		t.Fatalf("heartbeat must suppress nudge during failed-revision backoff, got %d nudges", nudges)
	}
	loop.syncPass(ctx)
	if kernel.attemptCount() != 1 {
		t.Fatalf("syncPass must not restart kernel during backoff, got %d attempts", kernel.attemptCount())
	}

	// After 30s elapses, attempt 2 runs and fails -> backoff doubles to 60s.
	now = now.Add(16 * time.Second)
	loop.syncPass(ctx)
	if kernel.attemptCount() != 2 {
		t.Fatalf("expected retry after 30s backoff, got %d attempts", kernel.attemptCount())
	}
	now = now.Add(45 * time.Second)
	loop.syncPass(ctx)
	if kernel.attemptCount() != 2 {
		t.Fatalf("expected 60s exponential backoff after second failure, got %d attempts", kernel.attemptCount())
	}

	// Publishing a new revision immediately clears backoff on heartbeat & sync.
	mu.Lock()
	serverRev = 3
	mu.Unlock()
	kernel.mu.Lock()
	kernel.fail = false
	kernel.mu.Unlock()

	if _, err := loop.heartbeatPass(ctx, nudge); err != nil {
		t.Fatalf("heartbeatPass rev 3: %v", err)
	}
	if nudges != 1 {
		t.Fatalf("new revision must immediately clear backoff and nudge, got %d nudges", nudges)
	}
	loop.syncPass(ctx)
	if kernel.attemptCount() != 3 || state.AppliedRevision != 3 {
		t.Fatalf("new revision must apply immediately, attempts=%d applied=%d", kernel.attemptCount(), state.AppliedRevision)
	}
}

type failingMetrics struct {
	err error
}

func (f failingMetrics) Collect() (Metrics, error) {
	return Metrics{UptimeSeconds: 42}, f.err
}

func TestHeartbeatContinuesWhenMetricsCollectFails(t *testing.T) {
	var gotReq agentclient.HeartbeatRequest
	var hits int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/agent/heartbeat" {
			http.NotFound(w, r)
			return
		}
		hits++
		_ = json.NewDecoder(r.Body).Decode(&gotReq)
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(agentclient.HeartbeatResponse{
			ServerID:       1,
			ServerRevision: 5,
			TrafficSeq:     7,
		})
	}))
	defer srv.Close()

	client, err := agentclient.New(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	state := &agentstate.State{}
	loop := NewLoop(LoopOptions{
		Config:  &config.Agent{ServerID: 1},
		Client:  client,
		State:   state,
		Metrics: failingMetrics{err: errors.New("/proc unreadable")},
		Logger:  slog.New(slog.NewTextHandler(io.Discard, nil)),
	})
	loop.mu.Lock()
	loop.awaitingHeartbeat = true
	loop.mu.Unlock()

	nudges := 0
	if _, err := loop.heartbeatPass(context.Background(), func() { nudges++ }); err != nil {
		t.Fatalf("heartbeatPass: %v", err)
	}
	if hits != 1 {
		t.Fatalf("metrics error must not skip heartbeat, got %d requests", hits)
	}
	if gotReq.UptimeSeconds != 42 || gotReq.CPUPercent != 0 {
		t.Fatalf("expected partial/zeroed metrics in heartbeat, got %+v", gotReq)
	}
	if state.TrafficBatchSeq != 7 {
		t.Fatalf("expected seq reconciliation after metrics error, got %d", state.TrafficBatchSeq)
	}
	loop.mu.Lock()
	waiting := loop.awaitingHeartbeat
	loop.mu.Unlock()
	if waiting {
		t.Fatal("awaitingHeartbeat must clear after heartbeat succeeds despite metrics error")
	}
	if nudges != 1 {
		t.Fatalf("expected nudge for newer revision, got %d", nudges)
	}
}

type drainerStubKernel struct {
	stubKernel
	onStart func()
	onStop  func()
	deltas  map[kernelsingbox.Pair]kernelsingbox.Traffic
}

func (k *drainerStubKernel) addDelta(pair kernelsingbox.Pair, up, down int64) {
	k.mu.Lock()
	defer k.mu.Unlock()
	if k.deltas == nil {
		k.deltas = map[kernelsingbox.Pair]kernelsingbox.Traffic{}
	}
	cur := k.deltas[pair]
	cur.Upload += up
	cur.Download += down
	k.deltas[pair] = cur
}

func (k *drainerStubKernel) Start(configJSON []byte, users []kernelsingbox.UserRef) error {
	if k.onStart != nil {
		k.onStart()
	}
	return k.stubKernel.Start(configJSON, users)
}

func (k *drainerStubKernel) Stop() error {
	if k.onStop != nil {
		k.onStop()
	}
	return k.stubKernel.Stop()
}

func (k *drainerStubKernel) DrainTraffic() map[kernelsingbox.Pair]kernelsingbox.Traffic {
	k.mu.Lock()
	defer k.mu.Unlock()
	out := k.deltas
	k.deltas = map[kernelsingbox.Pair]kernelsingbox.Traffic{}
	return out
}

func TestLoopPreservesRetiredTrafficAcrossReloadAndShutdown(t *testing.T) {
	var mu sync.Mutex
	var totalUp, totalDown int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/agent/config":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"status":   "updated",
				"revision": 2,
				"config":   map[string]any{"singbox": json.RawMessage(`{"inbounds":[]}`)},
			})
		case "/api/agent/traffic":
			var batch agentclient.TrafficBatch
			_ = json.NewDecoder(r.Body).Decode(&batch)
			mu.Lock()
			for _, rec := range batch.Records {
				totalUp += rec.U
				totalDown += rec.D
			}
			mu.Unlock()
			_ = json.NewEncoder(w).Encode(agentclient.TrafficAck{Accepted: true, BatchSeq: batch.BatchSeq, Records: int64(len(batch.Records))})
		case "/api/agent/devices":
			var batch agentclient.DeviceBatch
			_ = json.NewDecoder(r.Body).Decode(&batch)
			_ = json.NewEncoder(w).Encode(agentclient.DeviceAck{Accepted: true, BatchSeq: batch.BatchSeq, Devices: int64(len(batch.Devices))})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	client, err := agentclient.New(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	pair := kernelsingbox.Pair{UserID: 1, NodeID: 7}
	kernel := &drainerStubKernel{}
	// Simulate bytes transferred DURING buildInstance / Start swap and DURING Stop teardown.
	kernel.onStart = func() { kernel.addDelta(pair, 30, 40) }
	kernel.onStop = func() { kernel.addDelta(pair, 15, 25) }

	loop := NewLoop(LoopOptions{
		Config: &config.Agent{Collection: config.Collection{Traffic: true}},
		Client: client,
		State:  &agentstate.State{},
		Kernel: kernel,
		Logger: slog.New(slog.NewTextHandler(io.Discard, nil)),
	})
	ctx := context.Background()

	kernel.addDelta(pair, 100, 200)
	loop.syncPass(ctx)      // drains pre-start (100/200) + during-start (30/40)
	loop.telemetryPass(ctx) // flushes 130/240

	kernel.addDelta(pair, 50, 60)
	loop.shutdownFlush() // Stop adds 15/25, drains 65/85 and flushes

	mu.Lock()
	gotUp, gotDown := totalUp, totalDown
	mu.Unlock()
	if gotUp != 195 || gotDown != 325 {
		t.Fatalf("total flushed traffic = %d/%d, want 195/325", gotUp, gotDown)
	}
}

func TestFlushTrafficAndDevicesNeverRegressBatchSeq(t *testing.T) {
	var loop *Loop
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/agent/traffic":
			var batch agentclient.TrafficBatch
			_ = json.NewDecoder(r.Body).Decode(&batch)
			// Simulate a concurrent heartbeat advancing TrafficBatchSeq past batch.BatchSeq.
			loop.reconcileSeq(&agentclient.HeartbeatResponse{TrafficSeq: 50}, 0)
			_ = json.NewEncoder(w).Encode(agentclient.TrafficAck{Accepted: true, BatchSeq: batch.BatchSeq, Records: int64(len(batch.Records))})
		case "/api/agent/devices":
			var batch agentclient.DeviceBatch
			_ = json.NewDecoder(r.Body).Decode(&batch)
			// Simulate a concurrent heartbeat advancing DeviceBatchSeq past batch.BatchSeq.
			loop.reconcileSeq(&agentclient.HeartbeatResponse{DeviceSeq: 60}, 0)
			_ = json.NewEncoder(w).Encode(agentclient.DeviceAck{Accepted: true, BatchSeq: batch.BatchSeq, Devices: int64(len(batch.Devices))})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	client, err := agentclient.New(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	state := &agentstate.State{TrafficBatchSeq: 1, DeviceBatchSeq: 1}
	loop = newTestLoop(t, client, &stubKernel{}, state)
	loop.pending[kernelsingbox.Pair{UserID: 1, NodeID: 7}] = kernelsingbox.Traffic{Upload: 10, Download: 20}

	now := time.Now().UTC()
	loop.flushTraffic(context.Background(), now)
	loop.flushDevices(context.Background(), nil, now)

	if state.TrafficBatchSeq != 50 {
		t.Fatalf("TrafficBatchSeq regressed to %d, want 50", state.TrafficBatchSeq)
	}
	if state.DeviceBatchSeq != 60 {
		t.Fatalf("DeviceBatchSeq regressed to %d, want 60", state.DeviceBatchSeq)
	}
}

func TestTruncateUTF8RuneBoundaries(t *testing.T) {
	// 3-byte Chinese characters: 4 runes = 12 bytes, limit 10 -> 3 runes = 9 bytes.
	got := truncate("你好世界", 10)
	if got != "你好世" || !utf8.ValidString(got) || len(got) > 10 {
		t.Fatalf("truncate chinese = %q (len %d, valid %v)", got, len(got), utf8.ValidString(got))
	}
	// 4-byte emoji: limit 3 -> empty string, never split rune.
	if got := truncate("🚀", 3); got != "" || !utf8.ValidString(got) {
		t.Fatalf("truncate emoji to 3 = %q", got)
	}
	// Invalid UTF-8 bytes are sanitized cleanly.
	if got := truncate("err:\xff\xfe"+strings.Repeat("x", 20), 10); !utf8.ValidString(got) || len(got) > 10 {
		t.Fatalf("truncate invalid utf8 = %q (len %d, valid %v)", got, len(got), utf8.ValidString(got))
	}
}

func TestShutdownFlushReplaysInflightThenSendsFinalTrafficAndVisits(t *testing.T) {
	var mu sync.Mutex
	var traffic []agentclient.TrafficBatch
	var visits []agentclient.VisitBatch
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		switch r.URL.Path {
		case "/api/agent/traffic":
			var batch agentclient.TrafficBatch
			if err := json.NewDecoder(r.Body).Decode(&batch); err != nil {
				t.Error(err)
				return
			}
			traffic = append(traffic, batch)
			_ = json.NewEncoder(w).Encode(agentclient.TrafficAck{Accepted: true, BatchSeq: batch.BatchSeq, Records: int64(len(batch.Records))})
		case "/api/agent/visits":
			var batch agentclient.VisitBatch
			if err := json.NewDecoder(r.Body).Decode(&batch); err != nil {
				t.Error(err)
				return
			}
			visits = append(visits, batch)
			_ = json.NewEncoder(w).Encode(agentclient.VisitAck{Accepted: true, BatchSeq: batch.BatchSeq, Records: int64(len(batch.Records))})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	client, err := agentclient.New(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	kernel := &drainerStubKernel{}
	loop := newTestLoop(t, client, kernel, nil)
	loop.cfg.Collection.Visits = true
	pair := kernelsingbox.Pair{UserID: 1, NodeID: 7}
	now := time.Now().UTC()
	loop.inflight = buildTrafficBatches(map[kernelsingbox.Pair]kernelsingbox.Traffic{
		pair: {Upload: 10, Download: 20},
	}, 0, now)
	loop.visitInflight = buildVisitBatches([]kernelsingbox.Visit{{
		UserID: 1, NodeID: 7, DestHost: "first.example.com", DestPort: 443, Network: "tcp", At: now,
	}}, 0)
	kernel.onStop = func() {
		kernel.addDelta(pair, 30, 40)
		kernel.setVisits([]kernelsingbox.Visit{{
			UserID: 1, NodeID: 7, DestHost: "final.example.com", DestPort: 443, Network: "tcp", At: now,
		}})
	}
	loop.shutdownFlush()

	mu.Lock()
	defer mu.Unlock()
	if len(traffic) != 2 || len(visits) != 2 {
		t.Fatalf("expected replay and final batches, got traffic=%+v visits=%+v", traffic, visits)
	}
	for i, host := range []string{"first.example.com", "final.example.com"} {
		seq := int64(i + 1)
		if traffic[i].BatchSeq != seq || len(traffic[i].Records) != 1 || visits[i].BatchSeq != seq || len(visits[i].Records) != 1 {
			t.Fatalf("expected one record per batch at seq %d, got traffic=%+v visits=%+v", seq, traffic[i], visits[i])
		}
		if got := visits[i].Records[0].DestHost; got != host {
			t.Fatalf("visit at seq %d = %q, want %q", seq, got, host)
		}
	}
	first, final := traffic[0].Records[0], traffic[1].Records[0]
	if first.U != 10 || first.D != 20 || final.U != 30 || final.D != 40 {
		t.Fatalf("unexpected replay or final traffic: %+v", traffic)
	}
}

func TestToUserRefsPreservesSpeedAndDeviceLimits(t *testing.T) {
	refs := toUserRefs([]agentclient.User{{
		ID:          42,
		SpeedLimit:  100,
		DeviceLimit: 3,
		Nodes:       []agentclient.UserNode{{ID: 7, Protocol: "vless", Port: 443}},
	}})
	if len(refs) != 1 {
		t.Fatalf("expected 1 user ref, got %d", len(refs))
	}
	if refs[0].ID != 42 || refs[0].SpeedLimit != 100 || refs[0].DeviceLimit != 3 {
		t.Fatalf("unexpected user ref: %+v", refs[0])
	}
}

func TestRunWaitsForVerifiedHeartbeat(t *testing.T) {
	for _, mode := range []string{"recover", "mismatch", "cancel"} {
		t.Run(mode, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
			defer cancel()
			var beats, polls atomic.Int32
			kernel := &stubKernel{}
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/api/agent/heartbeat":
					if beats.Add(1) == 1 {
						// Exhaust this pass without waiting for HTTP transport retries.
						w.WriteHeader(http.StatusUnauthorized)
						return
					}
					if mode == "cancel" {
						cancel()
						return
					}
					id := 1
					if mode == "mismatch" {
						id = 2
					}
					fmt.Fprintf(w, `{"ok":true,"server_id":%d}`, id)
				case "/api/agent/config":
					polls.Add(1)
					if beats.Load() < 2 || mode != "recover" {
						t.Error("config requested without a matching heartbeat")
					}
					fmt.Fprint(w, `{"status":"updated","revision":1,"config":{"singbox":{"inbounds":[]}}}`)
				case "/api/agent/devices":
					cancel()
				default:
					http.NotFound(w, r)
				}
			}))
			defer server.Close()
			client, err := agentclient.New(server.URL)
			if err != nil {
				t.Fatal(err)
			}
			loop := newTestLoop(t, client, kernel, nil)
			loop.cfg.AgentKey = "test"
			loop.cfg.ServerID = 1
			loop.cfg.HeartbeatInterval = 10 * time.Millisecond
			loop.hops.sync = func(context.Context, int64, agentclient.HopConfig) agentclient.HopStatus {
				return agentclient.HopStatus{}
			}
			err = loop.Run(ctx)
			if ctx.Err() == context.DeadlineExceeded || beats.Load() < 2 || (err != nil) != (mode == "mismatch") {
				t.Fatalf("beats=%d ctx=%v err=%v", beats.Load(), ctx.Err(), err)
			}
			if (mode == "recover") != (kernel.startCount() == 1) || (mode != "recover" && polls.Load() != 0) {
				t.Fatalf("polls=%d starts=%d", polls.Load(), kernel.startCount())
			}
		})
	}
}

func TestVisitEndpointRejectionKeepsBatch(t *testing.T) {
	for _, status := range []int{401, 403, 404, 422} {
		t.Run(fmt.Sprint(status), func(t *testing.T) {
			var calls atomic.Int32
			requests := make(chan agentclient.VisitBatch, 2)
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var b agentclient.VisitBatch
				if err := json.NewDecoder(r.Body).Decode(&b); err != nil {
					t.Error(err)
				}
				n := calls.Add(1)
				if n <= 2 {
					requests <- b
				}
				if n == 1 {
					w.WriteHeader(status)
					fmt.Fprint(w, `{"error":{"code":"validation","message":"batch_seq must be a positive integer"}}`)
					return
				}
				json.NewEncoder(w).Encode(agentclient.VisitAck{Accepted: true, BatchSeq: b.BatchSeq, Records: int64(len(b.Records))})
			}))
			defer srv.Close()
			c, err := agentclient.New(srv.URL)
			if err != nil {
				t.Fatal(err)
			}
			l := newTestLoop(t, c, &stubKernel{}, nil)
			l.flushVisits(t.Context(), []kernelsingbox.Visit{{DestHost: "a.example"}, {DestHost: "b.example"}})
			if calls.Load() != 1 || l.state.VisitBatchSeq != 0 {
				t.Fatalf("calls=%d seq=%d", calls.Load(), l.state.VisitBatchSeq)
			}
			l.flushVisits(t.Context(), nil)
			if calls.Load() != 2 || l.state.VisitBatchSeq != 1 || !reflect.DeepEqual(<-requests, <-requests) {
				t.Fatalf("retry altered the batch or sequence, calls=%d", calls.Load())
			}
		})
	}
}

func TestVisitBatchLevelValidationErrorKeepsBatch(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		w.WriteHeader(http.StatusUnprocessableEntity)
		fmt.Fprint(w, `{"error":{"code":"validation","message":"batch_seq must be a positive integer"}}`)
	}))
	defer srv.Close()
	client, err := agentclient.New(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	loop := newTestLoop(t, client, &stubKernel{}, nil)
	loop.flushVisits(t.Context(), []kernelsingbox.Visit{{DestHost: "a.example"}, {DestHost: "b.example"}})
	if calls.Load() != 1 || len(loop.visitInflight) != 1 || loop.state.VisitBatchSeq != 0 {
		t.Fatalf("batch-level rejection must not split or advance: calls=%d inflight=%d seq=%d",
			calls.Load(), len(loop.visitInflight), loop.state.VisitBatchSeq)
	}
}

// lostAckPanel fakes the panel side of a lost-ACK round trip for /visits:
// the first request of seq `lostSeq` is either stored or discarded and its
// connection is dropped; the internal retry of the same seq is answered by
// an intermediary 413 (`storeFirst` decides whether the panel kept it). Any
// later request over `splitAbove` records is refused with 413 like a body
// size limit, so a split would be accepted, and everything else is stored
// idempotently per sequence. The heartbeat reports the highest stored visit
// sequence so the agent can learn the outcome.
// lostAckStream is the panel-side story of one batch sequence whose first
// submission lost its ACK. The first `dropAttempts` requests (default 1) are
// processed — stored when storeFirst — and their connection dropped; the next
// `rejectedRetries` requests (default 1, negative = forever) are refused like
// an intermediary would (retryStatus, 0 = 413); anything later is handled as
// an ordinary request (idempotent per sequence).
type lostAckStream struct {
	seq             int64
	storeFirst      bool
	dropAttempts    int
	rejectedRetries int
	retryStatus     int
	requests        int
	attempts        []int64
}

type lostAckOutcome int

const (
	lostAckPass   lostAckOutcome = iota // ordinary request from here on
	lostAckDrop                         // processed, but the ACK never arrives
	lostAckReject                       // refused by an intermediary
)

// step records the request and tells how to answer it. Callers hold the
// panel mutex.
func (s *lostAckStream) step(seq int64) lostAckOutcome {
	if seq != s.seq {
		return lostAckPass
	}
	s.requests++
	drops, rejects := s.dropAttempts, s.rejectedRetries
	if drops == 0 {
		drops = 1
	}
	if rejects == 0 {
		rejects = 1
	}
	switch {
	case s.requests <= drops:
		return lostAckDrop
	case rejects < 0 || s.requests <= drops+rejects:
		return lostAckReject
	}
	return lostAckPass
}

func (s *lostAckStream) status() int {
	if s.retryStatus == 0 {
		return http.StatusRequestEntityTooLarge
	}
	return s.retryStatus
}

// lostAckPanel fakes the panel for the lost-ACK rounds of /visits and
// /traffic. Stored requests are kept per sequence (idempotent), requests over
// `splitAbove` visit records are refused with 413 like a body size limit, and
// the heartbeat reports the highest stored sequence of each stream so the
// agent can learn the outcome. heartbeatGate, when set, holds the first
// heartbeat's response after it read those sequences (one-shot).
type lostAckPanel struct {
	t                *testing.T
	mu               sync.Mutex
	visits           lostAckStream
	visitStore       map[int64][]agentclient.VisitRecord
	splitAbove       int
	traffic          lostAckStream
	trafficStore     map[int64]int
	heartbeatGate    chan struct{}
	heartbeatEntered chan struct{}
}

func newLostAckPanel() *lostAckPanel {
	return &lostAckPanel{
		visitStore:   map[int64][]agentclient.VisitRecord{},
		trafficStore: map[int64]int{},
	}
}

func rejected(w http.ResponseWriter, status int, message string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	code := "unknown"
	switch status {
	case http.StatusRequestEntityTooLarge:
		code = "payload_too_large"
	case http.StatusUnprocessableEntity:
		code = "validation"
	case http.StatusForbidden:
		code = "forbidden"
	case http.StatusUnauthorized:
		code = "unauthorized"
	}
	_ = json.NewEncoder(w).Encode(map[string]any{"error": map[string]string{"code": code, "message": message}})
}

func (p *lostAckPanel) storedRecords() []agentclient.VisitRecord {
	p.mu.Lock()
	defer p.mu.Unlock()
	var out []agentclient.VisitRecord
	for _, recs := range p.visitStore {
		out = append(out, recs...)
	}
	return out
}

func (p *lostAckPanel) storedTrafficRecords() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	total := 0
	for _, n := range p.trafficStore {
		total += n
	}
	return total
}

func (p *lostAckPanel) visitAttempts() []int64 {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]int64(nil), p.visits.attempts...)
}

func (p *lostAckPanel) trafficAttempts() []int64 {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]int64(nil), p.traffic.attempts...)
}

func (p *lostAckPanel) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	switch r.URL.Path {
	case "/api/agent/heartbeat":
		p.mu.Lock()
		var highestVisits, highestTraffic int64
		for seq := range p.visitStore {
			highestVisits = max(highestVisits, seq)
		}
		for seq := range p.trafficStore {
			highestTraffic = max(highestTraffic, seq)
		}
		// The sequences are read now; the response may be held back until the
		// test releases it, by which time the panel may have stored more.
		gate, entered := p.heartbeatGate, p.heartbeatEntered
		p.heartbeatGate, p.heartbeatEntered = nil, nil
		p.mu.Unlock()
		if gate != nil {
			entered <- struct{}{}
			<-gate
		}
		fmt.Fprintf(w, `{"ok":true,"server_id":4,"server_revision":0,"visit_seq":%d,"traffic_seq":%d}`, highestVisits, highestTraffic)
	case "/api/agent/traffic":
		var b agentclient.TrafficBatch
		if err := json.NewDecoder(r.Body).Decode(&b); err != nil {
			p.t.Errorf("decode traffic: %v", err)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		p.mu.Lock()
		p.traffic.attempts = append(p.traffic.attempts, b.BatchSeq)
		switch p.traffic.step(b.BatchSeq) {
		case lostAckDrop:
			if p.traffic.storeFirst {
				p.trafficStore[b.BatchSeq] = len(b.Records)
			}
			p.mu.Unlock()
			dropConnection(w)
			return
		case lostAckReject:
			status := p.traffic.status()
			p.mu.Unlock()
			rejected(w, status, "records[0] user is not authorized on this node")
			return
		}
		if _, dup := p.trafficStore[b.BatchSeq]; !dup {
			p.trafficStore[b.BatchSeq] = len(b.Records)
		}
		p.mu.Unlock()
		_ = json.NewEncoder(w).Encode(agentclient.TrafficAck{Accepted: true, BatchSeq: b.BatchSeq, Records: int64(len(b.Records))})
	case "/api/agent/visits":
		var b agentclient.VisitBatch
		if err := json.NewDecoder(r.Body).Decode(&b); err != nil {
			p.t.Errorf("decode visits: %v", err)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		p.mu.Lock()
		p.visits.attempts = append(p.visits.attempts, b.BatchSeq)
		switch p.visits.step(b.BatchSeq) {
		case lostAckDrop:
			if p.visits.storeFirst {
				p.visitStore[b.BatchSeq] = append([]agentclient.VisitRecord(nil), b.Records...)
			}
			p.mu.Unlock()
			dropConnection(w)
			return
		case lostAckReject:
			status := p.visits.status()
			p.mu.Unlock()
			rejected(w, status, "request body too large")
			return
		}
		if len(b.Records) > p.splitAbove {
			p.mu.Unlock()
			rejected(w, http.StatusRequestEntityTooLarge, "request body too large")
			return
		}
		if _, dup := p.visitStore[b.BatchSeq]; !dup {
			p.visitStore[b.BatchSeq] = append([]agentclient.VisitRecord(nil), b.Records...)
		}
		p.mu.Unlock()
		_ = json.NewEncoder(w).Encode(agentclient.VisitAck{Accepted: true, BatchSeq: b.BatchSeq, Records: int64(len(b.Records))})
	default:
		http.NotFound(w, r)
	}
}

// dropConnection ends the request without a response, as a panel would when
// its ACK is lost on the way back.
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

func newLostAckVisitLoop(t *testing.T, panel *lostAckPanel, visits int) *Loop {
	t.Helper()
	panel.t = t
	srv := httptest.NewServer(panel)
	t.Cleanup(srv.Close)
	client, err := agentclient.New(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	loop := NewLoop(LoopOptions{
		Config:  &config.Agent{AgentKey: "k", ServerID: 4, Collection: config.Collection{Visits: true}},
		Client:  client,
		State:   &agentstate.State{},
		Kernel:  &stubKernel{},
		Metrics: stubMetrics{},
		Logger:  slog.New(slog.NewTextHandler(io.Discard, nil)),
	})
	if err := loop.EnsureIdentity(t.Context()); err != nil {
		t.Fatal(err)
	}
	at := time.Now().UTC()
	records := make([]kernelsingbox.Visit, 0, visits)
	for i := 0; i < visits; i++ {
		records = append(records, kernelsingbox.Visit{
			UserID: 1, NodeID: 7, DestHost: fmt.Sprintf("good-%d.example.com", i), DestPort: 443, Network: "tcp", At: at,
		})
	}
	loop.appendPendingVisits(records)
	return loop
}

func countByHost(records []agentclient.VisitRecord) map[string]int {
	out := map[string]int{}
	for _, rec := range records {
		out[rec.DestHost]++
	}
	return out
}

func assertEachVisitOnce(t *testing.T, records []agentclient.VisitRecord, visits int) {
	t.Helper()
	delivered := countByHost(records)
	for i := 0; i < visits; i++ {
		host := fmt.Sprintf("good-%d.example.com", i)
		if delivered[host] != 1 {
			t.Fatalf("visit %s must be stored exactly once, got %d (all: %v)", host, delivered[host], delivered)
		}
	}
	if len(records) != visits {
		t.Fatalf("panel must hold exactly %d visit rows, got %d", visits, len(records))
	}
}

// The panel stored the batch but its ACK was lost; the client's retry of the
// same payload is answered 413 by a proxy, and so is every later replay.
// Splitting under new sequences would store every record twice. The agent
// keeps replaying the same sequence (idempotent) but must not split until a
// heartbeat started after the uncertainty reports the sequence as stored.
func TestFlushVisitsLostAckThenProxy413DoesNotDoubleCount(t *testing.T) {
	panel := newLostAckPanel()
	panel.splitAbove = 2
	panel.visits = lostAckStream{seq: 1, storeFirst: true, rejectedRetries: -1}
	loop := newLostAckVisitLoop(t, panel, 4)

	// Round 1: the first attempt is stored but its ACK is lost; the internal
	// retry gets the proxy's 413, which must not split the batch.
	loop.flushVisits(t.Context(), nil)
	if attempts := panel.visitAttempts(); !reflect.DeepEqual(attempts, []int64{1, 1}) {
		t.Fatalf("the rejected batch must be replayed once by the client and never split, attempts=%v", attempts)
	}
	loop.mu.Lock()
	frozen := loop.visitUncertain && len(loop.visitInflight) == 1 && loop.visitInflight[0].BatchSeq == 1
	loop.mu.Unlock()
	if !frozen {
		t.Fatal("the batch must stay frozen with its uncertainty recorded")
	}

	// Round 2, still without a qualifying heartbeat: the same sequence is
	// replayed (the panel deduplicates it) and refused again by the proxy; the
	// agent must keep waiting rather than act on the rejection.
	loop.flushVisits(t.Context(), nil)
	if attempts := panel.visitAttempts(); !reflect.DeepEqual(attempts, []int64{1, 1, 1}) {
		t.Fatalf("without a qualifying heartbeat the batch may only be replayed under its own sequence, attempts=%v", attempts)
	}
	loop.mu.Lock()
	frozen = loop.visitUncertain && len(loop.visitInflight) == 1 && loop.visitInflight[0].BatchSeq == 1 && loop.state.VisitBatchSeq == 0
	loop.mu.Unlock()
	if !frozen {
		t.Fatal("the rejection must not split, resequence or advance the frozen batch")
	}
	assertEachVisitOnce(t, panel.storedRecords(), 4)

	// The heartbeat reports visit_seq=1: the panel did store the batch.
	if _, err := loop.heartbeatPass(t.Context(), nil); err != nil {
		t.Fatalf("heartbeat: %v", err)
	}
	loop.flushVisits(t.Context(), nil)
	if attempts := panel.visitAttempts(); !reflect.DeepEqual(attempts, []int64{1, 1, 1}) {
		t.Fatalf("a batch the panel already stored must be dropped, not resent or split, attempts=%v", attempts)
	}
	assertEachVisitOnce(t, panel.storedRecords(), 4)
	loop.mu.Lock()
	drained := len(loop.visitInflight) == 0 && loop.state.VisitBatchSeq == 1 && !loop.visitUncertain
	loop.mu.Unlock()
	if !drained {
		t.Fatal("the queue must move past the confirmed batch and advance its sequence")
	}
}

// When the proxy only refused the client's own retry, the next cycle's replay
// reaches the panel, which deduplicates the sequence and ACKs it: no
// heartbeat is needed and nothing is stored twice.
func TestFlushVisitsLostAckIsSettledByAnAcknowledgedReplay(t *testing.T) {
	panel := newLostAckPanel()
	panel.splitAbove = maxBatchRecords
	panel.visits = lostAckStream{seq: 1, storeFirst: true}
	loop := newLostAckVisitLoop(t, panel, 4)

	loop.flushVisits(t.Context(), nil)
	if attempts := panel.visitAttempts(); !reflect.DeepEqual(attempts, []int64{1, 1}) {
		t.Fatalf("round 1 attempts=%v", attempts)
	}
	loop.flushVisits(t.Context(), nil)
	if attempts := panel.visitAttempts(); !reflect.DeepEqual(attempts, []int64{1, 1, 1}) {
		t.Fatalf("round 2 must replay the same sequence once, attempts=%v", attempts)
	}
	assertEachVisitOnce(t, panel.storedRecords(), 4)
	loop.mu.Lock()
	drained := len(loop.visitInflight) == 0 && loop.state.VisitBatchSeq == 1 && !loop.visitUncertain
	loop.mu.Unlock()
	if !drained {
		t.Fatal("an acknowledged replay must settle the batch")
	}
}

// Boundary across calls: the first round's attempts all time out (the panel
// stored the first one), so the client gives up without ever seeing a 4xx.
// The next round's very first attempt is the proxy's 413 — the client has no
// local memory of the uncertainty, the agent must.
func TestFlushVisitsExhaustedRetriesThenProxy413NextRoundDoesNotDoubleCount(t *testing.T) {
	panel := newLostAckPanel()
	panel.splitAbove = 2
	panel.visits = lostAckStream{seq: 1, storeFirst: true, dropAttempts: 4, rejectedRetries: -1}
	loop := newLostAckVisitLoop(t, panel, 4)

	// All four attempts of round 1 lose their ACK; the error is retryable,
	// so the batch freezes the ordinary way.
	loop.flushVisits(t.Context(), nil)
	if attempts := panel.visitAttempts(); !reflect.DeepEqual(attempts, []int64{1, 1, 1, 1}) {
		t.Fatalf("round 1 attempts=%v", attempts)
	}
	loop.mu.Lock()
	uncertain := loop.visitUncertain && loop.visitUncertainAt == loop.heartbeatStarts
	loop.mu.Unlock()
	if !uncertain {
		t.Fatal("a round that never learned the outcome must leave the batch marked uncertain")
	}

	// Round 2: the first attempt is refused by the proxy. Nothing in this
	// call says the panel may already hold the sequence; the marker does.
	loop.flushVisits(t.Context(), nil)
	if attempts := panel.visitAttempts(); len(attempts) != 5 || attempts[4] != 1 {
		t.Fatalf("round 2 must only replay the same sequence, attempts=%v", attempts)
	}
	loop.mu.Lock()
	frozen := loop.visitUncertain && len(loop.visitInflight) == 1 && loop.visitInflight[0].BatchSeq == 1
	loop.mu.Unlock()
	if !frozen {
		t.Fatal("a rejection in a later round must not split an uncertain batch")
	}
	assertEachVisitOnce(t, panel.storedRecords(), 4)

	if _, err := loop.heartbeatPass(t.Context(), nil); err != nil {
		t.Fatalf("heartbeat: %v", err)
	}
	loop.flushVisits(t.Context(), nil)
	if attempts := panel.visitAttempts(); len(attempts) != 5 {
		t.Fatalf("the confirmed batch must be dropped, attempts=%v", attempts)
	}
	assertEachVisitOnce(t, panel.storedRecords(), 4)
}

// A heartbeat that started before the batch became uncertain may have read
// visit_seq before the panel committed the batch; returning only after the
// rejection, it still carries the stale value and must not count as
// confirmation. Only a heartbeat started after the uncertainty may.
func TestFlushVisitsHeartbeatStartedBeforeTheUncertaintyCannotConfirm(t *testing.T) {
	panel := newLostAckPanel()
	panel.splitAbove = 2
	panel.visits = lostAckStream{seq: 1, storeFirst: true, rejectedRetries: -1}
	// The first handler clears both fields. Keep local references so the
	// test never reads those fields while the handler is running.
	gate := make(chan struct{})
	entered := make(chan struct{}, 1)
	panel.heartbeatGate = gate
	panel.heartbeatEntered = entered
	loop := newLostAckVisitLoop(t, panel, 4)
	// Release the held-back response on any exit so the server can close
	// (cleanups run last-in first-out, so this must come after the server's).
	t.Cleanup(func() {
		select {
		case <-gate:
		default:
			close(gate)
		}
	})

	// A heartbeat goes out and the panel reads visit_seq=0, but its response
	// is held back.
	hbCtx, cancelHeartbeat := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancelHeartbeat()
	heartbeated := make(chan error, 1)
	go func() {
		_, err := loop.heartbeatPass(hbCtx, nil)
		heartbeated <- err
	}()
	select {
	case <-entered:
	case err := <-heartbeated:
		t.Fatalf("heartbeat finished before reaching the gate: %v", err)
	case <-hbCtx.Done():
		t.Fatalf("waiting for heartbeat to reach the gate: %v", hbCtx.Err())
	}

	// Now the batch is stored, its ACK lost, and the retry refused.
	loop.flushVisits(t.Context(), nil)
	if attempts := panel.visitAttempts(); !reflect.DeepEqual(attempts, []int64{1, 1}) {
		t.Fatalf("round 1 attempts=%v", attempts)
	}

	// The stale heartbeat finally returns with the pre-commit visit_seq=0.
	close(gate)
	if err := <-heartbeated; err != nil {
		t.Fatalf("heartbeat: %v", err)
	}
	loop.mu.Lock()
	stale := loop.panelVisitSeq == 0 && loop.panelSeqHeartbeat <= loop.visitUncertainAt
	loop.mu.Unlock()
	if !stale {
		t.Fatal("test setup: the held-back heartbeat must be the one that started before the uncertainty")
	}

	// Replaying is refused again. Acting on that rejection would split a
	// batch the panel already holds; the stale heartbeat must not allow it.
	loop.flushVisits(t.Context(), nil)
	if attempts := panel.visitAttempts(); !reflect.DeepEqual(attempts, []int64{1, 1, 1}) {
		t.Fatalf("attempts=%v", attempts)
	}
	loop.mu.Lock()
	frozen := loop.visitUncertain && len(loop.visitInflight) == 1 && loop.visitInflight[0].BatchSeq == 1
	loop.mu.Unlock()
	if !frozen {
		t.Fatal("a heartbeat that started before the uncertainty must not unlock a split")
	}
	assertEachVisitOnce(t, panel.storedRecords(), 4)

	// A heartbeat started after the uncertainty sees visit_seq=1.
	if _, err := loop.heartbeatPass(t.Context(), nil); err != nil {
		t.Fatalf("heartbeat: %v", err)
	}
	loop.flushVisits(t.Context(), nil)
	if attempts := panel.visitAttempts(); !reflect.DeepEqual(attempts, []int64{1, 1, 1}) {
		t.Fatalf("the confirmed batch must be dropped, attempts=%v", attempts)
	}
	assertEachVisitOnce(t, panel.storedRecords(), 4)
}

// Variant: the lost request never reached the panel. The heartbeat then
// reports a lower visit_seq, which clears the uncertainty, and the proxy's
// 413 becomes an ordinary size rejection that the agent splits as before.
func TestFlushVisitsLostRequestThenProxy413SplitsAfterHeartbeatConfirms(t *testing.T) {
	panel := newLostAckPanel()
	panel.splitAbove = 2
	panel.visits = lostAckStream{seq: 1, storeFirst: false, rejectedRetries: -1}
	loop := newLostAckVisitLoop(t, panel, 4)

	loop.flushVisits(t.Context(), nil)
	if attempts := panel.visitAttempts(); !reflect.DeepEqual(attempts, []int64{1, 1}) {
		t.Fatalf("the rejected batch must not be split while its outcome is unknown, attempts=%v", attempts)
	}

	// visit_seq=0: the panel never saw sequence 1.
	if _, err := loop.heartbeatPass(t.Context(), nil); err != nil {
		t.Fatalf("heartbeat: %v", err)
	}
	loop.flushVisits(t.Context(), nil)
	attempts := panel.visitAttempts()
	// 1 is refused again for real, then the two halves go out as 2 and 3.
	if !reflect.DeepEqual(attempts, []int64{1, 1, 1, 2, 3}) {
		t.Fatalf("a rejection the panel confirmed must split the batch under fresh sequences, attempts=%v", attempts)
	}
	assertEachVisitOnce(t, panel.storedRecords(), 4)
	loop.mu.Lock()
	drained := len(loop.visitInflight) == 0 && loop.state.VisitBatchSeq == 3 && !loop.visitUncertain
	loop.mu.Unlock()
	if !drained {
		t.Fatal("the split queue must drain completely")
	}
}

// Endpoint errors (401/403/404) keep their existing semantics even when they
// follow an unknown-outcome attempt: nothing is split, so the frozen batch is
// simply replayed on the next cycle without waiting for a heartbeat.
func TestFlushVisitsEndpointErrorAfterUnknownOutcomeStillReplays(t *testing.T) {
	panel := newLostAckPanel()
	panel.splitAbove = 2
	panel.visits = lostAckStream{seq: 1, storeFirst: false, retryStatus: http.StatusForbidden}
	loop := newLostAckVisitLoop(t, panel, 2)

	loop.flushVisits(t.Context(), nil)
	if attempts := panel.visitAttempts(); !reflect.DeepEqual(attempts, []int64{1, 1}) {
		t.Fatalf("the client must retry the lost request once, attempts=%v", attempts)
	}

	// The panel is back (the stub answers later attempts with 200): the next
	// cycle replays the same sequence and payload without any heartbeat.
	loop.flushVisits(t.Context(), nil)
	if attempts := panel.visitAttempts(); !reflect.DeepEqual(attempts, []int64{1, 1, 1}) {
		t.Fatalf("the frozen batch must be replayed on the next cycle, attempts=%v", attempts)
	}
	assertEachVisitOnce(t, panel.storedRecords(), 2)
}

func newLostAckTrafficLoop(t *testing.T, panel *lostAckPanel) *Loop {
	t.Helper()
	loop := newLostAckVisitLoop(t, panel, 0)
	loop.cfg.Collection.Traffic = true
	loop.mu.Lock()
	loop.pending[kernelsingbox.Pair{UserID: 1, NodeID: 7}] = kernelsingbox.Traffic{Upload: 10, Download: 20}
	loop.pending[kernelsingbox.Pair{UserID: 2, NodeID: 7}] = kernelsingbox.Traffic{Upload: 30, Download: 40}
	loop.mu.Unlock()
	return loop
}

func trafficQueueState(loop *Loop) (inflight, pending int, seq int64, uncertain bool) {
	loop.mu.Lock()
	defer loop.mu.Unlock()
	return len(loop.inflight), len(loop.pending), loop.state.TrafficBatchSeq, loop.trafficUncertain
}

// Traffic batches carry the same hazard: the panel billed the deltas, the
// ACK was lost, and every retry is rejected. Re-queuing under a fresh
// sequence would bill them twice.
func TestFlushTrafficLostAckThenProxy422DoesNotDoubleCount(t *testing.T) {
	panel := newLostAckPanel()
	panel.traffic = lostAckStream{seq: 1, storeFirst: true, retryStatus: http.StatusUnprocessableEntity, rejectedRetries: -1}
	loop := newLostAckTrafficLoop(t, panel)
	now := time.Now().UTC()

	// Round 1: billed, ACK lost, retry rejected.
	loop.flushTraffic(t.Context(), now)
	if attempts := panel.trafficAttempts(); !reflect.DeepEqual(attempts, []int64{1, 1}) {
		t.Fatalf("the rejected traffic batch must not be requeued and resent, attempts=%v", attempts)
	}
	if inflight, pending, seq, uncertain := trafficQueueState(loop); inflight != 1 || pending != 0 || seq != 0 || !uncertain {
		t.Fatalf("the batch must stay frozen and its deltas must not return to pending: inflight=%d pending=%d seq=%d uncertain=%v", inflight, pending, seq, uncertain)
	}

	// Round 2 without a qualifying heartbeat: same sequence, refused again.
	loop.flushTraffic(t.Context(), now)
	if attempts := panel.trafficAttempts(); !reflect.DeepEqual(attempts, []int64{1, 1, 1}) {
		t.Fatalf("without a qualifying heartbeat the batch may only be replayed under its own sequence, attempts=%v", attempts)
	}
	if inflight, pending, _, uncertain := trafficQueueState(loop); inflight != 1 || pending != 0 || !uncertain {
		t.Fatal("the rejection must not requeue an uncertain batch")
	}
	if got := panel.storedTrafficRecords(); got != 2 {
		t.Fatalf("the panel must hold exactly the two original traffic records, got %d", got)
	}

	// traffic_seq=1: the panel did bill the batch.
	if _, err := loop.heartbeatPass(t.Context(), nil); err != nil {
		t.Fatalf("heartbeat: %v", err)
	}
	loop.flushTraffic(t.Context(), now)
	if attempts := panel.trafficAttempts(); !reflect.DeepEqual(attempts, []int64{1, 1, 1}) {
		t.Fatalf("a batch the panel already stored must be dropped, attempts=%v", attempts)
	}
	if got := panel.storedTrafficRecords(); got != 2 {
		t.Fatalf("the panel must hold exactly the two original traffic records, got %d", got)
	}
	if inflight, pending, seq, uncertain := trafficQueueState(loop); inflight != 0 || pending != 0 || seq != 1 || uncertain {
		t.Fatalf("the traffic queue must move past the confirmed batch without requeuing: inflight=%d pending=%d seq=%d uncertain=%v", inflight, pending, seq, uncertain)
	}
}

// Boundary across calls for traffic: every attempt of the first round loses
// its ACK (the first one was billed); the next round opens with the proxy's
// 422 and must not requeue the deltas.
func TestFlushTrafficExhaustedRetriesThenProxy422NextRoundDoesNotDoubleCount(t *testing.T) {
	panel := newLostAckPanel()
	panel.traffic = lostAckStream{seq: 1, storeFirst: true, dropAttempts: 4, retryStatus: http.StatusUnprocessableEntity, rejectedRetries: -1}
	loop := newLostAckTrafficLoop(t, panel)
	now := time.Now().UTC()

	loop.flushTraffic(t.Context(), now)
	if attempts := panel.trafficAttempts(); !reflect.DeepEqual(attempts, []int64{1, 1, 1, 1}) {
		t.Fatalf("round 1 attempts=%v", attempts)
	}
	loop.flushTraffic(t.Context(), now)
	if attempts := panel.trafficAttempts(); len(attempts) != 5 {
		t.Fatalf("round 2 must only replay the same sequence, attempts=%v", attempts)
	}
	if inflight, pending, _, uncertain := trafficQueueState(loop); inflight != 1 || pending != 0 || !uncertain {
		t.Fatal("a rejection in a later round must not requeue an uncertain batch")
	}
	if got := panel.storedTrafficRecords(); got != 2 {
		t.Fatalf("the panel must hold exactly the two original traffic records, got %d", got)
	}

	if _, err := loop.heartbeatPass(t.Context(), nil); err != nil {
		t.Fatalf("heartbeat: %v", err)
	}
	loop.flushTraffic(t.Context(), now)
	if attempts := panel.trafficAttempts(); len(attempts) != 5 {
		t.Fatalf("the confirmed batch must be dropped, attempts=%v", attempts)
	}
	if inflight, pending, _, _ := trafficQueueState(loop); inflight != 0 || pending != 0 {
		t.Fatal("the traffic queue must drain without requeuing")
	}
}

// Variant: the panel never billed the batch, so once a heartbeat confirms
// that, the rejection is acted on exactly as before (deltas requeued).
func TestFlushTrafficLostRequestThenProxy422RequeuesAfterHeartbeatConfirms(t *testing.T) {
	panel := newLostAckPanel()
	panel.traffic = lostAckStream{seq: 1, storeFirst: false, retryStatus: http.StatusUnprocessableEntity, rejectedRetries: -1}
	loop := newLostAckTrafficLoop(t, panel)
	now := time.Now().UTC()

	loop.flushTraffic(t.Context(), now)
	if _, err := loop.heartbeatPass(t.Context(), nil); err != nil {
		t.Fatalf("heartbeat: %v", err)
	}
	loop.flushTraffic(t.Context(), now)
	attempts := panel.trafficAttempts()
	if len(attempts) != 3 || attempts[2] != 1 {
		t.Fatalf("the replay must be refused once more before the confirmed rejection is acted on, attempts=%v", attempts)
	}
	loop.mu.Lock()
	requeued := len(loop.inflight) == 0 && loop.pending[kernelsingbox.Pair{UserID: 1, NodeID: 7}].Upload == 10 && !loop.trafficUncertain
	loop.mu.Unlock()
	if !requeued {
		t.Fatal("a rejection the panel confirmed must requeue the deltas under a fresh sequence")
	}
}

// When the proxy only refused the client's own retry, the next replay reaches
// the panel, which deduplicates the sequence and ACKs it.
func TestFlushTrafficLostAckIsSettledByAnAcknowledgedReplay(t *testing.T) {
	panel := newLostAckPanel()
	panel.traffic = lostAckStream{seq: 1, storeFirst: true, retryStatus: http.StatusUnprocessableEntity}
	loop := newLostAckTrafficLoop(t, panel)
	now := time.Now().UTC()

	loop.flushTraffic(t.Context(), now)
	loop.flushTraffic(t.Context(), now)
	if attempts := panel.trafficAttempts(); !reflect.DeepEqual(attempts, []int64{1, 1, 1}) {
		t.Fatalf("round 2 must replay the same sequence once, attempts=%v", attempts)
	}
	if got := panel.storedTrafficRecords(); got != 2 {
		t.Fatalf("the panel must hold exactly the two original traffic records, got %d", got)
	}
	if inflight, pending, _, uncertain := trafficQueueState(loop); inflight != 0 || pending != 0 || uncertain {
		t.Fatal("an acknowledged replay must settle the batch")
	}
}

func TestHeartbeatCarriesConfiguredServerIDAndMismatchCodeIsFatal(t *testing.T) {
	var sent []map[string]any
	loop := newHeartbeatTestLoop(t, 4, &agentstate.State{}, map[string]any{
		"ok": true, "server_id": 4, "server_revision": 1, "heartbeat_interval_seconds": 30,
	}, func(request map[string]any) { sent = append(sent, request) })
	if _, err := loop.heartbeatPass(t.Context(), func() {}); err != nil {
		t.Fatalf("heartbeat: %v", err)
	}
	if got := sent[0]["server_id"]; got != float64(4) {
		t.Fatalf("heartbeat must declare the configured server_id so the panel can refuse a mismatch before any side effect, got %v", got)
	}

	// A panel that refuses with the dedicated code must stop the agent
	// outright instead of being retried like a transient failure.
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusConflict)
		fmt.Fprint(w, `{"error":{"code":"server_id_mismatch","message":"agent key belongs to server 9 but the agent is configured for server 4"}}`)
	}))
	t.Cleanup(srv.Close)
	client, err := agentclient.New(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	misconfigured := newTestLoop(t, client, &stubKernel{}, nil)
	misconfigured.cfg.AgentKey = "k"
	misconfigured.cfg.ServerID = 4
	if err := misconfigured.EnsureIdentity(t.Context()); err != nil {
		t.Fatal(err)
	}
	_, err = misconfigured.heartbeatPass(t.Context(), nil)
	if err == nil || !strings.Contains(err.Error(), "another server") {
		t.Fatalf("a server_id_mismatch refusal must be fatal, got %v", err)
	}
}

func TestTrafficEndpointRejectionKeepsBatch(t *testing.T) {
	for _, status := range []int{401, 403, 404} {
		t.Run(fmt.Sprint(status), func(t *testing.T) {
			var calls atomic.Int32
			requests := make(chan agentclient.TrafficBatch, 2)
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path != "/api/agent/traffic" {
					http.NotFound(w, r)
					return
				}
				var b agentclient.TrafficBatch
				if err := json.NewDecoder(r.Body).Decode(&b); err != nil {
					t.Error(err)
				}
				n := calls.Add(1)
				if n <= 2 {
					requests <- b
				}
				if n == 1 {
					w.WriteHeader(status)
					fmt.Fprint(w, `{"error":{"code":"unauthorized","message":"invalid agent key"}}`)
					return
				}
				_ = json.NewEncoder(w).Encode(agentclient.TrafficAck{Accepted: true, BatchSeq: b.BatchSeq, Records: int64(len(b.Records))})
			}))
			defer srv.Close()
			c, err := agentclient.New(srv.URL)
			if err != nil {
				t.Fatal(err)
			}
			l := newTestLoop(t, c, &stubKernel{}, nil)
			l.pending[kernelsingbox.Pair{UserID: 1, NodeID: 7}] = kernelsingbox.Traffic{Upload: 100, Download: 200}
			now := time.Now().UTC()

			l.flushTraffic(t.Context(), now)
			if calls.Load() != 1 || l.state.TrafficBatchSeq != 0 {
				t.Fatalf("an endpoint rejection must not requeue or advance: calls=%d seq=%d", calls.Load(), l.state.TrafficBatchSeq)
			}
			if len(l.inflight) != 1 || l.inflightIdx != 0 || len(l.pending) != 0 || len(l.pairRejects) != 0 {
				t.Fatalf("the frozen batch must stay queued untouched: inflight=%d idx=%d pending=%d rejects=%d",
					len(l.inflight), l.inflightIdx, len(l.pending), len(l.pairRejects))
			}

			l.flushTraffic(t.Context(), now)
			if calls.Load() != 2 || l.state.TrafficBatchSeq != 1 {
				t.Fatalf("the replay must be applied: calls=%d seq=%d", calls.Load(), l.state.TrafficBatchSeq)
			}
			first, second := <-requests, <-requests
			if !reflect.DeepEqual(first, second) {
				t.Fatalf("the retry altered the batch or sequence: %+v vs %+v", first, second)
			}
		})
	}
}

func TestResolveRejectedVisitBatchSurvivesQueueReset(t *testing.T) {
	c, err := agentclient.New("http://127.0.0.1:1")
	if err != nil {
		t.Fatal(err)
	}
	l := newTestLoop(t, c, &stubKernel{}, nil)
	batch := agentclient.VisitBatch{BatchSeq: 1, Records: []agentclient.VisitRecord{
		{DestHost: "a.example"},
		{DestHost: "b.example"},
	}}
	rejected := errors.New("panel 413 payload_too_large")

	// The heartbeat cleared the queue while the rejection was in flight, so
	// the split below must not index into it.
	l.mu.Lock()
	l.visitInflight = nil
	l.visitInflightIdx = 0
	handled := l.resolveRejectedVisitBatchLocked(0, batch, rejected)
	l.mu.Unlock()
	if handled {
		t.Fatal("a reset queue must be reported as unhandled instead of split")
	}

	// A queue that still holds the batch is split exactly as before.
	l.mu.Lock()
	l.visitInflight = []agentclient.VisitBatch{batch}
	l.visitInflightIdx = 0
	handled = l.resolveRejectedVisitBatchLocked(0, batch, rejected)
	l.mu.Unlock()
	// The rejected sequence (1) becomes the high-water mark, so the two halves
	// take 2 and 3.
	if !handled || len(l.visitInflight) != 2 || l.state.VisitBatchSeq != 3 {
		t.Fatalf("the batch must be split in two: handled=%v inflight=%d seq=%d",
			handled, len(l.visitInflight), l.state.VisitBatchSeq)
	}
}

func TestTelemetryUnacknowledgedTrafficBatchIsReplayed(t *testing.T) {
	var mu sync.Mutex
	var seqs []int64
	usable := false
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/agent/traffic":
			var batch agentclient.TrafficBatch
			_ = json.NewDecoder(r.Body).Decode(&batch)
			mu.Lock()
			seqs = append(seqs, batch.BatchSeq)
			ok := usable
			mu.Unlock()
			if !ok {
				// A 2xx that acknowledges another sequence: not this batch.
				_, _ = w.Write([]byte(`{"accepted":true,"batch_seq":0,"records":0}`))
				return
			}
			_ = json.NewEncoder(w).Encode(agentclient.TrafficAck{Accepted: true, BatchSeq: batch.BatchSeq, Records: int64(len(batch.Records))})
		case "/api/agent/devices":
			var batch agentclient.DeviceBatch
			_ = json.NewDecoder(r.Body).Decode(&batch)
			_ = json.NewEncoder(w).Encode(agentclient.DeviceAck{Accepted: true, BatchSeq: batch.BatchSeq, Devices: int64(len(batch.Devices))})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	client, err := agentclient.New(srv.URL)
	if err != nil {
		t.Fatalf("client: %v", err)
	}
	kernel := &stubKernel{}
	state := &agentstate.State{}
	loop := newTestLoop(t, client, kernel, state)
	pair := kernelsingbox.Pair{UserID: 1, NodeID: 7}
	ctx := context.Background()

	kernel.setSnapshot(kernelsingbox.Snapshot{Traffic: map[kernelsingbox.Pair]kernelsingbox.Traffic{pair: {Upload: 100, Download: 200}}})
	loop.telemetryPass(ctx)
	if state.TrafficBatchSeq != 0 {
		t.Fatalf("an unacknowledged batch must not advance the sequence, got %d", state.TrafficBatchSeq)
	}

	loop.telemetryPass(ctx)
	mu.Lock()
	got := append([]int64{}, seqs...)
	mu.Unlock()
	if len(got) != 2 || got[0] != 1 || got[1] != 1 {
		t.Fatalf("the frozen batch must be replayed with the same sequence, got %v", got)
	}

	mu.Lock()
	usable = true
	mu.Unlock()
	loop.telemetryPass(ctx)
	if state.TrafficBatchSeq != 1 {
		t.Fatalf("a real acknowledgement must advance the sequence, got %d", state.TrafficBatchSeq)
	}
}

func TestTelemetryUnacknowledgedVisitBatchIsReplayed(t *testing.T) {
	var mu sync.Mutex
	var seqs []int64
	var hosts []string
	usable := false
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/agent/visits":
			var batch agentclient.VisitBatch
			_ = json.NewDecoder(r.Body).Decode(&batch)
			mu.Lock()
			seqs = append(seqs, batch.BatchSeq)
			for _, rec := range batch.Records {
				hosts = append(hosts, rec.DestHost)
			}
			ok := usable
			mu.Unlock()
			if !ok {
				// The panel refuses while collection is off; it must not be
				// read as "stored".
				_, _ = w.Write([]byte(`{"accepted":false,"batch_seq":1,"records":0}`))
				return
			}
			_ = json.NewEncoder(w).Encode(agentclient.VisitAck{Accepted: true, BatchSeq: batch.BatchSeq, Records: int64(len(batch.Records))})
		case "/api/agent/devices":
			var batch agentclient.DeviceBatch
			_ = json.NewDecoder(r.Body).Decode(&batch)
			_ = json.NewEncoder(w).Encode(agentclient.DeviceAck{Accepted: true, BatchSeq: batch.BatchSeq, Devices: int64(len(batch.Devices))})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	client, err := agentclient.New(srv.URL)
	if err != nil {
		t.Fatalf("client: %v", err)
	}
	kernel := &stubKernel{}
	state := &agentstate.State{}
	loop := newTestLoop(t, client, kernel, state)
	loop.cfg.Collection.Visits = true
	ctx := context.Background()

	kernel.setVisits([]kernelsingbox.Visit{{
		UserID: 1, NodeID: 7, DestHost: "first.example.com", DestPort: 443, Network: "tcp", At: time.Now().UTC(),
	}})
	loop.telemetryPass(ctx)
	if state.VisitBatchSeq != 0 {
		t.Fatalf("an unacknowledged batch must not advance the sequence, got %d", state.VisitBatchSeq)
	}

	loop.telemetryPass(ctx)
	mu.Lock()
	got := append([]int64{}, seqs...)
	mu.Unlock()
	if len(got) != 2 || got[0] != 1 || got[1] != 1 {
		t.Fatalf("the frozen batch must be replayed with the same sequence, got %v", got)
	}

	mu.Lock()
	usable = true
	mu.Unlock()
	loop.telemetryPass(ctx)
	if state.VisitBatchSeq != 1 {
		t.Fatalf("a real acknowledgement must advance the sequence, got %d", state.VisitBatchSeq)
	}
	mu.Lock()
	reported := append([]string{}, hosts...)
	mu.Unlock()
	if len(reported) != 3 || reported[0] != "first.example.com" || reported[2] != "first.example.com" {
		t.Fatalf("the visit must survive every replay, got %v", reported)
	}
}
