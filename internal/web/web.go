package web

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"strconv"
	"strings"
	"time"

	"vps-node/internal/adminauth"
	"vps-node/internal/agentupdate"
	"vps-node/internal/backup"
	"vps-node/internal/httpx"
	"vps-node/internal/repo"
	"vps-node/internal/subscription"
	"vps-node/internal/warp"
)

const (
	settingPublicStatus            = "local.public_status"
	settingRetentionAggregate      = "retention.aggregate_days"
	settingServerOfflineAfter      = "server.offline_after_seconds"
	settingCollectionVisits        = "collection.visits"
	settingRetentionVisit          = "retention.visit_days"
	settingRetentionVisitAggregate = "retention.visit_aggregate_days"
	settingSubscribeURLs           = "subscribe_urls"
	settingSubscribePath           = "subscribe_path"
	settingSubscribeName           = "subscribe_name"
	settingClashTemplate           = "clash_meta_template"
	settingSingBoxTemplate         = "sing_box_template"
)

var weakPasswords = map[string]bool{
	"admin": true, "password": true, "123456": true, "12345678": true,
	"123456789": true, "root": true, "changeme": true, "change-me": true, "letmein": true, "panel": true,
}

type Options struct {
	DB            *sql.DB
	Repo          *repo.Repo
	Sessions      *adminauth.Sessions
	Limiter       *adminauth.Limiter
	AppKey        []byte
	BackupDir     string
	Logger        *slog.Logger
	AdminUsername string
	AdminPassword string

	// PanelVersion is the panel build version ("dev" when unknown); it is
	// echoed on server DTOs and in agent heartbeat responses so version
	// drift between agent and panel can be detected.
	PanelVersion string
	// AgentDigest is the digest of the Agent code (deploy/agent-digest.sh)
	// this panel build was made from. Agents report their own digest with
	// each heartbeat; an Agent counts as outdated — and as eligible for a
	// signed self-update — only when the two differ. Empty means unknown:
	// Agents are then compared by build version, as before.
	AgentDigest     string
	LoadAgentBundle func(version, arch string) (agentupdate.Manifest, string, error)

	AgentHeartbeatInterval time.Duration
	AgentSyncInterval      time.Duration
	AgentTrafficInterval   time.Duration

	// Now overrides time.Now for subscription cache expiry decisions (tests).
	Now func() time.Time

	// EventsMaxClients caps concurrent /api/events SSE streams (default 8).
	EventsMaxClients int

	// EventsTickInterval overrides the periodic SSE ping/revalidation cadence
	// (default 15s; intended for tests).
	EventsTickInterval time.Duration

	// ShutdownCtx, when canceled, terminates active long-lived SSE streams
	// immediately so graceful server shutdown does not wait for the timeout.
	ShutdownCtx context.Context

	// TrustedProxies is an optional list of reverse-proxy CIDRs or IPs whose
	// X-Forwarded-For / X-Real-IP headers are trusted for clientIP resolution.
	// When empty, clientIP always returns the raw peer address.
	TrustedProxies []string

	// WarpAPIURL overrides the Cloudflare registration API base (tests point
	// it at a fake API); empty means the production URL.
	WarpAPIURL string
}

type Handler struct {
	hopping             hopReports
	db                  *sql.DB
	repo                *repo.Repo
	sessions            *adminauth.Sessions
	limiter             *adminauth.Limiter
	ipLimiter           *adminauth.Limiter
	setupLimiter        *adminauth.Limiter
	passwordLimiter     *adminauth.Limiter
	usageLimiter        *adminauth.Limiter
	usageTrafficLimiter *adminauth.Limiter
	appKey              []byte
	identityKey         []byte
	backups             backupOperations
	logger              *slog.Logger

	// warpAPIURL overrides the Cloudflare registration API base (tests point
	// it at a fake API); empty means the production URL. warpClientFactory
	// overrides the whole client builder; nil means warp.NewClient.
	warpAPIURL        string
	warpClientFactory func(warp.Params) *warp.Client

	agentHeartbeatIntervalSeconds int
	agentSyncIntervalSeconds      int
	agentTrafficIntervalSeconds   int
	panelVersion                  string
	agentDigest                   string

	publicIPRefresh    publicIPRefreshTracker
	configReports      configReports
	live               liveStore
	agentUpdates       *agentUpdates
	subCache           *subscriptionCache
	customFetch        customFetchGroup
	events             *eventsBroker
	eventsTickInterval time.Duration
	shutdownCtx        context.Context
	trustedProxies     []netip.Prefix
}

type ctxKey int

const (
	ctxKeyAdminID ctxKey = iota + 1
	ctxKeySessionHash
	ctxKeyAgentID
	ctxKeyAgentServerID
)

