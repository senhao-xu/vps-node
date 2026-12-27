package repo

import (
	"context"
	"database/sql"
	"time"
)

type UserSubscription struct {
	UserID    int64
	TokenHash string
	TokenEnc  []byte
	CreatedAt time.Time
	UpdatedAt time.Time
}

type SubscriptionNode struct {
	HopBackend string
	Node
}

func insertSubscriptionExec(ctx context.Context, q execer, userID int64, tokenHash string, tokenEnc []byte) error {
	now := nowUnix()
	_, err := q.ExecContext(ctx, `INSERT INTO user_subscriptions (user_id, token_hash, token_enc, created_at, updated_at) VALUES (?, ?, ?, ?, ?)`, userID, tokenHash, tokenEnc, now, now)
	return mapErr(err)
}

func (r *Repo) CreateUserWithNodesAndSubscription(ctx context.Context, n NewUser, nodeIDs []int64, tokenHash string, tokenEnc []byte) (int64, error) {
	return r.CreateUserWithGrantsAndSubscription(ctx, n, nodeIDs, nil, tokenHash, tokenEnc)
}

// CreateUserWithGrantsAndSubscription creates a user with direct node grants,
// permission-group memberships and a subscription credential in one tx, and
// bumps every server the user can reach (direct ∪ group). A user created with
// the group traffic source materializes the owning group's template in the
// same tx.
func (r *Repo) CreateUserWithGrantsAndSubscription(ctx context.Context, n NewUser, nodeIDs, groupIDs []int64, tokenHash string, tokenEnc []byte) (int64, error) {
	unique := dedupeInt64(nodeIDs)
	groups := dedupeInt64(groupIDs)
	var id int64
	err := Tx(ctx, r.DB, func(tx *sql.Tx) error {
		var err error
		id, err = insertUserExec(ctx, tx, n)
		if err != nil {
			return err
		}
		if err := insertSubscriptionExec(ctx, tx, id, tokenHash, tokenEnc); err != nil {
			return err
		}
		now := nowUnix()
		for _, nodeID := range unique {
			if _, err := tx.ExecContext(ctx, `INSERT INTO user_nodes (user_id, node_id, created_at) VALUES (?, ?, ?)`, id, nodeID, now); err != nil {
				return mapErr(err)
			}
		}
		if err := insertUserGroupsExec(ctx, tx, id, groups, now); err != nil {
			return err
		}
		if n.TrafficSource == TrafficSourceGroup && len(groups) == 1 {
			user, err := getUserExec(ctx, tx, id)
			if err != nil {
				return err
			}
			t, err := groupTemplateExec(ctx, tx, groups[0])
			if err != nil {
				return err
			}
			if _, err := applyGroupTemplateToUserExec(ctx, tx, id, t, user, time.Unix(now, 0)); err != nil {
				return err
			}
		}
		serverIDs, err := listServerIDsByUserExec(ctx, tx, id)
		if err != nil {
			return err
		}
		for _, serverID := range serverIDs {
			if err := bumpRevisionExec(ctx, tx, serverID); err != nil {
				return err
			}
		}
		return nil
	})
	return id, err
}

func (r *Repo) GetUserSubscription(ctx context.Context, userID int64) (UserSubscription, error) {
	return scanSubscription(r.DB.QueryRowContext(ctx, `SELECT user_id, token_hash, token_enc, created_at, updated_at FROM user_subscriptions WHERE user_id = ?`, userID).Scan)
}

func (r *Repo) CreateUserSubscription(ctx context.Context, userID int64, tokenHash string, tokenEnc []byte) error {
	return Tx(ctx, r.DB, func(tx *sql.Tx) error {
		if _, err := getUserExec(ctx, tx, userID); err != nil {
			return err
		}
		return insertSubscriptionExec(ctx, tx, userID, tokenHash, tokenEnc)
	})
}

func (r *Repo) RotateUserSubscription(ctx context.Context, userID int64, tokenHash string, tokenEnc []byte) error {
	res, err := r.DB.ExecContext(ctx, `UPDATE user_subscriptions SET token_hash = ?, token_enc = ?, updated_at = ? WHERE user_id = ?`, tokenHash, tokenEnc, nowUnix(), userID)
	if err != nil {
		return mapErr(err)
	}
	if rowsAffected(res) == 0 {
		return ErrNotFound
	}
	return nil
}

func (r *Repo) ResolveSubscription(ctx context.Context, tokenHash string) (User, error) {
	row := r.DB.QueryRowContext(ctx, `SELECT users.id, users.uuid, users.username, users.token_hash, users.status, users.transfer_enable, users.u, users.d, users.speed_limit, users.device_limit, users.online_count, users.last_online_at, users.started_at, users.expires_at, users.traffic_reset_mode, users.next_reset_at, users.last_reset_at, users.reset_count, users.created_at, users.updated_at, users.traffic_source
		FROM users JOIN user_subscriptions us ON us.user_id = users.id WHERE us.token_hash = ?`, tokenHash)
	return scanUser(row.Scan)
}

func (r *Repo) ListSubscriptionNodes(ctx context.Context, userID int64) ([]SubscriptionNode, error) {
	rows, err := r.DB.QueryContext(ctx, `SELECT n.id, n.server_id, n.address, n.ipv6_enabled, n.ipv6_address, n.name, n.protocol, n.port, n.protocol_settings, n.secret_enc, n.status, n.created_at, n.updated_at, `+hopBackendSQL+`
		FROM nodes n JOIN `+effectiveUserNodesSQL+` un ON un.node_id = n.id JOIN servers ON servers.id = n.server_id
		WHERE un.user_id = ? AND n.status = 'active' AND servers.status = 'active'
        AND NOT EXISTS (SELECT 1 FROM node_health h WHERE h.node_id=n.id AND h.auto_hide=1 AND h.down=1)
        ORDER BY n.id`, userID)
	if err != nil {
		return nil, mapErr(err)
	}
	defer rows.Close()
	out := []SubscriptionNode{}
	for rows.Next() {
		var n SubscriptionNode
		var created, updated int64
		var ipv6Enabled int
		if err := rows.Scan(&n.ID, &n.ServerID, &n.Address, &ipv6Enabled, &n.IPv6Address, &n.Name, &n.Protocol, &n.Port, &n.ProtocolSettings, &n.SecretEnc, &n.Status, &created, &updated, &n.HopBackend); err != nil {
			return nil, mapErr(err)
		}
		n.IPv6Enabled = ipv6Enabled != 0
		n.CreatedAt, n.UpdatedAt = toTime(created), toTime(updated)
		out = append(out, n)
	}
	return out, rows.Err()
}

func scanSubscription(scan func(...any) error) (UserSubscription, error) {
	var s UserSubscription
	var created, updated int64
	if err := scan(&s.UserID, &s.TokenHash, &s.TokenEnc, &created, &updated); err != nil {
		return UserSubscription{}, mapErr(err)
	}
	s.CreatedAt, s.UpdatedAt = toTime(created), toTime(updated)
	return s, nil
}
