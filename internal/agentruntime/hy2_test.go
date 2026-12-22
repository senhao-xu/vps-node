package agentruntime

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"
	"time"

	"vps-node/internal/agentclient"
)

func TestHY2SyncRetriesWithoutRestartingKernel(t *testing.T) {
	ctx := context.Background()
	rule := agentclient.HopRule{NodeID: 9, Start: 20000, End: 20999, Port: 443}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("version") == "5" {
			json.NewEncoder(w).Encode(map[string]any{"status": "current", "revision": 5})
			return
		}
		json.NewEncoder(w).Encode(map[string]any{"status": "updated", "revision": 5,
			"config":         map[string]any{"singbox": json.RawMessage(`{"inbounds":[{"type":"hysteria2","tag":"hysteria2-9","listen_port":443}]}`)},
			"hy2_forwarding": agentclient.HopConfig{Backend: "auto", Rules: []agentclient.HopRule{rule}}})
	}))
	defer srv.Close()
	client, err := agentclient.New(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	kernel := &stubKernel{}
	loop := newTestLoop(t, client, kernel, nil)
	now := time.Now()
	loop.now = func() time.Time { return now }
	calls := 0
	loop.hops.sync = func(_ context.Context, _ int64, cfg agentclient.HopConfig) agentclient.HopStatus {
		calls++
		if kernel.startCount() != 1 {
			t.Fatal("forwarding before successful kernel start")
		}
		if calls == 1 {
			return agentclient.HopStatus{Error: "no permission"}
		}
		return agentclient.HopStatus{Backend: cfg.Backend, Rules: cfg.Rules, IPv4: true}
	}
	loop.syncPass(ctx)
	if loop.hops.status.Error == "" || loop.state.AppliedRevision != 5 {
		t.Fatal("single port must stay online on NAT failure")
	}
	loop.syncPass(ctx)
	if calls != 1 {
		t.Fatal("unexpected early retry")
	}
	now = now.Add(time.Minute)
	loop.syncPass(ctx)
	if calls != 2 || loop.hops.status.Error != "" || len(loop.hops.status.Rules) != 1 || kernel.startCount() != 1 {
		t.Fatal("forwarding not repaired independently")
	}
	loop.stopHops()
	if calls != 3 || len(loop.hops.status.Rules) != 0 {
		t.Fatal("redirects survived stop")
	}
}

func TestHY2MixedRulesRetryValidationAndClearOnNextRevision(t *testing.T) {
	ctx := context.Background()
	good := agentclient.HopRule{NodeID: 9, Port: 443, Start: 20000, End: 20999}
	bad := agentclient.HopRule{NodeID: 9, Port: 443, Start: 30000, End: 65536}
	rules := []agentclient.HopRule{bad, good}
	revision := 5
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("version") == "5" {
			json.NewEncoder(w).Encode(map[string]any{"status": "current", "revision": 5})
			return
		}
		json.NewEncoder(w).Encode(map[string]any{"status": "updated", "revision": revision,
			"config":         map[string]any{"singbox": json.RawMessage(`{"inbounds":[{"type":"hysteria2","tag":"hysteria2-9","listen_port":443}]}`)},
			"hy2_forwarding": agentclient.HopConfig{Backend: "auto", Rules: rules}})
	}))
	defer srv.Close()
	client, err := agentclient.New(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	loop := newTestLoop(t, client, &stubKernel{}, nil)
	now := time.Now()
	loop.now = func() time.Time { return now }
	calls := 0
	loop.hops.sync = func(_ context.Context, _ int64, cfg agentclient.HopConfig) agentclient.HopStatus {
		calls++
		return agentclient.HopStatus{Backend: cfg.Backend, Rules: cfg.Rules, IPv4: true}
	}
	loop.syncPass(ctx)
	if calls != 1 || len(loop.hops.status.Rules) != 1 || loop.hops.status.Rules[0] != good || loop.hops.status.Error == "" {
		t.Fatalf("valid rule not kept alongside validation error: %+v", loop.hops.status)
	}
	now = now.Add(time.Minute)
	loop.refreshHops(ctx, false)
	if calls != 2 || loop.hops.status.Error == "" {
		t.Fatal("validation error not reported by periodic refresh")
	}
	revision = 6
	rules = []agentclient.HopRule{good}
	loop.mu.Lock()
	loop.forceApply = true
	loop.mu.Unlock()
	loop.syncPass(ctx)
	if calls != 3 || loop.hops.status.Error != "" || len(loop.hops.status.Rules) != 1 {
		t.Fatalf("validation error not cleared after valid revision: %+v", loop.hops.status)
	}
}