func New(o Options) (http.Handler, error) {
	logger := o.Logger
	if logger == nil {
		logger = slog.Default()
	}
	var ipLimiter, setupLimiter, passwordLimiter, usageLimiter, usageTrafficLimiter *adminauth.Limiter
	if o.Limiter != nil {
		setupLimiter = adminauth.NewLimiter(o.Limiter.Max, o.Limiter.Window, o.Limiter.Lockout)
		passwordLimiter = adminauth.NewLimiter(o.Limiter.Max, o.Limiter.Window, o.Limiter.Lockout)
		ipMax := o.Limiter.Max * 5
		if ipMax < 20 {
			ipMax = 20
		}
		ipLimiter = adminauth.NewLimiter(ipMax, o.Limiter.Window, o.Limiter.Lockout)
		usageLimiter = adminauth.NewLimiter(ipMax, o.Limiter.Window, o.Limiter.Lockout)
		usageTrafficLimiter = adminauth.NewLimiter(60, time.Minute, time.Minute)
	}
	trustedProxies, err := parseTrustedProxies(o.TrustedProxies)
	if err != nil {
		return nil, err
	}
	nowFn := o.Now
	if nowFn == nil {
		nowFn = time.Now
	}
	identityKey, err := backup.LoadIdentity(context.Background(), o.DB, o.AppKey)
	if err != nil {
		return nil, fmt.Errorf("load business identity: %w", err)
	}
	h := &Handler{
		db:                  o.DB,
		repo:                o.Repo,
		sessions:            o.Sessions,
		limiter:             o.Limiter,
		ipLimiter:           ipLimiter,
		setupLimiter:        setupLimiter,
		passwordLimiter:     passwordLimiter,
		usageLimiter:        usageLimiter,
		usageTrafficLimiter: usageTrafficLimiter,
		appKey:              o.AppKey,
		identityKey:         identityKey,
		backups:             newBackupOperations(o.BackupDir),
		logger:              logger,
		warpAPIURL:          o.WarpAPIURL,
		subCache:            newSubscriptionCache(nowFn),
		events:              newEventsBroker(o.EventsMaxClients),
		eventsTickInterval:  o.EventsTickInterval,
		shutdownCtx:         o.ShutdownCtx,
		trustedProxies:      trustedProxies,

		agentHeartbeatIntervalSeconds: intervalSeconds(o.AgentHeartbeatInterval, defaultHeartbeatIntervalSeconds),
		agentSyncIntervalSeconds:      intervalSeconds(o.AgentSyncInterval, defaultSyncIntervalSeconds),
		agentTrafficIntervalSeconds:   intervalSeconds(o.AgentTrafficInterval, defaultTrafficIntervalSeconds),
		panelVersion:                  o.PanelVersion,
		agentDigest:                   o.AgentDigest,
		agentUpdates:                  newAgentUpdates(o),
	}
	if err := h.ensureAdmin(context.Background(), o.AdminUsername, o.AdminPassword); err != nil {
		return nil, err
	}

	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/public/status", h.handlePublicStatus)
	mux.HandleFunc("POST /api/public/usage", h.handlePublicUsage)
	mux.HandleFunc("POST /api/public/usage/traffic", h.handlePublicUsageTraffic)
	mux.HandleFunc("GET /api/setup/status", h.handleSetupStatus)
	mux.Handle("POST /api/setup/initialize", adminauth.SameOrigin(http.HandlerFunc(h.handleInitialize)))
	mux.HandleFunc("GET /install-agent.sh", handleAgentInstaller)
	h.registerAdminRoutes(mux)
	h.registerAgentRoutes(mux)
	root := http.NewServeMux()
	root.Handle("GET /healthz", httpx.Healthz())
	// Registered outside the Maintenance.RLock wrapper so long-running binary
	// downloads and external custom-node fetches only hold the read lock around
	// DB phases, never across network I/O.
	root.HandleFunc("GET /api/agent/update/{taskID}", h.handleAgentUpdateDownload)
	root.HandleFunc("GET /api/custom-nodes/{id}/share", h.requireAdminOutsideMaintenance(h.handleCustomNodeShare))
	root.HandleFunc("POST /api/custom-nodes/{id}/refresh", h.requireAdminOutsideMaintenance(h.handleCustomNodeRefresh))
	h.registerBackupRoutes(root)
	root.HandleFunc("/", func(writer http.ResponseWriter, request *http.Request) {
		// Public subscription endpoints manage Maintenance.RLock around DB
		// phases only so upstream custom-node fetches never block a restore.
		if !strings.HasPrefix(request.URL.Path, "/api/") && request.URL.Path != "/install-agent.sh" {
			h.handlePublicSubscriptionDispatcher(writer, request)
			return
		}
		if !h.repo.Maintenance.TryRLock() {
			writeErr(writer, errUnavailable("panel restore in progress"))
			return
		}
		defer h.repo.Maintenance.RUnlock()
		mux.ServeHTTP(writer, request)
	})
	return root, nil
}

func (h *Handler) handlePublicSubscriptionDispatcher(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		http.NotFound(w, r)
		return
	}
	if !h.repo.Maintenance.TryRLock() {
		writeErr(w, errUnavailable("panel restore in progress"))
		return
	}
	settings, err := h.settingsDTO(r.Context())
	h.repo.Maintenance.RUnlock()
	if err != nil {
		writeErr(w, err)
		return
	}
	parts := strings.Split(strings.Trim(r.URL.Path, "/"), "/")
	if len(parts) != 2 || parts[0] != settings.SubscribePath || parts[1] == "" {
		http.NotFound(w, r)
		return
	}
	h.handlePublicSubscription(w, r, parts[1])
}

