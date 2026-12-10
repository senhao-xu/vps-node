# Design: 服务器公网 IP 手动刷新与访问统计默认 30 天

对应 `prd.md` 的 R1–R5。现状锚点见 `research/current-public-ip-flow.md`。

## 1. 方案概览

```
管理员点「刷新」
  → POST /api/servers/:id/public-ip/refresh        面板记下「待送达」
  → Agent 下一次心跳的响应带 refresh_public_ip      面板送达并清除标记（只送达一次）
  → Agent 清空 v4+v6 探测缓存 → 立即重新探测 → 立刻补发一次心跳
       （带 public_ip_refreshed: true 与新地址）
  → 面板写入 observed_ip / observed_ipv6，记下「刚完成一次刷新」的时间
  → 页面轮询 GET /api/servers/:id，看到 public_ip_refreshed_at 变化 → 提示成功
```

- 三层改动，**无数据库迁移**：待送达标记与完成时间都是面板进程内的临时状态。
- 刷新结果仍只经由心跳落库，`observed_ip / observed_ipv6` 的写入路径不变。
- 手动 `servers.ip / ipv6`、`server_revision`、`last_seen_at` 语义均不变。

## 2. 协议契约（`docs/api-contract.md` 的显式改动）

契约是冻结的绑定文档，以下为本任务允许的全部改动，均为向后兼容的可选扩展。

### 2.1 新增管理端点 `POST /api/servers/:id/public-ip/refresh`

- `202`：`{ "queued": true }`
- `404 not_found`：服务器不存在。`401`：未登录（沿用 `requireAdmin`）。
- `409 conflict`：该服务器已有一个等待送达的刷新请求。消息：`a public IP refresh is already waiting for the agent`。
- 语义：请求在 Agent 的下一次心跳响应中送达，**每个请求只送达一次**；送达前一直保留，因此离线的 Agent 会在重连后的第一次心跳执行刷新。请求存于内存，面板重启即丢失（再点一次即可）。

### 2.2 心跳响应（面板 → Agent）新增可选字段 `refresh_public_ip`

- 仅当该服务器有待送达的刷新请求时出现，值为 `true`；随心跳响应送达后面板即清除标记。
- 旧版 Agent 忽略未知字段，不受影响。

### 2.3 心跳请求（Agent → 面板）新增可选字段 `public_ip_refreshed`

- 当本次心跳携带的 `public_ip` / `public_ipv6` 来自一次受控的强制重新探测时为 `true`。
- 旧版面板忽略该字段。

### 2.4 服务器详情 DTO 新增 `public_ip_refreshed_at`

- 仅 `GET /api/servers/:id` 返回；RFC3339Nano（UTC）字符串或 `null`。
- 含义：本面板进程内，该服务器的 Agent 最近一次回报「已完成强制刷新」的时间。面板重启后回到 `null`。
- 用纳秒精度：同一秒内的两次刷新也必须能被区分。

### 2.5 设置默认值

- `GET /api/settings` 示例与说明中 `retention_visit_days` 的默认值 `7` → `30`，并注明：升级前已保存过设置页的部署会沿用其已存值。

## 3. 面板（`internal/web`）

### 3.1 临时状态：`publicIPRefreshTracker`

新文件 `internal/web/server_public_ip.go`。零值可用（map 懒初始化），所有方法由 `sync.Mutex` 保护。

```go
type publicIPRefreshTracker struct {
	mu        sync.Mutex
	pending   map[int64]struct{}   // 等待随心跳响应送达的服务器
	refreshed map[int64]time.Time  // 最近一次收到 public_ip_refreshed 的时间
}

func (t *publicIPRefreshTracker) request(serverID int64) bool            // 已有待送达请求时返回 false
func (t *publicIPRefreshTracker) deliver(serverID int64) bool            // 取走待送达请求；返回是否取到
func (t *publicIPRefreshTracker) markRefreshed(serverID int64, at time.Time)
func (t *publicIPRefreshTracker) refreshedAt(serverID int64) (time.Time, bool)
func (t *publicIPRefreshTracker) forget(serverID int64)
```

`Handler` 增加字段 `publicIPRefresh publicIPRefreshTracker`（`web.go` 的结构体定义）。

### 3.2 管理端点

