package web

import (
	"crypto/rand"
	"encoding/hex"
	"io"
	"net/http"
	"os"
	"regexp"
	"strconv"
	"sync"
	"time"

	"vps-node/internal/agentupdate"
	"vps-node/internal/httpx"
	"vps-node/internal/repo"
)

const (
	updateWaveSize    = 5
	updateWaveTimeout = 10 * time.Minute
)

// agentDigestPattern accepts the SHA-256 hex digest of deploy/agent-digest.sh
// as reported by an Agent; anything else counts as not reported.
var agentDigestPattern = regexp.MustCompile(`^[0-9a-f]{64}$`)

type agentUpdateDTO struct {
	Eligible bool   `json:"eligible"`
	Reason   string `json:"reason,omitempty"`
	State    string `json:"state,omitempty"`
	Error    string `json:"error,omitempty"`
}

type agentUpdateCommand struct {
	TaskID   string               `json:"task_id"`
	Manifest agentupdate.Manifest `json:"manifest"`
}

type updateBundle struct {
	manifest agentupdate.Manifest
	path     string
}

type updateTask struct {
	serverID int64
	batch    int64
	command  agentUpdateCommand
	sent     bool
	state    string
	failure  string
}

type agentUpdates struct {
	mu      sync.Mutex
	bundles map[string]updateBundle
	arch    map[int64]string
	// digests holds the Agent code digest of the last heartbeat per server;
	// presence in the map means the server reported in this process.
	digests  map[int64]string
	latest   map[int64]*updateTask
	batch    int64
	waiting  []*updateTask
	active   map[int64]*updateTask
	deadline time.Time
	// version and expectedDigest identify the Agent code of this panel
	// build: the build version and the Agent code digest
	// (deploy/agent-digest.sh; empty when the build did not provide one).
	version        string
	expectedDigest string
}

func newAgentUpdates(options Options) *agentUpdates {
	load := options.LoadAgentBundle
	if load == nil {
		load = agentupdate.LoadBundle
	}
	updates := &agentUpdates{
		bundles:        make(map[string]updateBundle),
		arch:           make(map[int64]string),
		digests:        make(map[int64]string),
		latest:         make(map[int64]*updateTask),
		active:         make(map[int64]*updateTask),
		version:        options.PanelVersion,
		expectedDigest: options.AgentDigest,
	}
	for _, arch := range []string{"amd64", "arm64"} {
		manifest, path, err := load(options.PanelVersion, arch)
		if err == nil && manifest.Version == options.PanelVersion && manifest.Arch == arch && path != "" {
			updates.bundles[arch] = updateBundle{manifest: manifest, path: path}
		}
	}
	return updates
}

// codeCurrent reports whether an Agent that reported digest and version
// already runs the Agent code of this panel build. Digests decide whenever
// both sides know them; an Agent without a digest, or a panel without one, is
// compared by build version as before.
func (updates *agentUpdates) codeCurrent(digest, version string) bool {
	if digest != "" && updates.expectedDigest != "" {
		return digest == updates.expectedDigest
	}
	return version == updates.version
}

// outdated reports whether the server's Agent runs other Agent code than
// this panel build. A panel without a build version cannot tell, and neither
// can it before the server's first heartbeat in this process; both are never
// outdated.
func (updates *agentUpdates) outdated(server serverDTO) bool {
	if updates.version == "" || updates.version == "dev" {
		return false
	}
	updates.mu.Lock()
	digest, reported := updates.digests[server.ID]
	updates.mu.Unlock()
	return reported && !updates.codeCurrent(digest, server.AgentVersion)
}

func (updates *agentUpdates) availability(serverID int64, status, version string) agentUpdateDTO {
	var result agentUpdateDTO
	if task := updates.latest[serverID]; task != nil {
		result.State, result.Error = task.state, task.failure
	}
	arch := updates.arch[serverID]
	_, available := updates.bundles[arch]
	switch {
	case result.State == "queued" || result.State == "downloading" || result.State == "restarting":
		result.Reason = "已有更新任务"
	case status == repo.ServerStatusDisabled:
		result.Reason = "服务器已停用"
	case status != repo.ServerStatusActive:
		result.Reason = "服务器离线"
	case arch == "":
		result.Reason = "尚未收到支持自更新的 Agent 心跳"
	case !available:
		result.Reason = "面板缺少对应架构的签名更新包"
	case updates.codeCurrent(updates.digests[serverID], version):
		result.Reason = "Agent 代码已与面板一致"
	case updates.version != "" && version == updates.version:
		result.Reason = "Agent 版本号与更新包相同，请发布新版本后更新"
	default:
		result.Eligible = true
	}
	return result
}

func (updates *agentUpdates) reset() {
	updates.mu.Lock()
	defer updates.mu.Unlock()
	clear(updates.arch)
	clear(updates.digests)
	clear(updates.latest)
	clear(updates.active)
	updates.waiting = nil
}

