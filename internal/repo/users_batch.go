package repo

import (
	"context"
	"database/sql"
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
		res, err := tx.ExecContext(ctx,
			`UPDATE users SET status = ?, updated_at = ? WHERE id IN (`+inPlaceholders(len(existing))+`)`,
			append([]any{status, nowUnix()}, int64Args(existing)...)...)
		if err != nil {
			return mapErr(err)
		}
		updated = rowsAffected(res)
		serverIDs, err := listServerIDsByUsersExec(ctx, tx, existing)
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
