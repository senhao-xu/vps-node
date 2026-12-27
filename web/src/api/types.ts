export type UserStatus = 'active' | 'disabled' | 'expired'
export type ServerStatus = 'active' | 'disabled' | 'offline'
export type NodeStatus = 'active' | 'disabled'
export type Protocol = 'shadowsocks' | 'vless' | 'trojan' | 'vmess' | 'naive' | 'hysteria2' | 'anytls' | 'socks' | 'http' | 'snell'
export type SnellMode = 'default' | 'unshaped' | 'unsafe-raw'
export type TrafficBucket = 'minute' | 'hour' | 'day'
export type UserExpiryFilter = 'valid' | 'expired'

export type Admin = {
  id: number
  username: string
}

export type SetupStatus = {
  required: boolean
}

export type Paged<T> = {
  items: T[]
  total: number
  page: number
  page_size: number
}

export type TrafficResetMode = 'none' | 'monthly_calendar' | 'monthly_anniversary' | 'yearly'

/** Where a user's traffic params come from: own values or the group template. */
export type TrafficSource = 'custom' | 'group'

export type User = {
  id: number
  uuid: string
  username: string
  status: UserStatus
  transfer_enable: number
  u: number
  d: number
  used_bytes: number
  speed_limit: number
  device_limit: number
  online_count: number
  last_online_at: string | null
  started_at: string | null
  expires_at: string | null
  traffic_reset_mode: TrafficResetMode
  next_reset_at: string | null
  last_reset_at: string | null
  reset_count: number
  node_count: number
  /** Permission groups the user belongs to (at most one). */
  group_ids: number[]
  /** custom = own traffic fields; group = materialized from the group template. */
  traffic_source: TrafficSource
  created_at: string
}

export type UserDetail = User & {
  remaining_bytes: number
  used_percent: number
}

export type UserCreated = UserDetail & {
  token: string
  subscription_url: string
}

export type NodeRef = {
  id: number
  name: string
}

export type Hy2Backend = 'auto' | 'nftables' | 'iptables' | 'manual'
export type Hy2HopMode = 'auto' | 'custom' | 'manual'

export type Hy2Status = {
  backend: string
  ipv4: boolean
  ipv6: boolean
  error?: string
  rules?: Hy2Rule[]
}

/** Panel 预期下发给 Agent 的 HY2 转发规则（仅启用中的托管节点）。 */
export type Hy2Rule = { node_id: number; start: number; end: number; port: number }

export type ServerRef = NodeRef & {
  ip: string
  ipv6: string
  observed_ip: string
  observed_ipv6: string
  hy2_backend?: Hy2Backend
  hy2_status?: Hy2Status
}

export type HealthConfig = {
  interval_minutes: number
  fail_after: number
  recover_after: number
  auto_hide: boolean
  notify: boolean
}

export type NodeHealth = HealthConfig & {
  checked_at: number
  due: number
  down: boolean
  streak: number
  mode: string
  error: string
  latency_ms: number
  loss: number | null
  week: number | null
  month: number | null
  history?: { at: number; ok: boolean; latency_ms: number; loss: number | null }[]
}

export type NodeBrief = {
  health?: NodeHealth
  id: number
  server_id: number
  address: string
  ipv6_enabled: boolean
  ipv6_address: string
  name: string
  protocol: Protocol
  sni: string
  port: number
  rate: number
  tags: string[]
  status: NodeStatus
  created_at: string
  server: ServerRef
  /** Effective server status; only present on the node list response. */
  server_status?: ServerStatus
  /**
   * Effective traffic-split policy of the node (first enabled ruleset in
   * position order containing it); absent = direct.
   */
  routing_ruleset?: RoutingRulesetRef
}

export type RoutingRulesetRef = {
  id: number
  name: string
  enabled: boolean
}

export type NodeDetail = NodeBrief & {
  user_count: number
  online_users: number
  server: ServerRef
  settings?: NodeSettings
}

export type NodeShare = {
  node_id: number
  user_id: number
  /** Whether the chosen user is currently authorized on the node. */
  authorized: boolean
  /** Share link(s) built with the user's credentials (primary, plus IPv6 when enabled). */
  links: string[]
}

