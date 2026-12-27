package web

import (
	"context"
	"database/sql"
	"net/http"
	"net/netip"
	"strings"
	"time"

	"vps-node/internal/httpx"
	"vps-node/internal/repo"
)

type subscriptionResponse struct {
	http.ResponseWriter
	status, nodes int
}

func (w *subscriptionResponse) WriteHeader(code int) {
	w.status = code
	w.ResponseWriter.WriteHeader(code)
}

// Persist only a known product name. User agents and request URLs can contain credentials.
func subscriptionClient(raw string) string {
	ua := strings.ToLower(raw)
	for _, name := range []string{"Clash Verge", "Clash-Verge", "Clash Meta", "FlClash", "Mihomo", "Clash", "Shadowrocket", "sing-box", "SFA/", "SFI/", "SFM/", "v2rayNG", "v2rayN", "NekoBox", "Stash", "Surge", "Quantumult", "Loon", "Hiddify", "curl", "Wget"} {
		if strings.Contains(ua, strings.ToLower(name)) {
			switch name {
			case "SFA/", "SFI/", "SFM/":
				return "sing-box"
			case "Clash-Verge":
				return "Clash Verge"
			}
			return name
		}
	}
	return "其他"
}

func subscriptionSubnet(raw string) string {
	ip, err := netip.ParseAddr(raw)
	if err != nil {
		return ""
	}
	ip = ip.Unmap()
	bits := 48
	if ip.Is4() {
		bits = 24
	}
	return netip.PrefixFrom(ip, bits).Masked().String()
}

func (h *Handler) recordSubscription(r *http.Request, userID int64, hash, format string, w *subscriptionResponse, cache *subscriptionCache) {
	if !h.repo.Maintenance.TryRLock() {
		return
	}
	defer h.repo.Maintenance.RUnlock()
	if h.subCache != cache {
		return
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), 2*time.Second)
	defer cancel()
	_, err := h.db.ExecContext(ctx, `INSERT INTO subscription_access(user_id,at,client,subnet,format,method,status,nodes)
 SELECT user_id,?,?,?,?,?,?,? FROM user_subscriptions WHERE user_id=? AND token_hash=?`,
		h.repo.CurrentTime().Unix(), subscriptionClient(r.UserAgent()), subscriptionSubnet(h.clientIP(r)), format, r.Method, w.status, w.nodes, userID, hash)
	if err != nil {
		h.logger.Warn("record subscription access failed", "user_id", userID, "error", err)
	}
}

const accessBurst = 30

type accessRecord struct {
	ID     int64  `json:"id"`
	At     int64  `json:"at"`
	Client string `json:"client"`
	Subnet string `json:"subnet"`
	Format string `json:"format"`
	Method string `json:"method"`
	Status int    `json:"status"`
	Nodes  int    `json:"nodes"`
}

func (h *Handler) handleSubscriptionAccess(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	id, err := pathID(r)
	if err != nil {
		writeErr(w, err)
		return
	}
	page, err := parsePageQuery(r)
	if err != nil {
		writeErr(w, err)
		return
	}
	page.PageSize = min(page.PageSize, 100)
	if _, err = h.repo.GetUser(ctx, id); err != nil {
		writeErr(w, err)
		return
	}
	var total, recent, last int64
	items := []accessRecord{}
	err = repo.Tx(ctx, h.db, func(tx *sql.Tx) error {
		err := tx.QueryRowContext(ctx, `SELECT count(*),count(*) FILTER (WHERE at>=?),coalesce(max(at),0) FROM subscription_access WHERE user_id=?`, h.repo.CurrentTime().Unix()-60, id).Scan(&total, &recent, &last)
		if err != nil {
			return err
		}
		rows, err := tx.QueryContext(ctx, `SELECT id,at,client,subnet,format,method,status,nodes FROM subscription_access WHERE user_id=? ORDER BY at DESC,id DESC LIMIT ? OFFSET ?`, id, page.PageSize, (page.Page-1)*page.PageSize)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var item accessRecord
			if err := rows.Scan(&item.ID, &item.At, &item.Client, &item.Subnet, &item.Format, &item.Method, &item.Status, &item.Nodes); err != nil {
				return err
			}
			items = append(items, item)
		}
		return rows.Err()
	})
	if err != nil {
		writeErr(w, err)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	httpx.WriteJSON(w, 200, map[string]any{"items": items, "total": total, "last_at": last, "recent": recent, "frequent": recent >= accessBurst, "page": page.Page, "page_size": page.PageSize})
}
