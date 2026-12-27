package web

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"time"

	"vps-node/internal/httpx"
	"vps-node/internal/repo"
)

type monitorPoint struct {
	At     int64    `json:"at"`
	CPU    float64  `json:"cpu"`
	Memory float64  `json:"memory"`
	Disk   float64  `json:"disk"`
	TX     *float64 `json:"tx"`
	RX     *float64 `json:"rx"`
	Load   *float64 `json:"load"`
	TCP    *float64 `json:"tcp"`
	UDP    *float64 `json:"udp"`
}
type outage struct {
	Start int64 `json:"start"`
	End   int64 `json:"end"`
}
type monitorHistory struct {
	Points       []monitorPoint `json:"points"`
	Outages      []outage       `json:"outages"`
	Availability *float64       `json:"availability"`
	From         int64          `json:"from"`
	To           int64          `json:"to"`
}

func (h *Handler) handleMonitor(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r)
	if err != nil {
		writeErr(w, err)
		return
	}
	ctx := r.Context()
	if _, err = h.repo.GetServer(ctx, id); err != nil {
		writeErr(w, err)
		return
	}
	var seconds, step int64
	switch r.URL.Query().Get("range") {
	case "1h":
		seconds, step = 3600, 60
	case "24h", "":
		seconds, step = 86400, 600
	case "7d":
		seconds, step = 7*86400, 3600
	default:
		writeErr(w, errInvalid("invalid range"))
		return
	}
	to := time.Now().Unix()
	from := to - seconds
	history := monitorHistory{From: from, To: to, Points: []monitorPoint{}, Outages: []outage{}}
	rows, err := h.db.QueryContext(ctx, `SELECT at/?*?,AVG(cpu),AVG(memory),AVG(disk),AVG(tx),AVG(rx),AVG(load),AVG(tcp),AVG(udp)
  FROM server_samples WHERE server_id=? AND at BETWEEN ? AND ? GROUP BY 1 ORDER BY 1`, step, step, id, from, to)
	if err != nil {
		writeErr(w, err)
		return
	}
	defer rows.Close()
	for rows.Next() {
		var p monitorPoint
		if err := rows.Scan(&p.At, &p.CPU, &p.Memory, &p.Disk, &p.TX, &p.RX, &p.Load, &p.TCP, &p.UDP); err != nil {
			writeErr(w, err)
			return
		}
		history.Points = append(history.Points, p)
	}
	if err := rows.Err(); err != nil {
		writeErr(w, err)
		return
	}
	history.Availability, history.Outages, err = h.availability(ctx, id, from, to, int64(h.offlineAfter(ctx)/time.Second))
	if err != nil {
		writeErr(w, err)
		return
	}
	httpx.WriteJSON(w, 200, history)
}

// Each heartbeat covers the next offline timeout. Exclude time before the
// first observed heartbeat, and include an ongoing outage through now.
func (h *Handler) availability(ctx context.Context, id, from, to, timeout int64) (*float64, []outage, error) {
	rows, err := h.db.QueryContext(ctx, `SELECT at FROM server_samples WHERE server_id=? AND at>=COALESCE(
 (SELECT MAX(at) FROM server_samples WHERE server_id=? AND at<=?),?) AND at<=? ORDER BY at`, id, id, from, from, to)
	if err != nil {
		return nil, nil, err
	}
	defer rows.Close()
	outages := []outage{}
	var start, until, missed int64
	for rows.Next() {
		var at int64
		if err := rows.Scan(&at); err != nil {
			return nil, nil, err
		}
		if start == 0 {
			start = max(at, from)
			until = start
		}
		if until < at {
			outages = append(outages, outage{until, at})
			missed += at - until
		}
		until = max(start, at+timeout)
	}
	if err := rows.Err(); err != nil {
		return nil, nil, err
	}
	if start == 0 || start >= to {
		return nil, outages, nil
	}
	if until < to {
		missed += to - until
		outages = append(outages, outage{until, to})
	}
	percent := 100 * (1 - float64(missed)/float64(to-start))
	return &percent, outages, nil
}

type publicServer struct {
	Name         string   `json:"name"`
	Region       string   `json:"region"`
	Status       string   `json:"status"`
	Uptime       int64    `json:"uptime"`
	Availability *float64 `json:"availability"`
	Latency      *float64 `json:"latency_ms"`
}

func (h *Handler) handlePublicStatus(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	ctx := r.Context()
	settings, err := h.repo.ListSettings(ctx)
	if err != nil {
		writeErr(w, err)
		return
	}
	if !settingBool(settings, settingPublicStatus, false) {
		writeErr(w, errNotFound("公开状态页未开启"))
		return
	}
	servers, err := h.repo.ListServers(ctx)
	if err != nil {
		writeErr(w, err)
		return
	}
	now := time.Now()
	threshold := settingInt(settings, settingServerOfflineAfter, 60, 1)
	items := []publicServer{}
	for _, s := range servers {
		if !s.PublicVisible || s.Status == repo.ServerStatusDisabled {
			continue
		}
		item := publicServer{Name: s.Name, Region: s.Region, Status: effectiveServerStatus(s, time.Duration(threshold)*time.Second, now)}
		if item.Status == repo.ServerStatusActive {
			item.Uptime = s.UptimeSeconds
		}
		item.Availability, _, err = h.availability(ctx, s.ID, now.Unix()-86400, now.Unix(), int64(threshold))
		if err != nil {
			writeErr(w, err)
			return
		}
		err = h.db.QueryRowContext(ctx, `SELECT json_extract(result,'$.latency_ms') FROM node_tests t JOIN nodes n ON n.id=t.node_id
   WHERE n.server_id=? AND n.status='active' AND t.finished_at>? AND result!='' AND json_extract(result,'$.failures')<5
   ORDER BY t.finished_at DESC LIMIT 1`, s.ID, now.Unix()-86400).Scan(&item.Latency)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			writeErr(w, err)
			return
		}
		items = append(items, item)
	}
	httpx.WriteJSON(w, 200, map[string]any{"items": items, "at": now.Unix()})
}
