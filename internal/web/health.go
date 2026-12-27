package web

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"time"

	"vps-node/internal/httpx"
	"vps-node/internal/repo"
)

type healthConfig struct {
	Interval     int  `json:"interval_minutes"`
	FailAfter    int  `json:"fail_after"`
	RecoverAfter int  `json:"recover_after"`
	AutoHide     bool `json:"auto_hide"`
	Notify       bool `json:"notify"`
}
type healthSample struct {
	unavailable bool   // A skipped check must not eject a working private endpoint.
	Mode        string `json:"mode"`
	Latency     int64  `json:"latency_ms"`
	Loss        *int   `json:"loss"`
	Error       string `json:"error"`
}
type nodeHealth struct {
	healthConfig
	healthSample
	CheckedAt int64         `json:"checked_at"`
	Due       int64         `json:"due"`
	Down      bool          `json:"down"`
	Streak    int           `json:"streak"`
	Week      *float64      `json:"week"`
	Month     *float64      `json:"month"`
	History   []healthPoint `json:"history,omitempty"`
}
type healthPoint struct {
	At      int64 `json:"at"`
	OK      bool  `json:"ok"`
	Latency int64 `json:"latency_ms"`
	Loss    *int  `json:"loss"`
}

func saveHealth(ctx context.Context, store *repo.Repo, t healthTask, sample healthSample) error {
	now := store.CurrentTime().Unix()
	var changed bool
	err := repo.Tx(ctx, store.DB, func(tx *sql.Tx) error {
		var h nodeHealth
		err := tx.QueryRowContext(ctx, `SELECT interval_minutes,fail_after,recover_after,auto_hide,streak,down
   FROM node_health h JOIN nodes n ON n.id=h.node_id JOIN servers s ON s.id=n.server_id
   WHERE node_id=? AND revision=? AND n.status='active' AND s.status='active'`, t.node.ID, t.revision).
			Scan(&h.Interval, &h.FailAfter, &h.RecoverAfter, &h.AutoHide, &h.Streak, &h.Down)
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		before := h.Down
		ok := sample.Error == ""
		if sample.unavailable {
			h.Streak = 0
		} else if ok {
			h.Streak = max(0, h.Streak) + 1
			if h.Streak >= h.RecoverAfter {
				h.Down = false
			}
		} else {
			h.Streak = min(0, h.Streak) - 1
			if -h.Streak >= h.FailAfter {
				h.Down = true
			}
		}
		changed = before != h.Down && h.AutoHide
		if h.Interval > 0 {
			h.Due = now + int64(h.Interval)*60
		}
		_, err = tx.ExecContext(ctx, `UPDATE node_health SET down=?,streak=?,checked_at=?,due=?,mode=?,latency=?,loss=?,error=?,revision=? WHERE node_id=?`,
			h.Down, h.Streak, now, h.Due, sample.Mode, sample.Latency, sample.Loss, sample.Error, rand.Text(), t.node.ID)
		if err != nil || sample.unavailable {
			return err
		}
		_, err = tx.ExecContext(ctx, `INSERT OR REPLACE INTO health_samples(node_id,at,ok,latency,loss) VALUES(?,?,?,?,?)`, t.node.ID, now, ok, sample.Latency, sample.Loss)
		return err
	})
	if err == nil && changed {
		repo.BumpContentEpoch()
	}
	return err
}

func (h *Handler) healthByNode(ctx context.Context, ids []int64) (map[int64]*nodeHealth, error) {
	result := map[int64]*nodeHealth{}
	if len(ids) == 0 {
		return result, nil
	}
	raw, err := json.Marshal(ids)
	if err != nil {
		return nil, err
	}
	now := h.repo.CurrentTime()
	rows, err := h.db.QueryContext(ctx, `SELECT h.node_id,interval_minutes,fail_after,recover_after,auto_hide,notify,due,checked_at,down,streak,mode,h.latency,h.loss,error,
 round(avg(ok) FILTER (WHERE at>=?)*100,2),round(avg(ok)*100,2)
 FROM node_health h LEFT JOIN health_samples a ON a.node_id=h.node_id AND a.at>=?
 WHERE h.node_id IN (SELECT value FROM json_each(?)) GROUP BY h.node_id`,
		now.Add(-7*24*time.Hour).Unix(), now.Add(-30*24*time.Hour).Unix(), string(raw))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var id int64
		var status nodeHealth
		if err := rows.Scan(&id, &status.Interval, &status.FailAfter, &status.RecoverAfter, &status.AutoHide, &status.Notify, &status.Due, &status.CheckedAt, &status.Down, &status.Streak, &status.Mode, &status.Latency, &status.Loss, &status.Error, &status.Week, &status.Month); err != nil {
			return nil, err
		}
		result[id] = &status
	}
	return result, rows.Err()
}

