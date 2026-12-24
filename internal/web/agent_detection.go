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
	repo.DetectionTypeSNI:       true,
	repo.DetectionTypeWarp:      true,
}

var ipDetectionSources = map[string]bool{
	"ip.net.coffee":  true,
	"ip-api.com":     true,
	"ippure.com":     true,
	"ip2location.io": true,
}

var unlockStatuses = map[string]bool{
	"true":    true,
	"false":   true,
	"reject":  true,
	"unknown": true,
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
		if run.Type == repo.DetectionTypeWarp {
			params, err := h.buildWarpProbeOfferParams(r.Context(), serverID, run.ParamsJSON)
			if err != nil {
				writeErr(w, err)
				return
			}
			offer.Params = params
		} else if raw := strings.TrimSpace(run.ParamsJSON); raw != "" {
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

type agentUnlockResultItem struct {
	Platform string `json:"platform"`
	Status   string `json:"status"`
	Region   string `json:"region"`
}

var backRouteCities = map[string]bool{
	"shanghai":  true,
	"beijing":   true,
	"guangzhou": true,
}

type agentBackRouteResultItem struct {
	City    string `json:"city"`
	Telecom string `json:"telecom"`
	Unicom  string `json:"unicom"`
	Mobile  string `json:"mobile"`
}

func decodeIPResultItems(raw []json.RawMessage) ([]repo.IPDetectionResult, error) {
	results := make([]repo.IPDetectionResult, 0, len(raw))
	for _, item := range raw {
		var in agentIPResultItem
		if err := json.Unmarshal(item, &in); err != nil {
			return nil, errValidation("invalid ip result item")
		}
		if !ipDetectionSources[in.Source] {
			return nil, errValidation("invalid ip result source")
		}
		if in.IPVersion != "" && in.IPVersion != "v4" && in.IPVersion != "v6" {
			return nil, errValidation("invalid ip result ip_version")
		}
		if len(in.IP) > 64 || len(in.ASN) > 64 || len(in.ASOrg) > 64 {
			return nil, errValidation("invalid ip result item")
		}
		if len(in.Country) > 32 || len(in.City) > 32 || len(in.IPType) > 32 || len(in.Native) > 32 {
			return nil, errValidation("invalid ip result item")
		}
		results = append(results, repo.IPDetectionResult{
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
	return results, nil
}

func decodeUnlockResultItems(raw []json.RawMessage) ([]repo.UnlockResult, error) {
	results := make([]repo.UnlockResult, 0, len(raw))
	for _, item := range raw {
		var in agentUnlockResultItem
		if err := json.Unmarshal(item, &in); err != nil {
			return nil, errValidation("invalid unlock result item")
		}
		if in.Platform == "" || len(in.Platform) > 64 {
			return nil, errValidation("invalid unlock platform")
		}
		if !unlockStatuses[in.Status] {
			return nil, errValidation("invalid unlock status")
		}
		if len(in.Region) > 32 {
			return nil, errValidation("invalid unlock region")
		}
		results = append(results, repo.UnlockResult{
			Platform: in.Platform,
			Status:   in.Status,
			Region:   in.Region,
		})
	}
	return results, nil
}

var sniStatuses = map[string]bool{
	"ok":   true,
	"warn": true,
	"fail": true,
}

var sniCDNs = map[string]bool{
	"Direct":     true,
	"CF":         true,
	"Akamai":     true,
	"Fastly":     true,
	"CloudFront": true,
	"EntCDN":     true,
}

type agentSNIResultItem struct {
	Host         string  `json:"host"`
	Status       string  `json:"status"`
	TLSVersion   string  `json:"tls_version"`
	ALPN         string  `json:"alpn"`
	HTTPStatus   int     `json:"http_status"`
	RedirectHost string  `json:"redirect_host"`
	CDN          string  `json:"cdn"`
	Notes        string  `json:"notes"`
	RTTMS        float64 `json:"rtt_ms"`
}

func decodeSNIResultItems(raw []json.RawMessage) ([]repo.SNIResult, error) {
	results := make([]repo.SNIResult, 0, len(raw))
	for _, item := range raw {
		var in agentSNIResultItem
		if err := json.Unmarshal(item, &in); err != nil {
			return nil, errValidation("invalid sni result item")
		}
		if !isValidSNIHost(strings.ToLower(in.Host)) {
			return nil, errValidation("invalid sni host")
		}
		if !sniStatuses[in.Status] {
			return nil, errValidation("invalid sni status")
		}
		if in.CDN != "" && !sniCDNs[in.CDN] {
			return nil, errValidation("invalid sni cdn")
		}
		if in.HTTPStatus < 0 || in.HTTPStatus > 599 || in.RTTMS < 0 || in.RTTMS > 300000 {
			return nil, errValidation("invalid sni probe numbers")
		}
		if len(in.Notes) > 256 || len(in.RedirectHost) > 253 || len(in.TLSVersion) > 32 || len(in.ALPN) > 32 {
			return nil, errValidation("invalid sni result strings")
		}
		results = append(results, repo.SNIResult{
			Host:         strings.ToLower(in.Host),
			Status:       in.Status,
			TLSVersion:   in.TLSVersion,
			ALPN:         in.ALPN,
			HTTPStatus:   in.HTTPStatus,
			RedirectHost: in.RedirectHost,
			CDN:          in.CDN,
			Notes:        in.Notes,
			RTTMS:        in.RTTMS,
		})
	}
	return results, nil
}

type agentWarpResultItem struct {
	AccountID int64   `json:"account_id"`
	Status    string  `json:"status"`
	WarpMode  string  `json:"warp_mode"`
	ExitIP    string  `json:"exit_ip"`
	Loc       string  `json:"loc"`
	Colo      string  `json:"colo"`
	RTTMS     float64 `json:"rtt_ms"`
	Error     string  `json:"error"`
}

func decodeWarpResultItems(raw []json.RawMessage, expectedAccountID int64) ([]repo.WarpProbeResult, error) {
	if len(raw) > 1 {
		return nil, errValidation("warp detection accepts at most one result item")
	}
	if expectedAccountID < 1 {
		return nil, errValidation("invalid warp account_id")
	}
	results := make([]repo.WarpProbeResult, 0, len(raw))
	for _, item := range raw {
		var in agentWarpResultItem
		if err := json.Unmarshal(item, &in); err != nil {
			return nil, errValidation("invalid warp result item")
		}
		if in.AccountID < 1 {
			return nil, errValidation("invalid warp account_id")
		}
		if in.AccountID != expectedAccountID {
			return nil, errValidation("warp result account_id does not match run")
		}
		if in.Status != "ok" && in.Status != "fail" {
			return nil, errValidation("invalid warp probe status")
		}
		switch in.WarpMode {
		case "", "on", "plus", "off":
		default:
			return nil, errValidation("invalid warp_mode")
		}
		if in.RTTMS < 0 || in.RTTMS > 300000 {
			return nil, errValidation("invalid warp probe rtt_ms")
		}
		if len(in.ExitIP) > 64 || len(in.Loc) > 16 || len(in.Colo) > 16 || len(in.Error) > 512 {
			return nil, errValidation("invalid warp probe strings")
		}
		results = append(results, repo.WarpProbeResult{
			AccountID: in.AccountID,
			Status:    in.Status,
			WarpMode:  in.WarpMode,
			ExitIP:    in.ExitIP,
			Loc:       in.Loc,
			Colo:      in.Colo,
			RTTMS:     in.RTTMS,
			Error:     in.Error,
		})
	}
	return results, nil
}

func decodeBackRouteResultItems(raw []json.RawMessage) ([]repo.BackRouteResult, error) {
	results := make([]repo.BackRouteResult, 0, len(raw))
	for _, item := range raw {
		var in agentBackRouteResultItem
		if err := json.Unmarshal(item, &in); err != nil {
			return nil, errValidation("invalid back_route result item")
		}
		if !backRouteCities[in.City] {
			return nil, errValidation("invalid back_route city")
		}
		if len(in.Telecom) > 32 || len(in.Unicom) > 32 || len(in.Mobile) > 32 {
			return nil, errValidation("invalid back_route line value")
		}
		results = append(results, repo.BackRouteResult{
			City:    in.City,
			Telecom: in.Telecom,
			Unicom:  in.Unicom,
			Mobile:  in.Mobile,
		})
	}
	return results, nil
}

func (h *Handler) handleAgentDetectionResults(w http.ResponseWriter, r *http.Request) {
	serverID := agentServerIDFrom(r.Context())
	var req struct {
		RunID      int64             `json:"run_id"`
		Type       string            `json:"type"`
		OK         bool              `json:"ok"`
		Error      string            `json:"error"`
		StartedAt  string            `json:"started_at"`
		FinishedAt string            `json:"finished_at"`
		Results    []json.RawMessage `json:"results"`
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
	// A report whose type disagrees with the run would upsert the wrong
	// snapshot table and prematurely close the run; reject it instead.
	if run.Type != req.Type {
		writeErr(w, errValidation("detection run type mismatch"))
		return
	}
	if run.State == repo.DetectionStateCompleted || run.State == repo.DetectionStateFailed {
		httpx.WriteJSON(w, http.StatusOK, map[string]any{
			"accepted":  false,
			"run_state": run.State,
		})
		return
	}
	errMsg := ""
	if !req.OK {
		errMsg = truncateUTF8Bytes(strings.TrimSpace(req.Error), maxLastApplyErrorBytes)
		if errMsg == "" {
			errMsg = "detection failed"
		}
	}
	var applied bool
	switch req.Type {
	case repo.DetectionTypeIP:
		var results []repo.IPDetectionResult
		if errMsg == "" && len(req.Results) > 0 {
			if results, err = decodeIPResultItems(req.Results); err != nil {
				writeErr(w, err)
				return
			}
		}
		applied, err = h.repo.CompleteIPDetectionRun(r.Context(), run, results, finishedAt, errMsg, now)
	case repo.DetectionTypeUnlock:
		var results []repo.UnlockResult
		if errMsg == "" && len(req.Results) > 0 {
			if results, err = decodeUnlockResultItems(req.Results); err != nil {
				writeErr(w, err)
				return
			}
		}
		applied, err = h.repo.CompleteUnlockDetectionRun(r.Context(), run, results, finishedAt, errMsg, now)
	case repo.DetectionTypeBackRoute:
		var results []repo.BackRouteResult
		if errMsg == "" && len(req.Results) > 0 {
			if results, err = decodeBackRouteResultItems(req.Results); err != nil {
				writeErr(w, err)
				return
			}
		}
		applied, err = h.repo.CompleteBackRouteDetectionRun(r.Context(), run, results, finishedAt, errMsg, now)
	case repo.DetectionTypeSNI:
		var results []repo.SNIResult
		if errMsg == "" && len(req.Results) > 0 {
			if results, err = decodeSNIResultItems(req.Results); err != nil {
				writeErr(w, err)
				return
			}
		}
		applied, err = h.repo.CompleteSNIDetectionRun(r.Context(), run, results, finishedAt, errMsg, now)
	case repo.DetectionTypeWarp:
		expectedAccountID := warpRunAccountID(run.ParamsJSON)
		if len(req.Results) > 1 {
			writeErr(w, errValidation("warp detection accepts at most one result item"))
			return
		}
		var results []repo.WarpProbeResult
		if errMsg == "" && len(req.Results) > 0 {
			if results, err = decodeWarpResultItems(req.Results, expectedAccountID); err != nil {
				writeErr(w, err)
				return
			}
		}
		applied, err = h.repo.CompleteWarpDetectionRun(r.Context(), run, results, expectedAccountID, finishedAt, errMsg, now)
	}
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
