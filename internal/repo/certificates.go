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
	var updated TLSCertificate
	err = Tx(ctx, r.DB, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx,
			`UPDATE tls_certificates
			 SET name = ?, domains_json = ?, issuer = ?, not_before = ?, not_after = ?, cert_enc = ?, key_enc = ?, updated_at = ?
			 WHERE id = ?`,
			in.Name, string(domainsJSON), in.Issuer, in.NotBefore.Unix(), in.NotAfter.Unix(), in.CertEnc, in.KeyEnc, nowUnix(), id)
		if err != nil {
			return mapErr(err)
		}
		if rowsAffected(res) == 0 {
			return ErrNotFound
		}
		row := tx.QueryRowContext(ctx,
			`SELECT id, name, domains_json, issuer, not_before, not_after, cert_enc, key_enc, created_at, updated_at
			 FROM tls_certificates WHERE id = ?`, id)
		updated, err = scanTLSCertificate(row.Scan)
		return err
	})
	return updated, err
}

func (r *Repo) RenameTLSCertificate(ctx context.Context, id int64, name string) (TLSCertificate, error) {
	var updated TLSCertificate
	err := Tx(ctx, r.DB, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx,
			`UPDATE tls_certificates SET name = ?, updated_at = ? WHERE id = ?`,
			name, nowUnix(), id)
		if err != nil {
			return mapErr(err)
		}
		if rowsAffected(res) == 0 {
			return ErrNotFound
		}
		row := tx.QueryRowContext(ctx,
			`SELECT id, name, domains_json, issuer, not_before, not_after, cert_enc, key_enc, created_at, updated_at
			 FROM tls_certificates WHERE id = ?`, id)
		updated, err = scanTLSCertificate(row.Scan)
		return err
	})
	return updated, err
}

func (r *Repo) DeleteTLSCertificate(ctx context.Context, id int64) error {
	return Tx(ctx, r.DB, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, `DELETE FROM tls_certificates WHERE id = ?`, id)
		if err != nil {
			return mapErr(err)
		}
		if rowsAffected(res) == 0 {
			return ErrNotFound
		}
		// Keep each node's encrypted PEM and detach only the vault reference.
		_, err = tx.ExecContext(ctx, `UPDATE nodes
			SET protocol_settings = json_remove(protocol_settings, '$.cert_id'), updated_at = ?
			WHERE json_extract(protocol_settings, '$.cert_id') = ?`, nowUnix(), id)
		return mapErr(err)
	})
}

// ListAllNodes returns every managed node across all servers, ordered by id.
func (r *Repo) ListAllNodes(ctx context.Context) ([]Node, error) {
	rows, err := r.DB.QueryContext(ctx, nodeSelect+` ORDER BY id ASC`)
	if err != nil {
		return nil, mapErr(err)
	}
	return collectNodes(rows)
}

type NodeSecretUpdate struct {
	Original         Node
	ProtocolSettings string
	SecretEnc        []byte
}

// UpdateNodesSecretsAndBump returns nodes changed or removed while their new
// settings were being prepared. Only successful writes affect server revisions.
func (r *Repo) UpdateNodesSecretsAndBump(ctx context.Context, cert TLSCertificate, updates []NodeSecretUpdate) ([]Node, error) {
	if len(updates) == 0 {
		return nil, nil
	}
	var stale []Node
	err := Tx(ctx, r.DB, func(tx *sql.Tx) error {
		var current bool
		if err := tx.QueryRowContext(ctx, `SELECT EXISTS(
			SELECT 1 FROM tls_certificates WHERE id = ? AND cert_enc = ? AND key_enc = ?
		)`, cert.ID, cert.CertEnc, cert.KeyEnc).Scan(&current); err != nil {
			return mapErr(err)
		}
		if !current {
			return ErrConflict
		}
		now := nowUnix()
		serverIDs := make([]int64, 0, len(updates))
		for _, u := range updates {
			n := u.Original
			// updated_at has second precision. Match the actual inputs to the
			// merge, including a possibly NULL secret, even within one second.
			res, err := tx.ExecContext(ctx,
				`UPDATE nodes SET protocol_settings = ?, secret_enc = ?, updated_at = ?
				 WHERE id = ? AND server_id = ? AND protocol = ? AND protocol_settings = ? AND secret_enc IS ?`,
				u.ProtocolSettings, u.SecretEnc, now, n.ID, n.ServerID, n.Protocol, n.ProtocolSettings, n.SecretEnc)
			if err != nil {
				return mapErr(err)
			}
			if rowsAffected(res) == 0 {
				stale = append(stale, n)
				continue
			}
			entries, err := entryServersForExitExec(ctx, tx, n.ID)
			if err != nil {
				return err
			}
			serverIDs = append(serverIDs, n.ServerID)
			serverIDs = append(serverIDs, entries...)
		}
		return bumpServersExec(ctx, tx, serverIDs...)
	})
	if err != nil {
		return nil, err
	}
	if len(stale) < len(updates) {
		BumpContentEpoch()
	}
	return stale, nil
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
