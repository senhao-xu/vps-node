package agentupdate

import (
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
)

type Status struct {
	TaskID string `json:"task_id"`
	State  string `json:"state"`
}

func ValidTaskID(taskID string) bool {
	if len(taskID) != 32 {
		return false
	}
	_, err := hex.DecodeString(taskID)
	return err == nil
}

type installation struct {
	Manifest  Manifest `json:"manifest"`
	Alternate bool     `json:"alternate"`
}

func (installed installation) path(dir string) string {
	if installed.Alternate {
		return filepath.Join(dir, "agent-b")
	}
	return filepath.Join(dir, "agent-a")
}

type diskState struct {
	Current   *installation `json:"current,omitempty"`
	Previous  *installation `json:"previous,omitempty"`
	Candidate *installation `json:"candidate,omitempty"`
	Trial     bool          `json:"trial,omitempty"`
	Status    Status        `json:"status"`
}

func readState(dir string) (diskState, error) {
	file, err := os.Open(filepath.Join(dir, "update.json"))
	if errors.Is(err, os.ErrNotExist) {
		return diskState{}, nil
	}
	if err != nil {
		return diskState{}, err
	}
	defer file.Close()
	data, err := io.ReadAll(io.LimitReader(file, 16384))
	if err != nil {
		return diskState{}, err
	}
	var state diskState
	if len(data) == 16384 || json.Unmarshal(data, &state) != nil || !ValidTaskID(state.Status.TaskID) {
		return diskState{}, errors.New("invalid update state")
	}
	if state.Candidate != nil {
		if state.Status.State != "restarting" || state.Current != nil && state.Current.Alternate == state.Candidate.Alternate {
			return diskState{}, errors.New("invalid update candidate")
		}
	} else if state.Trial || state.Status.State == "restarting" {
		return diskState{}, errors.New("missing update candidate")
	}
	return state, nil
}

func (state diskState) save(dir string) error {
	return replaceFile(filepath.Join(dir, "update.json"), 0600, func(destination io.Writer) error {
		return json.NewEncoder(destination).Encode(state)
	})
}

func replaceFile(path string, mode os.FileMode, write func(io.Writer) error) error {
	temporary := path + ".tmp"
	if err := os.Remove(temporary); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	file, err := os.OpenFile(temporary, os.O_WRONLY|os.O_CREATE|os.O_EXCL, mode)
	if err != nil {
		return err
	}
	defer os.Remove(temporary)
	err = write(file)
	if err == nil {
		err = file.Sync()
	}
	if closeErr := file.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	if err = os.Rename(temporary, path); err != nil {
		return err
	}
	directory, err := os.Open(filepath.Dir(path))
	if err != nil {
		return err
	}
	defer directory.Close()
	return directory.Sync()
}

func (state *diskState) rollback() {
	state.Status.State = "rolled_back"
	state.Trial = false
	state.Candidate = nil
}
