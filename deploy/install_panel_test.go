package deploy

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

const (
	newPanelBinary  = "#!/bin/sh\necho panel v2\n"
	newPanelUnit    = "[Service]\nExecStart=/usr/local/bin/panel -config /etc/panel/panel.yaml\n"
	oldPanelBinary  = "#!/bin/sh\necho panel v1\n"
	oldPanelUnit    = "[Service]\nExecStart=/usr/local/bin/panel.old\n"
	latestPanelName = "panel-latest-linux-amd64.tar.gz"
	latestAgentName = "panel-agent-latest-linux-amd64.tar.gz"
	newAgentBinary  = "#!/bin/sh\necho panel-agent v2\n"
	newAgentUnit    = "[Service]\nExecStart=/usr/local/bin/panel-agent\n"
)

const panelPreviousConfig = "# managed by the admin\nlisten: \"127.0.0.1:9443\"  # reverse proxy in front\ndb_path: 'data/custom.db'\n"

// panelSandbox rewrites the installer to act on temporary directories and
// runs it against mocked system commands that record their calls in a log.
type panelSandbox struct {
	t            *testing.T
	binDir       string
	etcDir       string
	stateDir     string
	backupDir    string
	unitDir      string
	systemdDir   string
	mocks        string
	tools        string
	control      string
	log          string
	script       string
	tmp          string
	release      string
	tarball      string
	agentTarball string
	sums         string
	customDB     string
}

type panelSandboxOptions struct {
	// withoutSystemd points the systemd check at a directory that does not exist.
	withoutSystemd bool
	// withoutCurl removes the curl mock so the installer has to fall back to wget.
	withoutCurl bool
}

