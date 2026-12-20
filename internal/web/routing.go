package web

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"unicode/utf8"

	"vps-node/internal/httpx"
	"vps-node/internal/repo"
	"vps-node/internal/singbox"
	"vps-node/internal/subscription"
)

// routingRuleSetDTO is one traffic-split policy with its bindings. DefaultExit
// and Rules echo the canonical storage forms.
type routingRuleSetDTO struct {
	ID          int64           `json:"id"`
	Name        string          `json:"name"`
	Enabled     bool            `json:"enabled"`
	Position    int64           `json:"position"`
	NodeIDs     []int64         `json:"node_ids"`
	DefaultExit json.RawMessage `json:"default_exit"`
	Rules       json.RawMessage `json:"rules"`
	CreatedAt   string          `json:"created_at"`
	UpdatedAt   string          `json:"updated_at"`
}

func toRoutingRuleSetDTO(rs repo.RuleSetWithNodes) routingRuleSetDTO {
	nodeIDs := rs.NodeIDs
	if nodeIDs == nil {
		nodeIDs = []int64{}
	}
	return routingRuleSetDTO{
		ID:          rs.ID,
		Name:        rs.Name,
		Enabled:     rs.Enabled,
		Position:    rs.Position,
		NodeIDs:     nodeIDs,
		DefaultExit: canonicalDefaultExit(rs.DefaultExit),
		Rules:       canonicalRuleSetRules(rs.Rules),
		CreatedAt:   rfc3339(rs.CreatedAt),
		UpdatedAt:   rfc3339(rs.UpdatedAt),
	}
}

func canonicalDefaultExit(raw string) json.RawMessage {
	direct := json.RawMessage(`{"type":"direct"}`)
	if raw == "" {
		return direct
	}
	var decoded any
	if err := json.Unmarshal([]byte(raw), &decoded); err != nil {
		return direct
	}
	if _, ok := decoded.(map[string]any); !ok {
		return direct
	}
	exit, err := singbox.ParseExitTarget(decoded)
	if err != nil {
		return json.RawMessage(raw)
	}
	if exit.Type == singbox.ExitReject {
		return direct
	}
	canonical, err := json.Marshal(exit)
	if err != nil {
		return json.RawMessage(raw)
	}
	return canonical
}

func canonicalRuleSetRules(raw string) json.RawMessage {
	empty := json.RawMessage("[]")
	if raw == "" {
		return empty
	}
	var decoded any
	if err := json.Unmarshal([]byte(raw), &decoded); err != nil {
		return empty
	}
	if _, ok := decoded.([]any); !ok {
		return empty
	}
	rules, err := singbox.ParseRuleSetRules(decoded)
	if err != nil {
		return json.RawMessage(raw)
	}
	canonical, err := json.Marshal(rules)
	if err != nil {
		return json.RawMessage(raw)
	}
	return canonical
}

func (h *Handler) handleRuleSetList(w http.ResponseWriter, r *http.Request) {
	ruleSets, err := h.repo.ListRuleSetsWithNodes(r.Context())
	if err != nil {
		writeErr(w, err)
		return
	}
	items := make([]routingRuleSetDTO, 0, len(ruleSets))
	for _, rs := range ruleSets {
		items = append(items, toRoutingRuleSetDTO(rs))
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"items": items})
}

func (h *Handler) handleRuleSetGet(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r)
	if err != nil {
		writeErr(w, err)
		return
	}
	rs, err := h.getRuleSetWithNodes(r.Context(), id)
	if err != nil {
		writeErr(w, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, toRoutingRuleSetDTO(rs))
}

type saveRuleSetRequest struct {
	Name        string          `json:"name"`
	Enabled     *bool           `json:"enabled"`
	NodeIDs     *[]int64        `json:"node_ids"`
	DefaultExit json.RawMessage `json:"default_exit"`
	Rules       json.RawMessage `json:"rules"`
}

