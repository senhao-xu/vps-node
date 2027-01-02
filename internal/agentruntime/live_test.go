package agentruntime

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"vps-node/internal/agentclient"
	"vps-node/internal/agentstate"
	"vps-node/internal/config"
)

// liveStubKernel blocks the first speed-test dial until the test releases it,
// so a config swap can land while the measurement is still running.
type liveStubKernel struct {
	stubKernel
	started chan struct{}
	release chan struct{}
	once    sync.Once
}

func (k *liveStubKernel) Activity(bool, bool) agentstate.LiveReport {
	return agentstate.LiveReport{}
}

func (k *liveStubKernel) Disconnect([]string) {}

func (k *liveStubKernel) DialProbe(context.Context, string, string) (net.Conn, error) {
	k.once.Do(func() { close(k.started) })
	<-k.release
	return nil, errors.New("probe disabled")
}

func TestRunLiveDropsSpeedResultFromRetiredGeneration(t *testing.T) {
	var mu sync.Mutex
	var reports []agentstate.LiveReport
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/agent/live" {
			http.NotFound(w, r)
			return
		}
		var report agentstate.LiveReport
		_ = json.NewDecoder(r.Body).Decode(&report)
		mu.Lock()
		reports = append(reports, report)
		first := len(reports) == 1
		mu.Unlock()
		var cmd agentstate.LiveCommands
		if first {
			cmd.Test = &agentstate.SpeedTask{ID: "task-1", Tag: "inbound-1"}
		}
		_ = json.NewEncoder(w).Encode(cmd)
	}))
	defer srv.Close()

	client, err := agentclient.New(srv.URL)
	if err != nil {
		t.Fatalf("client: %v", err)
	}
	kernel := &liveStubKernel{started: make(chan struct{}), release: make(chan struct{})}
	loop := NewLoop(LoopOptions{
		Config: &config.Agent{Collection: config.Collection{Traffic: true}},
		Client: client,
		State:  &agentstate.State{AppliedRevision: 1, AppliedGeneration: "gen-1"},
		Kernel: kernel,
		Logger: slog.New(slog.NewTextHandler(io.Discard, nil)),
	})
	loop.mu.Lock()
	loop.liveEnabled = true
	loop.liveGeneration = "gen-1"
	loop.mu.Unlock()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go loop.runLive(ctx)

	select {
	case <-kernel.started:
	case <-time.After(30 * time.Second):
		t.Fatal("the speed test never started")
	}

	// The config is swapped while the measurement is still in flight.
	loop.mu.Lock()
	loop.liveGeneration = "gen-2"
	loop.state.AppliedGeneration = "gen-2"
	loop.mu.Unlock()
	close(kernel.release)

	deadline := time.Now().Add(45 * time.Second)
	for {
		mu.Lock()
		swapped := 0
		for _, report := range reports {
			if report.Generation != "gen-2" {
				continue
			}
			swapped++
			if report.Result != nil {
				mu.Unlock()
				t.Fatalf("a result measured under the retired generation was reported as gen-2: %+v", report.Result)
			}
		}
		mu.Unlock()
		if swapped > 0 {
			return
		}
		if time.Now().After(deadline) {
			t.Fatal("no live report was sent after the generation swap")
		}
		time.Sleep(20 * time.Millisecond)
	}
}
