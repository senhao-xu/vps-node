package web

import (
	"context"
	"crypto/subtle"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"vps-node/internal/adminauth"
	"vps-node/internal/backup"
	"vps-node/internal/httpx"
	"vps-node/internal/repo"
)

type backupOperations struct {
	directory   string
	busy        sync.Mutex
	limiter     *adminauth.Limiter
	pendingMu   sync.Mutex
	pending     backupConfirmation
	expiryTimer *time.Timer
}

type backupConfirmation struct {
	adminID    int64
	session    string
	token      string
	digest     string
	stagedPath string
	expiresAt  time.Time
}

func newBackupOperations(directory string) backupOperations {
	cleanupStagedFiles(directory)
	return backupOperations{directory: directory, limiter: adminauth.NewLimiter(5, 15*time.Minute, 15*time.Minute)}
}

func (operations *backupOperations) setPending(next backupConfirmation) {
	operations.pendingMu.Lock()
	defer operations.pendingMu.Unlock()
	if operations.expiryTimer != nil {
		operations.expiryTimer.Stop()
		operations.expiryTimer = nil
	}
	if operations.pending.stagedPath != "" && operations.pending.stagedPath != next.stagedPath {
		_ = os.Remove(operations.pending.stagedPath)
	}
	operations.pending = next
	if next.token != "" {
		token := next.token
		delay := max(time.Until(next.expiresAt), time.Second)
		operations.expiryTimer = time.AfterFunc(delay, func() {
			operations.expirePending(token)
		})
	}
}

func (operations *backupOperations) expirePending(token string) {
	operations.pendingMu.Lock()
	defer operations.pendingMu.Unlock()
	if operations.pending.token == "" || operations.pending.token != token {
		return
	}
	if operations.pending.stagedPath != "" {
		_ = os.Remove(operations.pending.stagedPath)
	}
	operations.pending = backupConfirmation{}
	operations.expiryTimer = nil
}

func (operations *backupOperations) matchesPending(token string, adminID int64, session string, now time.Time) bool {
	operations.pendingMu.Lock()
	defer operations.pendingMu.Unlock()
	p := operations.pending
	if p.token == "" || p.stagedPath == "" {
		return false
	}
	if !now.Before(p.expiresAt) {
		if operations.expiryTimer != nil {
			operations.expiryTimer.Stop()
			operations.expiryTimer = nil
		}
		_ = os.Remove(p.stagedPath)
		operations.pending = backupConfirmation{}
		return false
	}
	return subtle.ConstantTimeCompare([]byte(p.token), []byte(token)) == 1 &&
		p.adminID == adminID &&
		p.session == session
}

func (operations *backupOperations) takePending(token string, adminID int64, session string, now time.Time) (backupConfirmation, bool) {
	operations.pendingMu.Lock()
	defer operations.pendingMu.Unlock()
	p := operations.pending
	if p.token == "" || p.stagedPath == "" ||
		subtle.ConstantTimeCompare([]byte(p.token), []byte(token)) != 1 ||
		p.adminID != adminID ||
		p.session != session ||
		!now.Before(p.expiresAt) {
		return backupConfirmation{}, false
	}
	if operations.expiryTimer != nil {
		operations.expiryTimer.Stop()
		operations.expiryTimer = nil
	}
	operations.pending = backupConfirmation{}
	return p, true
}

func (operations *backupOperations) discardPendingForSession(adminID int64, session, token string) {
	if token == "" {
		return
	}
	operations.pendingMu.Lock()
	defer operations.pendingMu.Unlock()
	p := operations.pending
	if p.token == "" ||
		p.adminID != adminID ||
		p.session != session ||
		subtle.ConstantTimeCompare([]byte(p.token), []byte(token)) != 1 {
		return
	}
	if operations.expiryTimer != nil {
		operations.expiryTimer.Stop()
		operations.expiryTimer = nil
	}
	if p.stagedPath != "" {
		_ = os.Remove(p.stagedPath)
	}
	operations.pending = backupConfirmation{}
}