export type UserNodes = {
  /** Direct (per-user) node grants; editable. */
  node_ids: number[]
  /** Nodes inherited from the user's permission groups; read-only here. */
  group_node_ids: number[]
  nodes: NodeBrief[]
}

export type NodeUsers = {
  /** Users directly authorized on the node; editable. */
  user_ids: number[]
  /** Users reaching the node through a permission group; read-only here. */
  group_user_ids: number[]
  users: User[]
}

export type Group = {
  id: number
  name: string
  description: string
  node_ids: number[]
  custom_node_ids: number[]
  /** Per-source entry whitelists; only non-empty whitelists are echoed (absent = all entries). */
  custom_node_entries: CustomNodeEntrySelection[]
  /** Traffic template; group-source members materialize these four values. */
  transfer_enable: number
  traffic_reset_mode: TrafficResetMode
  speed_limit: number
  device_limit: number
  user_count: number
  created_at: string
  updated_at: string
}

export type GroupInput = {
  name: string
  description?: string
  node_ids: number[]
  custom_node_ids: number[]
  /** Omitted clears every entry whitelist (full-replace contract). */
  custom_node_entries?: CustomNodeEntrySelection[]
  transfer_enable?: number
  traffic_reset_mode?: TrafficResetMode
  speed_limit?: number
  device_limit?: number
}

export type GroupUsers = {
  user_ids: number[]
  users: User[]
}

export type UserGroups = {
  group_ids: number[]
  groups: Group[]
}

export type OnlineDevice = {
  node_id: number
  server_id: number
  ip: string
  online: number
  last_seen_at: string
}

export type OnlineDevices = {
  items: OnlineDevice[]
}

export type Visit = {
  id: number
  user_id: number
  username: string
  node_id: number
  node_name: string
  server_id: number
  server_name: string
  dest_host: string
  dest_port: number
  network: string
  client_ip: string
  upload: number
  download: number
  created_at: string
  /** Service display name (e.g. "Telegram"); only present when dest_host is an IP inside a known service range. */
  service?: string
  /** Service range key (e.g. "telegram"); always paired with `service`. */
  service_key?: string
}

export type TopHost = {
  dest_host: string
  hits: number
  upload: number
  download: number
  total: number
  /** Merged service row only; `dest_host` is then the placeholder key `service:<service_key>`. */
  service?: string
  service_key?: string
  /** Member IPs folded into a merged service row, ordered by the current metric. */
  hosts?: string[]
}

export type TrafficPoint = {
  bucket_start: string
  upload_bytes: number
  download_bytes: number
}

export type TrafficSeries = {
  total_upload_bytes: number
  total_download_bytes: number
  series: TrafficPoint[]
}

export type TrafficQueryParams = {
  from?: string | null
  to?: string | null
  bucket?: TrafficBucket
}

export type BillingCycle = 'monthly' | 'quarterly' | 'semiannual' | 'yearly' | 'one_time'
export type TrafficAccounting = 'sum' | 'max'

export type AgentUpdateState = 'queued' | 'downloading' | 'restarting' | 'success' | 'failed' | 'rolled_back' | 'cancelled'

export type AgentUpdate = {
  eligible: boolean
  reason?: string
  state?: AgentUpdateState
  error?: string
}

export type AgentUpdateRequest = { ids: number[]; target_version: string }
export type AgentUpdateResult = { queued: number; skipped: number }

export type Activity = {
  tcp: number
  udp: number
  network?: { tx: number; rx: number; load: number }
}

export type Server = ServerRef & {
  activity?: Activity
  revision: number
  applied_revision: number | null
  agent_stopped: boolean
  config_status: 'applied' | 'disabled' | 'offline' | 'pending' | 'unknown' | 'apply_error' | 'sync_error'
  last_sync_at: number
  last_sync_error: string
  config_generation_mismatch: boolean
  hy2_backend: Hy2Backend
  notes: string
  public_visible: boolean
  offline_notify: boolean
  traffic_accounting: TrafficAccounting
  traffic_reset_day: number
  billing_cycle: BillingCycle
  monthly_upload_bytes: number
  monthly_download_bytes: number
  monthly_used_bytes: number
  region: string
  price_cents: number
  price_currency: string
  traffic_limit_bytes: number
  traffic_used_bytes: number
  expires_at: string | null
  sort_order: number
  status: ServerStatus
  cpu_percent: number
  memory_percent: number
  disk_percent: number
  uptime_seconds: number
  agent_version: string
  agent_update?: AgentUpdate
  /** Serving panel's build version; "dev" or empty means unknown (mismatch check skips it). */
  panel_version: string
  /** True when the Agent runs other Agent code than this panel build (compared by Agent code digest, not version string). */
  agent_outdated: boolean
  /** Last config-apply error reported via Agent heartbeat; empty string = no error. */
  last_apply_error: string
  last_seen_at: string | null
  node_count: number
  online_users: number
  created_at: string
}

