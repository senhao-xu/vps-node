package deploy

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

// Limit install tests to the mocks and the file utilities they need. A new
// installer dependency must never fall through to the host package manager.
func installerPath(t *testing.T, dir string) string {
	t.Helper()
	for _, name := range []string{"awk", "cat", "chmod", "cp", "dirname", "install", "mkdir", "mktemp", "rm", "sed", "sha256sum", "touch", "tr"} {
		binary, err := exec.LookPath(name)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(binary, filepath.Join(dir, name)); err != nil {
			t.Fatal(err)
		}
	}
	return "PATH=" + dir
}

func TestInstallerReleaseSelectionAndRequiredCredentials(t *testing.T) {
	for _, tc := range []struct {
		name, version, mirror, arch, wantURL string
		credentials                          bool
	}{
		{name: "latest-amd64", arch: "x86_64", credentials: true, wantURL: "https://github.com/senhao-xu/vps-node/releases/latest/download/panel-agent-latest-linux-amd64.tar.gz"},
		{name: "pinned-arm64", version: "1.2.3", arch: "aarch64", credentials: true, wantURL: "https://github.com/senhao-xu/vps-node/releases/download/v1.2.3/panel-agent-1.2.3-linux-arm64.tar.gz"},
		{name: "mirror-386", version: "test", mirror: "https://mirror.example/agent", arch: "i686", credentials: true, wantURL: "https://mirror.example/agent/panel-agent-test-linux-386.tar.gz"},
		{name: "missing-credentials", arch: "x86_64"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			script := strings.Replace(AgentInstallScript, "ETC_DIR=/etc/panel-agent", "ETC_DIR="+filepath.Join(dir, "config"), 1)
			fixtures := map[string]string{
				"installer": script,
				"uname":     "#!/bin/sh\nprintf '%s\\n' '" + tc.arch + "'\n",
				"id":        "#!/bin/sh\nprintf '0\\n'\n",
				"curl":      "#!/bin/sh\nexit 42\n",
			}
			for name, contents := range fixtures {
				if err := os.WriteFile(filepath.Join(dir, name), []byte(contents), 0700); err != nil {
					t.Fatal(err)
				}
			}
			cmd := exec.Command("/bin/sh", filepath.Join(dir, "installer"))
			cmd.Env = []string{installerPath(t, dir), "PANEL_VERSION=" + tc.version, "PANEL_DOWNLOAD_BASE=" + tc.mirror}
			if tc.credentials {
				cmd.Env = append(cmd.Env, "PANEL_URL=https://panel.example", "SERVER_ID=1", "AGENT_KEY=test-key")
			}
			output, err := cmd.CombinedOutput()
			var exit *exec.ExitError
			if !errors.As(err, &exit) {
				t.Fatalf("expected controlled abort, got %v", err)
			}
			if tc.credentials {
				if exit.ExitCode() != 42 || !strings.Contains(string(output), "downloading "+tc.wantURL) {
					t.Fatalf("exit=%d output=%s", exit.ExitCode(), output)
				}
			} else if exit.ExitCode() != 1 || !strings.Contains(string(output), "required for a fresh installation") || strings.Contains(string(output), "downloading") {
				t.Fatalf("missing credentials: exit=%d output=%s", exit.ExitCode(), output)
			}
		})
	}
}

