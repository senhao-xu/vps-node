//go:build !linux

package agentruntime

import (
	"context"

	"vps-node/internal/agentclient"
)

func syncHops(_ context.Context, _ int64, cfg agentclient.HopConfig) agentclient.HopStatus {
	status := agentclient.HopStatus{Backend: cfg.Backend}
	if cfg.Backend != "manual" && len(cfg.Rules) > 0 {
		status.Error = "HY2 自动端口转发需要 Linux"
	}
	return status
}