export type AgentInfo = {
  id: number
  version: string
  last_seen_at: string | null
  connected_at: string | null
}

export type ServerDetail = Server & {
  agent: AgentInfo | null
  nodes: NodeBrief[]
  hy2_rules?: Hy2Rule[]
  /**
   * When the agent last completed an on-demand public IP refresh (RFC3339Nano,
   * UTC). Null until the first one in the current panel process.
   */
  public_ip_refreshed_at: string | null
}

export type CreateServerResult = Server & { agent_key: string }

export type Dashboard = {
  users_total: number
  users_online: number
  servers_total: number
  servers_online: number
  servers_offline: number
  servers_disabled: number
  servers_pending: number
  nodes_total: number
  nodes_online: number
  connections_current: number
  groups_total: number
  traffic_today_bytes: number
  devices_current: number
}

export type DashboardUserTrafficRange = 'today' | 'total'

export type DashboardUserNodeTraffic = {
  node_id: number
  node_name: string
  server_id: number
  server_name: string
  upload_bytes: number
  download_bytes: number
  total_bytes: number
}

export type DashboardUserTrafficItem = {
  user_id: number
  username: string
  status: UserStatus
  transfer_enable: number
  upload_bytes: number
  download_bytes: number
  total_bytes: number
  nodes: DashboardUserNodeTraffic[]
}

export type DashboardUserTraffic = {
  range: DashboardUserTrafficRange
  items: DashboardUserTrafficItem[]
}

export type BackupPreview = {
  format_version: number
  panel_version: string
  created_at: string
  counts: Record<string, number>
  digest: string
  confirmation: string
  expires_at: string
}

export type BackupRestoreResult = {
  safety_backup: string
}

export type SafetyBackupItem = {
  name: string
  size: number
  created_at: string
}

export type OfflineNotificationChannel = 'off' | 'webhook' | 'telegram'

export type OfflineNotificationInput =
  | { channel: 'off' }
  | { channel: 'webhook'; webhook_url: string }
  | { channel: 'telegram'; bot_token: string; chat_id: string }

export type AlertRules = {
  server_offline: boolean
  server_traffic_threshold: number
  server_expiry_days: number
  cert_expiry_days: number
  subscription_burst: boolean
  user_quota_exhausted: boolean
}

export type Settings = {
  public_status: boolean
  retention_aggregate_days: number
  retention_visit_days: number
  retention_visit_aggregate_days: number
  collection_visits: boolean
  server_offline_after_seconds: number
  offline_notification_channel: OfflineNotificationChannel
  alert_rules?: AlertRules
  subscribe_urls: string
  subscribe_path: string
  subscribe_name: string
  clash_meta_template: string
  sing_box_template: string
}

export type SettingsUpdateInput = Partial<Omit<Settings, 'offline_notification_channel'>> & {
  offline_notification?: OfflineNotificationInput
}

export type TLSCertificate = {
  id: number
  name: string
  domains: string[]
  issuer: string
  not_before: string
  not_after: string
  node_count: number
  node_ids: number[]
  created_at: string
  updated_at: string
}

export type TLSCertificateApplyError = {
  node_id: number
  node_name: string
  error: string
}

export type Subscription = { configured: boolean; url: string | null }

export type AgentKeyResult = {
  agent_key: string
}

export type RealityKeypair = {
  private_key: string
  public_key: string
  short_id: string
}

export type RealitySettingsInput = {
  server_name?: string
  server_port?: number
  public_key?: string
  short_id?: string
  allow_insecure?: boolean
}

