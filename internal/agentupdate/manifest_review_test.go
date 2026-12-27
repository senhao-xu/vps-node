package agentupdate

import "testing"

func TestIsDowngradeRejectsSemverToCommitHash(t *testing.T) {
	if !isDowngrade("v1.2.3", "deadbeef") {
		t.Fatal("moving from semver release to commit-hash build must be treated as a downgrade")
	}
	if isDowngrade("deadbeef", "v1.2.3") {
		t.Fatal("moving from commit-hash build to semver release should not be treated as a downgrade")
	}
}