func TestInstallerPreservesExistingConfigAndRepairsPermissions(t *testing.T) {
	for _, existing := range []bool{false, true} {
		name := "fresh"
		if existing {
			name = "upgrade"
		}
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			binDir := filepath.Join(dir, "bin")
			configDir := filepath.Join(dir, "config")
			for _, path := range []string{binDir, configDir} {
				if err := os.Mkdir(path, 0700); err != nil {
					t.Fatal(err)
				}
			}
			configPath := filepath.Join(configDir, "agent.yaml")
			previous := []byte("panel_url: https://old.example\nserver_id: 7\nagent_key: original-key\n")
			if existing {
				if err := os.WriteFile(configPath, previous, 0644); err != nil {
					t.Fatal(err)
				}
			}
			script := strings.ReplaceAll(AgentInstallScript, "ETC_DIR=/etc/panel-agent", "ETC_DIR="+configDir)
			script = strings.ReplaceAll(script, "BIN_DIR=/usr/local/bin", "BIN_DIR="+binDir)
			script = strings.ReplaceAll(script, "/etc/systemd/system", filepath.Join(dir, "systemd"))
			script = strings.ReplaceAll(script, "XTABLES_LOCK=/run/xtables.lock", "XTABLES_LOCK="+filepath.Join(dir, "run", "xtables.lock"))
			script = strings.ReplaceAll(script, "XTABLES_LOCK_TMPFILES=/etc/tmpfiles.d/panel-agent.conf", "XTABLES_LOCK_TMPFILES="+filepath.Join(dir, "tmpfiles.d", "panel-agent.conf"))
			fixtures := map[string]string{
				"installer": script,
				"uname":     "#!/bin/sh\nprintf 'x86_64\\n'\n",
				"id":        "#!/bin/sh\nprintf '0\\n'\n",
				"curl":      "#!/bin/sh\nexit 0\n",
				"tar":       "#!/bin/sh\nprintf '#!/bin/sh\\nexit 0\\n' > \"$4/panel-agent\"\n",
				"chown":     "#!/bin/sh\nprintf 'repair:%s:%s\\n' \"$1\" \"$2\"\n",
				"systemctl": "#!/bin/sh\nexit 0\n",
				// Every firewall tool present, so the installer must not
				// reach for a package manager.
				"iptables":          "#!/bin/sh\nexit 0\n",
				"iptables-legacy":   "#!/bin/sh\nexit 0\n",
				"iptables-restore":  "#!/bin/sh\nexit 0\n",
				"ip6tables":         "#!/bin/sh\nexit 0\n",
				"ip6tables-legacy":  "#!/bin/sh\nexit 0\n",
				"ip6tables-restore": "#!/bin/sh\nexit 0\n",
				"apt-get":           "#!/bin/sh\necho 'UNEXPECTED apt-get' >&2\nexit 99\n",
			}
			for file, contents := range fixtures {
				if err := os.WriteFile(filepath.Join(dir, file), []byte(contents), 0700); err != nil {
					t.Fatal(err)
				}
			}
			cmd := exec.Command("/bin/sh", filepath.Join(dir, "installer"))
			cmd.Env = []string{installerPath(t, dir), "PANEL_ALLOW_UNVERIFIED=1"}
			if !existing {
				cmd.Env = append(cmd.Env, "PANEL_URL=https://new.example/path", "SERVER_ID=8", "AGENT_KEY=key'with: punctuation")
			}
			output, err := cmd.CombinedOutput()
			if err != nil {
				t.Fatalf("installer: %v\n%s", err, output)
			}
			contents, err := os.ReadFile(configPath)
			if err != nil {
				t.Fatal(err)
			}
			if existing {
				if string(contents) != string(previous) {
					t.Fatal("upgrade changed existing credentials")
				}
			} else {
				var config struct {
					PanelURL string `yaml:"panel_url"`
					ServerID int    `yaml:"server_id"`
					AgentKey string `yaml:"agent_key"`
				}
				if err := yaml.Unmarshal(contents, &config); err != nil {
					t.Fatal(err)
				}
				if config.PanelURL != "https://new.example/path" || config.ServerID != 8 || config.AgentKey != "key'with: punctuation" {
					t.Fatalf("fresh config credentials not preserved: %+v", config)
				}
			}
			info, err := os.Stat(configPath)
			if err != nil || info.Mode().Perm() != 0600 {
				t.Fatalf("config permissions not repaired: %v %v", info, err)
			}
			if !strings.Contains(string(output), "repair:panel-agent:panel-agent:"+configPath) {
				t.Fatal("config ownership not repaired")
			}
			if !strings.Contains(string(output), "firewall tools present") {
				t.Fatalf("expected firewall tools to be detected as present, got: %s", output)
			}
		})
	}
}