export type TLSSettingsInput = {
  server_name?: string
  allow_insecure?: boolean
}

export type Hysteria2BandwidthInput = {
  up?: number
  down?: number
}

export type Hysteria2ObfsInput = {
  open?: boolean
  type?: string
  password?: string
}

/**
 * Public `protocol_settings` shape echoed by `GET /api/nodes/{id}`. Secret material
 * (vless `private_key`, TLS `certificate`/`private_key`, server `password`) is
 * encrypted at rest and never echoed.
 */
export type NodeSettings = {
  cert_id?: number
  // shadowsocks
  cipher?: string
  obfs?: string | Hysteria2ObfsInput
  obfs_settings?: Record<string, unknown>
  plugin?: string
  plugin_opts?: string
  // vless
  tls?: number | TLSSettingsInput
  tls_settings?: Record<string, unknown>
  reality_settings?: RealitySettingsInput
  flow?: string
  network?: string
  network_settings?: Record<string, unknown>
  multiplex?: Record<string, unknown>
  utls?: Record<string, unknown>
  // hysteria2
  version?: number
  bandwidth?: Hysteria2BandwidthInput
  hop_mode?: Hy2HopMode
  hop_interval?: string
  // anytls
  padding_scheme?: string | string[]
  // snell (psk is secret material and is never echoed; only the plain mode is)
  mode?: SnellMode
}

/** Exit target of a routing rule or of a ruleset default. */
export type RoutingExit =
  | { type: 'direct' }
  | { type: 'warp' }
  | { type: 'managed'; node_id: number }
  | { type: 'custom'; custom_node_id: number; entry_key: string }
  /** 规则级出口：命中后节点直接拒绝连接，不渲染任何 outbound。默认出口不接受。 */
  | { type: 'reject' }

/** One ordered routing rule: matchers are OR-ed, first matching rule wins. */
export type RoutingRule = {
  exit: RoutingExit
  domains_suffix: string[]
  rule_sets: string[]
  geoip: string[]
  ip_cidr: string[]
  ip_is_private: boolean
}

/**
 * One traffic-split policy. A node's effective policy is the first enabled
 * ruleset in position order containing it; unbound nodes route directly.
 */
export type RoutingRuleSet = {
  id: number
  name: string
  enabled: boolean
  position: number
  node_ids: number[]
  default_exit: RoutingExit
  rules: RoutingRule[]
  created_at: string
  updated_at: string
}

export type CreateRoutingRuleSetInput = {
  name: string
  enabled?: boolean
  node_ids?: number[]
  default_exit: RoutingExit
  rules?: RoutingRule[]
}

/** Put /routing-rulesets/order payload: list order assigns positions. */
export type ReorderRoutingRuleSetsInput = {
  ids: number[]
}

/**
 * Xboard-style nested `protocol_settings` payload. The shape is a superset of the
 * per-protocol sections so the form can build one typed object; the panel validates
 * the resulting object against the protocol-specific allowlist.
 */
export type NodeSettingsInput = NodeSettings & {
  // shared encrypted material / optional password
  password?: string
  certificate?: string
  private_key?: string
  // snell shared psk (secret, never echoed back)
  psk?: string
}

export type CreateUserInput = {
  username: string
  transfer_enable?: number
  speed_limit?: number
  device_limit?: number
  traffic_reset_mode?: TrafficResetMode
  traffic_source?: TrafficSource
  started_at?: string | null
  expires_at?: string | null
  node_ids?: number[]
  group_ids?: number[]
}

export type UpdateUserInput = {
  status?: UserStatus
  username?: string
  transfer_enable?: number
  speed_limit?: number
  device_limit?: number
  traffic_reset_mode?: TrafficResetMode
  traffic_source?: TrafficSource
  started_at?: string | null
  expires_at?: string | null
}

export type BatchUserStatusResult = {
  updated: number
  missing_ids: number[]
}

export type BatchUserDeleteResult = {
  deleted: number
  missing_ids: number[]
}

