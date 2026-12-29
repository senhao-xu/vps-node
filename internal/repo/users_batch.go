package repo

import (
	"context"
	"database/sql"
	"time"
)

// listServerIDsByUsersExec is the set-based variant of listServerIDsByUserExec
// over a batch of users: effective grants (direct user_nodes UNION group
// grants) mapped to their owning servers, each server listed once.
func listServerIDsByUsersExec(ctx context.Context, q execer, userIDs []int64) ([]int64, error) {
	if len(userIDs) == 0 {
		return nil, nil
	}
	ph := inPlaceholders(len(userIDs))
	args := int64Args(userIDs)
	rows, err := q.QueryContext(ctx,
		`SELECT DISTINCT n.server_id FROM nodes n WHERE n.id IN (
			SELECT un.node_id FROM user_nodes un WHERE un.user_id IN (`+ph+`)
			UNION
			SELECT gn.node_id FROM user_groups ug JOIN group_nodes gn ON gn.group_id = ug.group_id WHERE ug.user_id IN (`+ph+`)
		)`, append(append([]any{}, args...), args...)...)
	if err != nil {
		return nil, mapErr(err)
	}
	defer rows.Close()

	ids := []int64{}
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return nil, mapErr(err)
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}

func missingInt64s(requested, found []int64) []int64 {
	set := make(map[int64]bool, len(found))
	for _, id := range found {
		set[id] = true
	}
	missing := []int64{}
	for _, id := range requested {
		if !set[id] {
			missing = append(missing, id)
		}
	}
	return missing
}

func existingUserIDsExec(ctx context.Context, q execer, ids []int64) ([]int64, error) {
	return queryInt64s(ctx, q,
		`SELECT id FROM users WHERE id IN (`+inPlaceholders(len(ids))+`) ORDER BY id`,
		int64Args(ids)...)
}

func (r *Repo) BatchSetUserStatusAndBump(ctx context.Context, ids []int64, status string) (int64, []int64, error) {
	unique := dedupeInt64(ids)
	if len(unique) == 0 {
		return 0, []int64{}, nil
	}
	var updated int64
	var missing []int64
	err := Tx(ctx, r.DB, func(tx *sql.Tx) error {
		existing, err := existingUserIDsExec(ctx, tx, unique)
		if err != nil {
			return err
		}
		missing = missingInt64s(unique, existing)
		if len(existing) == 0 {
			return nil
		}
		// Match the preview's diff semantics: only users whose status actually
		// changes are written, counted, and have their servers bumped.
		changed, err := queryInt64s(ctx, tx,
			`UPDATE users SET status = ?, updated_at = ? WHERE status <> ? AND id IN (`+inPlaceholders(len(existing))+`) RETURNING id`,
			append([]any{status, nowUnix(), status}, int64Args(existing)...)...)
		if err != nil {
			return err
		}
		updated = int64(len(changed))
		if len(changed) == 0 {
			return nil
		}
		serverIDs, err := listServerIDsByUsersExec(ctx, tx, changed)
		if err != nil {
			return err
		}
		return bumpServersExec(ctx, tx, serverIDs...)
	})
	if err != nil {
		return 0, nil, err
	}
	return updated, missing, nil
}

func (r *Repo) BatchDeleteUsersAndBump(ctx context.Context, ids []int64) (int64, []int64, error) {
	unique := dedupeInt64(ids)
	if len(unique) == 0 {
		return 0, []int64{}, nil
	}
	var deleted int64
	var missing []int64
	err := Tx(ctx, r.DB, func(tx *sql.Tx) error {
		existing, err := existingUserIDsExec(ctx, tx, unique)
		if err != nil {
			return err
		}
		missing = missingInt64s(unique, existing)
		if len(existing) == 0 {
			return nil
		}
		// Effective grants must be read before the DELETE: the cascade wipes
		// user_nodes/user_groups, so the affected servers are only discoverable
		// beforehand — exactly like the single-user DeleteUserAndBump.
		serverIDs, err := listServerIDsByUsersExec(ctx, tx, existing)
		if err != nil {
			return err
		}
		res, err := tx.ExecContext(ctx,
			`DELETE FROM users WHERE id IN (`+inPlaceholders(len(existing))+`)`,
			int64Args(existing)...)
		if err != nil {
			return mapErr(err)
		}
		deleted = rowsAffected(res)
		return bumpServersExec(ctx, tx, serverIDs...)
	})
	if err != nil {
		return 0, nil, err
	}
	return deleted, missing, nil
}

