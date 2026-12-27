package web

import (
	"context"
	"net/http"
	"sync"
	"time"

	"vps-node/internal/agentstate"
	"vps-node/internal/httpx"
	"vps-node/internal/repo"
)

const liveTTL = 15 * time.Second

type liveServer struct {
	at       time.Time
	watched  time.Time
	snapshot time.Time
	activity agentstate.Activity
	items    []liveConnection
	closing  map[string]time.Time
}

type liveConnection struct {
	agentstate.Connection
	ServerID int64  `json:"server_id"`
	Server   string `json:"server"`
	Node     string `json:"node"`
	Username string `json:"username"`
	Closing  bool   `json:"closing"`
}

type liveStore struct {
	mu      sync.Mutex
	servers map[int64]*liveServer
}

func (l *liveStore) serverLocked(id int64) *liveServer {
	if l.servers == nil {
		l.servers = make(map[int64]*liveServer)
	}
	if l.servers[id] == nil {
		l.servers[id] = &liveServer{closing: make(map[string]time.Time)}
	}
	return l.servers[id]
}

func (l *liveStore) reset() {
	l.mu.Lock()
	l.servers = nil
	l.mu.Unlock()
}

func (l *liveStore) forget(id int64) {
	l.mu.Lock()
	delete(l.servers, id)
	l.mu.Unlock()
}

func (l *liveStore) activity(id int64) *agentstate.Activity {
	l.mu.Lock()
	defer l.mu.Unlock()
	s := l.servers[id]
	if s == nil || time.Since(s.at) > liveTTL {
		return nil
	}
	a := s.activity
	return &a
}

func (l *liveStore) total() int {
	l.mu.Lock()
	defer l.mu.Unlock()
	total := 0
	for _, s := range l.servers {
		if time.Since(s.at) <= liveTTL {
			total += s.activity.TCP + s.activity.UDP
		}
	}
	return total
}

func validActivity(a agentstate.Activity) bool {
	n := a.Network
	return a.TCP >= 0 && a.UDP >= 0 && a.TCP <= 1e8 && a.UDP <= 1e8 && (n == nil || n.TX >= 0 && n.RX >= 0 && n.Load >= 0 && n.Load <= 1e7)
}

func (h *Handler) liveRows(ctx context.Context, server repo.Server, items []agentstate.Connection, targets bool) ([]liveConnection, error) {
	if len(items) == 0 {
		return nil, nil
	}
	nodes, err := h.repo.ListNodesByServer(ctx, server.ID)
	if err != nil {
		return nil, err
	}
	names := make(map[int64]string, len(nodes))
	for _, node := range nodes {
		names[node.ID] = node.Name
	}
	users, err := h.repo.AuthorizedUsernames(ctx, server.ID)
	if err != nil {
		return nil, err
	}
	seen := make(map[string]bool)
	rows := make([]liveConnection, 0, len(items))
	for _, c := range items {
		if c.ID == "" || len(c.ID) > 64 || seen[c.ID] || c.Upload < 0 || c.Download < 0 ||
			len(c.Host) > maxVisitHostLen || len(c.IP) > maxIPStrLen || len(c.Network) > 12 ||
			c.Port < 0 || c.Port > 65535 || c.Started <= 0 || c.Active < c.Started || c.Active > 253402300799 {
			return nil, errValidation("invalid connection snapshot")
		}
		seen[c.ID] = true
		user, ok := users[repo.UserNodePair{UserID: c.UserID, NodeID: c.NodeID}]
		if !ok {
			// A grant may have just been removed.
			continue
		}
		if !targets {
			c.Host = ""
			c.Port = 0
		}
		rows = append(rows, liveConnection{Connection: c, ServerID: server.ID, Server: server.Name, Node: names[c.NodeID], Username: user})
	}
	return rows, nil
}