func (h *Handler) handleRuleSetCreate(w http.ResponseWriter, r *http.Request) {
	var req saveRuleSetRequest
	if err := decodeJSON(w, r, &req); err != nil {
		writeErr(w, err)
		return
	}
	payload, err := h.buildRuleSetPayload(r.Context(), req, true)
	if err != nil {
		writeErr(w, err)
		return
	}
	id, err := h.repo.CreateRuleSetAndBump(r.Context(), *payload)
	if err != nil {
		writeErr(w, h.mapRuleSetErr(err))
		return
	}
	rs, err := h.getRuleSetWithNodes(r.Context(), id)
	if err != nil {
		writeErr(w, err)
		return
	}
	httpx.WriteJSON(w, http.StatusCreated, toRoutingRuleSetDTO(rs))
}

func (h *Handler) handleRuleSetUpdate(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r)
	if err != nil {
		writeErr(w, err)
		return
	}
	var req saveRuleSetRequest
	if err := decodeJSON(w, r, &req); err != nil {
		writeErr(w, err)
		return
	}
	payload, err := h.buildRuleSetPayload(r.Context(), req, false)
	if err != nil {
		writeErr(w, err)
		return
	}
	if err := h.repo.UpdateRuleSetAndBump(r.Context(), id, *payload); err != nil {
		writeErr(w, h.mapRuleSetErr(err))
		return
	}
	rs, err := h.getRuleSetWithNodes(r.Context(), id)
	if err != nil {
		writeErr(w, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, toRoutingRuleSetDTO(rs))
}

func (h *Handler) handleRuleSetDelete(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r)
	if err != nil {
		writeErr(w, err)
		return
	}
	if err := h.repo.DeleteRuleSetAndBump(r.Context(), id); err != nil {
		writeErr(w, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{})
}

