package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"syscall"

	"vps-node/internal/agentclient"
	"vps-node/internal/agentruntime"
	"vps-node/internal/agentupdate"
	"vps-node/internal/config"
	kernelsingbox "vps-node/internal/kernel/singbox"
	"vps-node/internal/logx"
)

// agentVersion is overridden at build time via
// -ldflags "-X main.agentVersion=<version>" (Makefile / Dockerfile.agent);
// the fallback only applies to bare `go build` without injection.
var agentVersion = "0.1.0"

// agentDigest identifies the Agent code (deploy/agent-digest.sh) and is
// overridden the same way. Empty means the build did not provide one, in
// which case the panel falls back to comparing build versions.
var agentDigest = ""

func main() {
	if agentupdate.RunWatchdog() {
		return
	}
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, "agent:", err)
		os.Exit(1)
	}
}

func run() error {
	configPath := flag.String("config", "agent.yaml", "path to agent config file")
	showVersion := flag.Bool("version", false, "print agent version and exit")
	flag.Parse()

	if *showVersion {
		fmt.Println("panel-agent " + agentVersion)
		return nil
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	updates, err := agentupdate.Boot(agentVersion, stop)
	if err != nil {
		return err
	}

	if _, err := os.Stat(*configPath); err != nil {
		if flagPassed("config") {
			return fmt.Errorf("config file %q not found", *configPath)
		}
		*configPath = ""
	}

	cfg, err := config.LoadAgent(*configPath)
	if err != nil {
		return err
	}

	logger, err := logx.New(cfg.LogLevel)
	if err != nil {
		return err
	}

	client, err := agentclient.New(cfg.PanelURL)
	if err != nil {
		return err
	}

	kernel := kernelsingbox.NewRuntime()

	detections := agentruntime.NewDetectorRegistry()
	detections.Register(agentruntime.NewIPDetector())
	detections.Register(agentruntime.NewUnlockDetector())
	detections.Register(agentruntime.NewBackRouteDetector())
	detections.Register(agentruntime.NewSNIDetector())
	detections.Register(agentruntime.NewWarpDetector(kernel))

	logger.Info("agent starting",
		"panel_url", cfg.PanelURL,
		"agent_digest", agentDigest,
		"heartbeat_interval", cfg.HeartbeatInterval.String(),
		"sync_interval", cfg.SyncInterval.String(),
		"traffic_interval", cfg.TrafficInterval.String(),
		"collection", map[string]bool{
			"traffic": cfg.Collection.Traffic,
			"visits":  cfg.Collection.Visits,
		})

	loop := agentruntime.NewLoop(agentruntime.LoopOptions{
		Config:     cfg,
		Client:     client,
		Kernel:     kernel,
		Metrics:    agentruntime.NewMetricsCollector(),
		Logger:     logger,
		Version:    agentVersion,
		Digest:     agentDigest,
		Updates:    updates,
		PublicIP:   agentruntime.NewPublicIPProvider(cfg.PublicIP, cfg.PublicIPv6, cfg.PublicIPURL, cfg.PublicIPv6URL),
		Detections: detections,
	})
	runErr := loop.Run(ctx)
	if stopErr := kernel.Stop(); stopErr != nil {
		logger.Warn("stopping embedded sing-box failed", "error", stopErr)
	}
	if runErr != nil {
		return runErr
	}
	return updates.ReexecIfPending()
}

func flagPassed(name string) bool {
	found := false
	flag.Visit(func(f *flag.Flag) {
		if f.Name == name {
			found = true
		}
	})
	return found
}
