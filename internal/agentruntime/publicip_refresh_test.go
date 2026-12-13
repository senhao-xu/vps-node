package agentruntime

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"vps-node/internal/agentclient"
	"vps-node/internal/agentstate"
	"vps-node/internal/config"
)

const (
	probeTestV4 = "203.0.113.7"
	probeTestV6 = "2001:db8::7"
	probeNewV4  = "198.51.100.4"
	probeNewV6  = "2001:db8::8"
)

// probeStub stands in for both public IP probe endpoints, selected by path,
// and counts the requests per address family.
type probeStub struct {
	mu    sync.Mutex
	v4    string
	v6    string
	fail4 bool
	fail6 bool
	delay time.Duration
	hits4 int
	hits6 int
	url   string
}

func newProbeStub(t *testing.T) *probeStub {
	t.Helper()
	s := &probeStub{v4: probeTestV4, v6: probeTestV6}
	srv := httptest.NewServer(http.HandlerFunc(s.serve))
	t.Cleanup(srv.Close)
	s.url = srv.URL
	return s
}

func (s *probeStub) serve(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	body, fail, delay := s.v4, s.fail4, s.delay
	if r.URL.Path == "/v6" {
		s.hits6++
		body, fail = s.v6, s.fail6
	} else {
		s.hits4++
	}
	s.mu.Unlock()
	time.Sleep(delay)
	if fail {
		w.WriteHeader(http.StatusGatewayTimeout)
		return
	}
	_, _ = w.Write([]byte(body))
}

func (s *probeStub) set(v4, v6 string) {
	s.mu.Lock()
	s.v4, s.v6 = v4, v6
	s.mu.Unlock()
}

func (s *probeStub) setFail(v4, v6 bool) {
	s.mu.Lock()
	s.fail4, s.fail6 = v4, v6
	s.mu.Unlock()
}

func (s *probeStub) setDelay(delay time.Duration) {
	s.mu.Lock()
	s.delay = delay
	s.mu.Unlock()
}

func (s *probeStub) hits() (int, int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.hits4, s.hits6
}

func (s *probeStub) provider() *PublicIPProvider {
	return withIPv6Route(NewPublicIPProvider("", "", s.url+"/v4", s.url+"/v6"), true)
}

func TestPublicIPProviderInvalidateReprobesBothFamilies(t *testing.T) {
	probe := newProbeStub(t)
	p := probe.provider()
	ctx := context.Background()

	if got := p.Get(ctx); got != probeTestV4 {
		t.Fatalf("Get()=%q want %s", got, probeTestV4)
	}
	if got := p.Get6(ctx); got.Address != probeTestV6 || got.ProbeFailed {
		t.Fatalf("Get6()=%+v want a confirmed address", got)
	}

	probe.set(probeNewV4, probeNewV6)
	if got := p.Get(ctx); got != probeTestV4 {
		t.Fatalf("within the cache TTL Get()=%q want %s", got, probeTestV4)
	}
	if got := p.Get6(ctx); got.Address != probeTestV6 {
		t.Fatalf("within the cache TTL Get6()=%+v want %s", got, probeTestV6)
	}

	p.Invalidate()
	if got := p.Get(ctx); got != probeNewV4 {
		t.Fatalf("Get() after Invalidate=%q want the re-probed %s", got, probeNewV4)
	}
	if got := p.Get6(ctx); got.Address != probeNewV6 || got.ProbeFailed {
		t.Fatalf("Get6() after Invalidate=%+v want the re-probed %s", got, probeNewV6)
	}
	if v4, v6 := probe.hits(); v4 != 2 || v6 != 2 {
		t.Fatalf("Invalidate must re-probe each family once, got v4=%d v6=%d requests", v4, v6)
	}
}

