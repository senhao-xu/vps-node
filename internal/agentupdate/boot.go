package agentupdate

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"syscall"
)

const (
	imagePath  = "/usr/local/bin/panel-agent"
	updateDir  = "/data"
	baseBinEnv = "_PANEL_AGENT_BASE_BIN"
)

func resolveUpdateDir() string {
	raw := strings.TrimSpace(os.Getenv("AGENT_UPDATE_DIR"))
	if raw == "" {
		return ""
	}
	if !filepath.IsAbs(raw) {
		return ""
	}
	// Linux reports the resolved executable path for both the agent and
	// its watchdog. Compare slots against the same physical directory.
	dir, err := filepath.EvalSymlinks(raw)
	if err != nil || dir == "/" {
		return ""
	}
	return dir
}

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

// execMountAllowedFrom checks whether the deepest mount covering dir in
// /proc/self/mountinfo is mounted rw and without noexec. Used for non-Docker
// (systemd / binary) update directories such as /var/lib/panel-agent.
func execMountAllowedFrom(reader io.Reader, dir string) bool {
	target := filepath.Clean(dir)
	if !filepath.IsAbs(target) || target == "/" {
		return false
	}
	scanner := bufio.NewScanner(reader)
	bestLen := -1
	valid := false
	for scanner.Scan() {
		fields := strings.Fields(scanner.Text())
		if len(fields) <= 5 {
			continue
		}
		mp := filepath.Clean(fields[4])
		if mp != "/" && target != mp && !strings.HasPrefix(target, mp+"/") {
			continue
		}
		sep := slices.Index(fields, "-")
		if sep < 6 || sep+2 >= len(fields) {
			continue
		}
		if len(mp) >= bestLen {
			bestLen = len(mp)
			options := "," + fields[5] + ","
			superOptions := "," + fields[len(fields)-1] + ","
			valid = strings.Contains(options, ",rw,") && !strings.Contains(options, ",noexec,") && strings.Contains(superOptions, ",rw,")
		}
	}
	return bestLen >= 0 && valid
}

func updateDirReady(dir string) bool {
	if dir == updateDir {
		return mounted()
	}
	info, err := os.Stat(dir)
	if err != nil || !info.IsDir() {
		return false
	}
	mountFile, err := os.Open("/proc/self/mountinfo")
	if err != nil {
		return false
	}
	defer mountFile.Close()
	if !execMountAllowedFrom(mountFile, dir) {
		return false
	}
	probe, err := os.CreateTemp(dir, ".agent-update-probe-*")
	if err != nil {
		return false
	}
	probeName := probe.Name()
	_ = probe.Close()
	_ = os.Remove(probeName)
	return true
}

func isStagedBinary(path, dir string) bool {
	return path == filepath.Join(dir, "agent-a") || path == filepath.Join(dir, "agent-b")
}

func Boot(version string, restart func()) (*Manager, error) {
	dir := resolveUpdateDir()
	if dir == "" || runtime.GOOS != "linux" || os.Getpid() == 1 || !Enabled() || !updateDirReady(dir) {
		return nil, nil
	}
	path, err := os.Executable()
	if err != nil {
		return nil, err
	}
	if resolved, err := filepath.EvalSymlinks(path); err == nil {
		path = resolved
	}
	baseBin := imagePath
	if !isStagedBinary(path, dir) {
		baseBin = path
	} else if envBase := strings.TrimSpace(os.Getenv(baseBinEnv)); envBase != "" && filepath.IsAbs(envBase) {
		baseBin = envBase
	}
	state, err := readState(dir)
	if !isStagedBinary(path, dir) {
		if err != nil {
			fmt.Fprintln(os.Stderr, "agent update disabled: corrupt state:", err)
			return nil, nil
		}
		state.launch(dir, version, func(targetPath, trialID string) error {
			return launchAgent(baseBin, dir, targetPath, trialID)
		})
	} else {
		running := state.Current
		if state.Trial {
			running = state.Candidate
		}
		if err != nil || running == nil || running.path(dir) != path || running.Manifest.Version != version {
			return nil, errors.New("unexpected agent update version")
		}
		if state.Trial {
			if err := reapWatchdog(); err != nil {
				return nil, err
			}
		}
	}
	return &Manager{dir: dir, baseBin: baseBin, version: version, state: state, restart: restart}, nil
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
		// If the base binary itself has been upgraded past the last OTA
		// binary stored in dir, boot the newer binary directly and retire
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

func launchAgent(baseBin, dir, path, trialID string) error {
	env := withEnv(os.Environ(), baseBinEnv, baseBin)
	if trialID == "" {
		return syscall.Exec(path, os.Args, env)
	}
	watchdog, err := startWatchdog(baseBin, dir, trialID)
	if err != nil {
		return err
	}
	env = withEnv(env, watchdogPID, os.Getenv(watchdogPID))
	err = syscall.Exec(path, os.Args, env)
	_ = os.Unsetenv(watchdogPID)
	_ = watchdog.Kill()
	_, _ = watchdog.Wait()
	return err
}

func withEnv(environ []string, key, value string) []string {
	prefix := key + "="
	out := make([]string, 0, len(environ)+1)
	replaced := false
	for _, kv := range environ {
		if strings.HasPrefix(kv, prefix) {
			if !replaced {
				out = append(out, prefix+value)
				replaced = true
			}
			continue
		}
		out = append(out, kv)
	}
	if !replaced {
		out = append(out, prefix+value)
	}
	return out
}
