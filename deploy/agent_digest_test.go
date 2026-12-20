package deploy

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

const digestPattern = `^[0-9a-f]{64}$`

var agentTags = []string{"with_quic", "with_utls", "with_wireguard", "with_gvisor", "with_naive_outbound", "with_musl", "netgo", "osusergo"}

// agentDigestOf runs deploy/agent-digest.sh inside the module rooted at dir.
func agentDigestOf(t *testing.T, dir string) string {
	t.Helper()
	goBinary, err := exec.LookPath("go")
	if err != nil {
		t.Skip("go is required to compute the Agent code digest")
	}
	cmd := exec.Command("sh", filepath.Join(dir, "deploy", "agent-digest.sh"))
	cmd.Env = append(os.Environ(), "PATH="+filepath.Dir(goBinary)+":"+os.Getenv("PATH"))
	// Only stdout is the digest. On a cold module cache `go list` inside the
	// script downloads dependencies and reports that on stderr.
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Run(); err != nil {
		t.Fatalf("agent-digest.sh: %v\n%s", err, stderr.String())
	}
	return strings.TrimSpace(stdout.String())
}

// copyTree copies a directory without following symbolic links.
func copyTree(t *testing.T, source, target string) {
	t.Helper()
	err := filepath.WalkDir(source, func(path string, entry os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		relative, _ := filepath.Rel(source, path)
		destination := filepath.Join(target, relative)
		info, err := entry.Info()
		if err != nil {
			return err
		}
		if entry.IsDir() {
			return os.MkdirAll(destination, info.Mode().Perm())
		}
		if err := os.MkdirAll(filepath.Dir(destination), 0o755); err != nil {
			return err
		}
		if info.Mode()&os.ModeSymlink != 0 {
			link, err := os.Readlink(path)
			if err != nil {
				return err
			}
			return os.Symlink(link, destination)
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		return os.WriteFile(destination, data, info.Mode().Perm())
	})
	if err != nil {
		t.Fatal(err)
	}
}

func appendLine(t *testing.T, path, line string) {
	t.Helper()
	file, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := file.WriteString(line); err != nil {
		t.Fatal(err)
	}
	if err := file.Close(); err != nil {
		t.Fatal(err)
	}
}

// TestAgentDigestTracksOnlyTheAgentCode is the property the split image
// workflows rely on: the digest changes with the Agent code and with nothing
// else, so a panel-only release keeps the digest of every installed Agent.
func TestAgentDigestTracksOnlyTheAgentCode(t *testing.T) {
	root, err := filepath.Abs("..")
	if err != nil {
		t.Fatal(err)
	}
	base := agentDigestOf(t, root)
	if !regexp.MustCompile(digestPattern).MatchString(base) {
		t.Fatalf("not a SHA-256 digest: %q", base)
	}
	if agentDigestOf(t, root) != base {
		t.Fatal("digest is not stable")
	}

	copied := filepath.Join(t.TempDir(), "elsewhere")
	for _, name := range []string{"cmd", "internal", "deploy/agent-digest.sh", "deploy/agent-go.sh", "go.mod", "go.sum"} {
		copyTree(t, filepath.Join(root, name), filepath.Join(copied, name))
	}
	if got := agentDigestOf(t, copied); got != base {
		t.Fatalf("digest depends on the checkout location: %s != %s", got, base)
	}

	// A panel-only change, the case for every release without Agent work.
	appendLine(t, filepath.Join(copied, "internal", "web", "web.go"), "\n// a panel-only change\n")
	appendLine(t, filepath.Join(copied, "cmd", "panel", "main.go"), "\n// another panel-only change\n")
	if got := agentDigestOf(t, copied); got != base {
		t.Fatalf("a panel-only change altered the Agent digest: %s != %s", got, base)
	}

	// An Agent change, in a package shared with the panel.
	appendLine(t, filepath.Join(copied, "internal", "logx", "logx.go"), "\n// an agent change\n")
	if got := agentDigestOf(t, copied); got == base {
		t.Fatal("an Agent change kept the Agent digest")
	}
}

type pushFilter struct {
	Branches []string `yaml:"branches"`
	Tags     []string `yaml:"tags"`
	Paths    []string `yaml:"paths"`
}

// matchPath reports whether a GitHub path filter selects path: the last
// matching pattern decides, so a later "!pattern" excludes again.
func matchPath(patterns []string, path string) bool {
	selected := false
	for _, pattern := range patterns {
		negated := strings.HasPrefix(pattern, "!")
		if globMatch(strings.TrimPrefix(pattern, "!"), path) {
			selected = !negated
		}
	}
	return selected
}

// globMatch implements the GitHub Actions path patterns used by the
// workflows: "*" and "?" never cross "/", "**" spans directories, "[...]"
// is a character class and a leading "!" negates nothing here.
func globMatch(pattern, path string) bool {
	var expression strings.Builder
	expression.WriteString("^")
	runes := []rune(pattern)
	for index := 0; index < len(runes); index++ {
		switch current := runes[index]; current {
		case '*':
			if index+1 < len(runes) && runes[index+1] == '*' {
				index++
				expression.WriteString(".*")
			} else {
				expression.WriteString("[^/]*")
			}
		case '?':
			expression.WriteString("[^/]")
		case '+':
			expression.WriteString("[^/]+")
		case '[':
			end := index + 1
			if end < len(runes) && (runes[end] == '!' || runes[end] == '^') {
				end++
			}
			if end < len(runes) && runes[end] == ']' {
				end++
			}
			for end < len(runes) && runes[end] != ']' {
				end++
			}
			if end >= len(runes) {
				expression.WriteString(regexp.QuoteMeta(string(current)))
				continue
			}
			class := string(runes[index+1 : end])
			if strings.HasPrefix(class, "!") {
				class = "^" + class[1:]
			}
			expression.WriteString("[" + class + "]")
			index = end
		default:
			expression.WriteString(regexp.QuoteMeta(string(current)))
		}
	}
	expression.WriteString("$")
	matched, _ := regexp.MatchString(expression.String(), path)
	return matched
}

// agentCodePaths lists the module directories that are compiled into
// panel-agent, as paths relative to the module root.
func agentCodePaths(t *testing.T) []string {
	t.Helper()
	goBinary, err := exec.LookPath("go")
	if err != nil {
		t.Skip("go is required to list the Agent code")
	}
	root, err := filepath.Abs("..")
	if err != nil {
		t.Fatal(err)
	}
	module, err := os.ReadFile(filepath.Join(root, "go.mod"))
	if err != nil {
		t.Fatal(err)
	}
	name := ""
	for _, line := range strings.Split(string(module), "\n") {
		if strings.HasPrefix(line, "module ") {
			name = strings.TrimSpace(strings.TrimPrefix(line, "module "))
		}
	}
	if name == "" {
		t.Fatal("go.mod has no module line")
	}
	cmd := exec.Command(goBinary, "list", "-deps", "-tags", strings.Join(agentTags, ","), "-f", "{{.Dir}}", "./cmd/agent")
	cmd.Dir = root
	cmd.Env = append(os.Environ(), "CGO_ENABLED=1", "GOOS=linux", "GOARCH=amd64")
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("go list: %v", err)
	}
	var paths []string
	for _, dir := range strings.Split(strings.TrimSpace(string(out)), "\n") {
		if rel, err := filepath.Rel(root, dir); err == nil && !strings.HasPrefix(rel, "..") {
			paths = append(paths, filepath.ToSlash(rel))
		}
	}
	if len(paths) == 0 {
		t.Fatal("go list reported no module packages")
	}
	return paths
}