func (h *Handler) handleLiveReport(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	serverID := agentServerIDFrom(ctx)
	var req agentstate.LiveReport
	if err := decodeJSON(w, r, &req); err != nil {
		writeErr(w, err)
		return
	}
	if !validActivity(req.Activity) || len(req.Connections) > agentstate.MaxSessions {
		writeErr(w, errValidation("invalid activity"))
		return
	}
	generation, err := h.configGeneration(ctx)
	if err != nil {
		writeErr(w, err)
		return
	}
	if generation != req.Generation {
		writeErr(w, errConflict("awaiting heartbeat"))
		return
	}
	server, err := h.repo.GetServer(ctx, serverID)
	if err != nil {
		writeErr(w, err)
		return
	}
	var cmd agentstate.LiveCommands
	if server.Status == repo.ServerStatusDisabled {
		h.live.forget(serverID)
		httpx.WriteJSON(w, 200, cmd)
		return
	}
	now := time.Now()
	h.live.mu.Lock()
	s := h.live.serverLocked(serverID)
	loadedWatch := now.Sub(s.watched) < liveTTL
	cmd.Watch = loadedWatch
	h.live.mu.Unlock()
	var items []liveConnection
	if loadedWatch {
		value, err := h.repo.GetSettingOr(ctx, settingCollectionVisits, "true")
		if err != nil {
			writeErr(w, err)
			return
		}
		cmd.Targets = value == "true"
		items, err = h.liveRows(ctx, server, req.Connections, cmd.Targets)
		if err != nil {
			writeErr(w, err)
			return
		}
	}
	h.live.mu.Lock()
	s = h.live.serverLocked(serverID)
	s.at = now
	s.activity = req.Activity
	cmd.Watch = now.Sub(s.watched) < liveTTL
	if !cmd.Watch {
		s.items = nil
		s.snapshot = time.Time{}
	}
	if req.Connections != nil && cmd.Watch && loadedWatch {
		s.items = items
		s.snapshot = now
	}
	// A complete follow-up snapshot acknowledges connections that closed.
	var present map[string]bool
	if len(s.closing) > 0 && cmd.Watch && req.Connections != nil && req.TCP+req.UDP <= agentstate.MaxSessions {
		present = make(map[string]bool, len(items))
		for _, row := range items {
			present[row.ID] = true
		}
	}
	for key, at := range s.closing {
		if now.Sub(at) > liveTTL || present != nil && !present[key] {
			delete(s.closing, key)
		} else {
			cmd.Close = append(cmd.Close, key)
		}
	}
	h.live.mu.Unlock()
	cmd.Test, err = h.speedCommand(ctx, serverID, req.Result, req.Busy)
	if err != nil {
		writeErr(w, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, cmd)
}

func (h *Handler) handleConnections(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	if _, err := h.configGeneration(ctx); err != nil {
		writeErr(w, err)
		return
	}
	user, err := queryID(r, "user_id")
	if err != nil {
		writeErr(w, err)
		return
	}
	node, err := queryID(r, "node_id")
	if err != nil {
		writeErr(w, err)
		return
	}
	server, err := queryID(r, "server_id")
	if err != nil {
		writeErr(w, err)
		return
	}
	if node != 0 {
		n, err := h.repo.GetNode(ctx, node)
		if err != nil {
			writeErr(w, err)
			return
		}
		if server != 0 && server != n.ServerID {
			writeErr(w, errInvalid("node/server mismatch"))
			return
		}
		server = n.ServerID
	}
	var allowed map[int64]bool
	if user != 0 {
		ids, err := h.repo.ListServerIDsByUser(ctx, user)
		if err != nil {
			writeErr(w, err)
			return
		}
		allowed = make(map[int64]bool, len(ids))
		for _, id := range ids {
			allowed[id] = true
		}
	}
	servers, err := h.repo.ListServers(ctx)
	if err != nil {
		writeErr(w, err)
		return
	}
	offlineAfter := h.offlineAfter(ctx)
	visits, err := h.repo.GetSettingOr(ctx, settingCollectionVisits, "true")
	if err != nil {
		writeErr(w, err)
		return
	}
	targets := visits == "true"
	rows := []liveConnection{}
	now := time.Now()
	waiting, unavailable, truncated := 0, 0, 0
	h.live.mu.Lock()
	for _, srv := range servers {
		if server != 0 && server != srv.ID || allowed != nil && !allowed[srv.ID] || effectiveServerStatus(srv, offlineAfter, now) != repo.ServerStatusActive {
			continue
		}
		s := h.live.serverLocked(srv.ID)
		s.watched = now
		if now.Sub(s.at) > liveTTL {
			unavailable++
			continue
		}
		if now.Sub(s.snapshot) > liveTTL {
			waiting++
			continue
		}
		if s.activity.TCP+s.activity.UDP > agentstate.MaxSessions {
			truncated++
		}
		for _, c := range s.items {
			if node != 0 && node != c.NodeID || user != 0 && user != c.UserID {
				continue
			}
			if !targets {
				c.Host = ""
				c.Port = 0
			}
			_, c.Closing = s.closing[c.ID]
			rows = append(rows, c)
		}
	}
	h.live.mu.Unlock()
	w.Header().Set("Cache-Control", "no-store")
	httpx.WriteJSON(w, 200, map[string]any{"items": rows, "waiting": waiting, "unavailable": unavailable, "truncated": truncated})
}

func (h *Handler) handleCloseConnections(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Items []struct {
			ServerID int64  `json:"server_id"`
			ID       string `json:"id"`
		} `json:"items"`
	}
	if err := decodeJSON(w, r, &req); err != nil {
		writeErr(w, err)
		return
	}
	if len(req.Items) == 0 || len(req.Items) > 10000 {
		writeErr(w, errInvalid("expected 1 to 10000 connection IDs"))
		return
	}
	if _, err := h.configGeneration(r.Context()); err != nil {
		writeErr(w, err)
		return
	}
	wanted := map[int64]map[string]bool{}
	for _, item := range req.Items {
		if item.ServerID <= 0 || item.ID == "" {
			writeErr(w, errInvalid("invalid connection ID"))
			return
		}
		if wanted[item.ServerID] == nil {
			wanted[item.ServerID] = map[string]bool{}
		}
		wanted[item.ServerID][item.ID] = true
	}
	now := time.Now()
	count := 0
	h.live.mu.Lock()
	for id, ids := range wanted {
		s := h.live.servers[id]
		if s == nil || now.Sub(s.snapshot) > liveTTL {
			continue
		}
		for _, c := range s.items {
			if ids[c.ID] {
				s.closing[c.ID] = now
				count++
			}
		}
	}
	h.live.mu.Unlock()
	httpx.WriteJSON(w, http.StatusAccepted, map[string]int{"queued": count})
}

func (h *Handler) handleNodeTraffic(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r)
	if err != nil {
		writeErr(w, err)
		return
	}
	if _, err := h.repo.GetNode(r.Context(), id); err != nil {
		writeErr(w, err)
		return
	}
	from, to, bucket, err := parseTrafficQuery(r)
	if err != nil {
		writeErr(w, err)
		return
	}
	dto, err := h.buildTrafficSeries(r.Context(), repo.TrafficFilter{NodeID: id, From: from, To: to}, from, to, bucket)
	if err != nil {
		writeErr(w, err)
		return
	}
	httpx.WriteJSON(w, 200, dto)
}
