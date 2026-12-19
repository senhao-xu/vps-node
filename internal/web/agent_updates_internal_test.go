package web

import (
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"vps-node/internal/agentupdate"
	"vps-node/internal/repo"
)

func updateFleet() (*agentUpdates, []repo.Server, []int64) {
	updates := newAgentUpdates(Options{PanelVersion: "v2.1.0", LoadAgentBundle: func(version, arch string) (agentupdate.Manifest, string, error) {
		return agentupdate.Manifest{Version: version, Arch: arch}, "bundle.gz", nil
	}})
	seenAt := time.Now()
	var servers []repo.Server
	var ids []int64
	for serverID := int64(1); serverID <= 8; serverID++ {
		servers = append(servers, repo.Server{ID: serverID, Status: repo.ServerStatusActive, LastSeenAt: &seenAt, AgentVersion: "v1.0.0"})
		ids = append(ids, serverID)
		updates.heartbeat(serverID, true, heartbeatRequest{UpdateArch: "amd64", Version: "v1.0.0"})
	}
	return updates, servers, ids
}

func TestAgentUpdateConcurrentWaves(test *testing.T) {
	updates, servers, ids := updateFleet()
	var accepted atomic.Int32
	var workers sync.WaitGroup
	for range 8 {
		workers.Go(func() {
			accepted.Add(int32(updates.queue(ids, servers, time.Minute)))
		})
	}
	workers.Wait()
	if int(accepted.Load()) != len(ids) {
		test.Fatalf("expected one task per server, got %d", accepted.Load())
	}
	heartbeat := heartbeatRequest{Version: "v1.0.0", UpdateArch: "amd64"}
	for _, serverID := range ids[:5] {
		command := updates.heartbeat(serverID, true, heartbeat)
		if command == nil || updates.download(serverID, command.TaskID) == "" {
			test.Fatalf("first wave suppressed %d", serverID)
		}
		if updates.heartbeat(6, true, heartbeat) != nil {
			test.Fatal("next wave released early")
		}
		updates.heartbeat(serverID, true, heartbeatRequest{Version: "v2.1.0", UpdateArch: "amd64", UpdateStatus: &agentupdate.Status{TaskID: command.TaskID, State: "success"}})
	}
	if updates.heartbeat(6, true, heartbeat) == nil {
		test.Fatal("second wave blocked after first wave success")
	}
}

func TestAgentUpdateFailureIsolationAndRetry(test *testing.T) {
	for _, failure := range []string{"failed", "rolled_back", "timeout", "arch_changed", "key_reset"} {
		test.Run(failure, func(test *testing.T) {
			updates, servers, ids := updateFleet()
			updates.queue(ids[:7], servers, time.Minute)
			updates.queue(ids[7:], servers, time.Minute)
			heartbeat := heartbeatRequest{Version: "v1.0.0", UpdateArch: "amd64"}
			command := updates.heartbeat(1, true, heartbeat)
			updates.download(1, command.TaskID)
			switch failure {
			case "timeout":
				updates.deadline = time.Now().Add(-time.Second)
			case "arch_changed":
				updates.heartbeat(1, true, heartbeatRequest{Version: "v1.0.0", UpdateArch: "arm64"})
			case "key_reset":
				updates.forget(1)
			default:
				updates.heartbeat(1, true, heartbeatRequest{Version: "v1.0.0", UpdateArch: "amd64", UpdateStatus: &agentupdate.Status{TaskID: command.TaskID, State: failure}})
			}
			if updates.download(1, command.TaskID) != "" {
				test.Fatal("failed download replayed")
			}
			for _, serverID := range ids[1:7] {
				if updates.heartbeat(serverID, true, heartbeat) != nil || updates.latest[serverID].state != "cancelled" {
					test.Fatalf("server %d did not cancel", serverID)
				}
			}
			if updates.heartbeat(8, true, heartbeat) == nil {
				test.Fatal("unrelated batch cancelled")
			}
			updates.heartbeat(1, true, heartbeat)
			if updates.queue(ids[:1], servers, time.Minute) != 1 || updates.latest[1].command.TaskID == command.TaskID {
				test.Fatal("retry must get a fresh task")
			}
			updates.reset()
			if updates.heartbeat(1, true, heartbeat) != nil || len(updates.latest) > 0 || len(updates.waiting) > 0 || len(updates.active) > 0 {
				test.Fatal("task survived restore")
			}
		})
	}
}