func TestHY2EmptyRulesSkipPeriodicClearAfterSuccess(t *testing.T) {
	ctx := context.Background()
	loop := newTestLoop(t, nil, &stubKernel{}, nil)
	now := time.Now()
	loop.now = func() time.Time { return now }
	calls := 0
	fail := true
	loop.hops.sync = func(_ context.Context, _ int64, cfg agentclient.HopConfig) agentclient.HopStatus {
		calls++
		if fail {
			return agentclient.HopStatus{Backend: cfg.Backend, Error: "clear failed"}
		}
		return agentclient.HopStatus{Backend: cfg.Backend}
	}
	loop.applyHops(ctx, &agentclient.ConfigResponse{
		Hopping: &agentclient.HopConfig{Backend: "auto"},
		Config: &struct {
			Singbox json.RawMessage `json:"singbox"`
		}{Singbox: json.RawMessage(`{"inbounds":[]}`)},
	})
	if calls != 1 || loop.hops.status.Error == "" {
		t.Fatalf("failed clear must be reported: %+v", loop.hops.status)
	}
	now = now.Add(time.Minute)
	loop.refreshHops(ctx, false)
	if calls != 2 {
		t.Fatal("failed clear must retry")
	}
	fail = false
	now = now.Add(time.Minute)
	loop.refreshHops(ctx, false)
	if calls != 3 || loop.hops.status.Error != "" {
		t.Fatalf("clear did not recover: %+v", loop.hops.status)
	}
	for range 3 {
		now = now.Add(time.Minute)
		loop.refreshHops(ctx, false)
	}
	if calls != 3 {
		t.Fatalf("successful empty clear repeated %d times", calls-3)
	}
}

func TestHY2ValidateDestinations(t *testing.T) {
	config := json.RawMessage(`{"inbounds":[{"type":"hysteria2","tag":"hysteria2-9","listen_port":443},{"type":"shadowsocks","listen_port":8443}]}`)
	good := agentclient.HopRule{NodeID: 9, Port: 443, Start: 10000, End: 10999}
	for _, bad := range []agentclient.HopRule{
		{NodeID: 9, Port: 443, Start: 8442, End: 8443},
		{NodeID: 9, Port: 443, Start: 1, End: 65536},
		{NodeID: 9, Port: 8443, Start: 20000, End: 21000},
		{NodeID: 10, Port: 443, Start: 20000, End: 21000},
		good,
	} {
		active, err := validateHops(config, []agentclient.HopRule{good, bad})
		if err == nil {
			t.Errorf("accepted invalid rule %+v", bad)
		}
		if len(active) != 1 || active[0] != good {
			t.Errorf("invalid rule %+v removed valid rule %+v, kept %+v", bad, good, active)
		}
	}
}