- 路由（`web.go` `registerAdminRoutes`，紧随 agent-key 两条之后）：
  `mux.HandleFunc("POST /api/servers/{id}/public-ip/refresh", requireAdmin(h.handleServerPublicIPRefresh))`
- `handleServerPublicIPRefresh`（放在新文件）：`pathID` → `repo.GetServer`（不存在则 404）→ `request(id)`；返回 false → `errConflict(...)`；否则 `202 {"queued": true}`。
- `handleServerDelete`（`servers.go`）在级联删除成功后调用 `forget(id)`。

### 3.3 心跳处理（`internal/web/agent.go`）

- `heartbeatRequest` 增加 `ReportedIPRefreshed bool \`json:"public_ip_refreshed"\``。
- `RecordHeartbeat` 成功后：`if req.ReportedIPRefreshed { h.publicIPRefresh.markRefreshed(serverID, time.Now().UTC()) }`。
- 所有读取（revision、各流 seq、detection epoch）成功后、写响应前：`refresh := h.publicIPRefresh.deliver(serverID)`；`refresh` 为真时在响应 map 中加入 `"refresh_public_ip": true`。这样送达只发生在响应确实会被写出时。

### 3.4 详情 DTO

- `serverDetailDTO` 增加 `PublicIPRefreshedAt *string \`json:"public_ip_refreshed_at"\``（`dto.go`）。只加在详情 DTO 上，列表 DTO 不变。
- `handleServerGet`（`servers.go`）：`refreshedAt(id)` 命中则格式化为 `time.RFC3339Nano`（UTC）。

## 4. Agent

### 4.1 载荷（`internal/agentclient/client.go`）

```go
// HeartbeatRequest
PublicIPRefreshed bool `json:"public_ip_refreshed,omitempty"`
// HeartbeatResponse
RefreshPublicIP bool `json:"refresh_public_ip,omitempty"`
```

### 4.2 缓存失效：`PublicIPProvider.Invalidate()`

```go
// Invalidate 使两个地址族的缓存立即过期；保留上次确认的地址作为探测失败时的回退。
func (p *PublicIPProvider) Invalidate() {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.v4.fetchedAt = time.Time{}
	p.v4.failedAt = time.Time{}
	p.v6.fetchedAt = time.Time{}
	p.v6.failedAt = time.Time{}
}
```

- 只清时间戳、不清值：下一次 `lookup` 会跳过 30 分钟缓存与 5 分钟失败负缓存去重新探测；探测失败时沿用现有分支返回「旧值 + `ProbeFailed`」，不会清空已知地址。
- IPv6 无路由时 `lookup` 自行清空 v6 缓存并返回空结果（明确「无 IPv6」），与 `90ad4e7` 的语义一致。
- 配置了静态 `public_ip` / `public_ipv6` 时 `lookup` 不走缓存，`Invalidate` 无副作用。

### 4.3 循环（`internal/agentruntime/loop.go`）

新增受 `l.mu` 保护的状态：

| 字段 | 含义 |
|---|---|
| `publicIPRefreshPending bool` | 心跳响应要求重新探测，等待下一次心跳 pass 取走 |
| `publicIPRefreshAckPending bool` | 强制探测的结果尚未通过一次成功的心跳上报 |
| `lastPublicIPRefresh time.Time` | 上一次强制探测的时间（限频用） |
| `nudgeHeartbeat func()` | 由 `Run` 设置，请求立即执行一次心跳 pass；`Run` 之外为 nil |

常量 `publicIPRefreshMinInterval = 5 * time.Second`。

**`Run`**：仿照 `syncNow`，新增缓冲为 1 的 `hbNow` 通道，在进入 `select` 前把 `nudgeHeartbeat` 设为对它的非阻塞发送；`select` 增加：

```go
case <-hbNow:
	if _, err := l.heartbeatPass(ctx, nudge); err != nil {
		if l.kernel != nil {
			_ = l.kernel.Stop()
		}
		return err
	}
```

`nudgeHeartbeat` 必须在 `Run` 开头那次 `heartbeatPass` 之前就绪，这样首个心跳响应里的指令也能触发立即探测。强制心跳不做 `hbTicker.Reset`。

**`heartbeatPass`**（签名不变）：