func intervalSeconds(d time.Duration, fallback int) int {
	if d <= 0 {
		return fallback
	}
	return int(d / time.Second)
}

func (h *Handler) registerAgentRoutes(mux *http.ServeMux) {
	mux.HandleFunc("POST /api/agent/live", h.requireAgent(h.handleLiveReport))
	mux.HandleFunc("POST /api/agent/heartbeat", h.requireAgent(h.handleAgentHeartbeat))
	mux.HandleFunc("GET /api/agent/config", h.requireAgent(h.handleAgentConfig))
	mux.HandleFunc("POST /api/agent/traffic", h.requireAgent(h.handleAgentTraffic))
	mux.HandleFunc("POST /api/agent/devices", h.requireAgent(h.handleAgentDevices))
	mux.HandleFunc("POST /api/agent/visits", h.requireAgent(h.handleAgentVisits))
	mux.HandleFunc("GET /api/agent/detections/pending", h.requireAgent(h.handleAgentDetectionsPending))
	mux.HandleFunc("POST /api/agent/detection-results", h.requireAgent(h.handleAgentDetectionResults))
}

func (h *Handler) registerAdminRoutes(mux *http.ServeMux) {
	mux.HandleFunc("POST /api/admin/login", adminauth.SameOrigin(http.HandlerFunc(h.handleLogin)).ServeHTTP)
	mux.HandleFunc("POST /api/admin/logout", h.requireAdminNoRenew(h.handleLogout))
	mux.HandleFunc("GET /api/admin/me", h.requireAdmin(h.handleMe))
	mux.HandleFunc("PUT /api/admin/password", h.requireAdminNoRenew(h.handleChangePassword))

	mux.HandleFunc("GET /api/users", h.requireAdmin(h.handleUserList))
	mux.HandleFunc("POST /api/users", h.requireAdmin(h.handleUserCreate))
	mux.HandleFunc("POST /api/users/batch-status", h.requireAdmin(h.handleUsersBatchStatus))
	mux.HandleFunc("POST /api/users/batch-delete", h.requireAdmin(h.handleUsersBatchDelete))
	mux.HandleFunc("POST /api/users/batch-extend", h.requireAdmin(h.handleUsersBatchExtend))
	mux.HandleFunc("POST /api/users/batch-reset-traffic", h.requireAdmin(h.handleUsersBatchResetTraffic))
	mux.HandleFunc("POST /api/users/batch-group", h.requireAdmin(h.handleUsersBatchGroup))
	mux.HandleFunc("GET /api/users/{id}", h.requireAdmin(h.handleUserGet))
	mux.HandleFunc("PUT /api/users/{id}", h.requireAdmin(h.handleUserUpdate))
	mux.HandleFunc("DELETE /api/users/{id}", h.requireAdmin(h.handleUserDelete))
	mux.HandleFunc("POST /api/users/{id}/reset-token", h.requireAdmin(h.handleUserResetToken))
	mux.HandleFunc("POST /api/users/{id}/reset-traffic", h.requireAdmin(h.handleUserResetTraffic))
	mux.HandleFunc("POST /api/users/{id}/expire-now", h.requireAdmin(h.handleUserExpireNow))
	mux.HandleFunc("GET /api/users/{id}/nodes", h.requireAdmin(h.handleUserNodesGet))
	mux.HandleFunc("PUT /api/users/{id}/nodes", h.requireAdmin(h.handleUserNodesPut))
	mux.HandleFunc("GET /api/users/{id}/devices", h.requireAdmin(h.handleUserDevices))
	mux.HandleFunc("GET /api/users/{id}/traffic", h.requireAdmin(h.handleUserTraffic))
	mux.HandleFunc("GET /api/users/{id}/visits", h.requireAdmin(h.handleUserVisits))
	mux.HandleFunc("GET /api/users/{id}/subscription/access", h.requireAdmin(h.handleSubscriptionAccess))
	mux.HandleFunc("POST /api/users/batch-preview", h.requireAdmin(h.handleBatchPreview))
	mux.HandleFunc("POST /api/nodes/batch-preview", h.requireAdmin(h.handleBatchPreview))
	mux.HandleFunc("GET /api/users/{id}/subscription", h.requireAdmin(h.handleSubscriptionGet))
	mux.HandleFunc("POST /api/users/{id}/subscription", h.requireAdmin(h.handleSubscriptionCreate))
	mux.HandleFunc("POST /api/users/{id}/subscription/rotate", h.requireAdmin(h.handleSubscriptionRotate))

	mux.HandleFunc("GET /api/servers", h.requireAdmin(h.handleServerList))
	mux.HandleFunc("PUT /api/servers/order", h.requireAdmin(h.handleServerReorder))
	mux.HandleFunc("POST /api/servers", h.requireAdmin(h.handleServerCreate))
	mux.HandleFunc("POST /api/servers/agent-updates", h.requireAdmin(h.handleAgentUpdateQueue))
	mux.HandleFunc("GET /api/servers/{id}", h.requireAdmin(h.handleServerGet))
	mux.HandleFunc("PUT /api/servers/{id}", h.requireAdmin(h.handleServerUpdate))
	mux.HandleFunc("DELETE /api/servers/{id}", h.requireAdmin(h.handleServerDelete))
	mux.HandleFunc("GET /api/servers/{id}/agent-key", h.requireAdmin(h.handleServerAgentKeyGet))
	mux.HandleFunc("POST /api/servers/{id}/agent-key", h.requireAdmin(h.handleServerAgentKeyGenerate))
	mux.HandleFunc("POST /api/servers/{id}/agent-key/reset", h.requireAdmin(h.handleServerAgentKeyReset))
	mux.HandleFunc("POST /api/servers/{id}/public-ip/refresh", h.requireAdmin(h.handleServerPublicIPRefresh))
	mux.HandleFunc("GET /api/servers/{id}/visits", h.requireAdmin(h.handleServerVisits))
	mux.HandleFunc("GET /api/servers/{id}/traffic", h.requireAdmin(h.handleServerTraffic))
	mux.HandleFunc("GET /api/servers/{id}/detections", h.requireAdmin(h.handleServerDetections))
	mux.HandleFunc("POST /api/servers/{id}/detections/{type}/run", h.requireAdmin(h.handleServerDetectionRun))

	mux.HandleFunc("GET /api/visits", h.requireAdmin(h.handleVisitList))
	mux.HandleFunc("GET /api/visits/top", h.requireAdmin(h.handleVisitTop))

	mux.HandleFunc("GET /api/connections", h.requireAdmin(h.handleConnections))
	mux.HandleFunc("POST /api/connections/close", h.requireAdmin(h.handleCloseConnections))
	mux.HandleFunc("GET /api/servers/{id}/monitor", h.requireAdmin(h.handleMonitor))
	mux.HandleFunc("GET /api/nodes/{id}/traffic", h.requireAdmin(h.handleNodeTraffic))
	mux.HandleFunc("GET /api/nodes/{id}/health", h.requireAdmin(h.handleNodeHealth))
	mux.HandleFunc("PUT /api/nodes/{id}/health", h.requireAdmin(h.handleNodeHealth))
	mux.HandleFunc("POST /api/nodes/{id}/health", h.requireAdmin(h.handleNodeHealth))
	mux.HandleFunc("GET /api/nodes/{id}/speed", h.requireAdmin(h.handleSpeed))
	mux.HandleFunc("POST /api/nodes/{id}/speed", h.requireAdmin(h.handleSpeed))
	mux.HandleFunc("PUT /api/nodes/{id}/speed", h.requireAdmin(h.handleSpeed))
	mux.HandleFunc("GET /api/nodes", h.requireAdmin(h.handleNodeList))
	mux.HandleFunc("POST /api/nodes", h.requireAdmin(h.handleNodeCreate))
	mux.HandleFunc("POST /api/nodes/batch-status", h.requireAdmin(h.handleNodesBatchStatus))
	mux.HandleFunc("POST /api/nodes/batch-rate", h.requireAdmin(h.handleNodesBatchRate))
	mux.HandleFunc("POST /api/nodes/batch-delete", h.requireAdmin(h.handleNodesBatchDelete))
	mux.HandleFunc("POST /api/nodes/reality-keypair", h.requireAdmin(h.handleRealityKeypairGenerate))

	mux.HandleFunc("GET /api/routing-rulesets", h.requireAdmin(h.handleRuleSetList))
	mux.HandleFunc("POST /api/routing-rulesets", h.requireAdmin(h.handleRuleSetCreate))
	mux.HandleFunc("PUT /api/routing-rulesets/order", h.requireAdmin(h.handleRuleSetReorder))
	mux.HandleFunc("GET /api/routing-rulesets/{id}", h.requireAdmin(h.handleRuleSetGet))
	mux.HandleFunc("PUT /api/routing-rulesets/{id}", h.requireAdmin(h.handleRuleSetUpdate))
	mux.HandleFunc("DELETE /api/routing-rulesets/{id}", h.requireAdmin(h.handleRuleSetDelete))

	mux.HandleFunc("GET /api/certificates", h.requireAdmin(h.handleCertificateList))
	mux.HandleFunc("POST /api/certificates", h.requireAdmin(h.handleCertificateCreate))
	mux.HandleFunc("PUT /api/certificates/{id}", h.requireAdmin(h.handleCertificateUpdate))
	mux.HandleFunc("POST /api/certificates/{id}/apply", h.requireAdmin(h.handleCertificateApply))
	mux.HandleFunc("DELETE /api/certificates/{id}", h.requireAdmin(h.handleCertificateDelete))

	mux.HandleFunc("GET /api/warp-accounts", h.requireAdmin(h.handleWarpAccountList))
	mux.HandleFunc("POST /api/warp-accounts", h.requireAdmin(h.handleWarpAccountCreate))
	mux.HandleFunc("POST /api/warp-accounts/register", h.requireAdmin(h.handleWarpAccountRegister))
	mux.HandleFunc("GET /api/warp-settings", h.requireAdmin(h.handleWarpSettingsGet))
	mux.HandleFunc("PUT /api/warp-settings", h.requireAdmin(h.handleWarpSettingsPut))
	mux.HandleFunc("PUT /api/warp-accounts/{id}", h.requireAdmin(h.handleWarpAccountUpdate))
	mux.HandleFunc("POST /api/warp-accounts/{id}/probe", h.requireAdmin(h.handleWarpAccountProbe))
	mux.HandleFunc("DELETE /api/warp-accounts/{id}", h.requireAdmin(h.handleWarpAccountDelete))
	mux.HandleFunc("GET /api/nodes/{id}", h.requireAdmin(h.handleNodeGet))
	mux.HandleFunc("POST /api/nodes/{id}/copy", h.requireAdmin(h.handleNodeCopy))
	mux.HandleFunc("GET /api/nodes/{id}/share", h.requireAdmin(h.handleNodeShare))
	mux.HandleFunc("GET /api/nodes/{id}/users", h.requireAdmin(h.handleNodeUsersGet))
	mux.HandleFunc("PUT /api/nodes/{id}/users", h.requireAdmin(h.handleNodeUsersPut))
	mux.HandleFunc("PUT /api/nodes/{id}", h.requireAdmin(h.handleNodeUpdate))
	mux.HandleFunc("DELETE /api/nodes/{id}", h.requireAdmin(h.handleNodeDelete))

	mux.HandleFunc("GET /api/custom-nodes", h.requireAdmin(h.handleCustomNodeList))
	mux.HandleFunc("POST /api/custom-nodes", h.requireAdmin(h.handleCustomNodeCreate))
	mux.HandleFunc("PUT /api/custom-nodes/{id}", h.requireAdmin(h.handleCustomNodeUpdate))
	mux.HandleFunc("DELETE /api/custom-nodes/{id}", h.requireAdmin(h.handleCustomNodeDelete))
	mux.HandleFunc("GET /api/custom-nodes/{id}/nodes", h.requireAdmin(h.handleCustomNodeNodesGet))
	mux.HandleFunc("PUT /api/custom-nodes/{id}/nodes/{key}", h.requireAdmin(h.handleCustomNodeEntryOverridePut))
	mux.HandleFunc("DELETE /api/custom-nodes/{id}/nodes/{key}", h.requireAdmin(h.handleCustomNodeEntryOverrideDelete))
	mux.HandleFunc("GET /api/custom-nodes/{id}/content", h.requireAdmin(h.handleCustomNodeContentGet))
	mux.HandleFunc("GET /api/users/{id}/custom-nodes", h.requireAdmin(h.handleUserCustomNodesGet))
	mux.HandleFunc("PUT /api/users/{id}/custom-nodes", h.requireAdmin(h.handleUserCustomNodesPut))

	mux.HandleFunc("GET /api/groups", h.requireAdmin(h.handleGroupList))
	mux.HandleFunc("POST /api/groups", h.requireAdmin(h.handleGroupCreate))
	mux.HandleFunc("GET /api/groups/{id}", h.requireAdmin(h.handleGroupGet))
	mux.HandleFunc("PUT /api/groups/{id}", h.requireAdmin(h.handleGroupUpdate))
	mux.HandleFunc("DELETE /api/groups/{id}", h.requireAdmin(h.handleGroupDelete))
	mux.HandleFunc("GET /api/groups/{id}/users", h.requireAdmin(h.handleGroupUsersGet))
	mux.HandleFunc("PUT /api/groups/{id}/users", h.requireAdmin(h.handleGroupUsersPut))
	mux.HandleFunc("GET /api/users/{id}/groups", h.requireAdmin(h.handleUserGroupsGet))
	mux.HandleFunc("PUT /api/users/{id}/groups", h.requireAdmin(h.handleUserGroupsPut))

	mux.HandleFunc("GET /api/dashboard", h.requireAdmin(h.handleDashboard))
	mux.HandleFunc("GET /api/events", h.requireAdmin(h.handleEvents))
	mux.HandleFunc("GET /api/dashboard/traffic", h.requireAdmin(h.handleDashboardTraffic))
	mux.HandleFunc("GET /api/dashboard/user-traffic", h.requireAdmin(h.handleDashboardUserTraffic))
	mux.HandleFunc("GET /api/settings", h.requireAdmin(h.handleSettingsGet))
	mux.HandleFunc("PUT /api/settings", h.requireAdmin(h.handleSettingsPut))
	mux.HandleFunc("POST /api/settings/offline-notification/test", h.requireAdmin(h.handleOfflineTest))
}

