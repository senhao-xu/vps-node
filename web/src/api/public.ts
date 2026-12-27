import { request } from '@/api/http'
import type { TrafficQueryParams, TrafficResetMode, TrafficSeries, UserStatus } from '@/api/types'

export type PublicUsageAvailability =
  | 'active'
  | 'disabled'
  | 'not_started'
  | 'expired'
  | 'exhausted'

export interface PublicUsage {
  username: string
  status: UserStatus
  availability: PublicUsageAvailability
  transfer_enable: number
  u: number
  d: number
  used_bytes: number
  remaining_bytes: number
  used_percent: number
  speed_limit: number
  device_limit: number
  online_count: number
  last_online_at: string | null
  started_at: string | null
  expires_at: string | null
  traffic_reset_mode: TrafficResetMode
  next_reset_at: string | null
  last_reset_at: string | null
  service_name: string
  subscription_url: string
  public_status: boolean
  at: number
}

export function getPublicUsage(token: string): Promise<PublicUsage> {
  return request<PublicUsage>('/api/public/usage', {
    method: 'POST',
    body: { token },
    authRedirect: false,
  })
}

export function getPublicUsageTraffic(
  token: string,
  params: TrafficQueryParams = {},
): Promise<TrafficSeries> {
  return request<TrafficSeries>('/api/public/usage/traffic', {
    method: 'POST',
    body: {
      token,
      from: params.from ?? '',
      to: params.to ?? '',
      bucket: params.bucket ?? '',
    },
    authRedirect: false,
  })
}