func newPanelSandbox(t *testing.T, opts panelSandboxOptions) *panelSandbox {
	t.Helper()
	root := t.TempDir()
	s := &panelSandbox{
		t:          t,
		binDir:     filepath.Join(root, "bin"),
		etcDir:     filepath.Join(root, "etc"),
		stateDir:   filepath.Join(root, "state"),
		backupDir:  filepath.Join(root, "backup"),
		unitDir:    filepath.Join(root, "units"),
		systemdDir: filepath.Join(root, "systemd"),
		mocks:      filepath.Join(root, "mocks"),
		tools:      hermeticTools(t),
		control:    filepath.Join(root, "control"),
		log:        filepath.Join(root, "calls.log"),
		tmp:        filepath.Join(root, "tmp"),
		release:    filepath.Join(root, "release"),
		customDB:   filepath.Join(root, "state", "data", "custom.db"),
	}
	s.tarball = filepath.Join(s.release, latestPanelName)
	s.agentTarball = filepath.Join(s.release, latestAgentName)
	if opts.withoutSystemd {
		s.systemdDir = filepath.Join(root, "missing-systemd")
	}
	dirs := []string{s.unitDir, s.mocks, s.control, s.tmp, s.release}
	if !opts.withoutSystemd {
		dirs = append(dirs, s.systemdDir)
	}
	for _, dir := range dirs {
		if err := os.Mkdir(dir, 0700); err != nil {
			t.Fatal(err)
		}
	}
	for path, archive := range map[string][]byte{
		s.tarball:      buildArchive(t, tarFile{"panel", newPanelBinary, 0755}, tarFile{"panel.service", newPanelUnit, 0644}, tarFile{"panel.example.yaml", "listen: \":8080\"\n", 0644}, tarFile{"install-panel.sh", "#!/bin/sh\n", 0755}),
		s.agentTarball: buildArchive(t, tarFile{"panel-agent", newAgentBinary, 0755}, tarFile{"panel-agent.service", newAgentUnit, 0644}, tarFile{"install-agent.sh", "#!/bin/sh\n", 0755}),
	} {
		if err := os.WriteFile(path, archive, 0600); err != nil {
			t.Fatal(err)
		}
	}
	s.script = filepath.Join(root, "installer")
	if err := os.WriteFile(s.script, []byte(s.rewrite(panelInstallSource(t))), 0700); err != nil {
		t.Fatal(err)
	}
	fixtures := map[string]string{
		"uname": "#!/bin/sh\nprintf '%s\\n' \"${MOCK_ARCH:-x86_64}\"\n",
		"id": `#!/bin/sh
if [ "$1" = -u ]; then printf '%s\n' "${MOCK_UID:-0}"; exit 0; fi
[ "${MOCK_USER_EXISTS:-0}" = 1 ]
`,
		// Mock curl records its arguments and serves the release tarball,
		// SHA256SUMS or the health endpoint depending on the URL.
		"curl": `#!/bin/sh
printf 'curl:%s\n' "$*" >> "$MOCK_LOG"
url="" out=""
while [ $# -gt 0 ]; do
    case "$1" in
        -o) out="$2"; shift 2 ;;
        --max-time|--proto|-T) shift 2 ;;
        -*) shift ;;
        *) url="$1"; shift ;;
    esac
done
case "$url" in
    */healthz)
        if [ -f "$MOCK_CONTROL/unhealthy" ]; then exit 1; fi
        if [ -f "$MOCK_CONTROL/slow" ]; then rm -f "$MOCK_CONTROL/slow"; exit 1; fi
        if [ -f "$MOCK_CONTROL/unhealthy-probes" ]; then
            n=$(cat "$MOCK_CONTROL/unhealthy-probes")
            if [ "$n" -gt 0 ]; then echo $((n - 1)) > "$MOCK_CONTROL/unhealthy-probes"; exit 1; fi
        fi
        exit 0
        ;;
    */SHA256SUMS)
        if [ -f "$MOCK_SUMS" ]; then cp "$MOCK_SUMS" "$out"; exit 0; fi
        exit 22
        ;;
    *)
        [ ! -f "$MOCK_CONTROL/download-fails" ] || exit 42
        cp "$MOCK_RELEASE/$(basename "$url")" "$out"
        ;;
esac
`,
		"wget": `#!/bin/sh
printf 'wget:%s\n' "$*" >> "$MOCK_LOG"
url="" out=""
while [ $# -gt 0 ]; do
    case "$1" in
        -qO|-O) out="$2"; shift 2 ;;
        -T) shift 2 ;;
        --*) shift ;;
        -*) shift ;;
        *) url="$1"; shift ;;
    esac
done
case "$url" in
    */SHA256SUMS)
        if [ -f "$MOCK_SUMS" ]; then cp "$MOCK_SUMS" "$out"; exit 0; fi
        exit 22
        ;;
    */healthz) [ ! -f "$MOCK_CONTROL/unhealthy" ] ;;
    *) cp "$MOCK_RELEASE/$(basename "$url")" "$out" ;;
esac
`,
		// The mocked start can simulate a release that writes to the database.
		"systemctl": `#!/bin/sh
printf 'systemctl:%s\n' "$*" >> "$MOCK_LOG"
case "$1" in
    start)
        if [ -f "$MOCK_CONTROL/corrupt-db-on-start" ]; then
            rm -f "$MOCK_CONTROL/corrupt-db-on-start"
            printf 'corrupted\n' > "$MOCK_DB"
        fi
        # unhealthy-first-start makes only the first start fail its health checks.
        if [ -f "$MOCK_CONTROL/unhealthy-first-start" ]; then
            rm -f "$MOCK_CONTROL/unhealthy-first-start"
            echo 3 > "$MOCK_CONTROL/unhealthy-probes"
        fi
        ;;
esac
exit 0
`,
		"useradd":    "#!/bin/sh\nprintf 'useradd:%s\\n' \"$*\" >> \"$MOCK_LOG\"\n",
		"userdel":    "#!/bin/sh\nprintf 'userdel:%s\\n' \"$*\" >> \"$MOCK_LOG\"\n",
		"chown":      "#!/bin/sh\nprintf 'chown:%s\\n' \"$*\" >> \"$MOCK_LOG\"\n",
		"journalctl": "#!/bin/sh\nprintf 'journalctl:%s\\n' \"$*\" >> \"$MOCK_LOG\"\necho '-- journal --'\n",
		"sleep":      "#!/bin/sh\nexit 0\n",
	}
	if opts.withoutCurl {
		delete(fixtures, "curl")
	}
	for name, contents := range fixtures {
		if err := os.WriteFile(filepath.Join(s.mocks, name), []byte(contents), 0700); err != nil {
			t.Fatal(err)
		}
	}
	return s
}