func (updates *agentUpdates) describe(server serverDTO) *agentUpdateDTO {
	updates.mu.Lock()
	defer updates.mu.Unlock()
	updates.advance(time.Now())
	result := updates.availability(server.ID, server.Status, server.AgentVersion)
	return &result
}

func (updates *agentUpdates) queue(ids []int64, servers []repo.Server, offlineAfter time.Duration) int {
	byID := make(map[int64]repo.Server, len(servers))
	for _, server := range servers {
		byID[server.ID] = server
	}
	updates.mu.Lock()
	defer updates.mu.Unlock()
	now := time.Now()
	updates.advance(now)
	updates.batch++
	count := 0
	for _, serverID := range ids {
		server, found := byID[serverID]
		if !found || !updates.availability(serverID, effectiveServerStatus(server, offlineAfter, now), server.AgentVersion).Eligible {
			continue
		}
		var random [16]byte
		rand.Read(random[:])
		task := &updateTask{
			serverID: serverID, batch: updates.batch, state: "queued",
			command: agentUpdateCommand{TaskID: hex.EncodeToString(random[:]), Manifest: updates.bundles[updates.arch[serverID]].manifest},
		}
		updates.latest[serverID] = task
		updates.waiting = append(updates.waiting, task)
		count++
	}
	updates.advance(now)
	return count
}

func (updates *agentUpdates) advance(now time.Time) {
	if !now.Before(updates.deadline) {
		for _, task := range updates.active {
			if task.sent {
				updates.fail(task, "failed", "更新超时，请检查服务器")
			}
		}
		for _, task := range updates.active {
			updates.fail(task, "failed", "等待心跳超时，请检查服务器")
		}
	}
	if len(updates.active) > 0 || len(updates.waiting) == 0 {
		return
	}
	updates.deadline = now.Add(updateWaveTimeout)
	for len(updates.waiting) > 0 && len(updates.active) < updateWaveSize {
		task := updates.waiting[0]
		updates.waiting[0] = nil
		updates.waiting = updates.waiting[1:]
		updates.active[task.serverID] = task
	}
}

func (updates *agentUpdates) fail(task *updateTask, state, message string) {
	task.state, task.failure = state, message
	delete(updates.active, task.serverID)
	for serverID, other := range updates.active {
		if other.batch == task.batch && !other.sent {
			other.state, other.failure = "cancelled", "同批更新失败，已取消"
			delete(updates.active, serverID)
		}
	}
	remaining := updates.waiting[:0]
	for _, other := range updates.waiting {
		if other.batch == task.batch {
			other.state, other.failure = "cancelled", "同批更新失败，已取消"
		} else {
			remaining = append(remaining, other)
		}
	}
	clear(updates.waiting[len(remaining):])
	updates.waiting = remaining
}

func (updates *agentUpdates) forget(serverID int64) {
	updates.mu.Lock()
	defer updates.mu.Unlock()
	if task := updates.latest[serverID]; task != nil && (task.state == "queued" || updates.active[serverID] != nil) {
		updates.fail(task, "cancelled", "服务器或凭据已更改")
	}
	delete(updates.latest, serverID)
	delete(updates.arch, serverID)
	delete(updates.digests, serverID)
	updates.advance(time.Now())
}

func (updates *agentUpdates) heartbeat(serverID int64, active bool, request heartbeatRequest) *agentUpdateCommand {
	updates.mu.Lock()
	defer updates.mu.Unlock()
	now := time.Now()
	updates.advance(now)
	arch := request.UpdateArch
	if arch != "amd64" && arch != "arm64" {
		arch = ""
	}
	updates.arch[serverID] = arch
	digest := request.Digest
	if !agentDigestPattern.MatchString(digest) {
		digest = ""
	}
	updates.digests[serverID] = digest
	task := updates.active[serverID]
	if task == nil {
		latest := updates.latest[serverID]
		report := request.UpdateStatus
		if latest != nil && latest.state == "success" && report != nil && report.TaskID == latest.command.TaskID && report.State == "rolled_back" {
			updates.fail(latest, "rolled_back", "已安装版本未通过重新启动检查，已回滚")
		}
		return nil
	}
	if !active || arch != task.command.Manifest.Arch {
		updates.fail(task, "failed", "服务器状态或更新能力已改变")
		return nil
	}
	if report := request.UpdateStatus; task.sent && report != nil && report.TaskID == task.command.TaskID {
		switch report.State {
		case "failed":
			updates.fail(task, "failed", "下载、校验或安装更新失败")
		case "rolled_back":
			updates.fail(task, "rolled_back", "新版未通过启动检查，已回滚")
		case "restarting":
			task.state = "restarting"
		case "success":
			if request.Version == task.command.Manifest.Version && request.LastApplyError == "" && task.state != "queued" {
				task.state = "success"
				delete(updates.active, serverID)
				updates.advance(now)
			}
		}
	}
	if task.state != "queued" {
		return nil
	}
	if updates.codeCurrent(digest, request.Version) {
		task.state, task.failure = "cancelled", "Agent 代码已与面板一致，已取消"
		delete(updates.active, serverID)
		updates.advance(now)
		return nil
	}
	task.sent = true
	return &task.command
}