func (h *Handler) ensureAdmin(ctx context.Context, username, password string) error {
	state, err := h.repo.SetupState(ctx)
	if err != nil {
		return err
	}
	if !state.Required() {
		if !state.HasAdmin {
			h.logger.Error("setup already completed but no admin exists; restore the database from backup")
		}
		return nil
	}
	if strings.TrimSpace(password) == "" {
		h.logger.Warn("first-run setup is open; restrict network access until you create the administrator at /setup")
		return nil
	}
	if strings.TrimSpace(username) == "" {
		username = "admin"
	}
	if len(password) < 8 || weakPasswords[strings.ToLower(password)] {
		h.logger.Warn("initial admin password is weak or a well-known default; change it immediately")
	}
	hash, err := adminauth.HashPassword(password)
	if err != nil {
		return err
	}
	if _, err := h.repo.CreateInitialAdmin(ctx, username, hash, nil); err != nil {
		if errors.Is(err, repo.ErrConflict) {
			return nil
		}
		return err
	}
	h.logger.Info("created initial admin account", "username", username)
	return nil
}

func (h *Handler) requireAdmin(next http.HandlerFunc) http.HandlerFunc {
	return h.requireAdminAuth(next, true)
}

func (h *Handler) requireAdminNoRenew(next http.HandlerFunc) http.HandlerFunc {
	return h.requireAdminAuth(next, false)
}