func (handler *Handler) registerBackupRoutes(mux *http.ServeMux) {
	mux.HandleFunc("POST /api/backups/export", handler.backupRoute(handler.exportBackup, true))
	mux.HandleFunc("POST /api/backups/preview", handler.backupRoute(handler.previewBackup, true))
	mux.HandleFunc("DELETE /api/backups/preview", handler.backupRoute(handler.cancelPreviewBackup, true))
	mux.HandleFunc("POST /api/backups/restore", handler.backupRoute(handler.restoreBackup, true))
	mux.HandleFunc("GET /api/backups/safety", handler.backupRoute(handler.listSafetyBackups, false))
	mux.HandleFunc("GET /api/backups/safety/{name}", handler.backupRoute(handler.downloadSafetyBackup, false))
	mux.HandleFunc("DELETE /api/backups/safety/{name}", handler.backupRoute(handler.deleteSafetyBackup, true))
}

func (handler *Handler) backupRoute(next func(http.ResponseWriter, *http.Request) error, exclusive bool) http.HandlerFunc {
	return func(writer http.ResponseWriter, request *http.Request) {
		writer.Header().Set("Cache-Control", "no-store")
		if !adminauth.SameOriginRequest(request) {
			writeErr(writer, errForbidden("cross-site request rejected"))
			return
		}
		cookie, err := request.Cookie(adminauth.CookieName)
		if err != nil || cookie.Value == "" {
			writeErr(writer, errUnauthorized("admin session required"))
			return
		}
		// Authenticate read-only before checking backups.busy so a concurrent
		// request during a long restore write transaction returns 409 instead
		// of contending on SQLite write locks.
		adminID, err := handler.sessions.ResolveReadOnly(request.Context(), cookie.Value)
		if err != nil {
			if errors.Is(err, adminauth.ErrInvalidSession) {
				writeErr(writer, errUnauthorized("admin session required"))
				return
			}
			writeErr(writer, err)
			return
		}
		if exclusive {
			if !handler.backups.busy.TryLock() {
				writeErr(writer, errConflict("已有备份或恢复操作正在进行"))
				return
			}
			defer handler.backups.busy.Unlock()
		}
		adminauth.SetSessionCookie(writer, cookie.Value, handler.cookieSecure(request), handler.sessions.TTL)
		ctx := context.WithValue(request.Context(), ctxKeyAdminID, adminID)
		ctx = context.WithValue(ctx, ctxKeySessionHash, adminauth.HashToken(cookie.Value))
		deadline := time.Now().Add(15 * time.Minute)
		controller := http.NewResponseController(writer)
		_ = controller.SetReadDeadline(deadline)
		_ = controller.SetWriteDeadline(deadline)
		ctx, cancel := context.WithDeadline(ctx, deadline)
		defer cancel()
		err = next(writer, request.WithContext(ctx))
		var tooLarge *http.MaxBytesError
		var incompatible *backup.IncompatibleVersionError
		switch {
		case errors.Is(err, backup.ErrTooLarge), errors.As(err, &tooLarge):
			writeErr(writer, errTooLarge("备份文件或数据量超过上限"))
		case errors.As(err, &incompatible):
			if incompatible.FormatVersion != incompatible.ExpectedFormat {
				writeErr(writer, errValidation(fmt.Sprintf(
					"备份文件格式版本不受支持（文件格式 v%d，当前面板需要 v%d）",
					incompatible.FormatVersion, incompatible.ExpectedFormat,
				)))
			} else {
				writeErr(writer, errValidation(fmt.Sprintf(
					"备份数据结构版本不兼容（文件 schema v%d，当前面板需要 v%d）",
					incompatible.SchemaVersion, incompatible.ExpectedSchema,
				)))
			}
		case errors.Is(err, backup.ErrInvalid):
			writeErr(writer, errValidation("备份密码错误、文件损坏或格式不受支持"))
		case err != nil:
			writeErr(writer, err)
		}
	}
}

