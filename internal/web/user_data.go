package web

import (
	"context"
	"net/http"

	"vps-node/internal/httpx"
	"vps-node/internal/repo"
)

func (h *Handler) toNodeDTOs(ctx context.Context, nodes []repo.Node) []nodeDTO {
	h.populateRoutingRefs(ctx, nodes)
	items := make([]nodeDTO, 0, len(nodes))
	for _, n := range nodes {
		items = append(items, toNodeDTO(n))
	}
	return items
}

func (h *Handler) handleUserDevices(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r)
	if err != nil {
		writeErr(w, err)
		return
	}
	if _, err := h.repo.GetUser(r.Context(), id); err != nil {
		writeErr(w, err)
		return
	}
	devices, err := h.repo.ListDevicesByUser(r.Context(), id)
	if err != nil {
		writeErr(w, err)
		return
	}
	items := make([]deviceDTO, 0, len(devices))
	for _, d := range devices {
		items = append(items, toDeviceDTO(d))
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"items": items})
}

func (h *Handler) handleUserVisits(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r)
	if err != nil {
		writeErr(w, err)
		return
	}
	if _, err := h.repo.GetUser(r.Context(), id); err != nil {
		writeErr(w, err)
		return
	}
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
	filter.UserID = id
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

func (h *Handler) handleUserTraffic(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r)
	if err != nil {
		writeErr(w, err)
		return
	}
	if _, err := h.repo.GetUser(r.Context(), id); err != nil {
		writeErr(w, err)
		return
	}
	from, to, bucketSeconds, err := parseTrafficQuery(r)
	if err != nil {
		writeErr(w, err)
		return
	}
	dto, err := h.buildTrafficSeries(r.Context(), repo.TrafficFilter{UserID: id, From: from, To: to}, from, to, bucketSeconds)
	if err != nil {
		writeErr(w, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, dto)
}
