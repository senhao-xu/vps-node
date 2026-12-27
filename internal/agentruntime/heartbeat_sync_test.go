package agentruntime

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"vps-node/internal/agentclient"
	"vps-node/internal/agentstate"
	"vps-node/internal/config"
	kernelsingbox "vps-node/internal/kernel/singbox"
)

type syncControlKernel struct {
	stubKernel
	ctlMu         sync.Mutex
	visitsEnabled []bool
	peerIPs       []map[int64][]string
}

func (k *syncControlKernel) SetVisitsEnabled(enabled bool) {
	k.ctlMu.Lock()
	k.visitsEnabled = append(k.visitsEnabled, enabled)
	k.ctlMu.Unlock()
}

func (k *syncControlKernel) SetPeerDeviceIPs(byUser map[int64][]string) {
	k.ctlMu.Lock()
	k.peerIPs = append(k.peerIPs, byUser)
	k.ctlMu.Unlock()
}

func TestHeartbeatSyncsCollectionVisitsAndPeerDeviceIPs(t *testing.T) {
	var (
		mu             sync.Mutex
		panelVisits    = false
		peerIPs        = map[int64][]string{7: {"198.51.100.1", "198.51.100.2"}}
		visitPostCount = 0
	)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/agent/heartbeat":
			mu.Lock()
			v := panelVisits
			peers := peerIPs
			mu.Unlock()
			_ = json.NewEncoder(w).Encode(map[string]any{
				"ok":                         true,
				"server_id":                  1,
				"server_revision":            1,
				"heartbeat_interval_seconds": 30,
				"collection_visits":          v,
				"peer_device_ips":            peers,
			})
		case "/api/agent/devices":
			_ = json.NewEncoder(w).Encode(map[string]any{"accepted": true, "batch_seq": 1, "devices": 0})
		case "/api/agent/visits":
			mu.Lock()
			visitPostCount++
			mu.Unlock()
			_ = json.NewEncoder(w).Encode(map[string]any{"accepted": true, "batch_seq": 1, "records": 1})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	client, err := agentclient.New(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	client.SetKey("test-key")
	kernel := &syncControlKernel{}
	kernel.setVisits([]kernelsingbox.Visit{{
		UserID: 7, NodeID: 1, DestHost: "example.com", DestPort: 443, Network: "tcp", At: time.Now(),
	}})

	loop := NewLoop(LoopOptions{
		Config: &config.Agent{
			PanelURL:   srv.URL,
			AgentKey:   "test-key",
			ServerID:   1,
			Collection: config.Collection{Traffic: true, Visits: true},
		},
		Client: client,
		State:  &agentstate.State{ServerID: 1},
		Kernel: kernel,
	})

	// Heartbeat with collection_visits=false must disable kernel visits, drop
	// any pending visits, forward peer_device_ips, and stop TelemetryOnce from
	// posting /api/agent/visits.
	if err := loop.HeartbeatOnce(context.Background()); err != nil {
		t.Fatalf("heartbeat 1: %v", err)
	}
	loop.TelemetryOnce(context.Background())

	kernel.ctlMu.Lock()
	if len(kernel.visitsEnabled) < 2 || kernel.visitsEnabled[len(kernel.visitsEnabled)-1] != false {
		t.Fatalf("expected kernel SetVisitsEnabled(false), got %v", kernel.visitsEnabled)
	}
	if len(kernel.peerIPs) != 1 || len(kernel.peerIPs[0][7]) != 2 {
		t.Fatalf("expected peer device IPs forwarded, got %+v", kernel.peerIPs)
	}
	kernel.ctlMu.Unlock()

	mu.Lock()
	if visitPostCount != 0 {
		t.Fatalf("visits must not be uploaded when panel disables collection_visits, got %d posts", visitPostCount)
	}
	panelVisits = true
	peerIPs = nil
	mu.Unlock()

	// Turning collection_visits back on must re-enable kernel visits and resume
	// uploading new visits on TelemetryOnce.
	if err := loop.HeartbeatOnce(context.Background()); err != nil {
		t.Fatalf("heartbeat 2: %v", err)
	}
	kernel.setVisits([]kernelsingbox.Visit{{
		UserID: 7, NodeID: 1, DestHost: "resumed.example.com", DestPort: 443, Network: "tcp", At: time.Now(),
	}})
	loop.TelemetryOnce(context.Background())

	kernel.ctlMu.Lock()
	if kernel.visitsEnabled[len(kernel.visitsEnabled)-1] != true {
		t.Fatalf("expected kernel SetVisitsEnabled(true), got %v", kernel.visitsEnabled)
	}
	if len(kernel.peerIPs) != 2 || len(kernel.peerIPs[1]) != 0 {
		t.Fatalf("expected cleared peer device IPs on second heartbeat, got %+v", kernel.peerIPs)
	}
	kernel.ctlMu.Unlock()

	mu.Lock()
	gotPosts := visitPostCount
	mu.Unlock()
	if gotPosts != 1 {
		t.Fatalf("expected 1 visit upload after re-enabling collection_visits, got %d", gotPosts)
	}
}