func workflowPaths(t *testing.T, name string) pushFilter {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("..", ".github", "workflows", name))
	if err != nil {
		t.Fatal(err)
	}
	var workflow struct {
		On struct {
			Push pushFilter `yaml:"push"`
		} `yaml:"on"`
	}
	if err := yaml.Unmarshal(data, &workflow); err != nil {
		t.Fatal(err)
	}
	return workflow.On.Push
}

// TestAgentImageWorkflowFollowsTheAgentCode keeps the path filter of the
// agent image workflow in sync with the Agent code: every directory that is
// compiled into panel-agent must rebuild the image, test files must not (they
// change no Agent code), and release tags must always build.
func TestAgentImageWorkflowFollowsTheAgentCode(t *testing.T) {
	push := workflowPaths(t, "docker-agent.yml")
	if len(push.Tags) != 1 || push.Tags[0] != "v*" || len(push.Branches) != 1 || push.Branches[0] != "main" {
		t.Fatalf("the agent image must build for main and every release tag: %+v", push)
	}
	for _, file := range []string{"go.mod", "go.sum", "deploy/Dockerfile.agent", "deploy/agent-digest.sh", "deploy/agent-go.sh", ".github/workflows/docker-agent.yml"} {
		if !matchPath(push.Paths, file) {
			t.Errorf("%s must rebuild the agent image; paths: %q", file, push.Paths)
		}
	}
	for _, dir := range agentCodePaths(t) {
		for _, file := range []string{"source.go", "source_linux.go", "nested/source.go"} {
			if !matchPath(push.Paths, dir+"/"+file) {
				t.Errorf("%s/%s is Agent code but does not rebuild the agent image; paths: %q", dir, file, push.Paths)
			}
		}
		for _, file := range []string{"source_test.go", "nested/source_test.go"} {
			if matchPath(push.Paths, dir+"/"+file) {
				t.Errorf("%s/%s changes no Agent code and must not rebuild the agent image", dir, file)
			}
		}
	}
	// The panel image has no filter: the web UI and most packages belong to it.
	if filter := workflowPaths(t, "docker.yml"); len(filter.Paths) != 0 || len(filter.Tags) != 1 || filter.Tags[0] != "v*" {
		t.Errorf("the panel image must follow every push and release tag: %+v", filter)
	}
}

func TestGlobMatchFollowsGitHubPathSemantics(t *testing.T) {
	patterns := []string{"cmd/agent/**", "internal/logx/**", "go.mod", "!**/*_test.go"}
	for path, want := range map[string]bool{
		"cmd/agent/main.go":             true,
		"cmd/agent/sub/helper.go":       true,
		"cmd/agent/main_test.go":        false,
		"cmd/agent/sub/nested_test.go":  false,
		"internal/logx/logx.go":         true,
		"internal/logx/logx_test.go":    false,
		"go.mod":                        true,
		"go.sum":                        false,
		"internal/web/web.go":           false,
		"internal/agentruntime/loop.go": false,
		"deploy/install-agent.sh":       false,
		"cmd/panel/../agent/./main.go":  false,
	} {
		if got := matchPath(patterns, path); got != want {
			t.Errorf("matchPath(%q) = %v, want %v", path, got, want)
		}
	}
}
