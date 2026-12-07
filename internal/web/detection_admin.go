package web

import (
	"encoding/json"
	"net/http"
	"strings"
	"time"

	"vps-node/internal/httpx"
	"vps-node/internal/repo"
)

const detectionRunsLimit = 10

func (h *Handler) handleServerDetectionRun(w http.ResponseWriter, r *http.Request) {
	serverID, err := pathID(r)
	if err != nil {
		writeErr(w, err)
		return
	}
	typ := r.PathValue("type")
	if typ != repo.DetectionTypeIP {
		writeErr(w, errValidation("unsupported detection type"))
		return
	}
	if _, err := h.repo.GetServer(r.Context(), serverID); err != nil {
		writeErr(w, err)
		return
	}
	var req struct {
		Params struct {
			Source string `json:"source"`
		} `json:"params"`
	}
	if err := decodeJSON(w, r, &req); err != nil {
		writeErr(w, err)
		return
	}
	source := strings.TrimSpace(req.Params.Source)
	if source != "" && !ipDetectionSources[source] {
		writeErr(w, errValidation("unknown ip detection source"))
		return
	}
	paramsJSON := ""
	if source != "" {
		buf, err := json.Marshal(map[string]string{"source": source})
		if err != nil {
			writeErr(w, err)
			return
		}
		paramsJSON = string(buf)
	}
	run, err := h.repo.CreateDetectionRun(r.Context(), serverID, typ, paramsJSON, time.Now().UTC())
	if err != nil {
		writeErr(w, err)
		return
	}
	httpx.WriteJSON(w, http.StatusCreated, toDetectionRunDTO(run))
}

func (h *Handler) handleServerDetections(w http.ResponseWriter, r *http.Request) {
	serverID, err := pathID(r)
	if err != nil {
		writeErr(w, err)
		return
	}
	ctx := r.Context()
	if _, err := h.repo.GetServer(ctx, serverID); err != nil {
		writeErr(w, err)
		return
	}
	epoch, err := h.repo.GetDetectionEpoch(ctx, serverID)
	if err != nil {
		writeErr(w, err)
		return
	}
	runs, err := h.repo.ListRecentDetectionRuns(ctx, serverID, detectionRunsLimit)
	if err != nil {
		writeErr(w, err)
		return
	}
	ipResults, err := h.repo.ListIPDetectionResults(ctx, serverID)
	if err != nil {
		writeErr(w, err)
		return
	}
	runDTOs := make([]detectionRunDTO, 0, len(runs))
	for _, run := range runs {
		runDTOs = append(runDTOs, toDetectionRunDTO(run))
	}
	ipDTOs := make([]ipDetectionDTO, 0, len(ipResults))
	for _, res := range ipResults {
		ipDTOs = append(ipDTOs, toIPDetectionDTO(res))
	}
	httpx.WriteJSON(w, http.StatusOK, detectionsDTO{
		Epoch:     epoch,
		Runs:      runDTOs,
		IP:        ipDTOs,
		Unlock:    []any{},
		BackRoute: []any{},
	})
}