func TestHY2ValidateSkipsInvalidRangeWithoutPoisoning(t *testing.T) {
	config := json.RawMessage(`{"inbounds":[{"type":"hysteria2","tag":"hysteria2-9","listen_port":443}]}`)
	first := agentclient.HopRule{NodeID: 9, Port: 443, Start: 10000, End: 10010}
	bad := agentclient.HopRule{NodeID: 9, Port: 443, Start: 20000, End: 70000}
	second := agentclient.HopRule{NodeID: 9, Port: 443, Start: 20000, End: 20010}
	active, err := validateHops(config, []agentclient.HopRule{first, bad, second})
	if err == nil {
		t.Fatal("expected validation error for out-of-range rule")
	}
	want := []agentclient.HopRule{first, second}
	if !slices.Equal(active, want) {
		t.Fatalf("active rules = %+v, want %+v", active, want)
	}
}

func TestHY2ValidateSkipsConflictingRuleAndKeepsLaterRules(t *testing.T) {
	config := json.RawMessage(`{"inbounds":[{"type":"hysteria2","tag":"hysteria2-9","listen_port":443}]}`)
	first := agentclient.HopRule{NodeID: 9, Port: 443, Start: 10000, End: 10010}
	conflict := agentclient.HopRule{NodeID: 9, Port: 443, Start: 10005, End: 10015}
	second := agentclient.HopRule{NodeID: 9, Port: 443, Start: 20000, End: 20010}
	active, err := validateHops(config, []agentclient.HopRule{first, conflict, second})
	if err == nil {
		t.Fatal("expected validation error for conflicting rule")
	}
	want := []agentclient.HopRule{first, second}
	if !slices.Equal(active, want) {
		t.Fatalf("active rules = %+v, want %+v", active, want)
	}
	if got := active[len(active)-1]; got != second {
		t.Fatalf("conflicting rule consumed ports needed by later rule: %+v", got)
	}
}

func TestHY2StopRetriesAfter403CleanupFailure(t *testing.T) {
	ctx := context.Background()
	rule := agentclient.HopRule{NodeID: 9, Start: 20000, End: 20999, Port: 443}
	disabled := false
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if disabled {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		json.NewEncoder(w).Encode(map[string]any{"status": "updated", "revision": 5,
			"config":         map[string]any{"singbox": json.RawMessage(`{"inbounds":[{"type":"hysteria2","tag":"hysteria2-9","listen_port":443}]}`)},
			"hy2_forwarding": agentclient.HopConfig{Backend: "auto", Rules: []agentclient.HopRule{rule}}})
	}))
	defer srv.Close()
	client, err := agentclient.New(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	loop := newTestLoop(t, client, &stubKernel{}, nil)
	now := time.Now()
	loop.now = func() time.Time { return now }
	calls := 0
	failClear := true
	loop.hops.sync = func(_ context.Context, _ int64, cfg agentclient.HopConfig) agentclient.HopStatus {
		calls++
		if len(cfg.Rules) == 0 && failClear {
			return agentclient.HopStatus{Backend: cfg.Backend, Error: "xtables lock timeout"}
		}
		return agentclient.HopStatus{Backend: cfg.Backend, Rules: cfg.Rules, IPv4: len(cfg.Rules) > 0}
	}
	loop.syncPass(ctx)
	if calls != 1 || len(loop.hops.status.Rules) != 1 {
		t.Fatalf("initial apply failed: calls=%d status=%+v", calls, loop.hops.status)
	}
	disabled = true
	loop.syncPass(ctx)
	if calls != 2 || loop.hops.status.Error == "" {
		t.Fatalf("expected failed cleanup on first 403: calls=%d status=%+v", calls, loop.hops.status)
	}
	failClear = false
	now = now.Add(time.Minute)
	loop.syncPass(ctx)
	if calls != 3 || loop.hops.status.Error != "" || len(loop.hops.status.Rules) != 0 {
		t.Fatalf("failed 403 cleanup did not retry and settle: calls=%d status=%+v", calls, loop.hops.status)
	}
	now = now.Add(time.Minute)
	loop.syncPass(ctx)
	if calls != 3 {
		t.Fatalf("settled 403 cleanup ran again: calls=%d", calls)
	}
}

