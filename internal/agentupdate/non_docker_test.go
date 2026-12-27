package agentupdate

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestExecMountAllowedFrom(t *testing.T) {
	mountinfo := strings.Join([]string{
		"20 1 8:1 / / rw,relatime shared:1 - ext4 /dev/sda1 rw",
		"21 20 0:19 / /var/lib/noexec rw,noexec,relatime shared:2 - tmpfs tmpfs rw",
		"22 20 0:20 / /var/lib/readonly ro,relatime shared:3 - ext4 /dev/sdb1 ro",
		"23 20 8:2 / /var/lib/panel-agent rw,relatime shared:4 - ext4 /dev/sdc1 rw",
	}, "\n")

	if !execMountAllowedFrom(strings.NewReader(mountinfo), "/var/lib/panel-agent") {
		t.Fatal("rw exec mount for /var/lib/panel-agent must be allowed")
	}
	if !execMountAllowedFrom(strings.NewReader(mountinfo), "/var/lib/other") {
		t.Fatal("directory inheriting rw exec root mount must be allowed")
	}
	if execMountAllowedFrom(strings.NewReader(mountinfo), "/var/lib/noexec/panel-agent") {
		t.Fatal("directory under noexec mount must be rejected")
	}
	if execMountAllowedFrom(strings.NewReader(mountinfo), "/var/lib/readonly/panel-agent") {
		t.Fatal("directory under read-only mount must be rejected")
	}
	if execMountAllowedFrom(strings.NewReader(mountinfo), "/") {
		t.Fatal("root directory itself must be rejected")
	}
}

func TestUpdateDirectorySymlinkUsesPhysicalSlots(t *testing.T) {
	dir, state := stagedUpdate(t)
	alias := filepath.Join(t.TempDir(), "updates")
	if err := os.Symlink(dir, alias); err != nil {
		t.Fatal(err)
	}
	t.Setenv("AGENT_UPDATE_DIR", alias)
	slot, err := filepath.EvalSymlinks(state.Candidate.path(alias))
	if err != nil {
		t.Fatal(err)
	}
	resolved := resolveUpdateDir()
	if !isStagedBinary(slot, resolved) || state.Candidate.path(resolved) != slot {
		t.Fatalf("slot %q not recognized under %q", slot, resolved)
	}
}

func TestNonDockerVersionAndEnvBundleDir(t *testing.T) {
	if !isDowngrade("1.2.3", "1.2.2") || !isDowngrade("v1.2.3", "1.2.2") || isDowngrade("1.2.2", "v1.2.3") {
		t.Fatal("semver comparison must support optional v prefix")
	}

	dir := t.TempDir()
	body := []byte("systemd-agent-binary")
	manifest := signedFixture(t, "1.5.0", body)
	if err := Verify(manifest, "1.5.0", runtime.GOARCH); err != nil {
		t.Fatalf("Verify must accept non-v release version: %v", err)
	}

	t.Setenv("PANEL_AGENT_UPDATES_DIR", dir)
	base := filepath.Join(dir, runtime.GOARCH)
	rawManifest := `{"version":"` + manifest.Version + `","arch":"` + manifest.Arch + `","size":20,"sha256":"` + manifest.SHA256 + `","signature":"` + manifest.Signature + `"}`
	if err := os.WriteFile(base+".json", []byte(rawManifest), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(base+".gz", []byte("compressed-placeholder"), 0600); err != nil {
		t.Fatal(err)
	}
	got, path, err := LoadBundle("1.5.0", runtime.GOARCH)
	if err != nil || got.Version != "1.5.0" || path != base+".gz" {
		t.Fatalf("LoadBundle with PANEL_AGENT_UPDATES_DIR: got=%+v path=%q err=%v", got, path, err)
	}
}

func TestReexecIfPendingNoopInDockerMode(t *testing.T) {
	m := &Manager{dir: updateDir}
	m.reexecPending.Store(true)
	if err := m.ReexecIfPending(); err != nil {
		t.Fatalf("docker mode ReexecIfPending must be a no-op, got %v", err)
	}
	var nilMgr *Manager
	if err := nilMgr.ReexecIfPending(); err != nil {
		t.Fatalf("nil manager ReexecIfPending must be a no-op, got %v", err)
	}
}
