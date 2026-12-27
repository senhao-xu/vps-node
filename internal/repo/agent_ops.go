package repo

import (
	"context"
	"database/sql"
	"time"

	"vps-node/internal/agentstate"
)

type HeartbeatSample struct {
	Instance     string
	OfflineAfter time.Duration
	Activity     *agentstate.Activity
}

func (r *Repo) ConnectedAt(ctx context.Context, serverID int64) (*time.Time, error) {
	var t sql.NullInt64
	err := r.DB.QueryRowContext(ctx, `SELECT (SELECT connected_at FROM server_samples WHERE server_id=? ORDER BY at DESC LIMIT 1)`, serverID).Scan(&t)
	return toTimePtr(t), err
}

// RecordHeartbeat stores one agent heartbeat. observedIPv6 is the value to
// store as observed_ipv6, or nil to keep the stored value (the agent's IPv6
// probe was inconclusive).
func (r *Repo) RecordHeartbeat(ctx context.Context, agentID, serverID int64, version string, cpu, memory, disk float64, uptimeSeconds int64, seenAt time.Time, observedIP string, observedIPv6 *string, lastApplyError string, samples ...HeartbeatSample) error {
	return Tx(ctx, r.DB, func(tx *sql.Tx) error {
		now := nowUnix()
		if _, err := tx.ExecContext(ctx,
			`UPDATE agents SET version = ?, last_seen_at = ?, updated_at = ? WHERE id = ?`,
			version, seenAt.Unix(), now, agentID); err != nil {
			return mapErr(err)
		}
		if _, err := tx.ExecContext(ctx,
			`UPDATE servers SET cpu_percent = ?, memory_percent = ?, disk_percent = ?, uptime_seconds = ?, agent_version = ?, last_seen_at = ?, observed_ip = ?, observed_ipv6 = COALESCE(?, observed_ipv6), last_apply_error = ?, updated_at = ?
			 WHERE id = ?`,
			cpu, memory, disk, uptimeSeconds, version, seenAt.Unix(), observedIP, observedIPv6, lastApplyError, now, serverID); err != nil {
			return mapErr(err)
		}
		if len(samples) > 0 {
			s := samples[0]
			var txRate, rxRate, load, tcp, udp any
			if a := s.Activity; a != nil {
				tcp, udp = a.TCP, a.UDP
				if n := a.Network; n != nil {
					txRate, rxRate, load = n.TX, n.RX, n.Load
				}
			}
			_, err := tx.ExecContext(ctx, `INSERT OR REPLACE INTO server_samples
     (server_id,at,instance,connected_at,cpu,memory,disk,load,tx,rx,tcp,udp)
     VALUES(?,?,?,COALESCE((SELECT CASE WHEN instance=? AND at>=? THEN connected_at END
      FROM server_samples WHERE server_id=? ORDER BY at DESC LIMIT 1),?),?,?,?,?,?,?,?,?)`,
				serverID, seenAt.Unix(), s.Instance, s.Instance, seenAt.Add(-s.OfflineAfter).Unix(), serverID, seenAt.Unix(),
				cpu, memory, disk, load, txRate, rxRate, tcp, udp)
			if err != nil {
				return mapErr(err)
			}
		}
		return nil
	})
}