// requireAdminOutsideMaintenance validates the admin session under a brief
// Maintenance.TryRLock and releases the lock before invoking next, so handlers
// performing external HTTP fetches never stall backup restores.
func (h *Handler) requireAdminOutsideMaintenance(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !adminauth.SameOriginRequest(r) {
			writeErr(w, errForbidden("cross-site request rejected"))
			return
		}
		cookie, err := r.Cookie(adminauth.CookieName)
		if err != nil || cookie.Value == "" {
			writeErr(w, errUnauthorized("admin session required"))
			return
		}
		if !h.repo.Maintenance.TryRLock() {
			writeErr(w, errUnavailable("panel restore in progress"))
			return
		}
		adminID, err := h.sessions.Resolve(r.Context(), cookie.Value)
		h.repo.Maintenance.RUnlock()
		if err != nil {
			if errors.Is(err, adminauth.ErrInvalidSession) {
				writeErr(w, errUnauthorized("admin session required"))
				return
			}
			writeErr(w, err)
			return
		}
		adminauth.SetSessionCookie(w, cookie.Value, h.cookieSecure(r), h.sessions.TTL)
		ctx := context.WithValue(r.Context(), ctxKeyAdminID, adminID)
		ctx = context.WithValue(ctx, ctxKeySessionHash, adminauth.HashToken(cookie.Value))
		next(w, r.WithContext(ctx))
	}
}

