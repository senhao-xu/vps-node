package web

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"time"

	"vps-node/internal/httpx"
	"vps-node/internal/repo"
)

const detectionRunsLimit = 10

const sniMaxHostLimit = 32

func (h *Handler) handleServerDetectionRun(w http.ResponseWriter, r *http.Request) {
	serverID, err := pathID(r)
	if err != nil {
		writeErr(w, err)
		return
	}
	typ := r.PathValue("type")
	if typ != repo.DetectionTypeIP && typ != repo.DetectionTypeUnlock && typ != repo.DetectionTypeBackRoute && typ != repo.DetectionTypeSNI {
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
	case repo.DetectionTypeSNI:
		hosts, err := decodeSNIRunParams(w, r)
		if err != nil {
			writeErr(w, err)
			return
		}
		if hosts == nil {
			if hosts, err = h.defaultSNIHosts(r.Context(), serverID); err != nil {
				writeErr(w, err)
				return
			}
		}
		buf, err := json.Marshal(map[string][]string{"hosts": hosts})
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

// decodeSNIRunParams returns nil (no override) when the request carries no
// hosts, letting the panel fall back to the region-keyed candidate pool.
func decodeSNIRunParams(w http.ResponseWriter, r *http.Request) ([]string, error) {
	if r.ContentLength == 0 {
		return nil, nil
	}
	var req struct {
		Params struct {
			Hosts []string `json:"hosts"`
		} `json:"params"`
	}
	if err := decodeJSON(w, r, &req); err != nil {
		return nil, err
	}
	if len(req.Params.Hosts) == 0 {
		return nil, nil
	}
	return validateSNIHosts(req.Params.Hosts)
}

func validateSNIHosts(hosts []string) ([]string, error) {
	if len(hosts) > sniMaxHostLimit {
		return nil, errValidation(fmt.Sprintf("at most %d sni hosts per run", sniMaxHostLimit))
	}
	cleaned := make([]string, 0, len(hosts))
	seen := make(map[string]bool, len(hosts))
	for _, host := range hosts {
		host = strings.ToLower(strings.TrimSuffix(strings.TrimSpace(host), "."))
		if host == "" {
			continue
		}
		if !isValidSNIHost(host) {
			return nil, errValidation("invalid sni host: " + host)
		}
		if seen[host] {
			continue
		}
		seen[host] = true
		cleaned = append(cleaned, host)
	}
	if len(cleaned) == 0 {
		return nil, errValidation("sni hosts must not be empty")
	}
	return cleaned, nil
}

// defaultSNIHosts picks the region-keyed candidate pool using the most recent
// IP detection snapshot; servers without a country fall back to the global pool.
func (h *Handler) defaultSNIHosts(ctx context.Context, serverID int64) ([]string, error) {
	ipResults, err := h.repo.ListIPDetectionResults(ctx, serverID)
	if err != nil {
		return nil, err
	}
	country := ""
	for _, res := range ipResults {
		if res.Country != "" {
			country = strings.ToUpper(res.Country)
			break
		}
	}
	candidates := sniCandidatesForCountry(country)
	hosts := make([]string, 0, len(candidates))
	for _, c := range candidates {
		hosts = append(hosts, c.Host)
	}
	return hosts, nil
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
	sniResults, err := h.repo.ListSNIDetectionResults(ctx, serverID)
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
	sniDTOs := make([]sniDetectionDTO, 0, len(sniResults))
	for _, res := range sniResults {
		sniDTOs = append(sniDTOs, toSNIDetectionDTO(res))
	}
	httpx.WriteJSON(w, http.StatusOK, detectionsDTO{
		Epoch:     epoch,
		Runs:      runDTOs,
		IP:        ipDTOs,
		Unlock:    unlockDTOs,
		BackRoute: backRouteDTOs,
		SNI:       sniDTOs,
	})
}