func TestPublicIPProviderInvalidateKeepsLastConfirmedOnFailure(t *testing.T) {
	modes := map[string]struct {
		breakProbe func(s *probeStub, p *PublicIPProvider)
		heal       func(s *probeStub, p *PublicIPProvider)
	}{
		"endpoint error": {
			breakProbe: func(s *probeStub, _ *PublicIPProvider) { s.setFail(true, true) },
			heal:       func(s *probeStub, _ *PublicIPProvider) { s.setFail(false, false) },
		},
		"invalid address": {
			breakProbe: func(s *probeStub, _ *PublicIPProvider) { s.set("not-an-ip", probeTestV4) },
			heal:       func(*probeStub, *PublicIPProvider) {},
		},
		"endpoint timeout": {
			breakProbe: func(s *probeStub, p *PublicIPProvider) {
				p.client4.Timeout = 50 * time.Millisecond
				p.client6.Timeout = 50 * time.Millisecond
				s.setDelay(time.Second)
			},
			heal: func(s *probeStub, p *PublicIPProvider) {
				p.client4.Timeout = publicIPFetchTimeout
				p.client6.Timeout = publicIPFetchTimeout
				s.setDelay(0)
			},
		},
	}
	for name, mode := range modes {
		t.Run(name, func(t *testing.T) {
			probe := newProbeStub(t)
			p := probe.provider()
			ctx := context.Background()
			if got := p.Get(ctx); got != probeTestV4 {
				t.Fatalf("Get()=%q want %s", got, probeTestV4)
			}
			if got := p.Get6(ctx); got.Address != probeTestV6 || got.ProbeFailed {
				t.Fatalf("Get6()=%+v want a confirmed address", got)
			}
			confirmedV4, confirmedV6 := probe.hits()

			mode.breakProbe(probe, p)
			p.Invalidate()
			if got := p.Get(ctx); got != probeTestV4 {
				t.Fatalf("a failed re-probe must keep the last confirmed v4, got %q", got)
			}
			if got := p.Get6(ctx); got.Address != probeTestV6 || !got.ProbeFailed {
				t.Fatalf("a failed re-probe must keep the last confirmed v6 flagged as unconfirmed, got %+v", got)
			}
			if v4, v6 := probe.hits(); v4 != confirmedV4+1 || v6 != confirmedV6+1 {
				t.Fatalf("Invalidate must bypass the failure backoff and probe again, got v4=%d v6=%d requests", v4, v6)
			}

			// The failure backoff is gone too: a recovered endpoint is picked up at once.
			mode.heal(probe, p)
			probe.set(probeNewV4, probeNewV6)
			p.Invalidate()
			if got := p.Get(ctx); got != probeNewV4 {
				t.Fatalf("Get() after a healed endpoint=%q want %s", got, probeNewV4)
			}
			if got := p.Get6(ctx); got.Address != probeNewV6 || got.ProbeFailed {
				t.Fatalf("Get6() after a healed endpoint=%+v want %s", got, probeNewV6)
			}
		})
	}
}

type heartbeatRecorder struct {
	mu       sync.Mutex
	requests []map[string]any
}

func (r *heartbeatRecorder) record(request map[string]any) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.requests = append(r.requests, request)
}

func (r *heartbeatRecorder) all() []map[string]any {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]map[string]any(nil), r.requests...)
}

// newRefreshTestLoop wires a loop to a stub panel that answers the n-th
// heartbeat (1-based) as decided by respond, and records every heartbeat body.
func newRefreshTestLoop(t *testing.T, respond func(n int) (map[string]any, int)) (*Loop, *heartbeatRecorder) {
	t.Helper()
	rec := &heartbeatRecorder{}
	var mu sync.Mutex
	served := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/agent/heartbeat" {
			http.NotFound(w, r)
			return
		}
		var request map[string]any
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
			t.Errorf("decode heartbeat: %v", err)
		} else {
			rec.record(request)
		}
		mu.Lock()
		served++
		n := served
		mu.Unlock()
		body, status := respond(n)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_ = json.NewEncoder(w).Encode(body)
	}))
	t.Cleanup(srv.Close)

	client, err := agentclient.New(srv.URL)
	if err != nil {
		t.Fatalf("client: %v", err)
	}
	loop := NewLoop(LoopOptions{
		Config:  &config.Agent{AgentKey: "k", ServerID: 4},
		Client:  client,
		State:   &agentstate.State{},
		Kernel:  &stubKernel{},
		Metrics: stubMetrics{},
		Logger:  discardLogger(),
	})
	if err := loop.EnsureIdentity(context.Background()); err != nil {
		t.Fatalf("ensure identity: %v", err)
	}
	return loop, rec
}

