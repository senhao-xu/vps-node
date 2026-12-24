import type { Hy2Backend, Hy2Status } from '@/api/types'

const backendLabels: Record<string, string> = {
  auto: '自动检测',
  nftables: 'nftables',
  iptables: 'iptables',
  'iptables-nft': 'iptables-nft',
  'iptables-legacy': 'iptables-legacy',
  manual: '手动管理',
}

export function hy2BackendLabel(backend = 'auto'): string {
  return backendLabels[backend] || backend || backendLabels.auto
}

export function hy2BackendMatches(backend: Hy2Backend = 'auto', status?: Hy2Status): boolean {
  const reported = status?.backend
  if (backend === 'manual' || !reported) return false
  if (reported === 'nftables') return backend !== 'iptables'
  return backend !== 'nftables' && ['iptables', 'iptables-nft', 'iptables-legacy'].includes(reported)
}
