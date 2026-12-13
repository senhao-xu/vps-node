package repo

import (
	"context"
	"database/sql"
	"errors"
	"time"
)

const (
	WarpAccountStatusActive  = "active"
	WarpAccountStatusPaused  = "paused"
	WarpAccountStatusRevoked = "revoked"
)

// ErrWarpAccountBound is returned when deleting an account that is still
// bound to a server. Callers map it to 409.
var ErrWarpAccountBound = errors.New("warp account is still bound to a server")

// WarpAccount is one panel-managed Cloudflare WARP (WireGuard) tunnel
// credential set. Accounts bind at the SERVER level: each machine holds at
// most one tunnel, so the same account is never used concurrently from
// several agents (Cloudflare kicks competing sessions).
type WarpAccount struct {
	ID            int64
	Name          string
	DeviceID      string
	SecretEnc     []byte
	Reserved      string
	AddressV4     string
	AddressV6     string
	PeerPublicKey string
	Endpoint      string
	EndpointPort  int
	Status        string
	// ServerID is the machine the account is bound to (nil = unbound pool
	// account; released automatically when the server is deleted).
	ServerID  *int64
	CreatedAt time.Time
	UpdatedAt time.Time
}

type NewWarpAccount struct {
	Name          string
	DeviceID      string
	SecretEnc     []byte
	Reserved      string
	AddressV4     string
	AddressV6     string
	PeerPublicKey string
	Endpoint      string
	EndpointPort  int
	Status        string
	ServerID      *int64
}

const warpAccountSelect = `SELECT id, name, device_id, secret_enc, reserved, address_v4, address_v6, peer_public_key, endpoint, endpoint_port, status, server_id, created_at, updated_at FROM warp_accounts`

func scanWarpAccountFunc(scan func(dest ...any) error) (WarpAccount, error) {
	var (
		acc          WarpAccount
		createdAt    int64
		updatedAt    int64
		endpointPort int
		serverID     sql.NullInt64
	)
	if err := scan(&acc.ID, &acc.Name, &acc.DeviceID, &acc.SecretEnc, &acc.Reserved,
		&acc.AddressV4, &acc.AddressV6, &acc.PeerPublicKey, &acc.Endpoint, &endpointPort,
		&acc.Status, &serverID, &createdAt, &updatedAt); err != nil {
		return WarpAccount{}, mapErr(err)
	}
	acc.EndpointPort = endpointPort
	if serverID.Valid {
		id := serverID.Int64
		acc.ServerID = &id
	}
	acc.CreatedAt = toTime(createdAt)
	acc.UpdatedAt = toTime(updatedAt)
	return acc, nil
}