func TestInstallerChecksumVerificationAndHTTPSFlags(t *testing.T) {
	payload := []byte("fake-tarball-content-for-sha256-test")
	sum := sha256.Sum256(payload)
	validHash := hex.EncodeToString(sum[:])
	wrongHash := strings.Repeat("0", 64)
	tarballName := "panel-agent-latest-linux-amd64.tar.gz"

	runCase := func(t *testing.T, panelSHA256, sumsContent string) (string, error, string) {
		t.Helper()
		dir := t.TempDir()
		binDir := filepath.Join(dir, "bin")
		configDir := filepath.Join(dir, "config")
		for _, path := range []string{binDir, configDir} {
			if err := os.Mkdir(path, 0700); err != nil {
				t.Fatal(err)
			}
		}
		if err := os.WriteFile(filepath.Join(dir, "payload.bin"), payload, 0600); err != nil {
			t.Fatal(err)
		}
		if sumsContent != "" {
			if err := os.WriteFile(filepath.Join(dir, "sums.txt"), []byte(sumsContent), 0600); err != nil {
				t.Fatal(err)
			}
		}
		curlLog := filepath.Join(dir, "curl.log")
		// Mock curl records its args and writes either the tarball payload or SHA256SUMS.
		mockCurl := `#!/bin/sh
printf '%s\n' "$*" >> "` + curlLog + `"
url=""
out=""
while [ $# -gt 0 ]; do
    case "$1" in
        -o) out="$2"; shift 2 ;;
        https://*|http://*) url="$1"; shift ;;
        *) shift ;;
    esac
done
case "$url" in
    */SHA256SUMS)
        if [ -f "` + filepath.Join(dir, "sums.txt") + `" ]; then
            cp "` + filepath.Join(dir, "sums.txt") + `" "$out"
            exit 0
        fi
        exit 22
        ;;
    *)
        cp "` + filepath.Join(dir, "payload.bin") + `" "$out"
        exit 0
        ;;
esac
`
		script := strings.ReplaceAll(AgentInstallScript, "ETC_DIR=/etc/panel-agent", "ETC_DIR="+configDir)
		script = strings.ReplaceAll(script, "BIN_DIR=/usr/local/bin", "BIN_DIR="+binDir)
		script = strings.ReplaceAll(script, "/etc/systemd/system", filepath.Join(dir, "systemd"))
		script = strings.ReplaceAll(script, "XTABLES_LOCK=/run/xtables.lock", "XTABLES_LOCK="+filepath.Join(dir, "run", "xtables.lock"))
		script = strings.ReplaceAll(script, "XTABLES_LOCK_TMPFILES=/etc/tmpfiles.d/panel-agent.conf", "XTABLES_LOCK_TMPFILES="+filepath.Join(dir, "tmpfiles.d", "panel-agent.conf"))
		fixtures := map[string]string{
			"installer":         script,
			"uname":             "#!/bin/sh\nprintf 'x86_64\\n'\n",
			"id":                "#!/bin/sh\nprintf '0\\n'\n",
			"curl":              mockCurl,
			"tar":               "#!/bin/sh\nprintf '#!/bin/sh\\nexit 0\\n' > \"$4/panel-agent\"\n",
			"chown":             "#!/bin/sh\nexit 0\n",
			"systemctl":         "#!/bin/sh\nexit 0\n",
			"iptables":          "#!/bin/sh\nexit 0\n",
			"iptables-legacy":   "#!/bin/sh\nexit 0\n",
			"iptables-restore":  "#!/bin/sh\nexit 0\n",
			"ip6tables":         "#!/bin/sh\nexit 0\n",
			"ip6tables-legacy":  "#!/bin/sh\nexit 0\n",
			"ip6tables-restore": "#!/bin/sh\nexit 0\n",
		}
		for file, contents := range fixtures {
			if err := os.WriteFile(filepath.Join(dir, file), []byte(contents), 0700); err != nil {
				t.Fatal(err)
			}
		}
		cmd := exec.Command("/bin/sh", filepath.Join(dir, "installer"))
		cmd.Env = []string{
			installerPath(t, dir),
			"PANEL_URL=https://panel.example",
			"SERVER_ID=1",
			"AGENT_KEY=test-key",
		}
		if panelSHA256 != "" {
			cmd.Env = append(cmd.Env, "PANEL_SHA256="+panelSHA256)
		}
		out, err := cmd.CombinedOutput()
		logBytes, _ := os.ReadFile(curlLog)
		return string(out), err, string(logBytes)
	}

	t.Run("PANEL_SHA256 match succeeds and uses https proto flags", func(t *testing.T) {
		out, err, curlArgs := runCase(t, strings.ToUpper(validHash), "")
		if err != nil {
			t.Fatalf("expected install to succeed: %v\n%s", err, out)
		}
		if !strings.Contains(out, "verified SHA-256") {
			t.Fatalf("expected verification message, got: %s", out)
		}
		if !strings.Contains(curlArgs, "--proto =https --tlsv1.2") {
			t.Fatalf("expected https curl flags, got: %q", curlArgs)
		}
	})

	t.Run("PANEL_SHA256 mismatch aborts install", func(t *testing.T) {
		out, err, _ := runCase(t, wrongHash, "")
		if err == nil {
			t.Fatalf("expected checksum mismatch to fail, got output:\n%s", out)
		}
		if !strings.Contains(out, "checksum mismatch") {
			t.Fatalf("expected mismatch error, got:\n%s", out)
		}
	})

	t.Run("SHA256SUMS match succeeds", func(t *testing.T) {
		out, err, _ := runCase(t, "", validHash+"  "+tarballName+"\n")
		if err != nil {
			t.Fatalf("expected install with valid SHA256SUMS to succeed: %v\n%s", err, out)
		}
		if !strings.Contains(out, "verified SHA-256") {
			t.Fatalf("expected verification message, got: %s", out)
		}
	})

	t.Run("SHA256SUMS mismatch aborts install", func(t *testing.T) {
		out, err, _ := runCase(t, "", wrongHash+"  "+tarballName+"\n")
		if err == nil {
			t.Fatalf("expected SHA256SUMS mismatch to fail, got output:\n%s", out)
		}
		if !strings.Contains(out, "checksum mismatch") {
			t.Fatalf("expected mismatch error, got:\n%s", out)
		}
	})

	t.Run("SHA256SUMS missing entry aborts install", func(t *testing.T) {
		out, err, _ := runCase(t, "", validHash+"  other-file.tar.gz\n")
		if err == nil {
			t.Fatalf("expected missing entry in SHA256SUMS to fail, got output:\n%s", out)
		}
		if !strings.Contains(out, "not found in SHA256SUMS") {
			t.Fatalf("expected missing entry error, got:\n%s", out)
		}
	})

	t.Run("SHA256SUMS download failure aborts install by default", func(t *testing.T) {
		out, err, _ := runCase(t, "", "")
		if err == nil {
			t.Fatalf("expected missing SHA256SUMS to fail closed, got output:\n%s", out)
		}
		if !strings.Contains(out, "failed to download SHA256SUMS") {
			t.Fatalf("expected download failure error, got:\n%s", out)
		}
	})
}

