package repo

import (
	"context"
	"time"
)

type groupTemplate struct {
	TransferEnable   int64
	TrafficResetMode string
	SpeedLimit       int64
	DeviceLimit      int64
}

func groupTemplateExec(ctx context.Context, q execer, groupID int64) (groupTemplate, error) {
	var t groupTemplate
	err := q.QueryRowContext(ctx,
		`SELECT transfer_enable, traffic_reset_mode, speed_limit, device_limit
		 FROM permission_groups WHERE id = ?`, groupID).
		Scan(&t.TransferEnable, &t.TrafficResetMode, &t.SpeedLimit, &t.DeviceLimit)
	if err != nil {
		return groupTemplate{}, mapErr(err)
	}
	return t, nil
}

// quotaDepleted mirrors resetBumpsAgents: a positive quota whose used bytes
// reached it keeps the user out of the agent config.
func quotaDepleted(used, quota int64) bool {
	return quota > 0 && used >= quota
}

// applyGroupTemplateToUserExec overwrites the user's template fields with the
// group's, recomputes next_reset_at from the user's reset anchor, and reports
// whether the quota-depletion state flipped or any agent-visible limit changed
// (callers bump revisions then).
func applyGroupTemplateToUserExec(ctx context.Context, q execer, userID int64, t groupTemplate, before User, now time.Time) (bool, error) {
	nextReset := before.NextResetAt
	if t.TrafficResetMode == TrafficResetNone {
		nextReset = nil
	} else if before.TrafficResetMode != t.TrafficResetMode || before.NextResetAt == nil {
		nextReset = ComputeNextTrafficReset(t.TrafficResetMode, resetAnchor(before.StartedAt, before.CreatedAt), now)
	}
	res, err := q.ExecContext(ctx,
		`UPDATE users SET transfer_enable = ?, traffic_reset_mode = ?, speed_limit = ?, device_limit = ?,
		 next_reset_at = ?, updated_at = ? WHERE id = ?`,
		t.TransferEnable, t.TrafficResetMode, t.SpeedLimit, t.DeviceLimit,
		timeArg(nextReset), nowUnix(), userID)
	if err != nil {
		return false, mapErr(err)
	}
	if rowsAffected(res) == 0 {
		return false, ErrNotFound
	}
	changed := quotaDepleted(before.UsedBytes(), before.TransferEnable) != quotaDepleted(before.UsedBytes(), t.TransferEnable) ||
		before.TransferEnable != t.TransferEnable ||
		before.SpeedLimit != t.SpeedLimit ||
		before.DeviceLimit != t.DeviceLimit
	return changed, nil
}

// rollbackUserTemplateExec restores the system defaults after a group-source
// user loses its group, and reports whether the depletion state flipped or any
// agent-visible limit changed.
func rollbackUserTemplateExec(ctx context.Context, q execer, userID int64, before User, now time.Time) (bool, error) {
	res, err := q.ExecContext(ctx,
		`UPDATE users SET transfer_enable = 0, traffic_reset_mode = ?, speed_limit = 0, device_limit = 0,
		 next_reset_at = NULL, traffic_source = ?, updated_at = ? WHERE id = ?`,
		TrafficResetNone, TrafficSourceCustom, nowUnix(), userID)
	if err != nil {
		return false, mapErr(err)
	}
	if rowsAffected(res) == 0 {
		return false, ErrNotFound
	}
	changed := quotaDepleted(before.UsedBytes(), before.TransferEnable) ||
		before.TransferEnable != 0 ||
		before.SpeedLimit != 0 ||
		before.DeviceLimit != 0
	return changed, nil
}

// listGroupTemplateMemberIDs returns the members of a group whose traffic
// params follow the group template.
func listGroupTemplateMemberIDs(ctx context.Context, q execer, groupID int64) ([]int64, error) {
	return queryInt64s(ctx, q,
		`SELECT ug.user_id FROM user_groups ug JOIN users u ON u.id = ug.user_id
		 WHERE ug.group_id = ? AND u.traffic_source = ? ORDER BY ug.user_id`, groupID, TrafficSourceGroup)
}

// syncGroupTemplateToMembersExec materializes the group's template into every
// template-following member inside the caller's transaction and bumps the
// servers of members whose quota-depletion state or agent-visible limits changed.
func syncGroupTemplateToMembersExec(ctx context.Context, q execer, groupID int64, now time.Time) error {
	members, err := listGroupTemplateMemberIDs(ctx, q, groupID)
	if err != nil {
		return err
	}
	if len(members) == 0 {
		return nil
	}
	t, err := groupTemplateExec(ctx, q, groupID)
	if err != nil {
		return err
	}
	return applyTemplateToUsersExec(ctx, q, members, t, now, false)
}

// applyTemplateToUsersExec applies a template (or, with t zeroed, the
// rollback defaults) to the given users, flipping traffic_source when
// rollback is requested. Affected users' servers are deduplicated and bumped once.
func applyTemplateToUsersExec(ctx context.Context, q execer, userIDs []int64, t groupTemplate, now time.Time, rollback bool) error {
	var affectedServers []int64
	for _, id := range userIDs {
		before, err := getUserExec(ctx, q, id)
		if err != nil {
			return err
		}
		if rollback && before.TrafficSource != TrafficSourceGroup {
			continue
		}
		var changed bool
		if rollback {
			changed, err = rollbackUserTemplateExec(ctx, q, id, before, now)
		} else {
			changed, err = applyGroupTemplateToUserExec(ctx, q, id, t, before, now)
		}
		if err != nil {
			return err
		}
		if !changed {
			continue
		}
		serverIDs, err := listServerIDsByUserExec(ctx, q, id)
		if err != nil {
			return err
		}
		affectedServers = append(affectedServers, serverIDs...)
	}
	return bumpServersExec(ctx, q, affectedServers...)
}

// rollbackGroupMembersExec restores template-following members of a group to
// the system defaults (group removal or deletion).
func rollbackGroupMembersExec(ctx context.Context, q execer, groupID int64, now time.Time) error {
	members, err := listGroupTemplateMemberIDs(ctx, q, groupID)
	if err != nil {
		return err
	}
	if len(members) == 0 {
		return nil
	}
	return applyTemplateToUsersExec(ctx, q, members, groupTemplate{}, now, true)
}