// panelInstallSource reads the panel installer next to the test. Unlike the
// agent installer it is not embedded: the panel does not serve it, so it must
// not become a build input of the panel image.
func panelInstallSource(t *testing.T) string {
	t.Helper()
	data, err := os.ReadFile("install-panel.sh")
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

// hermeticTools links the plain system tools the installer needs into one
// directory. Tests put only that directory and their mocks on PATH, so no real
// curl, systemctl or useradd can ever run.
func hermeticTools(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	for _, name := range []string{"sed", "awk", "tar", "gzip", "sha256sum", "shasum", "install", "cp", "mv", "rm", "mkdir", "chmod", "mktemp", "wc", "tr", "tail", "cat", "basename"} {
		if path, err := exec.LookPath(name); err == nil {
			if err := os.Symlink(path, filepath.Join(dir, name)); err != nil {
				t.Fatal(err)
			}
		}
	}
	return dir
}

type tarFile struct {
	name, body string
	mode       int64
}

// buildArchive mirrors the layout produced by `make release-agent` and
// `make release-panel`.
func buildArchive(t *testing.T, files ...tarFile) []byte {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	for _, file := range files {
		if err := tw.WriteHeader(&tar.Header{Name: file.name, Mode: file.mode, Size: int64(len(file.body)), Typeflag: tar.TypeReg}); err != nil {
			t.Fatal(err)
		}
		if _, err := tw.Write([]byte(file.body)); err != nil {
			t.Fatal(err)
		}
	}
	if err := errors.Join(tw.Close(), gz.Close()); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

// rewrite points an installer at the sandbox directories.
func (s *panelSandbox) rewrite(script string, extra ...[2]string) string {
	pairs := append([][2]string{
		{"BIN_DIR=/usr/local/bin", "BIN_DIR=" + s.binDir},
		{"ETC_DIR=/etc/panel-agent", "ETC_DIR=" + filepath.Join(s.control, "agent-etc")},
		{"ETC_DIR=/etc/panel", "ETC_DIR=" + s.etcDir},
		{"STATE_DIR=/var/lib/panel", "STATE_DIR=" + s.stateDir},
		{"BACKUP_DIR=/var/backups/panel", "BACKUP_DIR=" + s.backupDir},
		{"/etc/systemd/system", s.unitDir},
		{"SYSTEMD_DIR=/run/systemd/system", "SYSTEMD_DIR=" + s.systemdDir},
		{"HEALTH_TIMEOUT=30", "HEALTH_TIMEOUT=3"},
	}, extra...)
	for _, pair := range pairs {
		script = strings.ReplaceAll(script, pair[0], pair[1])
	}
	return script
}

// writeSums publishes a SHA256SUMS covering the given archives plus a decoy
// line that must never be picked.
func (s *panelSandbox) writeSums(t *testing.T, names ...string) {
	t.Helper()
	var sums strings.Builder
	sums.WriteString(strings.Repeat("0", 64) + "  other.tar.gz\n")
	for _, name := range names {
		data, err := os.ReadFile(filepath.Join(s.release, name))
		if err != nil {
			t.Fatal(err)
		}
		sum := sha256.Sum256(data)
		fmt.Fprintf(&sums, "%s  %s\n", hex.EncodeToString(sum[:]), name)
	}
	s.sums = filepath.Join(s.release, "SHA256SUMS")
	if err := os.WriteFile(s.sums, []byte(sums.String()), 0600); err != nil {
		t.Fatal(err)
	}
}

// installPrevious creates an existing installation with a custom config and a
// database outside the default location.
func (s *panelSandbox) installPrevious(t *testing.T) {
	t.Helper()
	for _, dir := range []string{s.binDir, s.etcDir, filepath.Dir(s.customDB)} {
		if err := os.MkdirAll(dir, 0700); err != nil {
			t.Fatal(err)
		}
	}
	for path, body := range map[string]string{
		filepath.Join(s.binDir, "panel"):          oldPanelBinary,
		filepath.Join(s.unitDir, "panel.service"): oldPanelUnit,
		filepath.Join(s.etcDir, "panel.yaml"):     panelPreviousConfig,
		s.customDB:                                "database v1\n",
		s.customDB + "-wal":                       "wal v1\n",
	} {
		if err := os.WriteFile(path, []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
	}
}

func (s *panelSandbox) environment(env map[string]string) []string {
	out := []string{
		"PATH=" + s.mocks + ":" + s.tools,
		"TMPDIR=" + s.tmp,
		"MOCK_LOG=" + s.log,
		"MOCK_CONTROL=" + s.control,
		"MOCK_RELEASE=" + s.release,
		"MOCK_SUMS=" + s.sums,
		"MOCK_DB=" + s.customDB,
	}
	for name, value := range env {
		out = append(out, name+"="+value)
	}
	return out
}

func (s *panelSandbox) run(t *testing.T, env map[string]string, args ...string) (string, int) {
	t.Helper()
	cmd := exec.Command("/bin/sh", append([]string{s.script}, args...)...)
	cmd.Env = s.environment(env)
	output, code := s.execute(t, cmd)
	return output, code
}

// pipe runs program text the way the one-line commands do: fed to sh on
// stdin. It returns the output, the exit status and what the mocks recorded.
func (s *panelSandbox) pipe(t *testing.T, program string, env map[string]string, args ...string) (string, int, string) {
	t.Helper()
	cmd := exec.Command("/bin/sh", append([]string{"-s", "--"}, args...)...)
	cmd.Stdin = strings.NewReader(program)
	cmd.Env = s.environment(env)
	output, code := s.execute(t, cmd)
	log, err := os.ReadFile(s.log)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		t.Fatal(err)
	}
	// Temporary names differ between runs and hide whether the calls match.
	return output, code, tmpNamePattern.ReplaceAllString(string(log), "tmp.X")
}

var tmpNamePattern = regexp.MustCompile(`tmp\.[A-Za-z0-9]+`)

// execute runs a command, drops the call log written before, and never fails
// the test on a non-zero exit.
func (s *panelSandbox) execute(t *testing.T, cmd *exec.Cmd) (string, int) {
	t.Helper()
	_ = os.Remove(s.log)
	output, err := cmd.CombinedOutput()
	code := 0
	var exit *exec.ExitError
	if errors.As(err, &exit) {
		code = exit.ExitCode()
	} else if err != nil {
		t.Fatalf("run %s: %v\n%s", cmd.Path, err, output)
	}
	return string(output), code
}

// calls returns the recorded invocations of the mocked command $1.
func (s *panelSandbox) calls(t *testing.T, command string) []string {
	t.Helper()
	data, err := os.ReadFile(s.log)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		t.Fatal(err)
	}
	var calls []string
	for _, line := range strings.Split(strings.TrimSpace(string(data)), "\n") {
		if after, ok := strings.CutPrefix(line, command+":"); ok {
			calls = append(calls, after)
		}
	}
	return calls
}

func (s *panelSandbox) read(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	return string(data)
}

func (s *panelSandbox) assertFile(t *testing.T, path, body string, mode os.FileMode) {
	t.Helper()
	info, err := os.Stat(path)
	if err != nil {
		t.Fatalf("stat %s: %v", path, err)
	}
	if info.Mode().Perm() != mode {
		t.Fatalf("%s mode is %o, want %o", path, info.Mode().Perm(), mode)
	}
	if got := s.read(t, path); got != body {
		t.Fatalf("%s contains %q, want %q", path, got, body)
	}
}

func (s *panelSandbox) assertMode(t *testing.T, path string, mode os.FileMode) {
	t.Helper()
	info, err := os.Stat(path)
	if err != nil {
		t.Fatalf("stat %s: %v", path, err)
	}
	if info.Mode().Perm() != mode {
		t.Fatalf("%s mode is %o, want %o", path, info.Mode().Perm(), mode)
	}
}

func (s *panelSandbox) assertMissing(t *testing.T, paths ...string) {
	t.Helper()
	for _, path := range paths {
		if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("%s should not exist (stat error: %v)", path, err)
		}
	}
}

