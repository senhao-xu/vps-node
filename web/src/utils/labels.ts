import type {
  CustomNodeSourceType,
  DetectionRunState,
  DetectionType,
  NodeStatus,
  Protocol,
  Server,
  ServerStatus,
  SNIDetectionResult,
  TrafficResetMode,
  User,
  UserStatus,
  UnlockStatus,
} from '@/api/types'
import type { QuotaUnit } from '@/utils/format'

export type Tone = 'success' | 'warning' | 'danger' | 'muted' | 'primary' | 'purple'

export interface StatusInfo {
  label: string
  tone: Tone
}

export function userStatusInfo(status: UserStatus): StatusInfo {
  switch (status) {
    case 'active':
      return { label: '正常', tone: 'success' }
    case 'disabled':
      return { label: '已禁用', tone: 'danger' }
    case 'expired':
      return { label: '已过期', tone: 'warning' }
    default:
      return { label: status, tone: 'muted' }
  }
}

export function displayUserStatus(user: Pick<User, 'status' | 'expires_at'>): StatusInfo {
  if (user.status === 'disabled') return userStatusInfo('disabled')
  if (user.expires_at) {
    const time = new Date(user.expires_at).getTime()
    if (!Number.isNaN(time) && time <= Date.now()) return userStatusInfo('expired')
  }
  return userStatusInfo(user.status)
}

export function serverDisplayStatus(server: Pick<Server, 'status' | 'last_seen_at'>): ServerStatus | 'pending' {
  return server.status === 'offline' && !server.last_seen_at ? 'pending' : server.status
}

export function serverStatusInfo(status: ServerStatus | 'pending'): StatusInfo {
  switch (status) {
    case 'active':
      return { label: '在线', tone: 'success' }
    case 'offline':
      return { label: '离线', tone: 'muted' }
    case 'pending':
      return { label: '未连接', tone: 'muted' }
    case 'disabled':
      return { label: '已禁用', tone: 'warning' }
    default:
      return { label: status, tone: 'muted' }
  }
}

export const VERSION_MISMATCH_HINT = 'Agent 代码与面板不一致，建议重装/升级 Agent；仅版本号不同但代码一致时不算'

/** True when the agent version string differs from the panel's while the panel confirmed the Agent code is the same. */
export function sameAgentCodeDifferentVersion(server: {
  agent_version: string | null | undefined
  panel_version: string | null | undefined
  agent_outdated: boolean
}): boolean {
  // 代码是否一致由面板按 Agent 代码摘要判定（agent_outdated）；版本号不同只说明镜像不是同一次构建
  return (
    !server.agent_outdated &&
    !!server.agent_version &&
    !!server.panel_version &&
    server.panel_version !== 'dev' &&
    server.agent_version !== server.panel_version
  )
}

export function nodeStatusInfo(status: NodeStatus): StatusInfo {
  return status === 'active'
    ? { label: '启用', tone: 'success' }
    : { label: '停用', tone: 'warning' }
}

export function protocolLabel(protocol: Protocol): string {
  switch (protocol) {
    case 'shadowsocks':
      return 'Shadowsocks'
    case 'trojan':
      return 'Trojan'
    case 'vmess':
      return 'VMess'
    case 'naive':
      return 'NaiveProxy'
    case 'vless':
      return 'VLESS'
    case 'hysteria2':
      return 'Hysteria2'
    case 'anytls':
      return 'AnyTLS'
    case 'socks':
      return 'SOCKS5'
    case 'http':
      return 'HTTP'
    case 'snell':
      return 'Snell'
    default:
      return protocol
  }
}

export function customNodeSourceLabel(sourceType: CustomNodeSourceType): string {
  switch (sourceType) {
    case 'links':
      return '分享链接'
    case 'subscription':
      return '订阅链接'
    default:
      return sourceType
  }
}

export function detectionTypeLabel(type: DetectionType): string {
  switch (type) {
    case 'ip':
      return 'IP 检测'
    case 'unlock':
      return '流媒体解锁'
    case 'back_route':
      return '回程路由'
    case 'sni':
      return 'SNI 优选'
    default:
      return type
  }
}

export function detectionRunStateInfo(state: DetectionRunState): StatusInfo {
  switch (state) {
    case 'pending':
    case 'running':
      return { label: '进行中', tone: 'warning' }
    case 'completed':
      return { label: '已完成', tone: 'success' }
    case 'failed':
      return { label: '失败', tone: 'danger' }
    default:
      return { label: state, tone: 'muted' }
  }
}

