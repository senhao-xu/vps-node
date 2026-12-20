package deploy

import (
	"bytes"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

func gitIn(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", append([]string{
		"-C", dir, "-c", "user.name=test", "-c", "user.email=test@example.com", "-c", "commit.gpgsign=false",
	}, args...)...)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
}

// history builds a repository with one base commit that carries tag when it
// is not empty, followed by one commit per message.
func history(t *testing.T, tag string, messages ...string) string {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git is required to build a commit history")
	}
	dir := t.TempDir()
	gitIn(t, dir, "init", "-q")
	commit := func(index int, message string) {
		if err := os.WriteFile(filepath.Join(dir, "file"), []byte(fmt.Sprint(index)), 0o600); err != nil {
			t.Fatal(err)
		}
		gitIn(t, dir, "add", "-A")
		gitIn(t, dir, "commit", "-q", "--allow-empty", "-m", message)
	}
	commit(0, "chore: before the tag")
	if tag != "" {
		gitIn(t, dir, "tag", tag)
	}
	for index, message := range messages {
		commit(index+1, message)
	}
	return dir
}

// nextVersion runs the script in dir. A refused history reports "error: ..."
// followed by the script's message.
func nextVersion(t *testing.T, dir string) string {
	t.Helper()
	script, err := filepath.Abs("next-version.sh")
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("sh", script)
	cmd.Dir = dir
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Run(); err != nil {
		return "error: " + strings.TrimSpace(stderr.String())
	}
	return strings.TrimSpace(stdout.String())
}

// TestNextVersionFollowsConventionalCommits covers the rule the automatic
// release tags are built on: the commits since the latest tag decide the bump.
func TestNextVersionFollowsConventionalCommits(t *testing.T) {
	for _, tc := range []struct {
		name     string
		tag      string
		messages []string
		want     string
	}{
		{name: "first feature", messages: []string{"chore: init", "feat: first feature"}, want: "0.1.0"},
		{name: "no release without a release-worthy commit", messages: []string{"chore: init", "docs: readme"}},
		{name: "fix", tag: "v1.2.3", messages: []string{"fix(agent): close the leak"}, want: "1.2.4"},
		{name: "performance change", tag: "v1.2.3", messages: []string{"perf: faster sync"}, want: "1.2.4"},
		{name: "dependency upgrade", tag: "v1.2.3", messages: []string{"build(deps): upgrade sing-box"}, want: "1.2.4"},
		{name: "feature wins over fix", tag: "v1.2.3", messages: []string{"fix: a", "feat(web): b"}, want: "1.3.0"},
		{name: "breaking change before 1.0 bumps the minor", tag: "v0.4.2", messages: []string{"feat!: drop the old config"}, want: "0.5.0"},
		{name: "breaking footer from 1.0 on bumps the major", tag: "v1.2.3", messages: []string{"feat: x\n\nBREAKING CHANGE: y"}, want: "2.0.0"},
		{name: "breaking wins over everything", tag: "v1.2.3", messages: []string{"fix: a", "feat: b", "fix(api)!: c"}, want: "2.0.0"},
		{name: "non-release types", tag: "v1.2.3", messages: []string{
			"docs: a", "refactor(web): b", "test: c", "chore(deploy): d", "ci: e", "style: f",
		}},
		{name: "merges and reverts are not features", tag: "v1.2.3", messages: []string{
			"Merge branch 'dev'", `Revert "feat: gone"`, "chore: x",
		}},
		{name: "types are case-insensitive", tag: "v1.2.3", messages: []string{"Fix(agent): leak"}, want: "1.2.4"},
		{name: "a pre-release tag counts as its version", tag: "v1.2.3-rc1", messages: []string{"fix: a"}, want: "1.2.4"},
		{name: "a tagged head has nothing to release", tag: "v1.2.3"},
		{name: "a two-part tag is refused", tag: "v1.2", messages: []string{"fix: a"}, want: "error"},
		{name: "a four-part tag is refused", tag: "v1.2.3.4", messages: []string{"fix: a"}, want: "error"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := nextVersion(t, history(t, tc.tag, tc.messages...))
			if tc.want == "error" {
				if !strings.HasPrefix(got, "error: ") {
					t.Fatalf("tag %s must be refused, got %q", tc.tag, got)
				}
				return
			}
			if got != tc.want {
				t.Fatalf("next version = %q, want %q", got, tc.want)
			}
		})
	}
}

// TestReleaseTagWorkflowStartsEveryReleaseWorkflow keeps the tagger wired to
// the workflows that publish a release: a tag pushed with GITHUB_TOKEN starts
// nothing by itself, so each of them must be dispatched by name.
func TestReleaseTagWorkflowStartsEveryReleaseWorkflow(t *testing.T) {
	data, err := os.ReadFile(filepath.Join("..", ".github", "workflows", "release-tag.yml"))
	if err != nil {
		t.Fatal(err)
	}
	workflow := string(data)
	for _, name := range []string{"release.yml", "docker.yml", "docker-agent.yml"} {
		target, err := os.ReadFile(filepath.Join("..", ".github", "workflows", name))
		if err != nil {
			t.Fatalf("release tag depends on %s: %v", name, err)
		}
		if !strings.Contains(workflow, "gh workflow run "+name+" ") {
			t.Errorf("release tag must start %s for the new tag", name)
		}
		if !strings.Contains(string(target), "workflow_dispatch:") {
			t.Errorf("%s must accept workflow_dispatch to be started by the release tag workflow", name)
		}
	}
	if !strings.Contains(workflow, "--workflow ci.yml") {
		t.Error("release tag must wait for the CI of the commit before tagging it")
	}
	var parsed struct {
		Concurrency struct {
			Group            string `yaml:"group"`
			CancelInProgress bool   `yaml:"cancel-in-progress"`
		} `yaml:"concurrency"`
	}
	if err := yaml.Unmarshal(data, &parsed); err != nil {
		t.Fatal(err)
	}
	if parsed.Concurrency.Group == "" || parsed.Concurrency.CancelInProgress {
		t.Error("release tag runs must queue behind each other instead of cancelling: every run needs the tag of the previous one")
	}
}
