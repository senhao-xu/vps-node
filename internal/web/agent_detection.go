package web

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"time"

	"vps-node/internal/httpx"
	"vps-node/internal/repo"
)

const maxDetectionResults = 64

var detectionTypes = map[string]bool{
	repo.DetectionTypeIP:        true,
	repo.DetectionTypeUnlock:    true,
	repo.DetectionTypeBackRoute: true,
}

var ipDetectionSources = map[string]bool{
	"ip.net.coffee":  true,
	"ip-api.com":     true,
	"ippure.com":     true,
	"ip2location.io": true,
}

type detectionRunOfferDTO struct {
	ID     int64           `json:"id"`
	Type   string          `json:"type"`
	Params json.RawMessage `json:"params,omitempty"`
}

func (h *Handler) handleAgentDetectionsPending(w http.ResponseWriter, r *http.Request) {
	serverID := agentServerIDFrom(r.Context())
	epoch, err := h.repo.GetDetectionEpoch(r.Context(), serverID)
	if err != nil {
		writeErr(w, err)
		return
	}
	runs, err := h.repo.ListPendingDetectionRuns(r.Context(), serverID)
	if err != nil {
		writeErr(w, err)
		return
	}
	offers := make([]detectionRunOfferDTO, 0, len(runs))
	for _, run := range runs {
		offer := detectionRunOfferDTO{ID: run.ID, Type: run.Type}
		if raw := strings.TrimSpace(run.ParamsJSON); raw != "" {
			offer.Params = json.RawMessage(raw)
		}
		offers = append(offers, offer)
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{
		"epoch": epoch,
		"runs":  offers,
	})
}

type agentIPResultItem struct {
	Source    string  `json:"source"`
	IPVersion string  `json:"ip_version"`
	IP        string  `json:"ip"`
	ASN       string  `json:"asn"`
	ASOrg     string  `json:"as_org"`
	Country   string  `json:"country"`
	City      string  `json:"city"`
	IPType    string  `json:"ip_type"`
	Native    string  `json:"native"`
	Latitude  float64 `json:"latitude"`
	Longitude float64 `json:"longitude"`
}

func (h *Handler) handleAgentDetectionResults(w http.ResponseWriter, r *http.Request) {
	serverID := agentServerIDFrom(r.Context())
	var req struct {
		RunID      int64               `json:"run_id"`
		Type       string              `json:"type"`
		OK         bool                `json:"ok"`
		Error      string              `json:"error"`
		StartedAt  string              `json:"started_at"`
		FinishedAt string              `json:"finished_at"`
		Results    []agentIPResultItem `json:"results"`
	}
	if err := decodeJSON(w, r, &req); err != nil {
		writeErr(w, err)
		return
	}
	if req.RunID < 1 {
		writeErr(w, errValidation("run_id must be a positive integer"))
		return
	}
	if !detectionTypes[req.Type] {
		writeErr(w, errValidation("unknown detection type"))
		return
	}
	now := time.Now()
	if _, err := parseAgentTimestamp(req.StartedAt, now); err != nil {
		writeErr(w, errValidation("started_at "+err.Error()))
		return
	}
	finishedAt, err := parseAgentTimestamp(req.FinishedAt, now)
	if err != nil {
		writeErr(w, errValidation("finished_at "+err.Error()))
		return
	}
	if len(req.Results) > maxDetectionResults {
		writeErr(w, errTooLarge(fmt.Sprintf("results exceed %d items", maxDetectionResults)))
		return
	}
	run, err := h.repo.GetDetectionRun(r.Context(), req.RunID)
	if err != nil {
		writeErr(w, err)
		return
	}
	if run.ServerID != serverID {
		writeErr(w, errNotFound("detection run not found"))
		return
	}
	if run.State == repo.DetectionStateCompleted || run.State == repo.DetectionStateFailed {
		httpx.WriteJSON(w, http.StatusOK, map[string]any{
			"accepted":  false,
			"run_state": run.State,
		})
		return
	}
	if req.Type != repo.DetectionTypeIP {
		writeErr(w, errValidation("unsupported detection type"))
		return
	}

	errMsg := ""
	if !req.OK {
		errMsg = strings.TrimSpace(req.Error)
		if errMsg == "" {
			errMsg = "detection failed"
		}
	}
	var results []repo.IPDetectionResult
	if errMsg == "" && len(req.Results) > 0 {
		results = make([]repo.IPDetectionResult, 0, len(req.Results))
		for _, in := range req.Results {
			results = append(results, repo.IPDetectionResult{
				ServerID:  serverID,
				Source:    in.Source,
				IPVersion: in.IPVersion,
				IP:        in.IP,
				ASN:       in.ASN,
				ASOrg:     in.ASOrg,
				Country:   in.Country,
				City:      in.City,
				IPType:    in.IPType,
				Native:    in.Native,
				Latitude:  in.Latitude,
				Longitude: in.Longitude,
			})
		}
	}
	applied, err := h.repo.CompleteIPDetectionRun(r.Context(), run, results, finishedAt, errMsg, now)
	if err != nil {
		writeErr(w, err)
		return
	}
	state := repo.DetectionStateFailed
	if errMsg == "" {
		state = repo.DetectionStateCompleted
	}
	if !applied {
		latest, err := h.repo.GetDetectionRun(r.Context(), req.RunID)
		if err != nil {
			writeErr(w, err)
			return
		}
		state = latest.State
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{
		"accepted":  applied,
		"run_state": state,
	})
}