func (s *panelSandbox) assertPreviousIntact(t *testing.T) {
	t.Helper()
	s.assertFile(t, filepath.Join(s.binDir, "panel"), oldPanelBinary, 0600)
	s.assertFile(t, filepath.Join(s.unitDir, "panel.service"), oldPanelUnit, 0600)
	s.assertFile(t, s.etcDir+"/panel.yaml", panelPreviousConfig, 0600)
	s.assertFile(t, s.customDB, "database v1\n", 0600)
	s.assertFile(t, s.customDB+"-wal", "wal v1\n", 0600)
	if calls := s.calls(t, "systemctl"); len(calls) != 0 {
		t.Fatalf("the service must not be touched, got %q", calls)
	}
}

func requireOutput(t *testing.T, output string, fragments ...string) {
	t.Helper()
	for _, fragment := range fragments {
		if !strings.Contains(output, fragment) {
			t.Fatalf("output lacks %q:\n%s", fragment, output)
		}
	}
}

func TestPanelInstallerReleaseSelection(t *testing.T) {
	for _, tc := range []struct {
		name, version, mirror, arch, wantURL string
	}{
		{name: "latest-amd64", arch: "x86_64", wantURL: "https://github.com/senhao-xu/vps-node/releases/latest/download/panel-latest-linux-amd64.tar.gz"},
		{name: "pinned-arm64", version: "1.2.3", arch: "aarch64", wantURL: "https://github.com/senhao-xu/vps-node/releases/download/v1.2.3/panel-1.2.3-linux-arm64.tar.gz"},
		{name: "mirror", version: "test", mirror: "https://mirror.example/assets", arch: "x86_64", wantURL: "https://mirror.example/assets/panel-test-linux-amd64.tar.gz"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := newPanelSandbox(t, panelSandboxOptions{})
			if err := os.WriteFile(s.control+"/download-fails", nil, 0600); err != nil {
				t.Fatal(err)
			}
			output, code := s.run(t, map[string]string{"PANEL_VERSION": tc.version, "PANEL_DOWNLOAD_BASE": tc.mirror, "MOCK_ARCH": tc.arch})
			if code != 42 {
				t.Fatalf("exit=%d output=\n%s", code, output)
			}
			requireOutput(t, output, "downloading "+tc.wantURL)
			s.assertMissing(t, s.binDir, s.etcDir, s.stateDir, s.backupDir)
		})
	}
}

