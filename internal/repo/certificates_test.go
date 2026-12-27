package repo_test

import (
	"errors"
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
