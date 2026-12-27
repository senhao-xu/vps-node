function safeDecodeURIComponent(value: string): string {
  try {
    return decodeURIComponent(value)
  } catch {
    return value
  }
}

/**
 * Extracts a bare subscription token from a raw token, a full subscription URL
 * (e.g. `https://panel.example.com/s/<token>?flag=clash-meta`), or a public
 * usage page URL (e.g. `https://panel.example.com/usage#<token>`).
 */
export function extractSubscriptionToken(raw: string): string {
  const trimmed = raw.trim()
  if (!trimmed) return ''

  if (trimmed.includes('://') || trimmed.startsWith('/')) {
    try {
      const parsed = new URL(trimmed, 'http://localhost')
      const hashToken = safeDecodeURIComponent(parsed.hash.replace(/^#\/?/, '').trim())
      if (hashToken) return hashToken
      const queryToken = parsed.searchParams.get('token')?.trim()
      if (queryToken) return queryToken
      const segments = parsed.pathname.split('/').filter(Boolean)
      const last = segments[segments.length - 1]
      if (last && last !== 'usage') {
        return safeDecodeURIComponent(last).trim()
      }
      return ''
    } catch {
      // Fall through to raw token handling below.
    }
  }

  return safeDecodeURIComponent(trimmed.replace(/^#\/?/, '').trim())
}

/**
 * Builds the fragment-based public traffic query link for a subscription URL or
 * raw token. Using the URL fragment keeps the secret token out of HTTP requests,
 * server access logs, and Referer headers.
 */
export function buildUsagePageUrl(subscriptionUrlOrToken: string, origin: string): string {
  const token = extractSubscriptionToken(subscriptionUrlOrToken)
  if (!token) return ''
  const base = origin.replace(/\/+$/, '')
  return `${base}/usage#${encodeURIComponent(token)}`
}

function toBase64(text: string): string {
  const bytes = new TextEncoder().encode(text)
  let binary = ''
  for (const byte of bytes) binary += String.fromCharCode(byte)
  return btoa(binary)
}

function appendQueryParam(rawUrl: string, key: string, value: string): string {
  if (!rawUrl) return ''
  const hashIndex = rawUrl.indexOf('#')
  const base = hashIndex >= 0 ? rawUrl.slice(0, hashIndex) : rawUrl
  const hash = hashIndex >= 0 ? rawUrl.slice(hashIndex) : ''
  const sep = base.includes('?') ? '&' : '?'
  return `${base}${sep}${encodeURIComponent(key)}=${encodeURIComponent(value)}${hash}`
}

export interface ClientImportLinks {
  clash: string
  shadowrocket: string
  singBox: string
  singBoxSubscriptionUrl: string
}

export function buildClientImportLinks(subscriptionUrl: string, profileName: string): ClientImportLinks {
  const singBoxSubscriptionUrl = appendQueryParam(subscriptionUrl, 'flag', 'sing-box')
  return {
    clash: `clash://install-config?url=${encodeURIComponent(subscriptionUrl)}`,
    shadowrocket: `shadowrocket://add/sub://${toBase64(subscriptionUrl)}`,
    singBoxSubscriptionUrl,
    singBox: `sing-box://import-remote-profile?url=${encodeURIComponent(singBoxSubscriptionUrl)}#${encodeURIComponent(profileName)}`,
  }
}
