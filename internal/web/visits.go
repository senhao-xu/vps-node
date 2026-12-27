package web

import (
	"net/http"
	"strconv"
	"time"

	"vps-node/internal/repo"
)

func queryID(r *http.Request, name string) (int64, error) {
	raw := r.URL.Query().Get(name)
	if raw == "" {
		return 0, nil
	}
	id, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || id < 1 {
		return 0, errInvalid("invalid " + name)
	}
	return id, nil
}

func visitFilterFromQuery(r *http.Request) (repo.VisitFilter, string, error) {
	userID, err := queryID(r, "user_id")
	if err != nil {
		return repo.VisitFilter{}, "", err
	}
	serverID, err := queryID(r, "server_id")
	if err != nil {
		return repo.VisitFilter{}, "", err
	}
	nodeID, err := queryID(r, "node_id")
	if err != nil {
		return repo.VisitFilter{}, "", err
	}
	from, err := parseTimeParam(r, "from")
	if err != nil {
		return repo.VisitFilter{}, "", err
	}
	to, err := parseTimeParam(r, "to")
	if err != nil {
		return repo.VisitFilter{}, "", err
	}
	service := r.URL.Query().Get("service")
	if service != "" {
		if _, ok := visitServices().Get(service); !ok {
			return repo.VisitFilter{}, "", errInvalid("invalid service")
		}
	}
	return repo.VisitFilter{
		UserID:   userID,
		ServerID: serverID,
		NodeID:   nodeID,
		Host:     r.URL.Query().Get("host"),
		ClientIP: r.URL.Query().Get("client_ip"),
		From:     from,
		To:       to,
	}, service, nil
}

func (h *Handler) handleVisitList(w http.ResponseWriter, r *http.Request) {
	page, err := parsePageQuery(r)
	if err != nil {
		writeErr(w, err)
		return
	}
	filter, service, err := visitFilterFromQuery(r)
	if err != nil {
		writeErr(w, err)
		return
	}
	filter.Page = page.Page
	filter.PageSize = page.PageSize
	if service != "" {
		if filter, err = h.applyVisitService(r.Context(), filter, service); err != nil {
			writeErr(w, err)
			return
		}
	}

	visits, total, err := h.repo.ListVisits(r.Context(), filter)
	if err != nil {
		writeErr(w, err)
		return
	}
	writePage(w, labeledVisits(visits), total, page)
}

func (h *Handler) handleVisitTop(w http.ResponseWriter, r *http.Request) {
	filter, _, err := visitFilterFromQuery(r)
	if err != nil {
		writeErr(w, err)
		return
	}

	metric := repo.TopMetricHits
	switch raw := r.URL.Query().Get("metric"); raw {
	case "", "hits":
	case "traffic":
		metric = repo.TopMetricTraffic
	default:
		writeErr(w, errInvalid("invalid metric"))
		return
	}

	// A single explicit endpoint also selects the exact range. The other
	// endpoint is open, as it is for the visit list.
	var sinceDay int64
	if filter.From == nil && filter.To == nil {
		days := 7
		if raw := r.URL.Query().Get("days"); raw != "" {
			n, err := strconv.Atoi(raw)
			if err != nil || n < 1 {
				writeErr(w, errInvalid("invalid days"))
				return
			}
			days = min(n, 365)
		}
		today := h.repo.CurrentTime().UTC().Truncate(24 * time.Hour)
		sinceDay = today.AddDate(0, 0, 1-days).Unix()
	}

	limit := 20
	if raw := r.URL.Query().Get("limit"); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n < 1 {
			writeErr(w, errInvalid("invalid limit"))
			return
		}
		limit = n
	}
	if limit > 200 {
		limit = 200
	}

	hosts, err := h.repo.TopVisitHosts(r.Context(), filter, sinceDay, topMergeFetchLimit, metric)
	if err != nil {
		writeErr(w, err)
		return
	}
	items := mergeTopHosts(hosts, limit, metric)
	writePage(w, items, int64(len(items)), pageQuery{Page: 1, PageSize: limit})
}
