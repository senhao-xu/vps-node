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

// ErrWarpAccountBound is returned when deleting an account that still has a
// node chained to it. Callers map it to 409.
var ErrWarpAccountBound = errors.New("warp account is still bound to a node")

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
	CreatedAt     time.Time
	UpdatedAt     time.Time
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
}

const warpAccountSelect = `SELECT id, name, device_id, secret_enc, reserved, address_v4, address_v6, peer_public_key, endpoint, endpoint_port, status, created_at, updated_at FROM warp_accounts`

func scanWarpAccountFunc(scan func(dest ...any) error) (WarpAccount, error) {
	var (
		acc          WarpAccount
		createdAt    int64
		updatedAt    int64
		endpointPort int
	)
	if err := scan(&acc.ID, &acc.Name, &acc.DeviceID, &acc.SecretEnc, &acc.Reserved,
		&acc.AddressV4, &acc.AddressV6, &acc.PeerPublicKey, &acc.Endpoint, &endpointPort,
		&acc.Status, &createdAt, &updatedAt); err != nil {
		return WarpAccount{}, mapErr(err)
	}
	acc.EndpointPort = endpointPort
	acc.CreatedAt = toTime(createdAt)
	acc.UpdatedAt = toTime(updatedAt)
	return acc, nil
}

