package repo_test

import (
	"testing"

	"vps-node/internal/repo"
)

func TestBatchNodeStatusCountsOnlyChanges(t *testing.T) {
	ctx := t.Context()
	r := newTestRepo(t)
	server := mustCreateServer(t, r, "server")
	active := mustCreateNode(t, r, server, "active", 443)
	disabled := mustCreateNode(t, r, server, "disabled", 8443)
	if err := r.SetNodeStatus(ctx, disabled, repo.NodeStatusDisabled); err != nil {
		t.Fatal(err)
	}
	ids := []int64{active, disabled}
	for _, want := range []int64{1, 0} {
		before, err := r.GetServerRevision(ctx, server)
		if err != nil {
			t.Fatal(err)
		}
		preview, err := r.BatchPreview(ctx, true, ids, repo.NodeStatusActive, nil)
		if err != nil {
			t.Fatal(err)
		}
		updated, skipped, missing, err := r.BatchSetNodeStatusAndBump(ctx, ids, repo.NodeStatusActive)
		if err != nil {
			t.Fatal(err)
		}
		if updated != want || len(skipped) != 0 || len(missing) != 0 || len(preview.Nodes) != int(want) || preview.Unchanged != len(ids)-int(want) {
			t.Fatalf("expected %d changes, got %d, skipped=%v missing=%v preview=%+v", want, updated, skipped, missing, preview)
		}
		if after, err := r.GetServerRevision(ctx, server); err != nil || after != before+want {
			t.Fatalf("revision %d -> %d, want delta %d, err=%v", before, after, want, err)
		}
	}
}