func TestAgentUpdateVersionMatchDoesNotCancelBatch(test *testing.T) {
	updates, servers, ids := updateFleet()
	if queued := updates.queue(ids[:6], servers, time.Minute); queued != 6 {
		test.Fatalf("expected 6 queued, got %d", queued)
	}
	heartbeat := heartbeatRequest{Version: "v1.0.0", UpdateArch: "amd64"}
	if cmd := updates.heartbeat(1, true, heartbeatRequest{Version: "v2.1.0", UpdateArch: "amd64"}); cmd != nil {
		test.Fatalf("already-current server should not receive update command: %+v", cmd)
	}
	if updates.latest[1].state != "cancelled" {
		test.Fatalf("expected server 1 cancelled, got %+v", updates.latest[1])
	}
	for _, serverID := range ids[1:5] {
		cmd := updates.heartbeat(serverID, true, heartbeat)
		if cmd == nil {
			test.Fatalf("server %d in same batch was wrongly cancelled", serverID)
		}
		if updates.download(serverID, cmd.TaskID) == "" {
			test.Fatalf("server %d download rejected", serverID)
		}
		updates.heartbeat(serverID, true, heartbeatRequest{Version: "v2.1.0", UpdateArch: "amd64", UpdateStatus: &agentupdate.Status{TaskID: cmd.TaskID, State: "success"}})
	}
	if cmd := updates.heartbeat(6, true, heartbeat); cmd == nil {
		test.Fatal("second wave server in same batch was wrongly cancelled")
	}
}

func TestAgentUpdateCodeCurrent(test *testing.T) {
	for _, tc := range []struct {
		name, panelDigest, agentDigest, panelVersion, agentVersion string
		current                                                    bool
	}{
		{name: "same code, other build version", panelDigest: "aaaa", agentDigest: "aaaa", panelVersion: "v2.1.0", agentVersion: "image-build", current: true},
		{name: "other code, same version string", panelDigest: "aaaa", agentDigest: "bbbb", panelVersion: "v2.1.0", agentVersion: "v2.1.0", current: false},
		{name: "agent without digest is compared by version", panelDigest: "aaaa", agentVersion: "v2.1.0", panelVersion: "v2.1.0", current: true},
		{name: "agent without digest and other version", panelDigest: "aaaa", agentVersion: "v1.0.0", panelVersion: "v2.1.0", current: false},
		{name: "panel without digest is compared by version", agentDigest: "bbbb", panelVersion: "v2.1.0", agentVersion: "v2.1.0", current: true},
		{name: "panel without digest and other version", agentDigest: "aaaa", panelVersion: "v2.1.0", agentVersion: "v1.0.0", current: false},
	} {
		test.Run(tc.name, func(test *testing.T) {
			updates := newAgentUpdates(Options{PanelVersion: tc.panelVersion, AgentDigest: tc.panelDigest})
			if got := updates.codeCurrent(tc.agentDigest, tc.agentVersion); got != tc.current {
				test.Fatalf("codeCurrent=%v, want %v", got, tc.current)
			}
		})
	}
}

func TestAgentUpdateOutdatedNeedsAHeartbeatAndABuildVersion(test *testing.T) {
	panelCode, otherCode := strings.Repeat("a", 64), strings.Repeat("b", 64)
	updates := newAgentUpdates(Options{PanelVersion: "v2.1.0", AgentDigest: panelCode})
	server := serverDTO{ID: 7, AgentVersion: "v1.0.0"}
	if updates.outdated(server) {
		test.Fatal("nothing is known before the first heartbeat in this process")
	}
	updates.heartbeat(7, true, heartbeatRequest{Version: "v1.0.0", Digest: otherCode})
	if !updates.outdated(server) {
		test.Fatal("other Agent code must be outdated")
	}
	updates.heartbeat(7, true, heartbeatRequest{Version: "image-build", Digest: panelCode})
	if updates.outdated(serverDTO{ID: 7, AgentVersion: "image-build"}) {
		test.Fatal("same Agent code must not be outdated because of the version string")
	}
	// Only a well-formed digest is trusted to identify Agent code.
	updates.heartbeat(7, true, heartbeatRequest{Version: "v1.0.0", Digest: "not a digest"})
	if !updates.outdated(server) {
		test.Fatal("a malformed digest falls back to the build version")
	}
	updates.forget(7)
	if updates.outdated(serverDTO{ID: 7, AgentVersion: "v1.0.0"}) {
		test.Fatal("a forgotten server has no reported Agent")
	}
	for _, version := range []string{"", "dev"} {
		unknown := newAgentUpdates(Options{PanelVersion: version, AgentDigest: panelCode})
		unknown.heartbeat(1, true, heartbeatRequest{Version: "v1.0.0", Digest: otherCode})
		if unknown.outdated(serverDTO{ID: 1, AgentVersion: "v1.0.0"}) {
			test.Fatalf("panel build %q cannot tell Agent code", version)
		}
	}
}