func TestPanelInstallerFreshInstall(t *testing.T) {
	s := newPanelSandbox(t, panelSandboxOptions{})
	s.writeSums(t, latestPanelName)
	output, code := s.run(t, map[string]string{
		"PANEL_PORT":           "09090",
		"PANEL_ADMIN_USER":     `o'brien\admin`,
		"PANEL_ADMIN_PASSWORD": `it's\n\t\\secret\c123`,
		"PANEL_SECURE_COOKIES": "true",
		"PANEL_DOWNLOAD_BASE":  "https://mirror.example/assets",
	})
	if code != 0 {
		t.Fatalf("exit=%d output=\n%s", code, output)
	}
	requireOutput(t, output,
		"verified SHA-256 for "+latestPanelName,
		"writing "+s.etcDir+"/panel.yaml",
		"waiting for the panel at http://127.0.0.1:9090/healthz",
		"panel is healthy",
		"panel installed from "+latestPanelName,
	)
	if strings.Contains(output, "Open http://<this host>") {
		t.Fatalf("unattended setup must not ask for the web form:\n%s", output)
	}

	var config struct {
		Listen       string `yaml:"listen"`
		DBPath       string `yaml:"db_path"`
		SecureCookie bool   `yaml:"secure_cookie"`
		Admin        struct {
			Username string `yaml:"username"`
			Password string `yaml:"password"`
		} `yaml:"admin"`
	}
	if err := yaml.Unmarshal([]byte(s.read(t, s.etcDir+"/panel.yaml")), &config); err != nil {
		t.Fatal(err)
	}
	if config.Listen != ":9090" || config.DBPath != s.stateDir+"/panel.db" || !config.SecureCookie ||
		config.Admin.Username != `o'brien\admin` || config.Admin.Password != `it's\n\t\\secret\c123` {
		t.Fatalf("unexpected config: %+v", config)
	}

	s.assertFile(t, s.binDir+"/panel", newPanelBinary, 0755)
	s.assertFile(t, s.unitDir+"/panel.service", newPanelUnit, 0644)
	s.assertMode(t, s.etcDir+"/panel.yaml", 0600)
	s.assertMode(t, s.etcDir, 0700)
	s.assertMode(t, s.stateDir, 0700)
	s.assertMissing(t, s.backupDir)

	wantCalls := []string{
		"stop panel.service",
		"daemon-reload",
		"enable panel.service",
		"start panel.service",
	}
	if got := s.calls(t, "systemctl"); strings.Join(got, "|") != strings.Join(wantCalls, "|") {
		t.Fatalf("systemctl calls: %q", got)
	}
	if calls := s.calls(t, "useradd"); len(calls) != 1 || !strings.Contains(calls[0], "--system --user-group") || !strings.HasSuffix(calls[0], " panel") {
		t.Fatalf("useradd calls: %q", calls)
	}
	chownCalls := s.calls(t, "chown")
	if len(chownCalls) != 2 || chownCalls[0] != "panel:panel "+s.etcDir+" "+s.stateDir || chownCalls[1] != "panel:panel "+s.etcDir+"/panel.yaml" {
		t.Fatalf("the service user must own both directories and the config: %q", chownCalls)
	}
	if entries, _ := os.ReadDir(s.tmp); len(entries) != 0 {
		t.Fatalf("temporary files were not removed: %v", entries)
	}
}

func TestPanelInstallerWaitsForTheHealthEndpoint(t *testing.T) {
	s := newPanelSandbox(t, panelSandboxOptions{})
	s.writeSums(t, latestPanelName)
	if err := os.WriteFile(s.control+"/slow", nil, 0600); err != nil {
		t.Fatal(err)
	}
	output, code := s.run(t, map[string]string{"PANEL_PORT": "8080"})
	if code != 0 {
		t.Fatalf("exit=%d output=\n%s", code, output)
	}
	requireOutput(t, output, "panel is healthy", "panel installed")
	calls := s.calls(t, "curl")
	health := "-fsS -o /dev/null --max-time 2 http://127.0.0.1:8080/healthz"
	if len(calls) != 4 || calls[2] != health || calls[3] != health {
		t.Fatalf("expected the tarball and checksum downloads followed by two health probes, got %q", calls)
	}
}

func TestPanelInstallerUpgradeKeepsConfigAndBacksUp(t *testing.T) {
	s := newPanelSandbox(t, panelSandboxOptions{})
	s.writeSums(t, latestPanelName)
	s.installPrevious(t)
	output, code := s.run(t, map[string]string{"PANEL_PORT": "9999", "PANEL_ADMIN_PASSWORD": "ignored-password"})
	if code != 0 {
		t.Fatalf("exit=%d output=\n%s", code, output)
	}
	requireOutput(t, output,
		s.etcDir+"/panel.yaml already exists; keeping it",
		"PANEL_ADMIN_PASSWORD is ignored",
		"previous release backed up to "+s.backupDir,
		"waiting for the panel at http://127.0.0.1:9443/healthz",
	)
	if strings.Contains(output, "9999") || strings.Contains(output, "ignored-password") {
		t.Fatalf("upgrade must not apply fresh-install options or echo secrets:\n%s", output)
	}

	s.assertFile(t, s.binDir+"/panel", newPanelBinary, 0755)
	s.assertFile(t, s.unitDir+"/panel.service", newPanelUnit, 0644)
	s.assertFile(t, s.etcDir+"/panel.yaml", panelPreviousConfig, 0600)
	s.assertFile(t, s.customDB, "database v1\n", 0600)
	s.assertFile(t, s.backupDir+"/panel.previous", oldPanelBinary, 0600)
	s.assertFile(t, s.backupDir+"/panel.service.previous", oldPanelUnit, 0600)
	s.assertFile(t, s.backupDir+"/db", "database v1\n", 0600)
	s.assertFile(t, s.backupDir+"/db-wal", "wal v1\n", 0600)
	if info, err := os.Stat(s.backupDir); err != nil || info.Mode().Perm() != 0700 {
		t.Fatalf("backup dir mode: %v %v", info, err)
	}
	if calls := s.calls(t, "systemctl"); len(calls) != 4 || calls[0] != "stop panel.service" || calls[3] != "start panel.service" {
		t.Fatalf("systemctl calls: %q", calls)
	}
}

