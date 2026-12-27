package repo

import (
	"context"
	"database/sql"
	"encoding/json"
	"time"
)

type TLSCertificate struct {
	ID        int64
	Name      string
	Domains   []string
	Issuer    string
	NotBefore time.Time
	NotAfter  time.Time
	CertEnc   []byte
	KeyEnc    []byte
	CreatedAt time.Time
	UpdatedAt time.Time
}

type NewTLSCertificate struct {
	Name      string
	Domains   []string
	Issuer    string
	NotBefore time.Time
	NotAfter  time.Time
	CertEnc   []byte
	KeyEnc    []byte
}

func (r *Repo) CreateTLSCertificate(ctx context.Context, in NewTLSCertificate) (int64, error) {
	domainsJSON, err := json.Marshal(in.Domains)
	if err != nil {
		return 0, err
	}
	now := nowUnix()
	res, err := r.DB.ExecContext(ctx,
		`INSERT INTO tls_certificates (name, domains_json, issuer, not_before, not_after, cert_enc, key_enc, created_at, updated_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		in.Name, string(domainsJSON), in.Issuer, in.NotBefore.Unix(), in.NotAfter.Unix(), in.CertEnc, in.KeyEnc, now, now)
	if err != nil {
		return 0, mapErr(err)
	}
	return res.LastInsertId()
}

func (r *Repo) GetTLSCertificate(ctx context.Context, id int64) (TLSCertificate, error) {
	row := r.DB.QueryRowContext(ctx,
		`SELECT id, name, domains_json, issuer, not_before, not_after, cert_enc, key_enc, created_at, updated_at
		 FROM tls_certificates WHERE id = ?`, id)
	return scanTLSCertificate(row.Scan)
}

func (r *Repo) ListTLSCertificates(ctx context.Context) ([]TLSCertificate, error) {
	rows, err := r.DB.QueryContext(ctx,
		`SELECT id, name, domains_json, issuer, not_before, not_after, cert_enc, key_enc, created_at, updated_at
		 FROM tls_certificates ORDER BY not_after ASC, id ASC`)
	if err != nil {
		return nil, mapErr(err)
	}
	defer rows.Close()

	items := []TLSCertificate{}
	for rows.Next() {
		c, err := scanTLSCertificate(rows.Scan)
		if err != nil {
			return nil, mapErr(err)
		}
		items = append(items, c)
	}
	return items, rows.Err()
}

func (r *Repo) UpdateTLSCertificate(ctx context.Context, id int64, in NewTLSCertificate) (TLSCertificate, error) {
	domainsJSON, err := json.Marshal(in.Domains)
	if err != nil {
		return TLSCertificate{}, err
	}
	res, err := r.DB.ExecContext(ctx,
		`UPDATE tls_certificates
		 SET name = ?, domains_json = ?, issuer = ?, not_before = ?, not_after = ?, cert_enc = ?, key_enc = ?, updated_at = ?
		 WHERE id = ?`,
		in.Name, string(domainsJSON), in.Issuer, in.NotBefore.Unix(), in.NotAfter.Unix(), in.CertEnc, in.KeyEnc, nowUnix(), id)
	if err != nil {
		return TLSCertificate{}, mapErr(err)
	}
	if rowsAffected(res) == 0 {
		return TLSCertificate{}, ErrNotFound
	}
	return r.GetTLSCertificate(ctx, id)
}

func (r *Repo) DeleteTLSCertificate(ctx context.Context, id int64) error {
	res, err := r.DB.ExecContext(ctx, `DELETE FROM tls_certificates WHERE id = ?`, id)
	if err != nil {
		return mapErr(err)
	}
	if rowsAffected(res) == 0 {
		return ErrNotFound
	}
	return nil
}

// ListAllNodes returns every managed node across all servers, ordered by id.
func (r *Repo) ListAllNodes(ctx context.Context) ([]Node, error) {
	rows, err := r.DB.QueryContext(ctx, nodeSelect+` ORDER BY id ASC`)
	if err != nil {
		return nil, mapErr(err)
	}
	return collectNodes(rows)
}

// UpdateNodesSecretsAndBump updates protocol_settings and secret_enc for a
// batch of nodes in a single transaction and bumps every affected server's
// revision once.
type NodeSecretUpdate struct {
	NodeID           int64
	ServerID         int64
	ProtocolSettings string
	SecretEnc        []byte
}

func (r *Repo) UpdateNodesSecretsAndBump(ctx context.Context, updates []NodeSecretUpdate) error {
	if len(updates) == 0 {
		return nil
	}
	err := Tx(ctx, r.DB, func(tx *sql.Tx) error {
		now := nowUnix()
		serverIDs := make([]int64, 0, len(updates))
		for _, u := range updates {
			if _, err := tx.ExecContext(ctx,
				`UPDATE nodes SET protocol_settings = ?, secret_enc = ?, updated_at = ? WHERE id = ?`,
				u.ProtocolSettings, u.SecretEnc, now, u.NodeID); err != nil {
				return mapErr(err)
			}
			serverIDs = append(serverIDs, u.ServerID)
		}
		return bumpServersExec(ctx, tx, serverIDs...)
	})
	if err != nil {
		return err
	}
	BumpContentEpoch()
	return nil
}

func scanTLSCertificate(scan func(dest ...any) error) (TLSCertificate, error) {
	var c TLSCertificate
	var domainsJSON string
	var notBefore, notAfter, createdAt, updatedAt int64
	if err := scan(&c.ID, &c.Name, &domainsJSON, &c.Issuer, &notBefore, &notAfter, &c.CertEnc, &c.KeyEnc, &createdAt, &updatedAt); err != nil {
		return TLSCertificate{}, mapErr(err)
	}
	c.Domains = []string{}
	_ = json.Unmarshal([]byte(domainsJSON), &c.Domains)
	c.NotBefore = toTime(notBefore)
	c.NotAfter = toTime(notAfter)
	c.CreatedAt = toTime(createdAt)
	c.UpdatedAt = toTime(updatedAt)
	return c, nil
}
