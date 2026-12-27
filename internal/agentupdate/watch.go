package agentupdate

import (
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"time"
)

const watchdogPID = "_PANEL_AGENT_WATCHDOG_PID"

func startWatchdog(baseBin, dir, taskID string) (*os.Process, error) {
	if baseBin == "" {
		baseBin = imagePath
	}
	if dir == "" {
		dir = updateDir
	}
	process, err := os.StartProcess(baseBin, []string{baseBin, "--watch-agent-trial", taskID}, &os.ProcAttr{
		Env:   []string{"AGENT_UPDATE_DIR=" + dir},
		Files: []*os.File{os.Stdin, os.Stdout, os.Stderr},
	})
	if err != nil {
		return nil, err
	}
	if err = os.Setenv(watchdogPID, strconv.Itoa(process.Pid)); err != nil {
		_ = process.Kill()
		_, _ = process.Wait()
		return nil, err
	}
	return process, nil
}

func reapWatchdog() error {
	pid, err := strconv.Atoi(os.Getenv(watchdogPID))
	if err != nil || pid < 2 {
		return errors.New("missing trial watchdog")
	}
	_ = os.Unsetenv(watchdogPID)
	process, err := os.FindProcess(pid)
	if err != nil {
		return err
	}
	go func() { _, _ = process.Wait() }()
	return nil
}

func RunWatchdog() bool {
	if len(os.Args) != 3 || os.Args[1] != "--watch-agent-trial" || !ValidTaskID(os.Args[2]) {
		return false
	}
	dir := resolveUpdateDir()
	if dir == "" {
		dir = updateDir
	}
	parentID := os.Getppid()
	if parentID <= 1 {
		return true
	}
	parent, err := os.FindProcess(parentID)
	if err != nil {
		return true
	}
	defer parent.Release()
	deadline := time.Now().Add(120 * time.Second)
	slotA := filepath.Join(dir, "agent-a")
	slotB := filepath.Join(dir, "agent-b")
	for os.Getppid() == parentID {
		if !trialPending(dir, os.Args[2]) {
			return true
		}
		if time.Now().After(deadline) {
			path, _ := os.Readlink("/proc/" + strconv.Itoa(parentID) + "/exe")
			if path == slotA || path == slotB {
				_ = parent.Kill()
			}
			return true
		}
		time.Sleep(250 * time.Millisecond)
	}
	return true
}

func trialPending(dir, taskID string) bool {
	state, err := readState(dir)
	return err != nil || state.Trial && state.Status.TaskID == taskID
}
