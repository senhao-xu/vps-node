package agentruntime

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"time"

	"vps-node/internal/agentclient"
)

type hopManager struct {
	desired       *agentclient.HopConfig
	status        *agentclient.HopStatus
	validationErr error
	nextCheck     time.Time
	emptySettled  bool
	sync          func(context.Context, int64, agentclient.HopConfig) agentclient.HopStatus
}

// Match the target against the actual HY2 inbounds before programming NAT.
// Invalid rules are filtered out so one malformed range cannot poison valid
// entries that follow it.
func validateHops(raw json.RawMessage, rules []agentclient.HopRule) ([]agentclient.HopRule, error) {
	if len(rules) == 0 {
		return rules, nil
	}
	var config struct {
		Inbounds []struct {
			Type string `json:"type"`
			Tag  string `json:"tag"`
			Port int    `json:"listen_port"`
		} `json:"inbounds"`
	}
	if err := json.Unmarshal(raw, &config); err != nil {
		return nil, err
	}
	targets := make(map[string]int)
	used := make([]bool, 65536)
	var active []agentclient.HopRule
	var errs []error
	for _, in := range config.Inbounds {
		if in.Port > 0 && in.Port <= 65535 {
			used[in.Port] = true
		}
		if in.Type == "hysteria2" {
			targets[in.Tag] = in.Port
		}
	}
	for _, r := range rules {
		if !validHopRule(r, targets) {
			errs = append(errs, fmt.Errorf("节点 %d 的 HY2 转发范围或监听端口无效", r.NodeID))
			continue
		}
		if conflict := rangeConflict(r, used); conflict > 0 {
			errs = append(errs, fmt.Errorf("节点 %d 的跳跃范围与端口 %d 冲突", r.NodeID, conflict))
			continue
		}
		active = append(active, r)
		for port := r.Start; port <= r.End; port++ {
			used[port] = true
		}
	}
	return active, errors.Join(errs...)
}

func validHopRule(r agentclient.HopRule, targets map[string]int) bool {
	return r.NodeID > 0 && r.Start >= 1 && r.End <= 65535 && r.End >= r.Start && r.Port >= 1 && r.Port <= 65535 && targets[fmt.Sprintf("hysteria2-%d", r.NodeID)] == r.Port
}

func rangeConflict(r agentclient.HopRule, used []bool) int {
	for port := r.Start; port <= r.End; port++ {
		if used[port] {
			return port
		}
	}
	return 0
}

func (l *Loop) applyHops(ctx context.Context, resp *agentclient.ConfigResponse) {
	cfg := resp.Hopping
	if cfg == nil && l.hops.desired == nil {
		return
	}
	if cfg == nil {
		cfg = &agentclient.HopConfig{Backend: "manual"}
	}
	rules, err := validateHops(resp.Config.Singbox, cfg.Rules)
	l.hops.desired = &agentclient.HopConfig{Backend: cfg.Backend, Rules: rules}
	l.hops.validationErr = err
	l.hops.emptySettled = false
	l.refreshHops(ctx, true)
}

func (l *Loop) refreshHops(ctx context.Context, force bool) {
	h := &l.hops
	if h.desired == nil || (!force && (h.emptySettled || l.nowTime().Before(h.nextCheck))) {
		return
	}
	h.nextCheck = l.nowTime().Add(time.Minute)
	status := h.sync(ctx, l.cfg.ServerID, *h.desired)
	if h.validationErr != nil {
		if status.Error != "" {
			status.Error += "\n"
		}
		status.Error += h.validationErr.Error()
	}
	h.emptySettled = len(h.desired.Rules) == 0 && h.validationErr == nil && status.Error == ""
	l.reportHops(status)
}

func (l *Loop) reportHops(status agentclient.HopStatus) {
	status.Error = truncate(status.Error, 512)
	l.mu.Lock()
	changed := !reflect.DeepEqual(l.hops.status, &status)
	l.hops.status = &status
	nudge := l.nudgeHeartbeat
	l.mu.Unlock()
	if changed {
		if status.Error != "" {
			l.logger.Warn("HY2 forwarding", "backend", status.Backend, "error", status.Error)
		}
		if nudge != nil {
			nudge()
		}
	}
}

func (l *Loop) stopHops() {
	if l.hops.desired != nil {
		l.clearHops(true)
	}
}

// A rejected first poll must also retire rules left by the previous process.
// Subsequent polls retry failed cleanup on the regular refresh interval.
func (l *Loop) clearHops(force bool) {
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	l.hops.desired = &agentclient.HopConfig{Backend: "manual"}
	l.hops.validationErr = nil
	l.refreshHops(ctx, force)
}