// BatchExtendUserExpiryAndBump extends expires_at by days for all existing
// users in ids. Users with an active future expiry extend from their current
// expires_at; users with no expiry or an already-past expiry extend from now.
// Expired users are restored to active.
func (r *Repo) BatchExtendUserExpiryAndBump(ctx context.Context, ids []int64, days int) (int64, []int64, error) {
	unique := dedupeInt64(ids)
	if len(unique) == 0 {
		return 0, []int64{}, nil
	}
	var updated int64
	var missing []int64
	now := r.CurrentTime()
	delta := time.Duration(days) * 24 * time.Hour
	err := Tx(ctx, r.DB, func(tx *sql.Tx) error {
		existing, err := existingUserIDsExec(ctx, tx, unique)
		if err != nil {
			return err
		}
		missing = missingInt64s(unique, existing)
		if len(existing) == 0 {
			return nil
		}
		bumpUsers := make([]int64, 0, len(existing))
		for _, id := range existing {
			u, err := getUserExec(ctx, tx, id)
			if err != nil {
				return err
			}
			base := now
			if u.ExpiresAt != nil && u.ExpiresAt.After(now) {
				base = *u.ExpiresAt
			}
			nextExpiry := base.Add(delta)
			nextStatus := u.Status
			if u.Status == UserStatusExpired {
				nextStatus = UserStatusActive
			}
			if _, err := tx.ExecContext(ctx,
				`UPDATE users SET expires_at = ?, status = ?, updated_at = ? WHERE id = ?`,
				nextExpiry.Unix(), nextStatus, now.Unix(), id); err != nil {
				return mapErr(err)
			}
			updated++
			bumpUsers = append(bumpUsers, id)
		}
		serverIDs, err := listServerIDsByUsersExec(ctx, tx, bumpUsers)
		if err != nil {
			return err
		}
		return bumpServersExec(ctx, tx, serverIDs...)
	})
	if err != nil {
		return 0, nil, err
	}
	return updated, missing, nil
}

func (r *Repo) BatchResetUserTrafficAndBump(ctx context.Context, ids []int64) (int64, []int64, error) {
	unique := dedupeInt64(ids)
	if len(unique) == 0 {
		return 0, []int64{}, nil
	}
	var updated int64
	var missing []int64
	now := r.CurrentTime()
	err := Tx(ctx, r.DB, func(tx *sql.Tx) error {
		existing, err := existingUserIDsExec(ctx, tx, unique)
		if err != nil {
			return err
		}
		missing = missingInt64s(unique, existing)
		if len(existing) == 0 {
			return nil
		}
		bumpUsers := []int64{}
		for _, id := range existing {
			u, err := getUserExec(ctx, tx, id)
			if err != nil {
				return err
			}
			nextReset := u.NextResetAt
			if nextReset != nil && nextReset.Unix() <= now.Unix() {
				nextReset = ComputeNextTrafficReset(u.TrafficResetMode, resetAnchor(u.StartedAt, u.CreatedAt), now)
			}
			if _, err := tx.ExecContext(ctx,
				`UPDATE users SET u = 0, d = 0, last_reset_at = ?, reset_count = reset_count + 1, next_reset_at = ?, updated_at = ? WHERE id = ?`,
				now.Unix(), timeArg(nextReset), now.Unix(), id); err != nil {
				return mapErr(err)
			}
			updated++
			if resetBumpsAgents(u) {
				bumpUsers = append(bumpUsers, id)
			}
		}
		if len(bumpUsers) == 0 {
			return nil
		}
		serverIDs, err := listServerIDsByUsersExec(ctx, tx, bumpUsers)
		if err != nil {
			return err
		}
		return bumpServersExec(ctx, tx, serverIDs...)
	})
	if err != nil {
		return 0, nil, err
	}
	return updated, missing, nil
}

