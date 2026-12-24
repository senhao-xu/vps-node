package web

import (
	"encoding/json"
	"slices"
	"sync"
	"time"

	"vps-node/internal/agentclient"
	"vps-node/internal/repo"
	"vps-node/internal/singbox"
)

func managedHop(id int64, port int, settings map[string]any) (agentclient.HopRule, bool) {
	mode := singbox.SettingString(settings, "hop_mode")
	interval, ok := repo.ParseHopRange(singbox.SettingString(settings, "hop_interval"))
	return agentclient.HopRule{NodeID: id, Port: port, Start: interval.Start, End: interval.End}, ok && (mode == "auto" || mode == "custom")
}

func serverHopRules(nodes []repo.Node, backend string) []agentclient.HopRule {
	if backend == "manual" {
		return nil
	}
	var rules []agentclient.HopRule
	for _, node := range nodes {
		if node.Protocol != repo.ProtocolHysteria2 || node.Status != repo.NodeStatusActive {
			continue
		}
		var settings map[string]any
		if json.Unmarshal([]byte(node.ProtocolSettings), &settings) != nil {
			continue
		}
		if rule, ok := managedHop(node.ID, node.Port, settings); ok {
			rules = append(rules, rule)
		}
	}
	return rules
}

// A heartbeat confirms specific redirects. A change to users or unrelated
// nodes must not invalidate a working range on this server.
const maxReportedHopRules = 128

var validReportedHopBackends = map[string]bool{
	"":                true,
	"auto":            true,
	"manual":          true,
	"nftables":        true,
	"iptables":        true,
	"iptables-nft":    true,
	"iptables-legacy": true,
}

type hopReports struct {
	mu      sync.Mutex
	reports map[int64]*hopReport
}

type hopReport struct {
	status  *agentclient.HopStatus
	expires time.Time
	timer   *time.Timer
}

func (h *hopReports) clear() {
	h.mu.Lock()
	for id, r := range h.reports {
		if r.timer != nil {
			r.timer.Stop()
		}
		delete(h.reports, id)
	}
	h.mu.Unlock()
}

func (h *hopReports) set(id int64, status *agentclient.HopStatus) {
	bump := false
	h.mu.Lock()
	if status == nil {
		if prev, ok := h.reports[id]; ok {
			if prev.timer != nil {
				prev.timer.Stop()
			}
			delete(h.reports, id)
			bump = true
		}
		h.mu.Unlock()
		if bump {
			repo.BumpContentEpoch()
		}
		return
	}
	sanitized := *status
	if !validReportedHopBackends[sanitized.Backend] {
		sanitized.Backend = ""
	}
	sanitized.Error = truncateUTF8Bytes(sanitized.Error, 512)
	if len(sanitized.Rules) > maxReportedHopRules {
		sanitized.Rules = slices.Clone(sanitized.Rules[:maxReportedHopRules])
	} else if len(sanitized.Rules) > 0 {
		sanitized.Rules = slices.Clone(sanitized.Rules)
	}
	now := time.Now()
	report := &hopReport{status: &sanitized, expires: now.Add(3 * time.Minute)}
	if h.reports == nil {
		h.reports = make(map[int64]*hopReport)
	}
	prev, loaded := h.reports[id]
	if loaded && prev.timer != nil {
		prev.timer.Stop()
	}
	h.reports[id] = report
	if len(sanitized.Rules) > 0 {
		// Cached links must expire with their confirmation, even if this
		// Agent stops sending heartbeats. A newer report supersedes this one.
		report.timer = time.AfterFunc(time.Until(report.expires), func() {
			expired := false
			h.mu.Lock()
			if h.reports[id] == report {
				delete(h.reports, id)
				expired = true
			}
			h.mu.Unlock()
			if expired {
				repo.BumpContentEpoch()
			}
		})
	}
	if loaded {
		unchanged := now.Before(prev.expires) &&
			prev.status.Backend == sanitized.Backend &&
			prev.status.IPv4 == sanitized.IPv4 &&
			prev.status.IPv6 == sanitized.IPv6 &&
			slices.Equal(prev.status.Rules, sanitized.Rules)
		if !unchanged && (len(prev.status.Rules) > 0 || len(sanitized.Rules) > 0) {
			bump = true
		}
	} else if len(sanitized.Rules) > 0 {
		bump = true
	}
	h.mu.Unlock()
	if bump {
		repo.BumpContentEpoch()
	}
}

func (h *hopReports) get(id int64) *agentclient.HopStatus {
	h.mu.Lock()
	report, ok := h.reports[id]
	h.mu.Unlock()
	if !ok || time.Now().After(report.expires) {
		return nil
	}
	return report.status
}

func (h *hopReports) ready(serverID int64, backend string, rule agentclient.HopRule) (ipv4, ipv6 bool) {
	s := h.get(serverID)
	if s == nil || !slices.Contains(s.Rules, rule) {
		return false, false
	}
	switch s.Backend {
	case "iptables-nft", "iptables-legacy", "iptables":
		if backend == "nftables" {
			return false, false
		}
	case "nftables":
		if backend == "iptables" {
			return false, false
		}
	default:
		return false, false
	}
	return s.IPv4, s.IPv6
}
