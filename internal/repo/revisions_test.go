package repo_test

import (
	"context"
	"testing"
	"time"
)

func TestReconcileServerExpiryIdempotentAndWriteAvoiding(t *testing.T) {
	r := newTestRepo(t)
	ctx := context.Background()
	serverID := mustCreateServer(t, r, "s1")
	nodeID := mustCreateNode(t, r, serverID, "n1", 443)

	base := time.Date(2026, time.March, 20, 12, 0, 0, 0, time.UTC)
	userID := mustCreateUser(t, r, "uuid-expiry")
	if err := r.AuthorizeUserNode(ctx, userID, nodeID); err != nil {
		t.Fatalf("authorize: %v", err)
	}

	rev0, err := r.ReconcileServerExpiry(ctx, serverID, base)
	if err != nil {
		t.Fatalf("initial reconcile: %v", err)
	}
	if rev0 != 0 {
		t.Fatalf("no pending boundary change must keep revision 0, got %d", rev0)
	}

	// Repeating the same instant is a pure read: revision and row state stay
	// identical, proving no write transaction ran.
	revAgain, err := r.ReconcileServerExpiry(ctx, serverID, base)
	if err != nil || revAgain != rev0 {
		t.Fatalf("repeat reconcile at the same instant: %d %v", revAgain, err)
	}
	var updatedAt int64
	if err := r.DB.QueryRowContext(ctx,
		`SELECT updated_at FROM server_revisions WHERE server_id = ?`, serverID).Scan(&updatedAt); err != nil {
		t.Fatalf("read revision row: %v", err)
	}
	if updatedAt != base.Unix() {
		t.Fatalf("revision row updated_at must stay at the seed instant, got %d want %d", updatedAt, base.Unix())
	}

	// Advancing time with NO expiry/start boundary crossed must also stay
	// read-only (no write tx, expiry_checked_at untouched).
	revNoCross, err := r.ReconcileServerExpiry(ctx, serverID, base.Add(30*time.Second))
	if err != nil || revNoCross != rev0 {
		t.Fatalf("reconcile without crossing: %d %v", revNoCross, err)
	}
	var checkedAt int64
	if err := r.DB.QueryRowContext(ctx,
		`SELECT expiry_checked_at FROM server_revisions WHERE server_id = ?`, serverID).Scan(&checkedAt); err != nil {
		t.Fatalf("read expiry_checked_at: %v", err)
	}
	if checkedAt != base.Unix() {
		t.Fatalf("no-crossing reconcile must not open a write tx to update expiry_checked_at: got %d want %d", checkedAt, base.Unix())
	}

	// A boundary crossing inside the window reconciles exactly once.
	expiry := base.Add(time.Minute)
	if err := r.SetUserExpiry(ctx, userID, nil, &expiry); err != nil {
		t.Fatalf("set expiry: %v", err)
	}
	rev1, err := r.ReconcileServerExpiry(ctx, serverID, expiry)
	if err != nil || rev1 != rev0+1 {
		t.Fatalf("expiry crossing must bump once: rev=%d want=%d err=%v", rev1, rev0+1, err)
	}
	revSameWindow, err := r.ReconcileServerExpiry(ctx, serverID, expiry)
	if err != nil || revSameWindow != rev1 {
		t.Fatalf("repeat within the same checkpoint must not bump: %d %v", revSameWindow, err)
	}

	// Missing revision rows: agents still read revision 0 and the first
	// reconcile seeds the row without spurious bumps.
	server2 := mustCreateServer(t, r, "s2")
	rev, err := r.GetServerRevision(ctx, server2)
	if err != nil || rev != 0 {
		t.Fatalf("missing revision row must read 0, got %d %v", rev, err)
	}
	rev, err = r.ReconcileServerExpiry(ctx, server2, base)
	if err != nil || rev != 0 {
		t.Fatalf("reconcile on a fresh server: %d %v", rev, err)
	}
	if _, err := r.DB.ExecContext(ctx, `DELETE FROM server_revisions WHERE server_id = ?`, server2); err != nil {
		t.Fatalf("drop revision row: %v", err)
	}
	rev, err = r.ReconcileServerExpiry(ctx, server2, base.Add(time.Hour))
	if err != nil || rev != 0 {
		t.Fatalf("reconcile after row loss must reseed at 0: %d %v", rev, err)
	}
}