// heartbeatResponse mirrors a panel answer; the refresh command is only
// present when one is waiting for the agent, as on the real panel.
func heartbeatResponse(command bool) map[string]any {
	body := map[string]any{
		"ok": true, "server_id": 4, "server_revision": 1, "heartbeat_interval_seconds": 30,
	}
	if command {
		body["refresh_public_ip"] = true
	}
	return body
}

type heartbeatFields struct {
	v4          string
	v6          string
	probeFailed bool
	refreshed   bool
}

func assertHeartbeat(t *testing.T, request map[string]any, want heartbeatFields) {
	t.Helper()
	if got, _ := request["public_ip"].(string); got != want.v4 {
		t.Errorf("public_ip=%q want %q", got, want.v4)
	}
	if got, _ := request["public_ipv6"].(string); got != want.v6 {
		t.Errorf("public_ipv6=%q want %q", got, want.v6)
	}
	if got := request["public_ipv6_probe_failed"] == true; got != want.probeFailed {
		t.Errorf("public_ipv6_probe_failed=%v want %v", request["public_ipv6_probe_failed"], want.probeFailed)
	}
	if got := request["public_ip_refreshed"] == true; got != want.refreshed {
		t.Errorf("public_ip_refreshed=%v want %v", request["public_ip_refreshed"], want.refreshed)
	}
}

func mustHeartbeat(t *testing.T, loop *Loop) {
	t.Helper()
	if err := loop.HeartbeatOnce(context.Background()); err != nil {
		t.Fatalf("heartbeat: %v", err)
	}
}

func refreshState(loop *Loop) (pending, ack bool) {
	loop.mu.Lock()
	defer loop.mu.Unlock()
	return loop.publicIPRefreshPending, loop.publicIPRefreshAckPending
}

// setLastPublicIPRefresh moves the last forced probe `ago` into the past,
// which decides whether the rate-limit window counts as elapsed.
func setLastPublicIPRefresh(loop *Loop, ago time.Duration) {
	loop.mu.Lock()
	loop.lastPublicIPRefresh = time.Now().Add(-ago)
	loop.mu.Unlock()
}

func recordHeartbeatNudges(loop *Loop) func() int {
	var nudges atomic.Int32
	loop.mu.Lock()
	loop.nudgeHeartbeat = func() { nudges.Add(1) }
	loop.mu.Unlock()
	return func() int { return int(nudges.Load()) }
}

func TestHeartbeatForcedProbeReportsRefreshedAddressesOnce(t *testing.T) {
	probe := newProbeStub(t)
	loop, sent := newRefreshTestLoop(t, func(n int) (map[string]any, int) {
		return heartbeatResponse(n == 1), http.StatusOK
	})
	loop.publicIP = probe.provider()

	mustHeartbeat(t, loop)
	probe.set(probeNewV4, probeNewV6)
	mustHeartbeat(t, loop)
	mustHeartbeat(t, loop)

	requests := sent.all()
	if len(requests) != 3 {
		t.Fatalf("expected 3 heartbeats, got %d", len(requests))
	}
	assertHeartbeat(t, requests[0], heartbeatFields{v4: probeTestV4, v6: probeTestV6})
	assertHeartbeat(t, requests[1], heartbeatFields{v4: probeNewV4, v6: probeNewV6, refreshed: true})
	assertHeartbeat(t, requests[2], heartbeatFields{v4: probeNewV4, v6: probeNewV6})
	if v4, v6 := probe.hits(); v4 != 2 || v6 != 2 {
		t.Fatalf("only the forced heartbeat may re-probe, got v4=%d v6=%d requests", v4, v6)
	}
	if pending, ack := refreshState(loop); pending || ack {
		t.Fatalf("refresh state must settle after the report, got pending=%v ack=%v", pending, ack)
	}
}