export type ServerInventoryInput = {
  hy2_backend?: Hy2Backend
  notes?: string
  public_visible?: boolean
  offline_notify?: boolean
  ipv6?: string
  traffic_accounting?: TrafficAccounting
  traffic_reset_day?: number
  billing_cycle?: BillingCycle
  ip?: string
  region?: string
  price_cents?: number
  price_currency?: string
  traffic_limit_bytes?: number
  expires_at?: string | null
}

export type CreateServerInput = ServerInventoryInput & {
  name: string
}

export type UpdateServerInput = ServerInventoryInput & {
  name?: string
  status?: ServerStatus
}

export type CreateNodeInput = {
  server_id: number
  address: string
  ipv6_enabled?: boolean
  ipv6_address?: string
  name: string
  protocol: Protocol
  port: number
  rate?: number
  tags?: string[]
  settings?: NodeSettingsInput
  certificate_id?: number
}

export type UpdateNodeInput = {
  address?: string
  ipv6_enabled?: boolean
  ipv6_address?: string
  name?: string
  protocol?: Protocol
  port?: number
  rate?: number
  tags?: string[]
  settings?: NodeSettingsInput
  certificate_id?: number
  status?: NodeStatus
}

export type NodeBatchSkip = {
  id: number
  name: string
  reason: string
}

export type BatchNodeStatusResult = {
  updated: number
  skipped: NodeBatchSkip[]
  missing_ids: number[]
}

export type BatchNodeRateResult = {
  updated: number
  missing_ids: number[]
}

export type BatchNodeDeleteResult = {
  deleted: number
  skipped: NodeBatchSkip[]
  missing_ids: number[]
}

export type CustomNodeSourceType = 'links' | 'subscription'

export type CustomNodeTraffic = {
  upload_bytes: number
  download_bytes: number
  used_bytes: number
  total_bytes: number
  expires_at: string | null
}

export type CustomNode = {
  id: number
  name: string
  source_type: CustomNodeSourceType
  user_agent: string
  insecure_skip_verify: boolean
  auto_refresh_enabled: boolean
  auto_refresh_interval_minutes: number
  status: NodeStatus
  has_cache: boolean
  fetched_at: string | null
  traffic: CustomNodeTraffic | null
  created_at: string
  updated_at: string
}

export type CustomNodeResult = CustomNode & { warnings?: string[] }

export type CustomNodeEntry = {
  /** Stable per-entry identifier (HMAC-SHA256 hex over the connection params). */
  key: string
  name: string
  original_name: string
  type: string
  server: string
  original_server: string
  port: number
  /** Whether sing-box can use this entry with its current connection options. */
  chain_supported: boolean
  has_override: boolean
}

export type CustomNodeEntries = {
  source_type: CustomNodeSourceType
  has_cache: boolean
  fetched_at: string | null
  traffic: CustomNodeTraffic | null
  entries: CustomNodeEntry[]
  skipped?: string[]
}

export type UpdateCustomNodeEntryInput = {
  name: string
  server: string
}

export type CustomNodeShare = {
  source_type: CustomNodeSourceType
  has_cache: boolean
  fetched_at: string | null
  /** Clash `proxies` fragment rendered from the source's convertible entries. */
  clash: string
  /** Plaintext share links, one per line (V2 native). Empty for Clash-only upstreams. */
  links: string[]
  skipped?: string[]
}

export type CustomNodeContent = {
  /** Decrypted original input: raw link text for `links`, the source URL for `subscription`. */
  content: string
}

export type CreateCustomNodeInput = {
  name: string
  source_type: CustomNodeSourceType
  content: string
  user_agent?: string
  insecure_skip_verify?: boolean
  auto_refresh_enabled?: boolean
  auto_refresh_interval_minutes?: number
}

export type UpdateCustomNodeInput = {
  name?: string
  content?: string
  status?: NodeStatus
  user_agent?: string
  insecure_skip_verify?: boolean
  auto_refresh_enabled?: boolean
  auto_refresh_interval_minutes?: number
}

export type CustomNodeEntrySelection = {
  custom_node_id: number
  entry_keys: string[]
}

export type UserCustomNodes = {
  custom_node_ids: number[]
  custom_nodes: CustomNode[]
  /** Entry whitelists; only sources with a non-empty whitelist are listed. */
  custom_node_entries: CustomNodeEntrySelection[]
  /** Sources inherited from permission groups (read-only here). */
  group_custom_node_ids: number[]
  /** Per-source entry scope the user's permission groups impose (absent = all entries). */
  group_custom_node_entries: CustomNodeEntrySelection[]
}