func (h *Handler) requireAdminAuth(next http.HandlerFunc, renewCookie bool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !adminauth.SameOriginRequest(r) {
			writeErr(w, errForbidden("cross-site request rejected"))
			return
		}
		cookie, err := r.Cookie(adminauth.CookieName)
		if err != nil || cookie.Value == "" {
			writeErr(w, errUnauthorized("admin session required"))
			return
		}
		adminID, err := h.sessions.Resolve(r.Context(), cookie.Value)
		if err != nil {
			if errors.Is(err, adminauth.ErrInvalidSession) {
				writeErr(w, errUnauthorized("admin session required"))
				return
			}
			writeErr(w, err)
			return
		}
		if renewCookie {
			adminauth.SetSessionCookie(w, cookie.Value, h.cookieSecure(r), h.sessions.TTL)
		}
		ctx := context.WithValue(r.Context(), ctxKeyAdminID, adminID)
		ctx = context.WithValue(ctx, ctxKeySessionHash, adminauth.HashToken(cookie.Value))
		next(w, r.WithContext(ctx))
	}
}

func adminIDFrom(ctx context.Context) int64 {
	id, _ := ctx.Value(ctxKeyAdminID).(int64)
	return id
}

func sessionHashFrom(ctx context.Context) string {
	hash, _ := ctx.Value(ctxKeySessionHash).(string)
	return hash
}

func (h *Handler) settingsDTO(ctx context.Context) (settingsDTO, error) {
	raw, err := h.repo.ListSettings(ctx)
	if err != nil {
		return settingsDTO{}, err
	}
	return settingsFromMap(raw), nil
}

func settingsFromMap(raw map[string]string) settingsDTO {
	return settingsDTO{
		RetentionAggregateDays:      settingInt(raw, settingRetentionAggregate, 90, 1),
		RetentionVisitDays:          settingInt(raw, settingRetentionVisit, 30, 1),
		RetentionVisitAggregateDays: settingInt(raw, settingRetentionVisitAggregate, 90, 1),
		PublicStatus:                settingBool(raw, settingPublicStatus, false),
		CollectionVisits:            settingBool(raw, settingCollectionVisits, true),
		ServerOfflineAfterSeconds:   settingInt(raw, settingServerOfflineAfter, 60, 1),
		OfflineNotificationChannel:  offlineChannel(raw[settingOfflineDestination]),
		AlertRules:                  parseAlertRules(raw[settingAlertRules]),
		SubscribeURLs:               raw[settingSubscribeURLs],
		SubscribePath:               settingString(raw, settingSubscribePath, "s"),
		SubscribeName:               raw[settingSubscribeName],
		ClashMetaTemplate:           settingString(raw, settingClashTemplate, subscription.DefaultClashMetaTemplate),
		SingBoxTemplate:             settingString(raw, settingSingBoxTemplate, subscription.DefaultSingBoxTemplate),
	}
}