func TestHeartbeatCommandNudgesRunOnce(t *testing.T) {
	loop, sent := newRefreshTestLoop(t, func(n int) (map[string]any, int) {
		// The panel commands on the first response and again later, the way a
		// second request from the administrator would arrive.
		return heartbeatResponse(n == 1 || n == 3), http.StatusOK
	})
	nudges := recordHeartbeatNudges(loop)

	mustHeartbeat(t, loop)
	if got := nudges(); got != 1 {
		t.Fatalf("a refresh command must request one immediate heartbeat, got %d", got)
	}

	// Without a provider there is nothing to re-probe, yet the completion is
	// still reported so the panel can finish the wait.
	mustHeartbeat(t, loop)
	requests := sent.all()
	assertHeartbeat(t, requests[1], heartbeatFields{refreshed: true})
	if got := nudges(); got != 1 {
		t.Fatalf("a heartbeat that carries no command must not wake the loop, got %d wake-ups", got)
	}

	setLastPublicIPRefresh(loop, publicIPRefreshMinInterval+time.Second)
	mustHeartbeat(t, loop)
	if got := nudges(); got != 2 {
		t.Fatalf("a command outside the rate-limit window must wake the loop, got %d wake-ups", got)
	}
	assertHeartbeat(t, sent.all()[2], heartbeatFields{})
}

func TestHeartbeatCommandWithinRateLimitWindowIsKeptForLater(t *testing.T) {
	probe := newProbeStub(t)
	loop, sent := newRefreshTestLoop(t, func(int) (map[string]any, int) {
		return heartbeatResponse(true), http.StatusOK
	})
	nudges := recordHeartbeatNudges(loop)
	loop.publicIP = probe.provider()

	mustHeartbeat(t, loop)
	mustHeartbeat(t, loop)
	if pending, _ := refreshState(loop); !pending {
		t.Fatal("a command arriving inside the rate-limit window must be kept")
	}
	if got := nudges(); got != 1 {
		t.Fatalf("a command arriving inside the rate-limit window must not wake the loop, got %d wake-ups", got)
	}

	setLastPublicIPRefresh(loop, 0)
	mustHeartbeat(t, loop)
	if v4, v6 := probe.hits(); v4 != 2 || v6 != 2 {
		t.Fatalf("a regular heartbeat inside the window must not probe, got v4=%d v6=%d requests", v4, v6)
	}
	if pending, _ := refreshState(loop); !pending {
		t.Fatal("the kept command must survive a regular heartbeat inside the window")
	}

	setLastPublicIPRefresh(loop, publicIPRefreshMinInterval+time.Second)
	mustHeartbeat(t, loop)
	requests := sent.all()
	if len(requests) != 4 {
		t.Fatalf("expected 4 heartbeats, got %d", len(requests))
	}
	assertHeartbeat(t, requests[3], heartbeatFields{v4: probeTestV4, v6: probeTestV6, refreshed: true})
	if v4, v6 := probe.hits(); v4 != 3 || v6 != 3 {
		t.Fatalf("the first heartbeat after the window must take the kept command, got v4=%d v6=%d requests", v4, v6)
	}
	if got := nudges(); got != 1 {
		t.Fatalf("only the first command may wake the loop, got %d wake-ups", got)
	}
	if _, ack := refreshState(loop); ack {
		t.Fatal("the reported probe must not be reported twice")
	}
}

