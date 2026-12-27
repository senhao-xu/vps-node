package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"

	"vps-node/internal/adminauth"
	"vps-node/internal/config"
	"vps-node/internal/db"
	"vps-node/internal/httpx"
	"vps-node/internal/janitor"
	"vps-node/internal/logx"
	"vps-node/internal/repo"
	"vps-node/internal/web"
	"vps-node/internal/webui"
)

// panelVersion is overridden at build time via
// -ldflags "-X main.panelVersion=<version>" (Makefile / Dockerfile.panel);
// the APP_VERSION env var is a fallback for builds without injection, and
// "dev" only applies to bare `go build` with neither.
var panelVersion = "dev"

// panelAgentDigest is the digest of the Agent code (deploy/agent-digest.sh)
// this panel build was made from, injected the same way; empty when the build
// did not provide one.
var panelAgentDigest = ""

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, "panel:", err)
		os.Exit(1)
	}
}

func run() error {
	configPath := flag.String("config", "panel.yaml", "path to panel config file")
	showVersion := flag.Bool("version", false, "print panel version and exit")
	flag.Parse()

	if panelVersion == "dev" {
		if v := os.Getenv("APP_VERSION"); v != "" {
			panelVersion = v
		}
	}
	if *showVersion {
		fmt.Println("panel " + panelVersion)
		return nil
	}

	if _, err := os.Stat(*configPath); err != nil {
		if flagPassed("config") {
			return fmt.Errorf("config file %q not found", *configPath)
		}
		*configPath = ""
	}

	cfg, err := config.LoadPanel(*configPath)
	if err != nil {
		return err
	}

	logger, err := logx.New(cfg.LogLevel)
	if err != nil {
		return err
	}

	if err := ensureDBDir(cfg.DBPath); err != nil {
		return fmt.Errorf("create db dir: %w", err)
	}

	database, err := db.Open(cfg.DBPath)
	if err != nil {
		return err
	}
	defer database.Close()

	if err := database.Migrate(context.Background()); err != nil {
		return err
	}
	if err := hardenDBPermissions(cfg.DBPath); err != nil {
		return fmt.Errorf("harden db permissions: %w", err)
	}

	store := repo.New(database.DB)

	if err := cfg.ResolveAppKey(context.Background(),
		func(ctx context.Context) (string, error) {
			value, err := store.GetSetting(ctx, config.AppKeySettingKey)
			if errors.Is(err, repo.ErrNotFound) {
				return "", nil
			}
			return value, err
		},
		func(ctx context.Context, value string) error {
			return store.SetSetting(ctx, config.AppKeySettingKey, value)
		},
	); err != nil {
		return err
	}
	logger.Info("app key resolved", "source", cfg.AppKeySource())

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	sessions := adminauth.NewSessions(database.DB, 24*time.Hour, cfg.SecureCookie)
	limiter := adminauth.NewLimiter(5, 15*time.Minute, 15*time.Minute)

	handler, err := web.New(web.Options{
		DB:             database.DB,
		Repo:           store,
		Sessions:       sessions,
		Limiter:        limiter,
		AppKey:         cfg.AppKey(),
		BackupDir:      filepath.Join(filepath.Dir(cfg.DBPath), "backups"),
		Logger:         logger,
		AdminUsername:  cfg.Admin.Username,
		AdminPassword:  cfg.Admin.Password,
		PanelVersion:   panelVersion,
		AgentDigest:    panelAgentDigest,
		TrustedProxies: cfg.TrustedProxies,
		ShutdownCtx:    ctx,
	})
	if err != nil {
		return err
	}

	mux := http.NewServeMux()
	mux.Handle("/", handler)

	root := webui.Wrap(mux, logger)
	srv := httpx.NewServer(httpx.ServerOptions{Addr: cfg.Listen, Handler: root, Logger: logger})

	sweeper := janitor.New(store, cfg.Retention.SweepInterval, logger).
		WithCaps(cfg.Retention.MaxTrafficRecords).
		WithVisitCap(cfg.Retention.MaxVisitRecords)

	refresher := janitor.NewCustomNodeRefresher(store, cfg.AppKey(), time.Minute, logger)

	resetter := janitor.NewTrafficResetter(store, time.Minute, logger)

	var workers sync.WaitGroup
	workers.Add(5)
	go func() {
		defer workers.Done()
		web.RunNodeHealth(ctx, store, cfg.AppKey(), logger)
	}()
	go func() {
		defer workers.Done()
		web.RunOfflineNotifications(ctx, store, cfg.AppKey(), logger)
	}()
	go func() {
		defer workers.Done()
		sweeper.Run(ctx)
	}()
	go func() {
		defer workers.Done()
		refresher.Run(ctx)
	}()
	go func() {
		defer workers.Done()
		resetter.Run(ctx)
	}()

	// Waits for the background workers to observe cancellation so the database
	// is never closed underneath an in-flight transaction.
	waitForWorkers := func() {
		stop()
		workers.Wait()
	}

	errCh := make(chan error, 1)
	go func() {
		errCh <- srv.ListenAndServe()
	}()

	logger.Info("panel started", "addr", cfg.Listen, "db", cfg.DBPath,
		"retention_aggregate_days", cfg.Retention.AggregateDays, "agent_digest", panelAgentDigest)

	select {
	case err := <-errCh:
		if !errors.Is(err, http.ErrServerClosed) {
			waitForWorkers()
			return err
		}
	case <-ctx.Done():
	}

	shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := srv.Shutdown(shutdownCtx); err != nil {
		waitForWorkers()
		return fmt.Errorf("shutdown: %w", err)
	}
	waitForWorkers()
	logger.Info("panel stopped")
	return nil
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

func isMemoryDBPath(dbPath string) bool {
	return dbPath == ":memory:" || strings.HasPrefix(dbPath, "file::memory:")
}

func ensureDBDir(dbPath string) error {
	if isMemoryDBPath(dbPath) {
		return nil
	}
	return os.MkdirAll(filepath.Dir(dbPath), 0o700)
}

func hardenDBPermissions(dbPath string) error {
	if isMemoryDBPath(dbPath) {
		return nil
	}
	for _, path := range []string{dbPath, dbPath + "-wal", dbPath + "-shm"} {
		if err := os.Chmod(path, 0o600); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	return nil
}