func settingString(raw map[string]string, key, fallback string) string {
	if value := raw[key]; value != "" {
		return value
	}
	return fallback
}

func settingInt(raw map[string]string, key string, fallback, min int) int {
	v, ok := raw[key]
	if !ok {
		return fallback
	}
	n, err := strconv.Atoi(v)
	if err != nil || n < min {
		return fallback
	}
	return n
}

func settingBool(raw map[string]string, key string, fallback bool) bool {
	v, ok := raw[key]
	if !ok || v == "" {
		return fallback
	}
	b, err := strconv.ParseBool(v)
	if err != nil {
		return fallback
	}
	return b
}

func (h *Handler) offlineAfter(ctx context.Context) time.Duration {
	raw, err := h.repo.ListSettings(ctx)
	if err != nil {
		return 60 * time.Second
	}
	return time.Duration(settingInt(raw, settingServerOfflineAfter, 60, 1)) * time.Second
}

func effectiveServerStatus(s repo.Server, offlineAfter time.Duration, now time.Time) string {
	if s.Status == repo.ServerStatusDisabled {
		return repo.ServerStatusDisabled
	}
	if s.LastSeenAt == nil || s.LastSeenAt.Unix() < now.Add(-offlineAfter).Unix() {
		return repo.ServerStatusOffline
	}
	return repo.ServerStatusActive
}

func clientIP(r *http.Request) string {
	if host, _, err := net.SplitHostPort(r.RemoteAddr); err == nil {
		return host
	}
	return r.RemoteAddr
}

func parseTrustedProxies(raw []string) ([]netip.Prefix, error) {
	if len(raw) == 0 {
		return nil, nil
	}
	prefixes := make([]netip.Prefix, 0, len(raw))
	for _, entry := range raw {
		s := strings.TrimSpace(entry)
		if s == "" {
			continue
		}
		if strings.Contains(s, "/") {
			p, err := netip.ParsePrefix(s)
			if err != nil {
				return nil, fmt.Errorf("invalid trusted proxy CIDR %q: %w", s, err)
			}
			addr := p.Addr()
			if addr.Is4In6() {
				bits := p.Bits() - 96
				if bits < 0 {
					bits = 0
				}
				p = netip.PrefixFrom(addr.Unmap(), bits)
			}
			prefixes = append(prefixes, p.Masked())
			continue
		}
		addr, err := netip.ParseAddr(s)
		if err != nil {
			return nil, fmt.Errorf("invalid trusted proxy IP %q: %w", s, err)
		}
		addr = addr.Unmap()
		prefixes = append(prefixes, netip.PrefixFrom(addr, addr.BitLen()))
	}
	return prefixes, nil
}

func (h *Handler) isTrustedProxy(addr netip.Addr) bool {
	addr = addr.Unmap()
	for _, p := range h.trustedProxies {
		if p.Contains(addr) {
			return true
		}
	}
	return false
}

// cookieSecure returns true when SecureCookie is configured, the request
// arrived directly over TLS, or a trusted proxy terminated TLS.
func (h *Handler) cookieSecure(r *http.Request) bool {
	if h.sessions.Secure || r.TLS != nil {
		return true
	}
	if len(h.trustedProxies) > 0 && strings.EqualFold(strings.TrimSpace(r.Header.Get("X-Forwarded-Proto")), "https") {
		if peerAddr, err := netip.ParseAddr(clientIP(r)); err == nil && h.isTrustedProxy(peerAddr) {
			return true
		}
	}
	return false
}

// parseForwardedAddr parses a forwarded IP literal, tolerating an optional
// :port suffix (e.g. "203.0.113.7:12345" or "[2001:db8::1]:12345").
func parseForwardedAddr(raw string) (netip.Addr, bool) {
	if addr, err := netip.ParseAddr(raw); err == nil && addr.IsValid() {
		return addr.Unmap(), true
	}
	if ap, err := netip.ParseAddrPort(raw); err == nil && ap.Addr().IsValid() {
		return ap.Addr().Unmap(), true
	}
	return netip.Addr{}, false
}

// rateLimitIPKey normalizes an IP address for rate-limit buckets: IPv4
// addresses stay exact, while IPv6 addresses are bucketed by /64 prefix so a
// single subscriber subnet cannot bypass per-IP limits by rotating host IDs.
func rateLimitIPKey(raw string) string {
	addr, err := netip.ParseAddr(raw)
	if err != nil || !addr.IsValid() {
		return raw
	}
	addr = addr.Unmap()
	if addr.Is6() {
		return netip.PrefixFrom(addr, 64).Masked().String()
	}
	return addr.String()
}