func (r *Repo) CreateWarpAccount(ctx context.Context, acc NewWarpAccount) (int64, error) {
	if acc.Status == "" {
		acc.Status = WarpAccountStatusActive
	}
	var id int64
	err := Tx(ctx, r.DB, func(tx *sql.Tx) error {
		now := nowUnix()
		res, err := tx.ExecContext(ctx,
			`INSERT INTO warp_accounts (name, device_id, secret_enc, reserved, address_v4, address_v6, peer_public_key, endpoint, endpoint_port, status, server_id, created_at, updated_at)
			 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			acc.Name, acc.DeviceID, acc.SecretEnc, acc.Reserved, acc.AddressV4, acc.AddressV6,
			acc.PeerPublicKey, acc.Endpoint, acc.EndpointPort, acc.Status, acc.ServerID, now, now)
		if err != nil {
			return mapErr(err)
		}
		id, err = res.LastInsertId()
		if err != nil {
			return mapErr(err)
		}
		// The tunnel appears in the bound server's rendered config, so its
		// agent must resync immediately.
		if acc.ServerID != nil && *acc.ServerID > 0 {
			return bumpRevisionExec(ctx, tx, *acc.ServerID)
		}
		return nil
	})
	if err != nil {
		return 0, err
	}
	BumpContentEpoch()
	return id, nil
}

func (r *Repo) GetWarpAccount(ctx context.Context, id int64) (WarpAccount, error) {
	row := r.DB.QueryRowContext(ctx, warpAccountSelect+` WHERE id = ?`, id)
	return scanWarpAccountFunc(row.Scan)
}

func (r *Repo) ListWarpAccounts(ctx context.Context) ([]WarpAccount, error) {
	rows, err := r.DB.QueryContext(ctx, warpAccountSelect+` ORDER BY id`)
	if err != nil {
		return nil, mapErr(err)
	}
	defer rows.Close()

	accounts := []WarpAccount{}
	for rows.Next() {
		acc, err := scanWarpAccountFunc(rows.Scan)
		if err != nil {
			return nil, err
		}
		accounts = append(accounts, acc)
	}
	return accounts, rows.Err()
}

// GetWarpAccountByServer returns the account bound to the server, or
// ErrNotFound when the machine has no WARP tunnel.
func (r *Repo) GetWarpAccountByServer(ctx context.Context, serverID int64) (WarpAccount, error) {
	row := r.DB.QueryRowContext(ctx, warpAccountSelect+` WHERE server_id = ?`, serverID)
	return scanWarpAccountFunc(row.Scan)
}

// UpdateWarpAccountAndBump patches the account and bumps the bound server:
// the tunnel parameters reach the agent through the rendered config, so any
// field change must refresh it. A server_id change bumps both the old and the
// new server; the partial unique index rejects double bindings with a
// unique-constraint error the handler maps to 409.
func (r *Repo) UpdateWarpAccountAndBump(ctx context.Context, id int64, acc NewWarpAccount, status *string, secretEnc []byte) error {
	err := Tx(ctx, r.DB, func(tx *sql.Tx) error {
		var current WarpAccount
		row := tx.QueryRowContext(ctx, warpAccountSelect+` WHERE id = ?`, id)
		var err error
		current, err = scanWarpAccountFunc(row.Scan)
		if err != nil {
			return err
		}
		currentStatus := current.Status
		if status == nil {
			status = &currentStatus
		}
		var res sql.Result
		if secretEnc != nil || acc.SecretEnc != nil {
			secretValue := acc.SecretEnc
			if secretEnc != nil {
				secretValue = secretEnc
			}
			res, err = tx.ExecContext(ctx,
				`UPDATE warp_accounts SET name = ?, device_id = ?, secret_enc = ?, reserved = ?, address_v4 = ?, address_v6 = ?, peer_public_key = ?, endpoint = ?, endpoint_port = ?, status = ?, server_id = ?, updated_at = ? WHERE id = ?`,
				acc.Name, acc.DeviceID, secretValue, acc.Reserved, acc.AddressV4, acc.AddressV6,
				acc.PeerPublicKey, acc.Endpoint, acc.EndpointPort, *status, acc.ServerID, nowUnix(), id)
		} else {
			res, err = tx.ExecContext(ctx,
				`UPDATE warp_accounts SET name = ?, device_id = ?, reserved = ?, address_v4 = ?, address_v6 = ?, peer_public_key = ?, endpoint = ?, endpoint_port = ?, status = ?, server_id = ?, updated_at = ? WHERE id = ?`,
				acc.Name, acc.DeviceID, acc.Reserved, acc.AddressV4, acc.AddressV6,
				acc.PeerPublicKey, acc.Endpoint, acc.EndpointPort, *status, acc.ServerID, nowUnix(), id)
		}
		if err != nil {
			return mapErr(err)
		}
		if rowsAffected(res) == 0 {
			return ErrNotFound
		}
		affected := []int64{}
		if current.ServerID != nil {
			affected = append(affected, *current.ServerID)
		}
		if acc.ServerID != nil {
			affected = append(affected, *acc.ServerID)
		}
		return bumpServersExec(ctx, tx, affected...)
	})
	if err != nil {
		return err
	}
	BumpContentEpoch()
	return nil
}

// SetWarpAccountStatus flips only the status column (pause / revoke) and
// bumps the bound server so the agent tears the tunnel down (fail-close) or
// brings it back.
func (r *Repo) SetWarpAccountStatus(ctx context.Context, id int64, status string) error {
	err := Tx(ctx, r.DB, func(tx *sql.Tx) error {
		var serverID sql.NullInt64
		if err := tx.QueryRowContext(ctx, `SELECT server_id FROM warp_accounts WHERE id = ?`, id).Scan(&serverID); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return ErrNotFound
			}
			return mapErr(err)
		}
		res, err := tx.ExecContext(ctx,
			`UPDATE warp_accounts SET status = ?, updated_at = ? WHERE id = ?`, status, nowUnix(), id)
		if err != nil {
			return mapErr(err)
		}
		if rowsAffected(res) == 0 {
			return ErrNotFound
		}
		if serverID.Valid {
			return bumpRevisionExec(ctx, tx, serverID.Int64)
		}
		return nil
	})
	if err != nil {
		return err
	}
	BumpContentEpoch()
	return nil
}

// DeleteWarpAccount removes the account unless a server is still bound to it
// (ErrWarpAccountBound → 409). Unbinding the server first is the admin's move.
func (r *Repo) DeleteWarpAccount(ctx context.Context, id int64) error {
	err := Tx(ctx, r.DB, func(tx *sql.Tx) error {
		var bound sql.NullInt64
		if err := tx.QueryRowContext(ctx, `SELECT server_id FROM warp_accounts WHERE id = ?`, id).Scan(&bound); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return ErrNotFound
			}
			return mapErr(err)
		}
		if bound.Valid {
			return ErrWarpAccountBound
		}
		res, err := tx.ExecContext(ctx, `DELETE FROM warp_accounts WHERE id = ?`, id)
		if err != nil {
			return mapErr(err)
		}
		if rowsAffected(res) == 0 {
			return ErrNotFound
		}
		return nil
	})
	if err != nil {
		return err
	}
	BumpContentEpoch()
	return nil
}