func TestHeartbeatRefreshedReportSurvivesSendFailure(t *testing.T) {
	probe := newProbeStub(t)
	loop, sent := newRefreshTestLoop(t, func(n int) (map[string]any, int) {
		if n == 2 {
			return map[string]any{"error": map[string]string{"code": "invalid_request", "message": "rejected"}}, http.StatusBadRequest
		}
		return heartbeatResponse(n == 1), http.StatusOK
	})
	loop.publicIP = probe.provider()

	mustHeartbeat(t, loop)
	probe.set(probeNewV4, probeNewV6)
	mustHeartbeat(t, loop)
	if _, ack := refreshState(loop); !ack {
		t.Fatal("a forced probe the panel did not accept must stay pending acknowledgement")
	}
	if v4, v6 := probe.hits(); v4 != 2 || v6 != 2 {
		t.Fatalf("the forced heartbeat must probe once, got v4=%d v6=%d requests", v4, v6)
	}

	mustHeartbeat(t, loop)
	mustHeartbeat(t, loop)

	requests := sent.all()
	if len(requests) != 4 {
		t.Fatalf("expected 4 heartbeats, got %d", len(requests))
	}
	assertHeartbeat(t, requests[2], heartbeatFields{v4: probeNewV4, v6: probeNewV6, refreshed: true})
	assertHeartbeat(t, requests[3], heartbeatFields{v4: probeNewV4, v6: probeNewV6})
	if v4, v6 := probe.hits(); v4 != 2 || v6 != 2 {
		t.Fatalf("the re-report must reuse the probe result instead of probing again, got v4=%d v6=%d requests", v4, v6)
	}
	if pending, ack := refreshState(loop); pending || ack {
		t.Fatalf("refresh state must settle once the report is accepted, got pending=%v ack=%v", pending, ack)
	}
}

func TestHeartbeatForcedProbeFailureKeepsConfirmedAddresses(t *testing.T) {
	probe := newProbeStub(t)
	loop, sent := newRefreshTestLoop(t, func(n int) (map[string]any, int) {
		return heartbeatResponse(n == 1), http.StatusOK
	})
	loop.publicIP = probe.provider()

	mustHeartbeat(t, loop)

	// The re-probe fails: the v4 endpoint errors out and the v6 one answers
	// with an address of the wrong family.
	probe.setFail(true, false)
	probe.set(probeNewV4, probeTestV4)
	mustHeartbeat(t, loop)
	assertHeartbeat(t, sent.all()[1], heartbeatFields{
		v4: probeTestV4, v6: probeTestV6, probeFailed: true, refreshed: true,
	})

	// Losing the IPv6 route altogether is a definitive "no IPv6" again,
	// while the last confirmed v4 address keeps being reported.
	withIPv6Route(loop.publicIP, false)
	mustHeartbeat(t, loop)
	assertHeartbeat(t, sent.all()[2], heartbeatFields{v4: probeTestV4})
}

func TestRunProbesPublicIPImmediatelyOnHeartbeatCommand(t *testing.T) {
	probe := newProbeStub(t)
	forced := make(chan struct{})
	loop, sent := newRefreshTestLoop(t, func(n int) (map[string]any, int) {
		if n == 2 {
			close(forced)
		}
		return heartbeatResponse(n == 1), http.StatusOK
	})
	loop.publicIP = probe.provider()
	loop.cfg.HeartbeatInterval = time.Hour

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- loop.Run(ctx) }()

	// The startup heartbeat is answered with the command; with a one-hour
	// heartbeat period only the wake-up can deliver the second heartbeat.
	select {
	case <-forced:
	case <-time.After(2 * time.Second):
		t.Fatal("the refresh command must trigger an immediate heartbeat")
	}
	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("run: %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Run did not stop after cancellation")
	}

	requests := sent.all()
	if len(requests) != 2 {
		t.Fatalf("expected the startup heartbeat and the forced one, got %d", len(requests))
	}
	assertHeartbeat(t, requests[0], heartbeatFields{v4: probeTestV4, v6: probeTestV6})
	assertHeartbeat(t, requests[1], heartbeatFields{v4: probeTestV4, v6: probeTestV6, refreshed: true})
	if v4, v6 := probe.hits(); v4 != 2 || v6 != 2 {
		t.Fatalf("the forced heartbeat must re-probe each family once, got v4=%d v6=%d requests", v4, v6)
	}
}