func (handler *Handler) authorizeBackup(ctx context.Context, password string) error {
	valid, err := handler.sessions.ValidHash(ctx, sessionHashFrom(ctx))
	if err != nil {
		return err
	}
	if !valid {
		return errUnauthorized("管理员会话已失效")
	}
	adminID := adminIDFrom(ctx)
	key := strconv.FormatInt(adminID, 10)
	limiter := handler.backups.limiter
	if !limiter.Begin(key, time.Now()) {
		return &apiError{Status: http.StatusTooManyRequests, Code: "rate_limited", Message: "尝试次数过多，请稍后再试"}
	}
	admin, err := handler.repo.GetAdmin(ctx, adminID)
	if err != nil {
		limiter.Release(key)
		return err
	}
	if len(password) > 72 || !adminauth.CheckPassword(admin.PasswordHash, password) {
		limiter.FailAttempt(key, time.Now())
		return errForbidden("当前管理员密码错误")
	}
	limiter.SucceedAttempt(key)
	return nil
}

func validateBackupPassword(password string) error {
	if !utf8.ValidString(password) || strings.TrimSpace(password) == "" {
		return errValidation("请输入有效的备份密码，不能全为空白")
	}
	return nil
}

func (handler *Handler) exportBackup(writer http.ResponseWriter, request *http.Request) error {
	var credentials struct {
		Password       string `json:"password"`
		AdminPassword  string `json:"admin_password"`
		IncludeHistory *bool  `json:"include_history"`
	}
	if err := decodeJSON(writer, request, &credentials); err != nil {
		return err
	}
	if err := handler.authorizeBackup(request.Context(), credentials.AdminPassword); err != nil {
		return err
	}
	if err := validateBackupPassword(credentials.Password); err != nil {
		return err
	}
	if credentials.Password == credentials.AdminPassword {
		return errValidation("请使用独立的备份密码")
	}
	includeHistory := true
	if credentials.IncludeHistory != nil {
		includeHistory = *credentials.IncludeHistory
	}
	file, err := handler.backups.temporaryFile()
	if err != nil {
		return err
	}
	defer discardBackup(file)
	if err := handler.writeBackupWithOptions(request.Context(), file, credentials.Password, backup.ExportOptions{IncludeHistory: includeHistory}); err != nil {
		return err
	}
	stat, err := file.Stat()
	if err != nil {
		return err
	}
	name := "vps-node-" + time.Now().UTC().Format("20060102-150405") + ".vnbak"
	writer.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="%s"`, name))
	writer.Header().Set("Content-Length", strconv.FormatInt(stat.Size(), 10))
	writer.Header().Set("Content-Type", "application/octet-stream")
	writer.Header().Set("X-Content-Type-Options", "nosniff")
	if _, err := io.Copy(writer, file); err != nil {
		handler.logger.Warn("backup download interrupted")
	}
	return nil
}

func (handler *Handler) previewBackup(writer http.ResponseWriter, request *http.Request) error {
	upload, err := handler.backups.readUpload(writer, request)
	if err != nil {
		return err
	}
	keepStaged := false
	defer func() {
		if !keepStaged {
			discardBackup(upload.file)
		}
	}()
	info, err := backup.Preview(request.Context(), upload.file, upload.password)
	if err != nil {
		return err
	}
	token, err := adminauth.NewToken()
	if err != nil {
		return err
	}
	stagedPath := upload.file.Name()
	if err := upload.file.Close(); err != nil {
		return err
	}
	keepStaged = true
	expiresAt := time.Now().UTC().Add(10 * time.Minute)
	handler.backups.setPending(backupConfirmation{
		adminID:    adminIDFrom(request.Context()),
		session:    sessionHashFrom(request.Context()),
		token:      token,
		digest:     upload.digest,
		stagedPath: stagedPath,
		expiresAt:  expiresAt,
	})
	httpx.WriteJSON(writer, http.StatusOK, struct {
		backup.Info
		Digest       string    `json:"digest"`
		Confirmation string    `json:"confirmation"`
		ExpiresAt    time.Time `json:"expires_at"`
	}{info, upload.digest, token, expiresAt})
	return nil
}

func (handler *Handler) cancelPreviewBackup(writer http.ResponseWriter, request *http.Request) error {
	ctx := request.Context()
	handler.backups.discardPendingForSession(
		adminIDFrom(ctx),
		sessionHashFrom(ctx),
		request.URL.Query().Get("confirmation"),
	)
	writer.WriteHeader(http.StatusNoContent)
	return nil
}

func (handler *Handler) restoreBackup(writer http.ResponseWriter, request *http.Request) error {
	var payload struct {
		Password      string `json:"password"`
		AdminPassword string `json:"admin_password"`
		Confirmation  string `json:"confirmation"`
	}
	if err := decodeJSON(writer, request, &payload); err != nil {
		return err
	}
	if err := validateBackupPassword(payload.Password); err != nil {
		return err
	}
	ctx := request.Context()
	adminID := adminIDFrom(ctx)
	session := sessionHashFrom(ctx)
	if !handler.backups.matchesPending(payload.Confirmation, adminID, session, time.Now()) {
		return errConflict("确认已失效，请重新预览备份")
	}
	if err := handler.authorizeBackup(ctx, payload.AdminPassword); err != nil {
		return err
	}
	pending, ok := handler.backups.takePending(payload.Confirmation, adminID, session, time.Now())
	if !ok {
		return errConflict("确认已失效，请重新预览备份")
	}
	defer os.Remove(pending.stagedPath)
	file, err := openVerifiedStagedFile(pending.stagedPath, pending.digest)
	if err != nil {
		return err
	}
	defer file.Close()
	snapshot, err := backup.Open(ctx, file, payload.Password)
	if err != nil {
		return err
	}
	defer snapshot.Close()
	path, err := handler.replaceBusinessData(ctx, snapshot, payload.Password)
	if err != nil {
		return err
	}
	httpx.WriteJSON(writer, http.StatusOK, map[string]string{"safety_backup": path})
	return nil
}

func (handler *Handler) listSafetyBackups(writer http.ResponseWriter, _ *http.Request) error {
	items, err := handler.backups.listSafetyBackups()
	if err != nil {
		return err
	}
	httpx.WriteJSON(writer, http.StatusOK, map[string]any{"items": items})
	return nil
}

func (handler *Handler) downloadSafetyBackup(writer http.ResponseWriter, request *http.Request) error {
	name := request.PathValue("name")
	path, info, err := handler.backups.safetyBackupPath(name)
	if err != nil {
		return err
	}
	file, err := os.Open(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return errNotFound("回退备份不存在")
		}
		return err
	}
	defer file.Close()
	writer.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="%s"`, name))
	writer.Header().Set("Content-Length", strconv.FormatInt(info.Size(), 10))
	writer.Header().Set("Content-Type", "application/octet-stream")
	writer.Header().Set("X-Content-Type-Options", "nosniff")
	if _, err := io.Copy(writer, file); err != nil {
		handler.logger.Warn("safety backup download interrupted")
	}
	return nil
}

