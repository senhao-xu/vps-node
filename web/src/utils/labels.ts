import type {
  CustomNodeSourceType,
  DetectionRunState,
  DetectionType,
  NodeStatus,
  Protocol,
  ServerStatus,
  User,
  UserStatus,
  UnlockStatus,
} from '@/api/types'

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

export function serverStatusInfo(status: ServerStatus): StatusInfo {
  switch (status) {
    case 'active':
      return { label: '在线', tone: 'success' }
    case 'offline':
      return { label: '离线', tone: 'muted' }
    case 'disabled':
      return { label: '已禁用', tone: 'warning' }
    default:
      return { label: status, tone: 'muted' }
  }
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

export const SHADOWSOCKS_METHODS = [
  '2022-blake3-aes-128-gcm',
  '2022-blake3-aes-256-gcm',
] as const