func TestPanelInstallerRollsBackAFailedUpgrade(t *testing.T) {
	for _, tc := range []struct {
		name      string
		markers   []string
		healthy   string
		unhealthy string
	}{
		{name: "previous-release-healthy-again", markers: []string{"unhealthy-first-start", "corrupt-db-on-start"}, healthy: "the previous release is serving again"},
		{name: "previous-release-still-unhealthy", markers: []string{"unhealthy", "corrupt-db-on-start"}, unhealthy: "could not confirm that the previous release is serving"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := newPanelSandbox(t, panelSandboxOptions{})
			s.writeSums(t, latestPanelName)
			s.installPrevious(t)
			for _, marker := range tc.markers {
				if err := os.WriteFile(filepath.Join(s.control, marker), nil, 0600); err != nil {
					t.Fatal(err)
				}
			}
			output, code := s.run(t, nil)
			if code != 1 {
				t.Fatalf("exit=%d output=\n%s", code, output)
			}
			requireOutput(t, output,
				"panel did not become healthy within 3 seconds",
				"-- journal --",
				"restoring the previous panel release",
				"the failed installation was rolled back (exit status 1)",
			)
			for _, message := range []string{tc.healthy, tc.unhealthy} {
				if message == "" {
					continue
				}
				requireOutput(t, output, message)
			}
			s.assertFile(t, s.binDir+"/panel", oldPanelBinary, 0755)
			s.assertFile(t, s.unitDir+"/panel.service", oldPanelUnit, 0644)
			s.assertFile(t, s.etcDir+"/panel.yaml", panelPreviousConfig, 0600)
			s.assertFile(t, s.customDB, "database v1\n", 0600)
			s.assertFile(t, s.customDB+"-wal", "wal v1\n", 0600)
			wantCalls := []string{"stop panel.service", "daemon-reload", "enable panel.service", "start panel.service", "daemon-reload", "start panel.service"}
			if got := s.calls(t, "systemctl"); strings.Join(got, "|") != strings.Join(wantCalls, "|") {
				t.Fatalf("systemctl calls: %q", got)
			}
		})
	}
}