export type DetectionType = 'ip' | 'unlock' | 'back_route' | 'sni'

export type DetectionRunState = 'pending' | 'running' | 'completed' | 'failed'

export type DetectionRun = {
  id: number
  type: DetectionType
  state: DetectionRunState
  error: string
  params?: { source?: string; hosts?: string[] }
  requested_at: string | null
  started_at: string | null
  finished_at: string | null
}

export type IPDetectionResult = {
  source: string
  ip: string
  asn: string
  as_org: string
  country: string
  city: string
  ip_type: string
  native: string
  latitude: number
  longitude: number
  detected_at: string
}

export type UnlockStatus = 'true' | 'false' | 'reject' | 'unknown'

export type UnlockDetectionResult = {
  platform: string
  status: UnlockStatus
  region: string
  detected_at: string | null
}

export type BackRouteDetectionResult = {
  /** One of 'shanghai' | 'beijing' | 'guangzhou' (fixed city order). */
  city: string
  /** Line classification per carrier, e.g. 'CN2 GIA' | '9929' | 'CMIN2' | '检测失败' | ''. */
  telecom: string
  unicom: string
  mobile: string
  detected_at: string
}

export type SNIDetectionResult = {
  host: string
  /** 'ok' (recommended) | 'warn' (usable with caveats, see notes) | 'fail'. */
  status: 'ok' | 'warn' | 'fail'
  tls_version: string
  alpn: string
  http_status: number
  redirect_host: string
  /** One of 'Direct' | 'CF' | 'Akamai' | 'Fastly' | 'CloudFront' | 'EntCDN' | ''. */
  cdn: string
  notes: string
  rtt_ms: number
  detected_at: string | null
}

export type DetectionsOverview = {
  epoch: number
  runs: DetectionRun[]
  ip: IPDetectionResult[]
  /** Latest snapshot per platform (ordered by platform name). */
  unlock: UnlockDetectionResult[]
  /** Latest snapshot per city (fixed order shanghai/beijing/guangzhou). */
  back_route: BackRouteDetectionResult[]
  /** Latest snapshot per REALITY target host (ok first, then ascending rtt). */
  sni: SNIDetectionResult[]
}

export type RunDetectionInput = {
  params?: { source?: string; hosts?: string[] }
}

export type WarpAccountStatus = 'active' | 'paused' | 'revoked'

export type WarpAccountProbe = {
  server_id: number | null
  server_name: string
  status: 'ok' | 'fail'
  warp_mode: 'on' | 'plus' | 'off' | ''
  exit_ip: string
  loc: string
  colo: string
  rtt_ms: number
  error: string
  checked_at: string
}

export type WarpProbeRun = {
  id: number
  state: DetectionRunState
  server_id: number
  requested_at: string
}

export type WarpAccount = {
  id: number
  name: string
  device_id: string
  reserved: string
  address_v4: string
  address_v6: string
  peer_public_key: string
  endpoint: string
  endpoint_port: number
  status: WarpAccountStatus
  has_license: boolean
  /** 机器级绑定（一机一账户一隧道）；null = 空闲池。 */
  server_id: number | null
  probe: WarpAccountProbe | null
  probe_run: WarpProbeRun | null
  created_at: string
  updated_at: string
}

export type CreateWarpAccountInput = {
  name: string
  /** 创建即绑定到机器（一台服务器至多一个 WARP 隧道）。 */
  server_id: number
  /** wgcf-profile.conf 或 wgcf-identity.json 文本；字段显式给出时优先于解析值。 */
  profile?: string
  private_key?: string
  access_token?: string
  license_key?: string
  client_id?: string
  reserved?: string
  address_v4?: string
  address_v6?: string
  peer_public_key?: string
  endpoint?: string
  endpoint_port?: number
}

export type UpdateWarpAccountInput = {
  name?: string
  status?: WarpAccountStatus
  license_key?: string
  client_id?: string
  /** 三态：缺省保持绑定，null 释放回池，正数改绑（每服务器唯一）。 */
  server_id?: number | null
}