func (r *Repo) CreateWarpAccount(ctx context.Context, acc NewWarpAccount) (int64, error) {
	if acc.Status == "" {
		acc.Status = WarpAccountStatusActive
	}
	now := nowUnix()
	res, err := r.DB.ExecContext(ctx,
		`INSERT INTO warp_accounts (name, device_id, secret_enc, reserved, address_v4, address_v6, peer_public_key, endpoint, endpoint_port, status, created_at, updated_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		acc.Name, acc.DeviceID, acc.SecretEnc, acc.Reserved, acc.AddressV4, acc.AddressV6,
		acc.PeerPublicKey, acc.Endpoint, acc.EndpointPort, acc.Status, now, now)
	if err != nil {
		return 0, mapErr(err)
	}
	id, err := res.LastInsertId()
	if err != nil {
		return 0, mapErr(err)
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

// GetWarpAccountByNode returns the account bound to nodeID, or ErrNotFound
// when the node has no WARP exit.
func (r *Repo) GetWarpAccountByNode(ctx context.Context, nodeID int64) (WarpAccount, error) {
	row := r.DB.QueryRowContext(ctx,
		`SELECT wa.id, wa.name, wa.device_id, wa.secret_enc, wa.reserved, wa.address_v4, wa.address_v6, wa.peer_public_key, wa.endpoint, wa.endpoint_port, wa.status, wa.created_at, wa.updated_at
		 FROM warp_accounts wa JOIN nodes n ON n.chain_warp_account_id = wa.id WHERE n.id = ?`, nodeID)
	return scanWarpAccountFunc(row.Scan)
}

// UpdateWarpAccountAndBump patches the account and bumps every server owning
// a node bound to it: the tunnel parameters reach agents through rendered
// configs, so any field change must refresh the bound nodes.
func (r *Repo) UpdateWarpAccountAndBump(ctx context.Context, id int64, acc NewWarpAccount, status *string, secretEnc []byte) error {
	err := Tx(ctx, r.DB, func(tx *sql.Tx) error {
		servers, err := r.listServersByWarpAccountExec(ctx, tx, id)
		if err != nil {
			return err
		}
		currentStatus, err := warpAccountStatusExec(ctx, tx, id)
		if err != nil {
			return err
		}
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
				`UPDATE warp_accounts SET name = ?, device_id = ?, secret_enc = ?, reserved = ?, address_v4 = ?, address_v6 = ?, peer_public_key = ?, endpoint = ?, endpoint_port = ?, status = ?, updated_at = ? WHERE id = ?`,
				acc.Name, acc.DeviceID, secretValue, acc.Reserved, acc.AddressV4, acc.AddressV6,
				acc.PeerPublicKey, acc.Endpoint, acc.EndpointPort, *status, nowUnix(), id)
		} else {
			res, err = tx.ExecContext(ctx,
				`UPDATE warp_accounts SET name = ?, device_id = ?, reserved = ?, address_v4 = ?, address_v6 = ?, peer_public_key = ?, endpoint = ?, endpoint_port = ?, status = ?, updated_at = ? WHERE id = ?`,
				acc.Name, acc.DeviceID, acc.Reserved, acc.AddressV4, acc.AddressV6,
				acc.PeerPublicKey, acc.Endpoint, acc.EndpointPort, *status, nowUnix(), id)
		}
		if err != nil {
			return mapErr(err)
		}
		if rowsAffected(res) == 0 {
			return ErrNotFound
		}
		return bumpServersExec(ctx, tx, servers...)
	})
	if err != nil {
		return err
	}
	BumpContentEpoch()
	return nil
}

// SetWarpAccountStatus flips only the status column (pause / revoke) and
// bumps bound servers so agents tear the tunnel down or bring it back.
func (r *Repo) SetWarpAccountStatus(ctx context.Context, id int64, status string) error {
	err := Tx(ctx, r.DB, func(tx *sql.Tx) error {
		servers, err := r.listServersByWarpAccountExec(ctx, tx, id)
		if err != nil {
			return err
		}
		res, err := tx.ExecContext(ctx,
			`UPDATE warp_accounts SET status = ?, updated_at = ? WHERE id = ?`, status, nowUnix(), id)
		if err != nil {
			return mapErr(err)
		}
		if rowsAffected(res) == 0 {
			return ErrNotFound
		}
		return bumpServersExec(ctx, tx, servers...)
	})
	if err != nil {
		return err
	}
	BumpContentEpoch()
	return nil
}

// DeleteWarpAccount removes the account unless a node is still chained to it
// (ErrWarpAccountBound → 409). Unbinding the node first is the admin's move.
func (r *Repo) DeleteWarpAccount(ctx context.Context, id int64) error {
	err := Tx(ctx, r.DB, func(tx *sql.Tx) error {
		var bound int
		if err := tx.QueryRowContext(ctx,
			`SELECT COUNT(*) FROM nodes WHERE chain_warp_account_id = ?`, id).Scan(&bound); err != nil {
			return mapErr(err)
		}
		if bound > 0 {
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

func (r *Repo) listServersByWarpAccountExec(ctx context.Context, tx *sql.Tx, id int64) ([]int64, error) {
	rows, err := tx.QueryContext(ctx,
		`SELECT DISTINCT n.server_id FROM nodes n WHERE n.chain_warp_account_id = ? ORDER BY n.server_id`, id)
	if err != nil {
		return nil, mapErr(err)
	}
	defer rows.Close()

	servers := []int64{}
	for rows.Next() {
		var serverID int64
		if err := rows.Scan(&serverID); err != nil {
			return nil, mapErr(err)
		}
		servers = append(servers, serverID)
	}
	return servers, rows.Err()
}

// ListWarpAccountBindings maps every bound account id to its node id, for
// list-view badges and delete protection.
func (r *Repo) ListWarpAccountBindings(ctx context.Context) (map[int64]int64, error) {
	rows, err := r.DB.QueryContext(ctx,
		`SELECT chain_warp_account_id, id FROM nodes WHERE chain_warp_account_id IS NOT NULL ORDER BY id`)
	if err != nil {
		return nil, mapErr(err)
	}
	defer rows.Close()

	bindings := map[int64]int64{}
	for rows.Next() {
		var accountID, nodeID int64
		if err := rows.Scan(&accountID, &nodeID); err != nil {
			return nil, mapErr(err)
		}
		bindings[accountID] = nodeID
	}
	return bindings, rows.Err()
}

type WarpAccountBinding struct {
	NodeID   int64
	ServerID int64
	Status   string
}

// ListWarpAccountBindingDetails maps every bound account id to its node id,
// owning server id, and node status.
func (r *Repo) ListWarpAccountBindingDetails(ctx context.Context) (map[int64]WarpAccountBinding, error) {
	rows, err := r.DB.QueryContext(ctx,
		`SELECT chain_warp_account_id, id, server_id, status FROM nodes WHERE chain_warp_account_id IS NOT NULL ORDER BY id`)
	if err != nil {
		return nil, mapErr(err)
	}
	defer rows.Close()

	bindings := map[int64]WarpAccountBinding{}
	for rows.Next() {
		var accountID int64
		var b WarpAccountBinding
		if err := rows.Scan(&accountID, &b.NodeID, &b.ServerID, &b.Status); err != nil {
			return nil, mapErr(err)
		}
		bindings[accountID] = b
	}
	return bindings, rows.Err()
}

// GetWarpAccountBinding returns the binding for accountID, or zero value when
// the account is unbound.
func (r *Repo) GetWarpAccountBinding(ctx context.Context, accountID int64) (WarpAccountBinding, bool, error) {
	var b WarpAccountBinding
	err := r.DB.QueryRowContext(ctx,
		`SELECT id, server_id, status FROM nodes WHERE chain_warp_account_id = ? LIMIT 1`, accountID).
		Scan(&b.NodeID, &b.ServerID, &b.Status)
	if errors.Is(err, sql.ErrNoRows) {
		return WarpAccountBinding{}, false, nil
	}
	if err != nil {
		return WarpAccountBinding{}, false, mapErr(err)
	}
	return b, true, nil
}

// GetWarpAccountBoundNodeID returns the node id currently chained to accountID,
// or 0 when the account is unbound.
func (r *Repo) GetWarpAccountBoundNodeID(ctx context.Context, accountID int64) (int64, error) {
	var nodeID int64
	err := r.DB.QueryRowContext(ctx,
		`SELECT id FROM nodes WHERE chain_warp_account_id = ? LIMIT 1`, accountID).Scan(&nodeID)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, nil
	}
	if err != nil {
		return 0, mapErr(err)
	}
	return nodeID, nil
}

func warpAccountStatusExec(ctx context.Context, tx *sql.Tx, id int64) (string, error) {
	var status string
	err := tx.QueryRowContext(ctx, `SELECT status FROM warp_accounts WHERE id = ?`, id).Scan(&status)
	if err != nil {
		return "", mapErr(err)
	}
	return status, nil
}
