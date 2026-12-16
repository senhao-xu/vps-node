package web

import (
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