func (handler *Handler) deleteSafetyBackup(writer http.ResponseWriter, request *http.Request) error {
	name := request.PathValue("name")
	path, _, err := handler.backups.safetyBackupPath(name)
	if err != nil {
		return err
	}
	if err := os.Remove(path); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return errNotFound("回退备份不存在")
		}
		return err
	}
	writer.WriteHeader(http.StatusNoContent)
	return nil
}

func (handler *Handler) replaceBusinessData(ctx context.Context, snapshot *backup.Snapshot, password string) (string, error) {
	handler.events.close()
	handler.repo.Maintenance.Lock()
	defer handler.repo.Maintenance.Unlock()
	handler.events = newEventsBroker(handler.events.max)
	valid, err := handler.sessions.ValidHash(ctx, sessionHashFrom(ctx))
	if err != nil {
		return "", err
	}
	if !valid {
		return "", errUnauthorized("管理员会话已失效")
	}
	path, err := handler.safetyBackup(ctx, password)
	if err != nil {
		return "", errInternal("无法保存并校验恢复前的自动备份，未覆盖数据。请检查空间、权限及现有凭据")
	}
	identity, err := snapshot.Restore(ctx, handler.db, handler.appKey)
	if err != nil {
		return "", err
	}
	handler.identityKey = identity
	handler.publicIPRefresh = publicIPRefreshTracker{}
	handler.agentUpdates.reset()
	handler.hopping.clear()
	handler.live.reset()
	handler.subCache = newSubscriptionCache(handler.subCache.now)
	repo.BumpContentEpoch()
	return path, nil
}
