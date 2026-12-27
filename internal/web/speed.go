package web

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"time"

	"vps-node/internal/agentstate"
	"vps-node/internal/httpx"
	"vps-node/internal/repo"
	"vps-node/internal/singbox"
)

type speedStatus struct {
	Interval int                     `json:"interval_hours"`
	Next     int64                   `json:"next_at"`
	Started  int64                   `json:"started_at"`
	Finished int64                   `json:"finished_at"`
	State    string                  `json:"state"`
	Result   *agentstate.SpeedResult `json:"result,omitempty"`
}

const (
	speedTimeout      = 60
	speedQueueTimeout = 300
)

func (h *Handler) handleSpeed(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	id, err := pathID(r)
	if err != nil {
		writeErr(w, err)
		return
	}
	node, err := h.repo.GetNode(ctx, id)
	if err != nil {
		writeErr(w, err)
		return
	}
	now := time.Now().Unix()
	switch r.Method {
	case http.MethodPut:
		var req struct {
			Interval *int `json:"interval_hours"`
		}
		if err := decodeJSON(w, r, &req); err != nil {
			writeErr(w, err)
			return
		}
		if req.Interval == nil || *req.Interval < 0 || *req.Interval > 168 {
			writeErr(w, errValidation("interval_hours must be 0-168"))
			return
		}
		next := int64(0)
		if *req.Interval > 0 {
			next = now + int64(*req.Interval)*3600
		}
		_, err = h.db.ExecContext(ctx, `INSERT INTO node_tests(node_id,interval_hours,next_at) VALUES(?,?,?)
   ON CONFLICT(node_id) DO UPDATE SET interval_hours=excluded.interval_hours,
   next_at=excluded.next_at`, id, *req.Interval, next)
	case http.MethodPost:
		if node.Status != repo.NodeStatusActive || h.live.activity(node.ServerID) == nil {
			writeErr(w, errConflict("节点未启用或 Agent 尚未连接测速服务"))
			return
		}
		var res sql.Result
		res, err = h.db.ExecContext(ctx, `INSERT INTO node_tests(node_id,queued_at) VALUES(?,?)
   ON CONFLICT(node_id) DO UPDATE SET queued_at=excluded.queued_at,task=''
   WHERE queued_at<=? AND (task='' OR started_at<=?)`, id, now, now-speedQueueTimeout, now-speedTimeout)
		if err == nil {
			if n, _ := res.RowsAffected(); n == 0 {
				writeErr(w, errConflict("测速任务正在执行"))
				return
			}
		}
	}
	if err != nil {
		writeErr(w, err)
		return
	}
	var s speedStatus
	var task, raw string
	var queued int64
	err = h.db.QueryRowContext(ctx, `SELECT interval_hours,next_at,queued_at,started_at,finished_at,task,result FROM node_tests WHERE node_id=?`, id).
		Scan(&s.Interval, &s.Next, &queued, &s.Started, &s.Finished, &task, &raw)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		writeErr(w, err)
		return
	}
	if raw != "" {
		if err := json.Unmarshal([]byte(raw), &s.Result); err != nil {
			writeErr(w, err)
			return
		}
	}
	switch {
	case queued != 0 && now-queued >= speedQueueTimeout:
		s.State = "timeout"
	case queued != 0:
		s.State = "queued"
	case task != "" && now-s.Started >= speedTimeout:
		s.State = "timeout"
	case task != "":
		s.State = "running"
	case s.Result != nil:
		s.State = "done"
	default:
		s.State = "idle"
	}
	httpx.WriteJSON(w, http.StatusOK, s)
}

// Claim one task per idle server. Expired manual requests must never
// trigger a download when a long-offline server reconnects.
func (h *Handler) speedCommand(ctx context.Context, serverID int64, result *agentstate.SpeedResult, busy bool) (*agentstate.SpeedTask, error) {
	now := time.Now().Unix()
	if result != nil {
		invalidLoss := result.ICMPLost != nil && (*result.ICMPLost < 0 || *result.ICMPLost > 5)
		if invalidLoss || result.ID == "" || result.Failures < 0 || result.Failures > 5 || result.LatencyMS < 0 || result.BytesPerSecond < 0 || len(result.Error) > 512 {
			return nil, errValidation("invalid test result")
		}
		raw, err := json.Marshal(result)
		if err != nil {
			return nil, err
		}
		_, err = h.db.ExecContext(ctx, `UPDATE node_tests SET result=?,finished_at=?,task='' WHERE task=? AND started_at>? AND node_id IN
   (SELECT id FROM nodes WHERE server_id=?)`, string(raw), now, result.ID, now-speedTimeout, serverID)
		if err != nil {
			return nil, err
		}
	}
	if busy {
		return nil, nil
	}
	var id int64
	var protocol string
	err := h.db.QueryRowContext(ctx, `SELECT n.id,n.protocol FROM node_tests t JOIN nodes n ON n.id=t.node_id
  WHERE n.server_id=? AND n.status='active' AND (queued_at>? OR next_at BETWEEN 1 AND ?)
  AND NOT EXISTS (SELECT 1 FROM node_tests b JOIN nodes bnode ON bnode.id=b.node_id
   WHERE bnode.server_id=n.server_id AND b.task!='' AND b.started_at>?)
  ORDER BY CASE WHEN queued_at>? THEN queued_at ELSE next_at END, n.id LIMIT 1`,
		serverID, now-speedQueueTimeout, now, now-speedTimeout, now-speedQueueTimeout).Scan(&id, &protocol)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	task := &agentstate.SpeedTask{ID: rand.Text(), Tag: singbox.InboundTag(singbox.Node{ID: id, Protocol: protocol})}
	res, err := h.db.ExecContext(ctx, `UPDATE node_tests SET task=?,started_at=?,queued_at=0,
  next_at=CASE WHEN interval_hours>0 THEN ?+interval_hours*3600 ELSE 0 END
  WHERE node_id=? AND (queued_at>? OR next_at BETWEEN 1 AND ?)
    AND EXISTS (SELECT 1 FROM nodes WHERE id=? AND status='active' AND server_id=? AND protocol=?)
    AND NOT EXISTS (SELECT 1 FROM node_tests b JOIN nodes n ON n.id=b.node_id
      WHERE n.server_id=? AND b.task!='' AND b.started_at>?)`,
		task.ID, now, now, id, now-speedQueueTimeout, now, id, serverID, protocol, serverID, now-speedTimeout)
	if err != nil {
		return nil, err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return nil, nil
	}
	return task, nil
}