export function ipDetectionTypeLabel(ipType: string): string {
  switch (ipType) {
    case 'isp':
      return '宽带'
    case 'hosting':
      return '机房'
    case 'mobile':
      return '移动网络'
    case 'proxy':
      return '代理'
    default:
      return '—'
  }
}

export function ipNativeInfo(native: string): StatusInfo {
  switch (native) {
    case 'native':
      return { label: '原生', tone: 'success' }
    case 'broadcast':
      return { label: '广播', tone: 'warning' }
    default:
      return { label: '未知', tone: 'muted' }
  }
}

export function unlockPlatformLabel(platform: string): string {
  switch (platform) {
    case 'netflix':
      return 'Netflix'
    case 'disney':
      return 'Disney+'
    case 'youtube_premium':
      return 'YouTube Premium'
    case 'chatgpt':
      return 'ChatGPT'
    case 'claude':
      return 'Claude'
    case 'gemini':
      return 'Gemini'
    default:
      return platform
  }
}

export function unlockStatusInfo(status: UnlockStatus): StatusInfo {
  switch (status) {
    case 'true':
      return { label: '可用', tone: 'success' }
    case 'false':
      return { label: '不可用', tone: 'danger' }
    case 'reject':
      return { label: '受限', tone: 'warning' }
    default:
      return { label: '未知', tone: 'muted' }
  }
}

export function sniStatusInfo(status: SNIDetectionResult['status']): StatusInfo {
  switch (status) {
    case 'ok':
      return { label: '推荐', tone: 'success' }
    case 'warn':
      return { label: '慎用', tone: 'warning' }
    default:
      return { label: '不可用', tone: 'danger' }
  }
}

export function sniCDNLabel(cdn: string): string {
  switch (cdn) {
    case 'Direct':
      return '源站直连'
    case 'CF':
      return 'Cloudflare（免费档）'
    case 'CloudFront':
      return 'CloudFront（免费档）'
    case 'Akamai':
      return 'Akamai'
    case 'Fastly':
      return 'Fastly'
    case 'EntCDN':
      return '企业级 CDN'
    default:
      return cdn || '—'
  }
}

export function cityLabel(city: string): string {
  switch (city) {
    case 'shanghai':
      return '上海'
    case 'beijing':
      return '北京'
    case 'guangzhou':
      return '广州'
    default:
      return city
  }
}

/**
 * Back-route line classification badge:
 * - green: premium lines (CN2 GIA / CTGGIA / 9929 / 10099 / CMIN2)
 * - amber: good lines (CN2 GT / AS4837 / CMI Basic)
 * - red: regular lines (163 / 169 / CMI)
 * - muted: 回程不可见 / unknown / failed / empty
 */
export function backRouteLineInfo(value: string): StatusInfo {
  switch (value) {
    case 'CN2 GIA':
    case 'CTGGIA':
    case '9929':
    case '10099':
    case 'CMIN2':
      return { label: value, tone: 'success' }
    case 'CN2 GT':
    case '4837':
    case 'CMI Basic':
      return { label: value, tone: 'warning' }
    case '163':
    case '169':
    case 'CMI':
      return { label: value, tone: 'danger' }
    case '回程不可见':
      return { label: value, tone: 'muted' }
    default:
      return { label: value || '未知', tone: 'muted' }
  }
}

export const SHADOWSOCKS_METHODS = [
  '2022-blake3-aes-128-gcm',
  '2022-blake3-aes-256-gcm',
] as const

export const SNELL_MODES = ['default', 'unshaped', 'unsafe-raw'] as const

export const TRAFFIC_RESET_MODE_OPTIONS: ReadonlyArray<{
  value: TrafficResetMode
  label: string
}> = [
  { value: 'none', label: '不重置' },
  { value: 'monthly_calendar', label: '每月 1 日（UTC）' },
  { value: 'monthly_anniversary', label: '每月订购日（UTC）' },
  { value: 'yearly', label: '每年 1 月 1 日（UTC）' },
]

export const QUOTA_UNIT_OPTIONS: ReadonlyArray<{ value: QuotaUnit; label: string }> = [
  { value: 'MB', label: 'MB' },
  { value: 'GB', label: 'GB' },
  { value: 'TB', label: 'TB' },
]

export function trafficResetModeLabel(mode: TrafficResetMode): string {
  return TRAFFIC_RESET_MODE_OPTIONS.find((option) => option.value === mode)?.label ?? '不重置'
}
