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
type hopReports struct{ reports sync.Map }
type hopReport struct {
	status  *agentclient.HopStatus
	expires time.Time
}

func (h *hopReports) set(id int64, status *agentclient.HopStatus) {
	if status == nil {
		if _, ok := h.reports.LoadAndDelete(id); ok {
			repo.BumpContentEpoch()
		}
		return
	}
	status.Error = truncateUTF8Bytes(status.Error, 512)
	report := hopReport{status: status, expires: time.Now().Add(3 * time.Minute)}
	prev, loaded := h.reports.Swap(id, report)
	if len(status.Rules) > 0 {
		// Cached links must expire with their confirmation, even if this
		// Agent stops sending heartbeats. A newer report supersedes this one.
		time.AfterFunc(time.Until(report.expires), func() {
			if h.reports.CompareAndDelete(id, report) {
				repo.BumpContentEpoch()
			}
		})
	}
	if loaded {
		old := prev.(hopReport)
		if time.Now().Before(old.expires) && old.status.Backend == status.Backend && old.status.IPv4 == status.IPv4 && old.status.IPv6 == status.IPv6 && slices.Equal(old.status.Rules, status.Rules) {
			return
		}
		if len(old.status.Rules) > 0 {
			repo.BumpContentEpoch()
			return
		}
	}
	if len(status.Rules) > 0 {
		repo.BumpContentEpoch()
	}
}

func (h *hopReports) get(id int64) *agentclient.HopStatus {
	raw, ok := h.reports.Load(id)
	if !ok {
		return nil
	}
	report := raw.(hopReport)
	if time.Now().After(report.expires) {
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