func TestHY2RestartForbiddenPollClearsStaleRules(t *testing.T) {
	for _, code := range []int{http.StatusUnauthorized, http.StatusForbidden} {
		t.Run(http.StatusText(code), func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(code)
			}))
			defer srv.Close()
			client, err := agentclient.New(srv.URL)
			if err != nil {
				t.Fatal(err)
			}
			loop := newTestLoop(t, client, &stubKernel{}, nil)
			loop.cfg.ServerID = 7
			now := time.Now()
			loop.now = func() time.Time { return now }
			calls := 0
			loop.hops.sync = func(_ context.Context, id int64, cfg agentclient.HopConfig) agentclient.HopStatus {
				if id != 7 || cfg.Backend != "manual" || len(cfg.Rules) != 0 {
					t.Fatalf("unexpected cleanup for server %d: %+v", id, cfg)
				}
				calls++
				if calls == 1 {
					return agentclient.HopStatus{Error: "clear failed"}
				}
				return agentclient.HopStatus{Backend: cfg.Backend}
			}
			for _, want := range []int{1, 1, 2, 2, 2} {
				loop.syncPass(t.Context())
				if calls != want || !loop.forceApply || (loop.hops.status.Error != "") != (want == 1) {
					t.Fatalf("cleanup calls=%d want=%d status=%+v", calls, want, loop.hops.status)
				}
				now = now.Add(30 * time.Second)
			}
		})
	}
}

func TestHY2AppliedRulesKeepRefreshingDuringApplyFailures(t *testing.T) {
	applied := agentclient.HopRule{NodeID: 9, Start: 20000, End: 20999, Port: 443}
	replacement := agentclient.HopRule{NodeID: 9, Start: 21000, End: 21999, Port: 443}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rule, revision := applied, 5
		if r.URL.Query().Get("version") == "5" {
			rule, revision = replacement, 6
		}
		json.NewEncoder(w).Encode(map[string]any{
			"status": "updated", "revision": revision,
			"config":         map[string]any{"singbox": json.RawMessage(`{"inbounds":[{"type":"hysteria2","tag":"hysteria2-9","listen_port":443}]}`)},
			"hy2_forwarding": agentclient.HopConfig{Backend: "auto", Rules: []agentclient.HopRule{rule}},
		})
	}))
	defer srv.Close()
	client, err := agentclient.New(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	kernel := &stubKernel{}
	loop := newTestLoop(t, client, kernel, nil)
	now := time.Now()
	loop.now = func() time.Time { return now }
	var synced []agentclient.HopRule
	loop.hops.sync = func(_ context.Context, _ int64, cfg agentclient.HopConfig) agentclient.HopStatus {
		synced = append(synced, cfg.Rules...)
		if len(synced) == 2 {
			return agentclient.HopStatus{Error: "port busy"}
		}
		return agentclient.HopStatus{Backend: cfg.Backend, Rules: cfg.Rules, IPv4: true}
	}
	loop.syncPass(t.Context())
	kernel.failTimes = 3
	// After three failed starts the retry delay exceeds the refresh interval.
	for range 3 {
		now = now.Add(time.Minute)
		loop.syncPass(t.Context())
		if len(synced) == 2 && loop.hops.status.Error == "" {
			t.Fatal("refresh failure must invalidate the last success")
		}
	}
	now = now.Add(time.Minute)
	loop.syncPass(t.Context())
	if loop.state.AppliedRevision != 5 || !slices.Equal(synced, []agentclient.HopRule{applied, applied, applied, applied, applied}) {
		t.Fatalf("wrong rules during backoff: revision=%d synced=%+v", loop.state.AppliedRevision, synced)
	}
	now = now.Add(time.Minute)
	loop.syncPass(t.Context())
	if loop.state.AppliedRevision != 6 || len(synced) != 6 || synced[5] != replacement {
		t.Fatalf("new rules missing after recovery: %+v", synced)
	}
}
