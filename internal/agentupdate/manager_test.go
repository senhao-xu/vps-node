package agentupdate

import (
	"bytes"
	"compress/gzip"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

const testTaskID = "fedcba98765432100123456789abcdef"

func compressedStream(body []byte) io.ReadCloser {
	var buffer bytes.Buffer
	gzipWriter := gzip.NewWriter(&buffer)
	_, _ = gzipWriter.Write(body)
	_ = gzipWriter.Close()
	return io.NopCloser(&buffer)
}

func loadUpdateState(tester *testing.T, dir string) diskState {
	tester.Helper()
	state, err := readState(dir)
	if err != nil {
		tester.Fatal(err)
	}
	return state
}

func stagedUpdate(tester *testing.T) (string, diskState) {
	tester.Helper()
	dir := tester.TempDir()
	changed := make(chan string, 2)
	manager := &Manager{dir: dir, version: "v1.0.0", restart: func() { changed <- "restart" }}
	body := []byte("test agent")
	manifest := signedFixture(tester, "v2.0.0", body)
	var downloads atomic.Int32
	download := func(context.Context, string) (io.ReadCloser, error) {
		downloads.Add(1)
		return compressedStream(body), nil
	}
	for range 2 {
		manager.Start(tester.Context(), testTaskID, "v2.0.0", manifest, download, func() { changed <- "failed" })
	}
	select {
	case result := <-changed:
		if result != "restart" || downloads.Load() != 1 {
			tester.Fatalf("result=%s, downloads=%d", result, downloads.Load())
		}
	case <-time.After(3 * time.Second):
		tester.Fatal("no update result")
	}
	state := loadUpdateState(tester, dir)
	if state.Current != nil || state.Candidate == nil || state.Trial || state.Status.State != "restarting" {
		tester.Fatalf("invalid staged state %+v", state)
	}
	return dir, state
}

func TestUpdateLaunchAndConfirm(tester *testing.T) {
	dir, state := stagedUpdate(tester)
	var launched bool
	state.launch(dir, "v1.0.0", func(path, trial string) error {
		if !loadUpdateState(tester, dir).Trial || trial != testTaskID || path != filepath.Join(dir, "agent-a") {
			tester.Fatal("trial not recorded before exec")
		}
		launched = true
		return nil
	})
	manager := &Manager{dir: dir, state: loadUpdateState(tester, dir)}
	if !launched || !trialPending(dir, testTaskID) || manager.Heartbeat(3) || manager.Applied(2) || !manager.Applied(3) || manager.Heartbeat(3) {
		tester.Fatal("confirmation must require both heartbeat and current config")
	}
	confirmed := loadUpdateState(tester, dir)
	if trialPending(dir, testTaskID) || confirmed.Current == nil || confirmed.Candidate != nil || confirmed.Status.State != "success" {
		tester.Fatalf("bad confirmation %+v", confirmed)
	}
	arch, report := manager.Report()
	if arch != runtime.GOARCH || report == nil || *report != confirmed.Status {
		tester.Fatalf("bad confirmation report %q %+v", arch, report)
	}
	var execPath string
	confirmed.launch(dir, "v1.0.0", func(path, trial string) error {
		if trial != "" {
			tester.Error("confirmed version should not repeat trial")
		}
		execPath = path
		return nil
	})
	if execPath != filepath.Join(dir, "agent-a") {
		tester.Fatalf("unexpected confirmed executable %q", execPath)
	}
}

func TestUpdateInterruptedDownloadAndInvalidState(tester *testing.T) {
	dir := tester.TempDir()
	state := diskState{Status: Status{TaskID: testTaskID, State: "downloading"}}
	if err := state.save(dir); err != nil {
		tester.Fatal(err)
	}
	state.launch(dir, "v1.0.0", func(path, trial string) error {
		tester.Fatal("interrupted download must not run")
		return nil
	})
	if saved := loadUpdateState(tester, dir); saved.Status.State != "failed" {
		tester.Fatal("expected failed state on reboot")
	}
	state.Trial = true
	if err := state.save(dir); err != nil {
		tester.Fatal(err)
	}
	if _, err := readState(dir); err == nil {
		tester.Fatal("trial without candidate accepted")
	}
}

func TestUpdateLaunchFallsBack(tester *testing.T) {
	for _, mode := range []string{"trial_crash", "corrupt", "exec_failure"} {
		tester.Run(mode, func(tester *testing.T) {
			dir, state := stagedUpdate(tester)
			state.Current = &installation{Manifest: state.Candidate.Manifest, Alternate: true}
			if err := os.WriteFile(state.Current.path(dir), []byte("test agent"), 0500); err != nil {
				tester.Fatal(err)
			}
			if mode == "trial_crash" {
				state.Trial = true
			} else if mode == "corrupt" {
				if err := os.Remove(state.Candidate.path(dir)); err != nil {
					tester.Fatal(err)
				}
			}
			var executed []string
			state.launch(dir, "v1.0.0", func(path, trial string) error {
				executed = append(executed, filepath.Base(path))
				if trial != "" {
					return errors.New("could not start candidate")
				}
				return nil
			})
			saved := loadUpdateState(tester, dir)
			if saved.Trial || saved.Status.State != "rolled_back" || saved.Candidate != nil || saved.Current == nil || !saved.Current.Alternate {
				tester.Fatalf("did not preserve stable build %+v", saved)
			}
			if len(executed) == 0 || executed[len(executed)-1] != "agent-b" || mode != "exec_failure" && len(executed) != 1 {
				tester.Fatalf("invalid execution sequence %q", executed)
			}
		})
	}
}

func TestUpdateFailurePreservesCurrent(tester *testing.T) {
	for _, mode := range []string{"mismatch", "network", "corrupt", "same_version", "downgrade"} {
		tester.Run(mode, func(tester *testing.T) {
			manifest := signedFixture(tester, "v2.0.0", []byte("valid"))
			dir := tester.TempDir()
			current := &installation{Manifest: manifest}
			if err := os.WriteFile(current.path(dir), []byte("stable"), 0500); err != nil {
				tester.Fatal(err)
			}
			finished := make(chan bool, 1)
			manager := &Manager{version: "v1.0.0", dir: dir, restart: func() { finished <- false }, state: diskState{Current: current}}
			target := "v2.0.0"
			if mode == "mismatch" {
				target = "v3.0.0"
			} else if mode == "same_version" {
				manager.version = target
			} else if mode == "downgrade" {
				manager.version = "v2.1.0"
			}
			manager.Start(tester.Context(), testTaskID, target, manifest, func(context.Context, string) (io.ReadCloser, error) {
				if mode == "mismatch" || mode == "same_version" || mode == "downgrade" {
					tester.Error("downloaded mismatched, already installed, or downgraded version")
				}
				if mode == "network" {
					return nil, io.ErrUnexpectedEOF
				}
				return compressedStream([]byte("wrong")), nil
			}, func() { finished <- true })
			select {
			case failed := <-finished:
				if !failed {
					tester.Fatal("should not restart")
				}
			case <-time.After(3 * time.Second):
				tester.Fatal("no failure report")
			}
			contents, err := os.ReadFile(current.path(dir))
			state := loadUpdateState(tester, dir)
			if err != nil || string(contents) != "stable" || state.Current == nil || state.Candidate != nil || state.Status.State != "failed" {
				tester.Fatalf("invalid state after failed update %+v", state)
			}
		})
	}
}

func TestStartSaveFailureUnlocksBeforeNotify(tester *testing.T) {
	notDir := filepath.Join(tester.TempDir(), "not-a-dir")
	if err := os.WriteFile(notDir, []byte("x"), 0600); err != nil {
		tester.Fatal(err)
	}
	manager := &Manager{dir: notDir, version: "v1.0.0"}
	manifest := signedFixture(tester, "v2.0.0", []byte("body"))
	notified := false
	manager.Start(tester.Context(), testTaskID, "v2.0.0", manifest, nil, func() {
		_, status := manager.Report()
		if status == nil || status.State != "failed" || status.TaskID != testTaskID {
			tester.Fatalf("unexpected status in notify callback: %+v", status)
		}
		notified = true
	})
	if !notified {
		tester.Fatal("expected notify callback on initial state save failure")
	}
}

func TestMountedFrom(tester *testing.T) {
	cases := []struct {
		name string
		info string
		want bool
	}{
		{"rw_exec", "100 1 8:1 / /data rw,relatime - ext4 /dev/sda1 rw\n", true},
		{"empty_source_rw", "100 1 0:85 / /data rw,relatime - tmpfs  rw\n", true},
		{"noexec", "100 1 8:1 / /data rw,noexec,relatime - ext4 /dev/sda1 rw\n", false},
		{"mount_ro", "100 1 8:1 / /data ro,relatime - ext4 /dev/sda1 rw\n", false},
		{"superblock_ro", "100 1 8:1 / /data rw,relatime - ext4 /dev/sda1 ro\n", false},
		{"stacked_last_wins_deny", "100 1 8:1 / /data rw,relatime - ext4 /dev/sda1 rw\n101 100 8:2 / /data rw,noexec - ext4 /dev/sdb1 rw\n", false},
		{"stacked_last_wins_allow", "100 1 8:1 / /data rw,noexec - ext4 /dev/sda1 rw\n101 100 8:2 / /data rw,relatime - ext4 /dev/sdb1 rw\n", true},
		{"missing", "100 1 8:1 / / rw,relatime - ext4 /dev/sda1 rw\n", false},
	}
	for _, tc := range cases {
		tester.Run(tc.name, func(tester *testing.T) {
			if got := mountedFrom(strings.NewReader(tc.info)); got != tc.want {
				tester.Fatalf("mountedFrom=%v, want %v", got, tc.want)
			}
		})
	}
}

func TestUpdateLaunchSkipsOlderSlotAfterImageUpgrade(tester *testing.T) {
	dir := tester.TempDir()
	body := []byte("older ota agent")
	manifest := signedFixture(tester, "v1.1.0", body)
	current := &installation{Manifest: manifest}
	if err := os.WriteFile(current.path(dir), body, 0500); err != nil {
		tester.Fatal(err)
	}
	state := diskState{
		Current: current,
		Status:  Status{TaskID: testTaskID, State: "success"},
	}
	if err := state.save(dir); err != nil {
		tester.Fatal(err)
	}
	state.launch(dir, "v1.2.0", func(path, trial string) error {
		tester.Fatalf("upgraded image must not exec older slot %q", path)
		return nil
	})
	saved := loadUpdateState(tester, dir)
	if saved.Current != nil || saved.Previous != nil {
		tester.Fatalf("stale slots should be retired after image upgrade, got %+v", saved)
	}
}