1. 取指标后，在锁内决定本次是否强制探测：
   - `probe := pending && time.Since(last) >= publicIPRefreshMinInterval`；成立则 `pending = false`、`last = now`。
     限频窗口内的 `pending` 保留，交给之后的常规心跳。
   - `refreshed := probe || ackPending`；`ackPending = refreshed`。
2. 组装请求时：`l.publicIP != nil` 且 `probe` 为真 → 先 `l.publicIP.Invalidate()`，再照旧 `Get` / `Get6`。
   `req.PublicIPRefreshed = refreshed`（没有 provider 时也回报，表示无事可做但已完成）。
3. `client.Heartbeat` 失败：保持 `ackPending`，下一次心跳用（已更新的）缓存值补报；成功后在锁内清 `ackPending`。
4. 响应处理末尾：`if resp.RefreshPublicIP { l.requestPublicIPRefresh(time.Now()) }`。

**`requestPublicIPRefresh(now)`**：锁内置 `pending = true`；若 `now - last >= publicIPRefreshMinInterval` 则取出 `nudgeHeartbeat` 并在解锁后调用，否则不唤醒（等常规心跳）。

**新增 `HeartbeatOnce(ctx)`**：与 `SyncOnce` / `TelemetryOnce` 同构，供 e2e 与测试驱动。

### 4.4 为什么不会形成死循环

- 正常面板：标记送达即清除，一次管理员请求最多触发一次强制探测。
- 异常面板（每个响应都带 `refresh_public_ip`）：上一次强制探测后 5 秒内到达的指令只置位 `pending`、不唤醒，循环退回「每个心跳周期至多一次探测」。探测本身若耗时超过 5 秒（两族各 5 秒超时），下一次强制探测要等上一次结束后才开始，间隔不会短于探测耗时。因此不会出现无间隔的心跳紧循环，对探测服务的请求频率有下限间隔。
- 指令不会被丢弃：限频窗口内的请求由后续常规心跳取走执行。最坏情况下页面需多等一个心跳周期（60 秒超时留有余量）。

## 5. 前端（`web/src`）

### 5.1 API 与类型

- `api/servers.ts`：
  `refreshServerPublicIp(serverId: number): Promise<{ queued: boolean }>` → `POST /api/servers/${serverId}/public-ip/refresh`（无请求体，与 `generateAgentKey` 同写法）。
- `api/types.ts`：`ServerDetail` 增加 `public_ip_refreshed_at: string | null`。

### 5.2 新组件 `components/ServerPublicIPRefreshButton.vue`

把「请求 + 等待 + 轮询」收进一个组件：`ServerDetailPage.vue` 已有 1500+ 行；且现有回归测试夹具只能加载 `components/` 下的 SFC。

- Props：`serverId: number`、`syncedAt: string | null`（页面当前持有的 `public_ip_refreshed_at`）。
- Emits：`updated(server: ServerDetail)`。
- 依赖：`refreshServerPublicIp`、`getServer`（`@/api/servers`）、`ApiError` / `errorMessage`（`@/api/http`）、`useToastStore`、`RefreshCw`（lucide）。
- 常量：轮询间隔 `2500ms`，等待上限 `60000ms`（默认心跳周期 30 秒 + 两族探测各最多 5 秒 + 余量）。

流程：

1. 点击（进行中则忽略）：`generation += 1`，记下 `before = props.syncedAt`，`refreshing = true`。
2. 调 `refreshServerPublicIp`。
   - `409`：说明已有一个请求在等 Agent，直接加入等待。
   - 其它失败：`toast.show(errorMessage(err), 'danger')`，结束。
3. 轮询 `getServer(serverId)`，每次成功都 `emit('updated', detail)` 让卡片即时刷新：
   - `detail.public_ip_refreshed_at` 非空且不等于 `before` → 结束，`toast.show('公网 IPv4 / IPv6 已同步', 'success')`。
   - 请求失败（瞬时）→ 继续，直到截止时间。
   - 超过截止时间 → 结束，`toast.show('Agent 未响应公网 IP 同步，请确认 Agent 在线且为最新版本')`。
4. 卸载：`generation += 1`、清定时器、`refreshing = false`。每次异步返回都先判断 `seq !== generation || unmounted`，陈旧的结果直接丢弃（不 emit、不提示、不重排）。写法对齐 `ServerDetectionsPanel.vue` 的 `generation` / `unmounted` 守卫与 `setTimeout` 链。

