import type { Protocol } from '@/api/types'

const AVATAR_TONES = [
  'var(--color-accent)',
  'var(--color-info)',
  'var(--color-success)',
  'var(--color-badge-purple)',
  'var(--color-warning)',
  'var(--color-danger)',
  'var(--color-avatar-ink)',
] as const

export function hashIndex(seed: string | number, modulo: number): number {
  const str = String(seed)
  let h = 0
  for (let i = 0; i < str.length; i += 1) {
    h = (h * 31 + str.charCodeAt(i)) >>> 0
  }
  return h % modulo
}

export function avatarColor(seed: string | number): string {
  return AVATAR_TONES[hashIndex(seed, AVATAR_TONES.length)] ?? 'var(--color-primary)'
}

export function nameInitials(name: string): string {
  const cleaned = name.trim()
  if (!cleaned) return '??'
  return cleaned.slice(0, 2).toUpperCase()
}

export function regionCode(region?: string | null, fallbackName?: string): string {
  const raw = (region ?? '').trim()
  if (raw) {
    const ascii = raw.match(/[A-Za-z]{2,3}/)
    if (ascii) return ascii[0].toUpperCase().slice(0, 2)
    return raw.slice(0, 2).toUpperCase()
  }
  const name = (fallbackName ?? '').trim()
  const prefix = name.match(/^[A-Za-z]{2,3}/)
  if (prefix) return prefix[0].toUpperCase().slice(0, 2)
  return name.slice(0, 2).toUpperCase() || 'SV'
}

export function protocolShortLabel(protocol: Protocol): string {
  switch (protocol) {
    case 'shadowsocks':
      return 'SS-2022'
    case 'trojan':
      return 'Trojan'
    case 'vmess':
      return 'VMess'
    case 'naive':
      return 'NaiveProxy'
    case 'vless':
      return 'VLESS'
    case 'hysteria2':
      return 'HY2'
    case 'anytls':
      return 'AnyTLS'
    case 'snell':
      return 'Snell'
    case 'socks':
      return 'SOCKS5'
    case 'http':
      return 'HTTP'
    default:
      return protocol
  }
}

export function protocolClass(protocol: Protocol): string {
  return `proto-badge p-${protocol}`
}
