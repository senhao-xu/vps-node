package agentupdate

import (
	"context"
	"io"
	"os"
	"runtime"
	"sync"
	"sync/atomic"
	"syscall"
)

type Manager struct {
	dir             string
	baseBin         string
	version         string
	restart         func()
	reexecPending   atomic.Bool
	mu              sync.Mutex
	state           diskState
	heartbeat       bool
	revision        int64
	applied         bool
	appliedRevision int64
}

// ReexecIfPending re-executes the base binary in place after graceful shutdown
// when a staged update requested a restart in non-Docker (systemd / binary)
// mode. In Docker (/data) mode it returns nil so the container exits cleanly
// and Docker restarts it.
func (manager *Manager) ReexecIfPending() error {
	if manager == nil || !manager.reexecPending.Load() || manager.dir == updateDir {
		return nil
	}
	base := manager.baseBin
	if base == "" {
		base = imagePath
	}
	return syscall.Exec(base, os.Args, os.Environ())
}

func (manager *Manager) Report() (string, *Status) {
	if manager == nil {
		return "", nil
	}
	manager.mu.Lock()
	defer manager.mu.Unlock()
	status := manager.state.Status
	if status.TaskID == "" {
		return runtime.GOARCH, nil
	}
	return runtime.GOARCH, &status
}

func (manager *Manager) Heartbeat(revision int64) bool {
	manager.mu.Lock()
	defer manager.mu.Unlock()
	manager.heartbeat, manager.revision = true, revision
	return manager.confirm()
}

func (manager *Manager) Applied(revision int64) bool {
	manager.mu.Lock()
	defer manager.mu.Unlock()
	manager.applied, manager.appliedRevision = true, revision
	return manager.confirm()
}

func (manager *Manager) confirm() bool {
	next := manager.state
	if !next.Trial || !manager.heartbeat || !manager.applied || manager.appliedRevision < manager.revision {
		return false
	}
	next.Current, next.Previous, next.Candidate = next.Candidate, next.Current, nil
	next.Trial = false
	next.Status.State = "success"
	if next.save(manager.dir) != nil {
		return false
	}
	manager.state = next
	return true
}

type Download func(context.Context, string) (io.ReadCloser, error)

func (manager *Manager) Start(ctx context.Context, taskID, target string, manifest Manifest, download Download, notify func()) {
	manager.mu.Lock()
	state := manager.state
	if !ValidTaskID(taskID) || taskID == state.Status.TaskID || state.Candidate != nil || state.Status.State == "downloading" {
		manager.mu.Unlock()
		return
	}
	manager.state.Status = Status{TaskID: taskID, State: "downloading"}
	if err := manager.state.save(manager.dir); err != nil {
		manager.state.Status.State = "failed"
		manager.mu.Unlock()
		if notify != nil {
			notify()
		}
		return
	}
	manager.mu.Unlock()
	go func() {
		success := manager.stage(ctx, taskID, target, manifest, download, state.Current)
		if success {
			manager.reexecPending.Store(true)
			manager.restart()
			return
		}
		manager.mu.Lock()
		manager.state.Status.State = "failed"
		_ = manager.state.save(manager.dir)
		manager.mu.Unlock()
		if notify != nil {
			notify()
		}
	}()
}

func (manager *Manager) stage(ctx context.Context, taskID, target string, manifest Manifest, download Download, current *installation) bool {
	if manager.version == target || isDowngrade(manager.version, target) || Verify(manifest, target, runtime.GOARCH) != nil {
		return false
	}
	stream, err := download(ctx, taskID)
	if err != nil {
		return false
	}
	defer stream.Close()
	candidate := &installation{Manifest: manifest, Alternate: current != nil && !current.Alternate}
	err = replaceFile(candidate.path(manager.dir), 0500, func(destination io.Writer) error {
		return Extract(manifest, stream, destination)
	})
	if err != nil || ctx.Err() != nil {
		return false
	}
	manager.mu.Lock()
	defer manager.mu.Unlock()
	next := manager.state
	next.Previous, next.Candidate = nil, candidate
	next.Status.State = "restarting"
	if next.save(manager.dir) != nil {
		return false
	}
	manager.state = next
	return true
}