按钮：`.btn.ghost.small` + `RefreshCw`（进行中加 scoped `.spin`，与 `user/UserVisits.vue` 一致），文案「刷新」/「同步中…」，`:disabled="refreshing"`，`title` 与 `aria-label` 为「让 Agent 重新探测公网 IPv4 / IPv6」。不做离线禁用：离线时请求会保留到 Agent 重连（与「线路检测」对离线服务器的处理一致），超时提示已覆盖该场景。

### 5.3 `pages/ServerDetailPage.vue`

「网络与标识」卡片头右侧用共享原语 `.card-head-actions` 包住地区徽标与新按钮：

```html
<div class="card-head-actions">
  <span v-if="server.region" class="flag-badge">{{ regionCode(server.region, server.name) }}</span>
  <ServerPublicIPRefreshButton
    :key="server.id"
    :server-id="server.id"
    :synced-at="server.public_ip_refreshed_at"
    @updated="server = $event"
  />
</div>
```

`:key="server.id"` 保证切换服务器时组件重新挂载（旧实例卸载即取消等待）。`updated` 直接整体替换 `server`，不经过页面的 `load()`，因此不触碰 `loading` / `error`，也不会干扰与 `loadAgentKey()` 共用的 `loadSeq`。

## 6. 访问统计默认 30 天

| 位置 | 改动 |
|---|---|
| `web/src/pages/VisitsPage.vue:44` | `topRange` 默认 `'7'` → `'30'` |
| `web/src/components/user/UserVisits.vue:34` | 同上 |
| `web/src/pages/SettingsPage.vue:29` | 表单默认 `retention_visit_days: 7` → `30` |
| `internal/web/web.go:300` | `settingInt(raw, settingRetentionVisit, 7, 1)` → `30` |
| `internal/janitor/janitor.go:100` | `j.daysSetting(ctx, settingRetentionVisit, 7)` → `30` |

- 7 / 90 天选项保留；`GET /api/visits/top` 的 `days` 缺省值保持 7（前端始终显式传参）。
- 不改写已落库的值。注意设置页保存时总是提交全部字段，所以「库里存了 7」只说明管理员保存过设置页；这类部署升级后需在设置页手动改为 30。

## 7. 兼容性、运维与回滚

| 组合 | 行为 |
|---|---|
| 新面板 + 旧 Agent | Agent 忽略 `refresh_public_ip`；请求被送达并清除；页面 60 秒后提示未响应。心跳不受影响。 |
| 旧面板 + 新 Agent | 响应无 `refresh_public_ip`，Agent 不动作；心跳里的 `public_ip_refreshed` 被旧面板忽略。 |
| 面板重启 | 待送达标记与完成时间丢失；页面重新加载后 `public_ip_refreshed_at` 为 `null`，再点一次即可。 |

- 无数据迁移、无配置变更；回滚 = 整体 revert。
- Agent 需升级后该功能才生效，超时提示已引导用户确认 Agent 版本。
- `retention.visit_days` 默认值变大后，未显式配置的部署 `visit_records` 最多保留约 4 倍时长的数据（清理仍分批执行）。

## 8. 取舍

- **心跳响应标记 vs 复用检测任务框架**：检测框架需要新增检测类型、repo 完成事务、TS 类型与标签、面板轮询状态，且结果仍要另开一条「写 `servers.observed_*`」的路径；心跳标记改动小、不建表，并复用现有的观测值写入路径。代价是请求与完成时间不持久化、没有任务历史——对一次性的缓存刷新足够。
- **完成回报 vs 定时盲轮询**：公网 IP 多数情况下刷新前后不变，无法靠比较值判断完成；固定时长的转圈体验差，也无法区分「旧版 Agent」与「已完成」。一个可选的回报字段换来确定的完成信号与诚实的失败提示。
- **进程内状态 vs 数据库列**：待送达标记丢失的后果只是「再点一次」，不值得一条迁移及其连带的列清单测试。
- **Agent 侧限频**：正常面板不会触发，但「响应触发立即请求」是典型的循环隐患，5 秒窗口以很小代价封住最坏情况。
- **`/api/visits/top` 缺省值不动**：改它属于接口契约变更，而界面始终显式传 `days`，收益为零。
