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
	if typ != repo.DetectionTypeIP && typ != repo.DetectionTypeUnlock && typ != repo.DetectionTypeBackRoute {
		writeErr(w, errValidation("unsupported detection type"))
		return
	}
	if _, err := h.repo.GetServer(r.Context(), serverID); err != nil {
		writeErr(w, err)
		return
	}
	paramsJSON := ""
	switch typ {
	case repo.DetectionTypeIP:
		source, err := decodeIPRunParams(w, r)
		if err != nil {
			writeErr(w, err)
			return
		}
		if source != "" {
			buf, err := json.Marshal(map[string]string{"source": source})
			if err != nil {
				writeErr(w, err)
				return
			}
			paramsJSON = string(buf)
		}
	case repo.DetectionTypeUnlock, repo.DetectionTypeBackRoute:
		if r.ContentLength != 0 {
			var ignored json.RawMessage
			if err := decodeJSON(w, r, &ignored); err != nil {
				writeErr(w, err)
				return
			}
		}
	}
	run, err := h.repo.CreateDetectionRun(r.Context(), serverID, typ, paramsJSON, time.Now().UTC())
	if err != nil {
		writeErr(w, err)
		return
	}
	httpx.WriteJSON(w, http.StatusCreated, toDetectionRunDTO(run))
}

func decodeIPRunParams(w http.ResponseWriter, r *http.Request) (string, error) {
	var req struct {
		Params struct {
			Source string `json:"source"`
		} `json:"params"`
	}
	if err := decodeJSON(w, r, &req); err != nil {
		return "", err
	}
	source := strings.TrimSpace(req.Params.Source)
	if source != "" && !ipDetectionSources[source] {
		return "", errValidation("unknown ip detection source")
	}
	return source, nil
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
	unlockResults, err := h.repo.ListUnlockDetectionResults(ctx, serverID)
	if err != nil {
		writeErr(w, err)
		return
	}
	backRouteResults, err := h.repo.ListBackRouteDetectionResults(ctx, serverID)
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
	unlockDTOs := make([]unlockDetectionDTO, 0, len(unlockResults))
	for _, res := range unlockResults {
		unlockDTOs = append(unlockDTOs, toUnlockDetectionDTO(res))
	}
	backRouteDTOs := make([]backRouteDetectionDTO, 0, len(backRouteResults))
	for _, res := range backRouteResults {
		backRouteDTOs = append(backRouteDTOs, toBackRouteDetectionDTO(res))
	}
	httpx.WriteJSON(w, http.StatusOK, detectionsDTO{
		Epoch:     epoch,
		Runs:      runDTOs,
		IP:        ipDTOs,
		Unlock:    unlockDTOs,
		BackRoute: backRouteDTOs,
	})
}
