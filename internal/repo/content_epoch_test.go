package repo_test

import (
	"context"
	"errors"
	"sync"
	"testing"

	"vps-node/internal/repo"
)

func TestContentEpochBumpAndLoad(t *testing.T) {
	before := repo.ContentEpoch()
	repo.BumpContentEpoch()
	if got := repo.ContentEpoch(); got != before+1 {
		t.Fatalf("ContentEpoch after one bump = %d, want %d", got, before+1)
	}
	if got := repo.ContentEpoch(); got != before+1 {
		t.Fatalf("ContentEpoch must be stable without bumps: %d != %d", got, before+1)
	}
}

func TestContentEpochConcurrentBumpAndLoad(t *testing.T) {
	before := repo.ContentEpoch()
	const goroutines, bumpsPerGoroutine = 8, 250
	var wg sync.WaitGroup
	for g := 0; g < goroutines; g++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < bumpsPerGoroutine; i++ {
				repo.BumpContentEpoch()
				if repo.ContentEpoch() <= before {
					t.Error("epoch must increase monotonically under concurrent bumps")
					return
				}
			}
		}()
	}
	wg.Wait()
	if got := repo.ContentEpoch(); got != before+goroutines*bumpsPerGoroutine {
		t.Fatalf("epoch after %d bumps = %d, want %d", goroutines*bumpsPerGoroutine, got, before+goroutines*bumpsPerGoroutine)
	}
}

func TestUpdateCustomNodeCacheAndBumpEpochOnlyOnChange(t *testing.T) {
	r := newTestRepo(t)
	ctx := context.Background()
	id, err := r.CreateCustomNode(ctx, repo.NewCustomNode{
		Name: "epoch-sub", SourceType: repo.CustomNodeSourceSubscription, ContentEnc: []byte("url"), Status: repo.CustomNodeStatusActive,
	})
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	prev, err := r.GetCustomNode(ctx, id)
	if err != nil {
		t.Fatalf("get: %v", err)
	}

	before := repo.ContentEpoch()
	if err := r.UpdateCustomNodeCacheAndBump(ctx, id, prev, "ss://v1", "", 1000); err != nil {
		t.Fatalf("first cache write: %v", err)
	}
	if got := repo.ContentEpoch(); got != before+1 {
		t.Fatalf("empty cache -> v1 must bump epoch: before=%d after=%d", before, got)
	}

	prev, err = r.GetCustomNode(ctx, id)
	if err != nil {
		t.Fatalf("get: %v", err)
	}
	before = repo.ContentEpoch()
	if err := r.UpdateCustomNodeCacheAndBump(ctx, id, prev, "ss://v1", "", 2000); err != nil {
		t.Fatalf("unchanged cache write: %v", err)
	}
	if got := repo.ContentEpoch(); got != before {
		t.Fatalf("unchanged refresh must not bump epoch: before=%d after=%d", before, got)
	}

	prev, err = r.GetCustomNode(ctx, id)
	if err != nil {
		t.Fatalf("get: %v", err)
	}
	before = repo.ContentEpoch()
	if err := r.UpdateCustomNodeCacheAndBump(ctx, id, prev, "ss://v2", "", 3000); err != nil {
		t.Fatalf("changed cache write: %v", err)
	}
	if got := repo.ContentEpoch(); got != before+1 {
		t.Fatalf("changed refresh must bump epoch: before=%d after=%d", before, got)
	}

	// A stale (lost-race) snapshot changes nothing and must not bump: a
	// concurrent writer advances fetched_at past the caller's snapshot first.
	prev, err = r.GetCustomNode(ctx, id)
	if err != nil {
		t.Fatalf("get: %v", err)
	}
	if _, err := r.DB.ExecContext(ctx, `UPDATE custom_nodes SET fetched_at = fetched_at + 1 WHERE id = ?`, id); err != nil {
		t.Fatalf("advance fetched_at: %v", err)
	}
	before = repo.ContentEpoch()
	err = r.UpdateCustomNodeCacheAndBump(ctx, id, prev, "ss://v3", "", 4000)
	if !errors.Is(err, repo.ErrStaleCustomNodeCache) {
		t.Fatalf("stale write must report ErrStaleCustomNodeCache, got %v", err)
	}
	if got := repo.ContentEpoch(); got != before {
		t.Fatalf("stale (lost-race) write must not bump epoch: before=%d after=%d", before, got)
	}
}