func (h *Handler) handleNodeHealth(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	id, err := pathID(r)
	if err != nil {
		writeErr(w, err)
		return
	}
	n, err := h.repo.GetNode(ctx, id)
	if err != nil {
		writeErr(w, err)
		return
	}
	switch r.Method {
	case http.MethodPut:
		var c healthConfig
		if err := decodeJSON(w, r, &c); err != nil {
			writeErr(w, err)
			return
		}
		if c.Interval < 0 || c.Interval > 1440 || c.FailAfter < 1 || c.FailAfter > 20 || c.RecoverAfter < 1 || c.RecoverAfter > 20 || c.AutoHide && c.Interval == 0 {
			writeErr(w, errValidation("检测间隔须为 0–1440 分钟，阈值为 1–20 次，自动摘除须开启定时检测"))
			return
		}
		due := 0
		if c.Interval > 0 {
			due = 1
		}
		_, err = h.db.ExecContext(ctx, `INSERT INTO node_health(node_id,interval_minutes,fail_after,recover_after,auto_hide,notify,due,revision) VALUES(?,?,?,?,?,?,?,?)
    ON CONFLICT(node_id) DO UPDATE SET interval_minutes=excluded.interval_minutes,fail_after=excluded.fail_after,
    recover_after=excluded.recover_after,auto_hide=excluded.auto_hide,notify=excluded.notify,
    due=excluded.due,revision=excluded.revision,
    streak=CASE WHEN fail_after<>excluded.fail_after OR recover_after<>excluded.recover_after THEN 0 ELSE streak END`, id, c.Interval, c.FailAfter, c.RecoverAfter, c.AutoHide, c.Notify, due, rand.Text())
		if err == nil {
			repo.BumpContentEpoch()
		}
	case http.MethodPost:
		server, e := h.repo.GetServer(ctx, n.ServerID)
		if e != nil {
			writeErr(w, e)
			return
		}
		if n.Status != repo.NodeStatusActive || server.Status != repo.ServerStatusActive {
			writeErr(w, errConflict("请先启用服务器和节点"))
			return
		}
		_, err = h.db.ExecContext(ctx, `INSERT INTO node_health(node_id,due,revision) VALUES(?,1,?)
    ON CONFLICT(node_id) DO UPDATE SET due=1 WHERE due=0 OR due>?`, id, rand.Text(), h.repo.CurrentTime().Unix())
	}
	if err != nil {
		writeErr(w, err)
		return
	}
	statuses, err := h.healthByNode(ctx, []int64{id})
	if err != nil {
		writeErr(w, err)
		return
	}
	health := statuses[id]
	if health == nil {
		health = &nodeHealth{healthConfig: healthConfig{FailAfter: 3, RecoverAfter: 2}}
	}
	rows, err := h.db.QueryContext(ctx, `SELECT at,ok,latency,loss FROM health_samples WHERE node_id=? AND at>=? ORDER BY at DESC LIMIT 100`, id, h.repo.CurrentTime().Add(-30*24*time.Hour).Unix())
	if err != nil {
		writeErr(w, err)
		return
	}
	defer rows.Close()
	for rows.Next() {
		var p healthPoint
		if err := rows.Scan(&p.At, &p.OK, &p.Latency, &p.Loss); err != nil {
			writeErr(w, err)
			return
		}
		health.History = append(health.History, p)
	}
	if err := rows.Err(); err != nil {
		writeErr(w, err)
		return
	}
	httpx.WriteJSON(w, 200, health)
}
