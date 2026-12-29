package repo

import (
	"context"
	"database/sql"
	"time"
)

type Agent struct {
	ID         int64
	ServerID   int64
	KeyHash    string
	KeyEnc     []byte
	Version    string
	LastSeenAt *time.Time
	CreatedAt  time.Time
	UpdatedAt  time.Time
}

func (r *Repo) CreateAgent(ctx context.Context, serverID int64, keyHash, version string) (int64, error) {
	now := nowUnix()
	res, err := r.DB.ExecContext(ctx,
		`INSERT INTO agents (server_id, key_hash, version, created_at, updated_at) VALUES (?, ?, ?, ?, ?)`,
		serverID, keyHash, version, now, now)
	if err != nil {
		return 0, mapErr(err)
	}
	return res.LastInsertId()
}

func (r *Repo) GetAgent(ctx context.Context, id int64) (Agent, error) {
	row := r.DB.QueryRowContext(ctx,
		`SELECT id, server_id, key_hash, key_enc, version, last_seen_at, created_at, updated_at FROM agents WHERE id = ?`, id)
	return scanAgent(row.Scan)
}

func (r *Repo) GetAgentByKeyHash(ctx context.Context, keyHash string) (Agent, error) {
	row := r.DB.QueryRowContext(ctx,
		`SELECT id, server_id, key_hash, key_enc, version, last_seen_at, created_at, updated_at FROM agents WHERE key_hash = ?`, keyHash)
	return scanAgent(row.Scan)
}

func (r *Repo) GetAgentByServerID(ctx context.Context, serverID int64) (Agent, error) {
	row := r.DB.QueryRowContext(ctx,
		`SELECT id, server_id, key_hash, key_enc, version, last_seen_at, created_at, updated_at FROM agents WHERE server_id = ?`, serverID)
	return scanAgent(row.Scan)
}

// CreateAgentKeyIfAbsent issues a server's first Agent Key. The single
// INSERT ... ON CONFLICT DO NOTHING statement decides atomically whether the
// key is written, so two concurrent first-time generates cannot both succeed
// and neither can replace a key that already exists. It reports false when the
// server already holds a key.
func (r *Repo) CreateAgentKeyIfAbsent(ctx context.Context, serverID int64, keyHash string, keyEnc []byte) (bool, error) {
	res, err := r.DB.ExecContext(ctx,
		`INSERT INTO agents (server_id, key_hash, key_enc, version, created_at, updated_at) VALUES (?, ?, ?, '', ?, ?)
		 ON CONFLICT (server_id) DO NOTHING`,
		serverID, keyHash, keyEnc, nowUnix(), nowUnix())
	if err != nil {
		return false, mapErr(err)
	}
	return rowsAffected(res) == 1, nil
}

// UpsertAgentKey replaces a server's Agent Key, creating it when none exists.
// The previous key stops authenticating immediately; callers that must not
// overwrite an existing key use CreateAgentKeyIfAbsent instead.
func (r *Repo) UpsertAgentKey(ctx context.Context, serverID int64, keyHash string, keyEnc []byte) error {
	_, err := r.DB.ExecContext(ctx,
		`INSERT INTO agents (server_id, key_hash, key_enc, version, created_at, updated_at) VALUES (?, ?, ?, '', ?, ?)
		 ON CONFLICT (server_id) DO UPDATE SET key_hash = excluded.key_hash, key_enc = excluded.key_enc, updated_at = excluded.updated_at`,
		serverID, keyHash, keyEnc, nowUnix(), nowUnix())
	return mapErr(err)
}

func (r *Repo) UpdateAgentHeartbeat(ctx context.Context, id int64, version string, seenAt time.Time) error {
	_, err := r.DB.ExecContext(ctx,
		`UPDATE agents SET version = ?, last_seen_at = ?, updated_at = ? WHERE id = ?`,
		version, seenAt.Unix(), nowUnix(), id)
	return mapErr(err)
}

func scanAgent(scan func(dest ...any) error) (Agent, error) {
	var a Agent
	var lastSeenAt sql.NullInt64
	var createdAt, updatedAt int64
	err := scan(&a.ID, &a.ServerID, &a.KeyHash, &a.KeyEnc, &a.Version, &lastSeenAt, &createdAt, &updatedAt)
	if err != nil {
		return Agent{}, mapErr(err)
	}
	a.LastSeenAt = toTimePtr(lastSeenAt)
	a.CreatedAt = toTime(createdAt)
	a.UpdatedAt = toTime(updatedAt)
	return a, nil
}
