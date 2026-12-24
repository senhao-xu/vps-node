package agentupdate

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"os"
	"runtime"
	"slices"
	"strings"
	"syscall"
)

const (
	imagePath = "/usr/local/bin/panel-agent"
	updateDir = "/data"
)

func mounted() bool {
	file, err := os.Open("/proc/self/mountinfo")
	if err != nil {
		return false
	}
	defer file.Close()
	return mountedFrom(file)
}

func mountedFrom(reader io.Reader) bool {
	scanner := bufio.NewScanner(reader)
	valid := false
	for scanner.Scan() {
		fields := strings.Fields(scanner.Text())
		if len(fields) <= 5 || fields[4] != updateDir {
			continue
		}
		sep := slices.Index(fields, "-")
		if sep < 6 || sep+2 >= len(fields) {
			valid = false
			continue
		}
		options := "," + fields[5] + ","
		superOptions := "," + fields[len(fields)-1] + ","
		valid = strings.Contains(options, ",rw,") && !strings.Contains(options, ",noexec,") && strings.Contains(superOptions, ",rw,")
	}
	return valid
}

func Boot(version string, restart func()) (*Manager, error) {
	if os.Getenv("AGENT_UPDATE_DIR") != updateDir || runtime.GOOS != "linux" || os.Getpid() == 1 || !Enabled() || !mounted() {
		return nil, nil
	}
	path, err := os.Executable()
	if err != nil {
		return nil, err
	}
	state, err := readState(updateDir)
	if path == imagePath {
		if err != nil {
			fmt.Fprintln(os.Stderr, "agent update disabled: corrupt state:", err)
			return nil, nil
		}
		state.launch(updateDir, version, launchAgent)
	} else {
		running := state.Current
		if state.Trial {
			running = state.Candidate
		}
		if err != nil || running == nil || running.path(updateDir) != path || running.Manifest.Version != version {
			return nil, errors.New("unexpected agent update version")
		}
		if state.Trial {
			if err := reapWatchdog(); err != nil {
				return nil, err
			}
		}
	}
	return &Manager{dir: updateDir, version: version, state: state, restart: restart}, nil
}

func (state *diskState) launch(dir, imageVersion string, execute func(string, string) error) {
	if state.Status.State == "downloading" {
		state.Status.State = "failed"
		_ = state.save(dir)
	}
	if candidate := state.Candidate; candidate != nil {
		if isDowngrade(imageVersion, candidate.Manifest.Version) {
			state.rollback()
			_ = state.save(dir)
		} else {
			path := candidate.path(dir)
			if !state.Trial && VerifyFile(candidate.Manifest, path) == nil {
				state.Trial = true
				if state.save(dir) == nil && execute(path, state.Status.TaskID) == nil {
					return
				}
			}
			state.rollback()
			_ = state.save(dir)
		}
	}
	for state.Current != nil {
		// If the container image itself has been upgraded past the last OTA
		// binary stored in /data, boot the newer image directly and retire
		// stale slots instead of silently reverting to an older release.
		if isDowngrade(imageVersion, state.Current.Manifest.Version) {
			state.Current, state.Previous = nil, nil
			state.Trial = false
			_ = state.save(dir)
			return
		}
		path := state.Current.path(dir)
		if VerifyFile(state.Current.Manifest, path) == nil && execute(path, "") == nil {
			return
		}
		state.Current, state.Previous = state.Previous, nil
		state.rollback()
		_ = state.save(dir)
	}
}

func launchAgent(path, trialID string) error {
	if trialID == "" {
		return syscall.Exec(path, os.Args, os.Environ())
	}
	watchdog, err := startWatchdog(trialID)
	if err != nil {
		return err
	}
	err = syscall.Exec(path, os.Args, os.Environ())
	_ = os.Unsetenv(watchdogPID)
	_ = watchdog.Kill()
	_, _ = watchdog.Wait()
	return err
}