func (updates *agentUpdates) download(serverID int64, taskID string) string {
	updates.mu.Lock()
	defer updates.mu.Unlock()
	updates.advance(time.Now())
	task := updates.active[serverID]
	if task == nil || !task.sent || task.command.TaskID != taskID || task.state != "queued" && task.state != "downloading" {
		return ""
	}
	task.state = "downloading"
	return updates.bundles[task.command.Manifest.Arch].path
}

func (updates *agentUpdates) transferred(serverID int64, taskID string) {
	updates.mu.Lock()
	defer updates.mu.Unlock()
	task := updates.active[serverID]
	if task != nil && task.command.TaskID == taskID && task.state == "downloading" {
		task.state = "restarting"
	}
}

func (handler *Handler) handleAgentUpdateQueue(writer http.ResponseWriter, request *http.Request) {
	var payload struct {
		IDs           []int64 `json:"ids"`
		TargetVersion string  `json:"target_version"`
	}
	if err := decodeJSON(writer, request, &payload); err != nil {
		writeErr(writer, err)
		return
	}
	ids := dedupeIDs(payload.IDs)
	if len(ids) == 0 || len(ids) > 500 || payload.TargetVersion == "" {
		writeErr(writer, errValidation("请选择 1 至 500 台服务器并确认目标版本"))
		return
	}
	for _, serverID := range ids {
		if serverID <= 0 {
			writeErr(writer, errValidation("服务器 ID 必须为正整数"))
			return
		}
	}
	if payload.TargetVersion != handler.panelVersion {
		writeErr(writer, errConflict("目标版本已变化，请刷新后确认"))
		return
	}
	servers, err := handler.repo.ListServers(request.Context())
	if err != nil {
		writeErr(writer, err)
		return
	}
	queued := handler.agentUpdates.queue(ids, servers, handler.offlineAfter(request.Context()))
	if queued == 0 {
		writeErr(writer, errConflict("所选服务器均不可更新，请刷新后重试"))
		return
	}
	httpx.WriteJSON(writer, http.StatusAccepted, map[string]int{"queued": queued, "skipped": len(ids) - queued})
}

func (handler *Handler) prepareAgentUpdateDownload(request *http.Request) (int64, string, string, error) {
	if !handler.repo.Maintenance.TryRLock() {
		return 0, "", "", errUnavailable("panel restore in progress")
	}
	defer handler.repo.Maintenance.RUnlock()
	agent, err := handler.authenticateAgent(request)
	if err != nil {
		return 0, "", "", err
	}
	server, err := handler.repo.GetServer(request.Context(), agent.ServerID)
	if err != nil {
		return 0, "", "", err
	}
	if effectiveServerStatus(server, handler.offlineAfter(request.Context()), time.Now()) != repo.ServerStatusActive {
		return 0, "", "", errForbidden("server not active")
	}
	taskID := request.PathValue("taskID")
	path := handler.agentUpdates.download(agent.ServerID, taskID)
	if path == "" {
		return 0, "", "", errNotFound("update unavailable")
	}
	return agent.ServerID, taskID, path, nil
}

func (handler *Handler) handleAgentUpdateDownload(writer http.ResponseWriter, request *http.Request) {
	if request.Method != http.MethodGet {
		writer.Header().Set("Allow", http.MethodGet)
		writeErr(writer, &apiError{Status: http.StatusMethodNotAllowed, Code: "method_not_allowed", Message: "method not allowed"})
		return
	}
	serverID, taskID, path, err := handler.prepareAgentUpdateDownload(request)
	if err != nil {
		writeErr(writer, err)
		return
	}
	file, err := os.Open(path)
	if err != nil {
		writeErr(writer, errNotFound("update unavailable"))
		return
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() {
		writeErr(writer, errNotFound("update unavailable"))
		return
	}
	_ = http.NewResponseController(writer).SetWriteDeadline(time.Now().Add(5 * time.Minute))
	writer.Header().Set("Content-Type", "application/gzip")
	writer.Header().Set("Cache-Control", "no-store")
	writer.Header().Set("Content-Length", strconv.FormatInt(info.Size(), 10))
	if written, err := io.Copy(writer, file); err == nil && written == info.Size() {
		handler.agentUpdates.transferred(serverID, taskID)
	}
}