func TestPanelInstallerRemovesAFailedFreshInstall(t *testing.T) {
	s := newPanelSandbox(t, panelSandboxOptions{})
	s.writeSums(t, latestPanelName)
	if err := os.WriteFile(filepath.Join(s.control, "unhealthy"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	output, code := s.run(t, map[string]string{"PANEL_PORT": "8080"})
	if code != 1 {
		t.Fatalf("exit=%d output=\n%s", code, output)
	}
	requireOutput(t, output, "restoring the previous panel release", "rolled back")
	s.assertMissing(t, s.binDir+"/panel", s.unitDir+"/panel.service", s.etcDir+"/panel.yaml", s.backupDir)
	wantCalls := []string{"stop panel.service", "daemon-reload", "enable panel.service", "start panel.service", "daemon-reload", "disable panel.service"}
	if got := s.calls(t, "systemctl"); strings.Join(got, "|") != strings.Join(wantCalls, "|") {
		t.Fatalf("systemctl calls: %q", got)
	}
}

func TestPanelInstallerAbortsWithoutTouchingTheInstallation(t *testing.T) {
	for _, tc := range []struct {
		name     string
		opts     panelSandboxOptions
		markers  []string
		env      map[string]string
		args     []string
		previous bool
		wantCode int
		want     string
	}{
		{name: "not-root", env: map[string]string{"MOCK_UID": "1000"}, wantCode: 1, want: "must run as root"},
		{name: "unsupported-arch", env: map[string]string{"MOCK_ARCH": "armv7l"}, previous: true, wantCode: 1, want: "unsupported architecture: armv7l (supported: amd64, arm64)"},
		{name: "no-systemd", opts: panelSandboxOptions{withoutSystemd: true}, previous: true, wantCode: 1, want: "systemd is required"},
		{name: "download-fails", markers: []string{"download-fails"}, previous: true, wantCode: 42, want: "downloading "},
		{name: "checksum-mismatch", env: map[string]string{"PANEL_SHA256": strings.Repeat("a", 64)}, previous: true, wantCode: 1, want: "SHA-256 checksum mismatch"},
		{name: "port-not-a-number", env: map[string]string{"PANEL_PORT": "https"}, previous: true, wantCode: 1, want: "PANEL_PORT must be a port number (1-65535)"},
		{name: "port-out-of-range", env: map[string]string{"PANEL_PORT": "70000"}, wantCode: 1, want: "PANEL_PORT must be a port number (1-65535)"},
		{name: "port-zero", env: map[string]string{"PANEL_PORT": "0"}, wantCode: 1, want: "PANEL_PORT must be a port number (1-65535)"},
		{name: "invalid-cookies-flag", env: map[string]string{"PANEL_SECURE_COOKIES": "maybe"}, wantCode: 1, want: "PANEL_SECURE_COOKIES must be true or false"},
		{name: "short-password", env: map[string]string{"PANEL_ADMIN_PASSWORD": "short"}, wantCode: 1, want: "PANEL_ADMIN_PASSWORD must be nonblank, at least 8 characters and at most 72 bytes"},
		{name: "blank-password", env: map[string]string{"PANEL_ADMIN_PASSWORD": "        "}, wantCode: 1, want: "PANEL_ADMIN_PASSWORD must be nonblank"},
		{name: "long-password", env: map[string]string{"PANEL_ADMIN_PASSWORD": strings.Repeat("p", 73)}, wantCode: 1, want: "PANEL_ADMIN_PASSWORD must be nonblank"},
		{name: "multiline-password", env: map[string]string{"PANEL_ADMIN_PASSWORD": "line one\nline two"}, wantCode: 1, want: "must not contain newline characters"},
		{name: "user-without-password", env: map[string]string{"PANEL_ADMIN_USER": "operator"}, wantCode: 1, want: "PANEL_ADMIN_USER requires PANEL_ADMIN_PASSWORD"},
		{name: "purge-without-uninstall", args: []string{"--purge"}, wantCode: 1, want: "--purge is only valid together with uninstall"},
		{name: "unknown-argument", args: []string{"--force"}, wantCode: 2, want: "unknown argument: --force"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := newPanelSandbox(t, tc.opts)
			s.writeSums(t, latestPanelName)
			if tc.previous {
				s.installPrevious(t)
			}
			for _, marker := range tc.markers {
				if err := os.WriteFile(filepath.Join(s.control, marker), nil, 0600); err != nil {
					t.Fatal(err)
				}
			}
			output, code := s.run(t, tc.env, tc.args...)
			if code != tc.wantCode || !strings.Contains(output, tc.want) {
				t.Fatalf("exit=%d output=\n%s", code, output)
			}
			if tc.previous {
				s.assertPreviousIntact(t)
			} else {
				s.assertMissing(t, s.binDir, s.etcDir, s.stateDir)
			}
		})
	}
}

func TestPanelInstallerRejectsASumsFileWithoutTheTarball(t *testing.T) {
	s := newPanelSandbox(t, panelSandboxOptions{})
	s.sums = filepath.Join(s.control, "SHA256SUMS")
	if err := os.WriteFile(s.sums, []byte(strings.Repeat("0", 64)+"  panel-other-linux-amd64.tar.gz\n"), 0600); err != nil {
		t.Fatal(err)
	}
	output, code := s.run(t, nil)
	if code != 1 || !strings.Contains(output, "checksum for "+latestPanelName+" not found in SHA256SUMS") {
		t.Fatalf("exit=%d output=\n%s", code, output)
	}
	s.assertMissing(t, s.binDir, s.etcDir)
}

func TestPanelInstallerFailsClosedWhenSumsUnavailable(t *testing.T) {
	s := newPanelSandbox(t, panelSandboxOptions{})
	output, code := s.run(t, nil)
	if code != 1 || !strings.Contains(output, "failed to download SHA256SUMS") {
		t.Fatalf("exit=%d output=\n%s", code, output)
	}
	s.assertMissing(t, s.binDir, s.etcDir)
}

func TestPanelInstallerUsesWgetWhenCurlIsMissing(t *testing.T) {
	s := newPanelSandbox(t, panelSandboxOptions{withoutCurl: true})
	s.writeSums(t, latestPanelName)
	output, code := s.run(t, nil)
	if code != 0 {
		t.Fatalf("exit=%d output=\n%s", code, output)
	}
	requireOutput(t, output, "verified SHA-256 for "+latestPanelName, "panel is healthy")
	if calls := s.calls(t, "curl"); len(calls) != 0 {
		t.Fatalf("curl must not be used: %q", calls)
	}
	calls := s.calls(t, "wget")
	health := "-q -O /dev/null -T 2 http://127.0.0.1:8080/healthz"
	switch {
	case len(calls) != 3,
		!strings.HasPrefix(calls[0], "-qO ") || !strings.Contains(calls[0], " --https-only --secure-protocol=TLSv1_2 ") || !strings.HasSuffix(calls[0], " https://github.com/senhao-xu/vps-node/releases/latest/download/"+latestPanelName),
		!strings.HasPrefix(calls[1], "-qO ") || !strings.Contains(calls[1], " --https-only --secure-protocol=TLSv1_2 ") || !strings.HasSuffix(calls[1], " https://github.com/senhao-xu/vps-node/releases/latest/download/SHA256SUMS"),
		calls[2] != health:
		t.Fatalf("wget calls: %q", calls)
	}
	requireOutput(t, output, "Open http://<this host>:8080", "panel installed")
	s.assertFile(t, s.binDir+"/panel", newPanelBinary, 0755)
}

func TestPanelInstallerUninstall(t *testing.T) {
	t.Run("keeps-config-and-data", func(t *testing.T) {
		s := newPanelSandbox(t, panelSandboxOptions{})
		s.installPrevious(t)
		if err := os.MkdirAll(s.backupDir, 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(s.backupDir+"/panel.previous", []byte(oldPanelBinary), 0600); err != nil {
			t.Fatal(err)
		}
		output, code := s.run(t, map[string]string{"MOCK_USER_EXISTS": "1"}, "uninstall")
		if code != 0 {
			t.Fatalf("exit=%d output=\n%s", code, output)
		}
		requireOutput(t, output, "configuration ("+s.etcDir+") and data ("+s.stateDir+") were kept")
		s.assertMissing(t, s.binDir+"/panel", s.unitDir+"/panel.service", s.backupDir)
		s.assertFile(t, s.etcDir+"/panel.yaml", panelPreviousConfig, 0600)
		s.assertFile(t, s.customDB, "database v1\n", 0600)
		wantCalls := []string{"stop panel.service", "disable panel.service", "daemon-reload", "reset-failed panel.service"}
		if got := s.calls(t, "systemctl"); strings.Join(got, "|") != strings.Join(wantCalls, "|") {
			t.Fatalf("systemctl calls: %q", got)
		}
		if calls := s.calls(t, "userdel"); len(calls) != 0 {
			t.Fatalf("the service user must be kept: %q", calls)
		}
	})

	t.Run("purge", func(t *testing.T) {
		s := newPanelSandbox(t, panelSandboxOptions{})
		s.installPrevious(t)
		output, code := s.run(t, map[string]string{"MOCK_USER_EXISTS": "1"}, "uninstall", "--purge")
		if code != 0 {
			t.Fatalf("exit=%d output=\n%s", code, output)
		}
		requireOutput(t, output, "removed together with its configuration, data and the panel user")
		s.assertMissing(t, s.binDir+"/panel", s.unitDir+"/panel.service", s.backupDir, s.etcDir, s.stateDir)
		if calls := s.calls(t, "userdel"); len(calls) != 1 || calls[0] != "panel" {
			t.Fatalf("userdel calls: %q", calls)
		}
	})

	t.Run("nothing-installed", func(t *testing.T) {
		s := newPanelSandbox(t, panelSandboxOptions{withoutSystemd: true})
		output, code := s.run(t, nil, "uninstall")
		if code != 0 || !strings.Contains(output, "panel is not installed; nothing to do") {
			t.Fatalf("exit=%d output=\n%s", code, output)
		}
		if calls := s.calls(t, "systemctl"); len(calls) != 0 {
			t.Fatalf("systemctl calls: %q", calls)
		}
	})
}

func TestPanelInstallerHelp(t *testing.T) {
	s := newPanelSandbox(t, panelSandboxOptions{})
	output, code := s.run(t, nil, "--help")
	if code != 0 {
		t.Fatalf("exit=%d output=\n%s", code, output)
	}
	requireOutput(t, output, "usage: curl -fsSL <script url> | sh", "sh -s -- uninstall [--purge]", "PANEL_DOWNLOAD_BASE")
}

// TestInstallersRunCompletelyOrNotAtAll feeds truncated copies of both
// installers to sh on stdin, exactly like `curl ... | sh`. A download that is
// cut short must never execute part of a program: either nothing has run or
// the run is indistinguishable from the complete script.
func TestInstallersRunCompletelyOrNotAtAll(t *testing.T) {
	env := map[string]string{"PANEL_URL": "https://panel.example", "SERVER_ID": "1", "AGENT_KEY": "test-key"}
	for name, source := range map[string]string{"install-agent.sh": AgentInstallScript, "install-panel.sh": panelInstallSource(t)} {
		t.Run(name, func(t *testing.T) {
			s := newPanelSandbox(t, panelSandboxOptions{})
			s.writeSums(t, latestPanelName, latestAgentName)
			if err := os.Mkdir(s.binDir, 0700); err != nil {
				t.Fatal(err)
			}
			script := s.rewrite(source)
			_, fullCode, fullLog := s.pipe(t, script, env)
			if fullCode != 0 || fullLog == "" {
				t.Fatalf("the complete script must run the mocks (exit %d):\n%s", fullCode, fullLog)
			}

			lines := strings.SplitAfter(script, "\n")
			cuts := make([]string, 0, len(lines)+40)
			for cut := 1; cut < len(lines); cut++ {
				cuts = append(cuts, strings.Join(lines[:cut], ""))
			}
			for cut := len(script) - 40; cut < len(script); cut++ {
				cuts = append(cuts, script[:cut])
			}
			for i, program := range cuts {
				output, code, log := s.pipe(t, program, env)
				switch {
				case log == "":
				case code == fullCode && log == fullLog:
				default:
					t.Fatalf("cut %d ran part of the program (exit %d):\noutput:\n%s\nlog:\n%s", i, code, output, log)
				}
			}
		})
	}
}