// The firewall helper must only reach for a package manager when a binary is
// actually missing, must not touch update-alternatives, and must prepare the
// xtables lock for the unprivileged service user.
func TestInstallerInstallsMissingFirewallToolsAndPreparesXtablesLock(t *testing.T) {
	for _, tc := range []struct {
		name         string
		present      []string
		wantAptInsts int
	}{
		{name: "all-present", present: []string{"iptables", "iptables-legacy", "iptables-restore", "ip6tables", "ip6tables-legacy", "ip6tables-restore"}},
		{name: "default-tools-suffice", present: []string{"iptables", "iptables-restore", "ip6tables", "ip6tables-restore"}},
		{name: "nothing-present-installs-package", wantAptInsts: 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			binDir := filepath.Join(dir, "bin")
			configDir := filepath.Join(dir, "config")
			for _, path := range []string{binDir, configDir, filepath.Join(dir, "run")} {
				if err := os.Mkdir(path, 0700); err != nil {
					t.Fatal(err)
				}
			}
			aptLog := filepath.Join(dir, "apt.log")
			lockPath := filepath.Join(dir, "run", "xtables.lock")
			tmpfilesPath := filepath.Join(dir, "tmpfiles.d", "panel-agent.conf")

			script := strings.ReplaceAll(AgentInstallScript, "ETC_DIR=/etc/panel-agent", "ETC_DIR="+configDir)
			script = strings.ReplaceAll(script, "BIN_DIR=/usr/local/bin", "BIN_DIR="+binDir)
			script = strings.ReplaceAll(script, "/etc/systemd/system", filepath.Join(dir, "systemd"))
			script = strings.ReplaceAll(script, "XTABLES_LOCK=/run/xtables.lock", "XTABLES_LOCK="+lockPath)
			script = strings.ReplaceAll(script, "XTABLES_LOCK_TMPFILES=/etc/tmpfiles.d/panel-agent.conf", "XTABLES_LOCK_TMPFILES="+tmpfilesPath)

			fixtures := map[string]string{
				"installer": script,
				"uname":     "#!/bin/sh\nprintf 'x86_64\\n'\n",
				"id":        "#!/bin/sh\nprintf '0\\n'\n",
				"curl":      "#!/bin/sh\nexit 0\n",
				"tar":       "#!/bin/sh\nprintf '#!/bin/sh\\nexit 0\\n' > \"$4/panel-agent\"\n",
				"chown":     "#!/bin/sh\nexit 0\n",
				"systemctl": "#!/bin/sh\nexit 0\n",
				// The mock package manager records the call and then creates
				// the binaries it was asked for, like a real install would.
				"apt-get": "#!/bin/sh\ncase \"$1\" in install)\n" +
					"  printf 'install\\n' >> " + aptLog + "\n" +
					"  for t in iptables iptables-legacy iptables-restore ip6tables ip6tables-legacy ip6tables-restore; do\n" +
					"    printf '#!/bin/sh\\nexit 0\\n' > " + filepath.Join(dir, "$t") + "\n" +
					"    chmod 0755 " + filepath.Join(dir, "$t") + "\n" +
					"  done ;;\n" +
					"esac\nexit 0\n",
				// Any alternatives change is a bug: the installer must leave
				// the host's default firewall flavour alone.
				"update-alternatives": "#!/bin/sh\necho 'UNEXPECTED update-alternatives' >&2\nexit 99\n",
			}
			for _, name := range tc.present {
				fixtures[name] = "#!/bin/sh\nexit 0\n"
			}
			for file, contents := range fixtures {
				if err := os.WriteFile(filepath.Join(dir, file), []byte(contents), 0700); err != nil {
					t.Fatal(err)
				}
			}
			// Pre-existing config so no credentials are needed.
			if err := os.WriteFile(filepath.Join(configDir, "agent.yaml"), []byte("panel_url: https://old.example\n"), 0600); err != nil {
				t.Fatal(err)
			}

			cmd := exec.Command("/bin/sh", filepath.Join(dir, "installer"))
			cmd.Env = []string{installerPath(t, dir), "PANEL_ALLOW_UNVERIFIED=1"}
			output, err := cmd.CombinedOutput()
			if err != nil {
				t.Fatalf("installer: %v\n%s", err, output)
			}

			aptBytes, _ := os.ReadFile(aptLog)
			aptInsts := strings.Count(string(aptBytes), "install\n")
			if aptInsts != tc.wantAptInsts {
				t.Fatalf("apt install calls = %d, want %d\napt log:\n%s\noutput:\n%s", aptInsts, tc.wantAptInsts, aptBytes, output)
			}
			if strings.Contains(string(output), "UNEXPECTED") {
				t.Fatalf("installer touched update-alternatives:\n%s", output)
			}
			info, err := os.Stat(lockPath)
			if err != nil {
				t.Fatalf("xtables lock not created: %v\n%s", err, output)
			}
			if info.Mode().Perm() != 0660 {
				t.Fatalf("xtables lock mode = %o, want 660", info.Mode().Perm())
			}
			tmpfiles, err := os.ReadFile(tmpfilesPath)
			if err != nil {
				t.Fatalf("tmpfiles.d entry not written: %v\n%s", err, output)
			}
			want := "f " + lockPath + " 0660 root panel-agent -\n"
			if string(tmpfiles) != want {
				t.Fatalf("tmpfiles.d entry = %q, want %q", tmpfiles, want)
			}
		})
	}
}