// BatchSetUserGroupAndBump assigns every existing user in ids to the given
// permission group (or clears group membership when groupID is nil), applying
// or rolling back group traffic templates for users following group templates.
func (r *Repo) BatchSetUserGroupAndBump(ctx context.Context, ids []int64, groupID *int64) (int64, []int64, error) {
	unique := dedupeInt64(ids)
	if len(unique) == 0 {
		return 0, []int64{}, nil
	}
	var updated int64
	var missing []int64
	mutated := false
	now := r.CurrentTime()
	err := Tx(ctx, r.DB, func(tx *sql.Tx) error {
		var targetTemplate groupTemplate
		if groupID != nil {
			var err error
			targetTemplate, err = groupTemplateExec(ctx, tx, *groupID)
			if err != nil {
				return err
			}
		}
		existing, err := existingUserIDsExec(ctx, tx, unique)
		if err != nil {
			return err
		}
		missing = missingInt64s(unique, existing)
		if len(existing) == 0 {
			return nil
		}
		targetSlice := []int64{}
		if groupID != nil {
			targetSlice = []int64{*groupID}
		}
		bumpServerSet := map[int64]bool{}
		changedGroupsSet := map[int64]bool{}
		templateBumpUsers := []int64{}
		membershipChanged := []int64{}
		for _, userID := range existing {
			user, err := getUserExec(ctx, tx, userID)
			if err != nil {
				return err
			}
			current, err := queryInt64s(ctx, tx, `SELECT group_id FROM user_groups WHERE user_id = ?`, userID)
			if err != nil {
				return err
			}
			changed := symmetricDiff(current, targetSlice)
			if len(changed) == 0 {
				continue
			}
			mutated = true
			updated++
			membershipChanged = append(membershipChanged, userID)
			for _, gid := range changed {
				changedGroupsSet[gid] = true
			}
			if _, err := tx.ExecContext(ctx, `DELETE FROM user_groups WHERE user_id = ?`, userID); err != nil {
				return mapErr(err)
			}
			if groupID != nil {
				if _, err := tx.ExecContext(ctx,
					`INSERT INTO user_groups (user_id, group_id, created_at) VALUES (?, ?, ?)`,
					userID, *groupID, now.Unix()); err != nil {
					return mapErr(err)
				}
			}
			if user.TrafficSource == TrafficSourceGroup {
				var templateChanged bool
				if groupID != nil {
					templateChanged, err = applyGroupTemplateToUserExec(ctx, tx, userID, targetTemplate, user, now)
				} else {
					templateChanged, err = rollbackUserTemplateExec(ctx, tx, userID, user, now)
				}
				if err != nil {
					return err
				}
				if templateChanged {
					templateBumpUsers = append(templateBumpUsers, userID)
				}
			}
		}
		// Users whose membership changed may have lost their only grant to a
		// node they are connected through; free those device slots now.
		if err := pruneUnauthorizedDevicesExec(ctx, tx, membershipChanged); err != nil {
			return err
		}
		if len(templateBumpUsers) > 0 {
			userServers, err := listServerIDsByUsersExec(ctx, tx, templateBumpUsers)
			if err != nil {
				return err
			}
			for _, sid := range userServers {
				bumpServerSet[sid] = true
			}
		}
		if len(changedGroupsSet) > 0 {
			changedGroups := make([]int64, 0, len(changedGroupsSet))
			for gid := range changedGroupsSet {
				changedGroups = append(changedGroups, gid)
			}
			groupServers, err := listServerIDsByGroupsExec(ctx, tx, changedGroups)
			if err != nil {
				return err
			}
			for _, sid := range groupServers {
				bumpServerSet[sid] = true
			}
		}
		if len(bumpServerSet) > 0 {
			serverIDs := make([]int64, 0, len(bumpServerSet))
			for sid := range bumpServerSet {
				serverIDs = append(serverIDs, sid)
			}
			return bumpServersExec(ctx, tx, serverIDs...)
		}
		return nil
	})
	if err != nil {
		return 0, nil, err
	}
	if mutated {
		BumpContentEpoch()
	}
	return updated, missing, nil
}
