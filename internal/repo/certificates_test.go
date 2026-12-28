package repo_test

import (
	"errors"
	"fmt"
	"testing"

	"vps-node/internal/repo"
)

func TestCertificateSyncSkipsStaleNodes(t *testing.T) {
	ctx := t.Context()
	r := newTestRepo(t)
	server := mustCreateServer(t, r, "server")
	certID, err := r.CreateTLSCertificate(ctx, repo.NewTLSCertificate{
		Name: "test", CertEnc: []byte("cert"), KeyEnc: []byte("key"),
	})
	if err != nil {
		t.Fatal(err)
	}
	cert, err := r.GetTLSCertificate(ctx, certID)
	if err != nil {
		t.Fatal(err)
	}
	var updates []repo.NodeSecretUpdate
	for i, name := range []string{"settings", "secret", "removed", "unchanged"} {
		id := mustCreateNode(t, r, server, name, 1001+i)
		node, err := r.GetNode(ctx, id)
		if err != nil {
			t.Fatal(err)
		}
		updates = append(updates, repo.NodeSecretUpdate{
			Original: node, ProtocolSettings: `{"cert_id":1}`, SecretEnc: []byte("renewed"),
		})
	}
	// Interleave edits after reading the nodes and before committing the batch.
	if _, err := r.DB.Exec(`
		UPDATE nodes SET protocol_settings='{"network":"ws"}' WHERE name='settings';
		UPDATE nodes SET secret_enc=CAST('edited' AS BLOB) WHERE name='secret';
		DELETE FROM nodes WHERE name='removed'`); err != nil {
		t.Fatal(err)
	}
	stale, err := r.UpdateNodesSecretsAndBump(ctx, cert, updates)
	if err != nil || len(stale) != 3 {
		t.Fatalf("got %d stale nodes, want 3: %v", len(stale), err)
	}
	nodes, err := r.ListAllNodes(ctx)
	if err != nil || len(nodes) != 3 {
		t.Fatalf("expected three remaining nodes: %v", err)
	}
	if nodes[0].ProtocolSettings != `{"network":"ws"}` || string(nodes[1].SecretEnc) != "edited" || string(nodes[2].SecretEnc) != "renewed" {
		t.Fatal("sync must only write the unchanged node")
	}
	if err := r.DeleteTLSCertificate(ctx, certID); err != nil {
		t.Fatal(err)
	}
	if _, err := r.UpdateNodesSecretsAndBump(ctx, cert, updates); !errors.Is(err, repo.ErrConflict) {
		t.Fatalf("sync using a deleted certificate returned %v", err)
	}
}

func TestDetachCertificateKeepsUnhealthyNodeHidden(t *testing.T) {
	ctx := t.Context()
	r := newTestRepo(t)
	server := mustCreateServer(t, r, "server")
	certID, err := r.CreateTLSCertificate(ctx, repo.NewTLSCertificate{
		Name: "test", CertEnc: []byte("cert"), KeyEnc: []byte("key"),
	})
	if err != nil {
		t.Fatal(err)
	}
	node, err := r.CreateNode(ctx, repo.NewNode{
		ServerID: server, Name: "tls", Protocol: repo.ProtocolTrojan, Port: 443,
		ProtocolSettings: fmt.Sprintf(`{"cert_id":%d,"server_name":"example.com"}`, certID),
		SecretEnc:        []byte("node copy"),
	})
	if err != nil {
		t.Fatal(err)
	}
	user := mustCreateUserWithNodes(t, r, "test", []int64{node})
	if _, err := r.DB.ExecContext(ctx, `INSERT INTO node_health(node_id,interval_minutes,auto_hide,streak,down,checked_at)
		VALUES (?,60,1,-3,1,1000)`, node); err != nil {
		t.Fatal(err)
	}
	if err := r.DeleteTLSCertificate(ctx, certID); err != nil {
		t.Fatal(err)
	}
	check := func(wantDown, wantStreak, wantChecked int) {
		t.Helper()
		var down, streak, checked int
		if err := r.DB.QueryRowContext(ctx, "SELECT down,streak,checked_at FROM node_health WHERE node_id=?", node).Scan(&down, &streak, &checked); err != nil {
			t.Fatal(err)
		}
		if down != wantDown || streak != wantStreak || checked != wantChecked {
			t.Fatalf("unexpected health: down=%d streak=%d checked_at=%d", down, streak, checked)
		}
	}
	check(1, -3, 1000)
	if nodes, err := r.ListSubscriptionNodes(ctx, user); err != nil || len(nodes) != 0 {
		t.Fatalf("unhealthy node reappeared: count=%d err=%v", len(nodes), err)
	}
	if _, err := r.DB.ExecContext(ctx, `UPDATE nodes SET protocol_settings='{"server_name":"changed.example.com"}' WHERE id=?`, node); err != nil {
		t.Fatal(err)
	}
	check(0, 0, 0)
}