// clientIP resolves the client IP for rate-limiting. When TrustedProxies is
// empty (default), it always returns the raw peer address from r.RemoteAddr.
// When TrustedProxies is configured and the direct peer matches a trusted
// proxy, it extracts the right-most untrusted IP from X-Forwarded-For without
// falling through to X-Real-IP when X-Forwarded-For is present; X-Real-IP is
// only consulted when X-Forwarded-For is absent.
func (h *Handler) clientIP(r *http.Request) string {
	peer := clientIP(r)
	if len(h.trustedProxies) == 0 {
		return peer
	}
	peerAddr, err := netip.ParseAddr(peer)
	if err != nil || !h.isTrustedProxy(peerAddr) {
		return peer
	}
	if xffHeaders := r.Header.Values("X-Forwarded-For"); len(xffHeaders) > 0 {
		var hops []string
		for _, hdr := range xffHeaders {
			for _, part := range strings.Split(hdr, ",") {
				if trimmed := strings.TrimSpace(part); trimmed != "" {
					hops = append(hops, trimmed)
				}
			}
		}
		for i := len(hops) - 1; i >= 0; i-- {
			addr, ok := parseForwardedAddr(hops[i])
			if !ok {
				break
			}
			if !h.isTrustedProxy(addr) {
				return addr.String()
			}
		}
		return peer
	}
	if xri := strings.TrimSpace(r.Header.Get("X-Real-IP")); xri != "" {
		if addr, ok := parseForwardedAddr(xri); ok && !h.isTrustedProxy(addr) {
			return addr.String()
		}
	}
	return peer
}

func isPrivateIP(ip string) bool {
	addr, err := netip.ParseAddr(ip)
	if err != nil {
		return false
	}
	return subscription.IsPrivateOrSpecialIP(addr)
}

func lastPublicForwardedIP(r *http.Request) string {
	if xffHeaders := r.Header.Values("X-Forwarded-For"); len(xffHeaders) > 0 {
		var hops []string
		for _, hdr := range xffHeaders {
			for _, part := range strings.Split(hdr, ",") {
				if trimmed := strings.TrimSpace(part); trimmed != "" {
					hops = append(hops, trimmed)
				}
			}
		}
		for i := len(hops) - 1; i >= 0; i-- {
			addr, ok := parseForwardedAddr(hops[i])
			if !ok {
				break
			}
			if !subscription.IsPrivateOrSpecialIP(addr) {
				return addr.String()
			}
		}
		return ""
	}
	if xri := strings.TrimSpace(r.Header.Get("X-Real-IP")); xri != "" {
		if addr, ok := parseForwardedAddr(xri); ok && !subscription.IsPrivateOrSpecialIP(addr) {
			return addr.String()
		}
	}
	return ""
}

// observedClientIP resolves the best-effort public IP of an agent for display:
// forwarding headers are only trusted from private peers (a local reverse
// proxy), taking the right-most public hop so client-supplied prefixes cannot
// spoof it, and non-public results are dropped.
func observedClientIP(r *http.Request) string {
	peer := clientIP(r)
	if !isPrivateIP(peer) {
		return peer
	}
	return lastPublicForwardedIP(r)
}

// observedIP prefers the agent's self-reported public IP, falling back to the
// connection-derived value; invalid or private reports are ignored.
func observedIP(r *http.Request, reported string) string {
	if candidate := strings.TrimSpace(reported); candidate != "" && !isPrivateIP(candidate) {
		if addr, err := netip.ParseAddr(candidate); err == nil && addr.IsValid() {
			return candidate
		}
	}
	return observedClientIP(r)
}

// observedIPv6 adopts the agent's self-reported public IPv6; there is no
// proxy-header chain to fall back on, so invalid or private reports resolve
// to an empty value.
func observedIPv6(reported string) string {
	candidate := strings.TrimSpace(reported)
	if candidate == "" {
		return ""
	}
	addr, err := netip.ParseAddr(candidate)
	if err != nil || !addr.IsValid() || addr.Is4() || addr.Is4In6() {
		return ""
	}
	if isPrivateIP(candidate) {
		return ""
	}
	return candidate
}

// observedIPv6Update maps a heartbeat onto the value stored as observed_ipv6.
// nil leaves the stored value alone: a failed probe (an IPv6 route exists but
// the endpoint could not confirm an address) says nothing about the address,
// so it must neither adopt nor clear anything. Only an explicit "no IPv6"
// report — empty and not probe-failed — clears it.
func observedIPv6Update(reported string, probeFailed bool) *string {
	if value := observedIPv6(reported); value != "" {
		return &value
	}
	if probeFailed {
		return nil
	}
	empty := ""
	return &empty
}

func dedupeIDs(ids []int64) []int64 {
	seen := make(map[int64]bool, len(ids))
	out := make([]int64, 0, len(ids))
	for _, id := range ids {
		if !seen[id] {
			seen[id] = true
			out = append(out, id)
		}
	}
	return out
}