// handleRuleSetReorder persists the list order; the first enabled ruleset
// containing a node is that node's effective policy.
func (h *Handler) handleRuleSetReorder(w http.ResponseWriter, r *http.Request) {
	var req struct {
		IDs []int64 `json:"ids"`
	}
	if err := decodeJSON(w, r, &req); err != nil {
		writeErr(w, err)
		return
	}
	if len(req.IDs) == 0 {
		writeErr(w, errValidation("ids must be a non-empty ruleset id list"))
		return
	}
	if err := h.repo.ReorderRuleSetsAndBump(r.Context(), req.IDs); err != nil {
		writeErr(w, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{})
}

func (h *Handler) getRuleSetWithNodes(ctx context.Context, id int64) (repo.RuleSetWithNodes, error) {
	rs, err := h.repo.GetRuleSet(ctx, id)
	if err != nil {
		return repo.RuleSetWithNodes{}, err
	}
	nodeIDs, err := h.repo.ListRuleSetNodeIDs(ctx, id)
	if err != nil {
		return repo.RuleSetWithNodes{}, err
	}
	return repo.RuleSetWithNodes{RuleSet: rs, NodeIDs: nodeIDs}, nil
}

// buildRuleSetPayload validates the save request into the canonical storage
// form: strict exit/rule parsing, exit target existence and status, binding
// existence. Positions are managed by the reorder endpoint, not saves.
func (h *Handler) buildRuleSetPayload(ctx context.Context, req saveRuleSetRequest, creating bool) (*repo.NewRuleSet, error) {
	name := req.Name
	if name == "" || utf8.RuneCountInString(name) > 128 {
		return nil, errValidation("name must be 1-128 characters")
	}
	enabled := creating
	if req.Enabled != nil {
		enabled = *req.Enabled
	}

	var defaultExitRaw any
	if len(req.DefaultExit) == 0 {
		return nil, errValidation("default_exit is required")
	}
	if err := json.Unmarshal(req.DefaultExit, &defaultExitRaw); err != nil {
		return nil, errValidation("default_exit must be a JSON object")
	}
	defaultExit, err := singbox.ParseExitTarget(defaultExitRaw)
	if err != nil {
		return nil, errValidation(err.Error())
	}
	if defaultExit.Type == singbox.ExitReject {
		return nil, errValidation(`default_exit must not be "reject"`)
	}
	customEntries := make(map[int64]map[string]customExitReference)
	canonicalDefaultExit, err := h.validateRuleSetExitTarget(ctx, defaultExit, customEntries)
	if err != nil {
		return nil, err
	}
	defaultExit = canonicalDefaultExit

	var rulesRaw any = nil
	if len(req.Rules) > 0 && string(req.Rules) != "null" {
		if err := json.Unmarshal(req.Rules, &rulesRaw); err != nil {
			return nil, errValidation("rules must be a JSON array")
		}
	}
	rules, err := singbox.ParseRuleSetRules(rulesRaw)
	if err != nil {
		return nil, errValidation(err.Error())
	}
	for i, rule := range rules {
		exit, err := h.validateRuleSetExitTarget(ctx, rule.Exit, customEntries)
		if err != nil {
			return nil, err
		}
		rules[i].Exit = exit
	}

	nodeIDs := []int64{}
	if req.NodeIDs != nil {
		nodeIDs = *req.NodeIDs
	}
	if len(nodeIDs) > 200 {
		return nil, errValidation("node_ids accepts at most 200 nodes")
	}
	for _, nodeID := range nodeIDs {
		if nodeID < 1 {
			return nil, errValidation("node_ids entries must be positive node ids")
		}
		if _, err := h.repo.GetNode(ctx, nodeID); err != nil {
			if errors.Is(err, repo.ErrNotFound) {
				return nil, errValidation("node_ids references a node that does not exist")
			}
			return nil, err
		}
	}

	defaultExitJSON, err := json.Marshal(defaultExit)
	if err != nil {
		return nil, err
	}
	rulesJSON, err := json.Marshal(rules)
	if err != nil {
		return nil, err
	}
	return &repo.NewRuleSet{
		Name:        name,
		Enabled:     enabled,
		DefaultExit: string(defaultExitJSON),
		Rules:       string(rulesJSON),
		NodeIDs:     nodeIDs,
	}, nil
}

type customExitReference struct {
	key       string
	supported bool
}

// validateRuleSetExitTarget checks managed/custom exit references: the target
// must exist and be active. Warp/direct carry no reference. Existence is
// validated here so typos surface at save time; a target disabled later only
// degrades its rules at render time (no forced re-validation).
func (h *Handler) validateRuleSetExitTarget(ctx context.Context, target singbox.ExitTarget, customEntries map[int64]map[string]customExitReference) (singbox.ExitTarget, error) {
	switch target.Type {
	case singbox.ExitManaged:
		if _, err := h.getNodeActive(ctx, target.NodeID); err != nil {
			if errors.Is(err, repo.ErrNotFound) {
				return target, errValidation("exit references a missing or disabled node")
			}
			return target, err
		}
	case singbox.ExitCustom:
		entries, loaded := customEntries[target.CustomNodeID]
		if !loaded {
			cn, err := h.repo.GetCustomNode(ctx, target.CustomNodeID)
			if errors.Is(err, repo.ErrNotFound) {
				return target, errValidation("exit references a custom node that does not exist")
			}
			if err != nil {
				return target, err
			}
			if cn.Status != repo.CustomNodeStatusActive {
				return target, errValidation("exit references a disabled custom node")
			}
			links, proxies, err := h.customNodeSourceContent(cn)
			if err != nil {
				return target, err
			}
			summaries, _ := subscription.SummarizeEntries(h.identityKey, links, proxies)
			entries = make(map[string]customExitReference, len(summaries))
			for _, entry := range summaries {
				entries[entry.Key] = customExitReference{key: entry.Key, supported: entry.ChainSupported}
				if entry.PreviousKey != "" {
					entries[entry.PreviousKey] = customExitReference{key: entry.Key, supported: entry.ChainSupported}
				}
				if entry.AmbiguousKey != "" {
					entries[entry.AmbiguousKey] = customExitReference{}
				}
			}
			customEntries[cn.ID] = entries
		}
		// Missing cached entries may reappear on refresh. A known line that
		// cannot be converted must never be offered or saved as an exit.
		if entry, found := entries[target.EntryKey]; found && !entry.supported {
			return target, errValidation("custom entry cannot be used as a routing exit")
		}
		if entry, found := entries[target.EntryKey]; found && entry.key != "" {
			target.EntryKey = entry.key
		}
	}
	return target, nil
}

func (h *Handler) mapRuleSetErr(err error) error {
	if errors.Is(err, repo.ErrChainCycle) {
		return errValidation("routing rules would form a cycle: an exit target routes traffic back into this ruleset")
	}
	if errors.Is(err, repo.ErrInvalidRuleSetPayload) {
		return errValidation("invalid ruleset payload")
	}
	return err
}
