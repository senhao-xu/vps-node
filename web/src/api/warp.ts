import { request } from './http'
import type { CreateWarpAccountInput, DetectionRun, UpdateWarpAccountInput, WarpAccount } from './types'

export function listWarpAccounts(): Promise<WarpAccount[]> {
  return request<{ items: WarpAccount[] }>('/api/warp-accounts').then((r) => r.items)
}

export function createWarpAccount(input: CreateWarpAccountInput): Promise<WarpAccount> {
  return request<WarpAccount>('/api/warp-accounts', { method: 'POST', body: input })
}

/** 面板向 Cloudflare 注册匿名设备（条款接受由 UI 文案承担）。license_error 非空 = key 被拒，账户以免费档保留。 */
export function registerWarpAccount(
  input: { name: string; license_key?: string; server_id: number },
): Promise<WarpAccount & { license_error?: string }> {
  return request<WarpAccount & { license_error?: string }>('/api/warp-accounts/register', {
    method: 'POST',
    body: input,
  })
}

export function updateWarpAccount(
  id: number,
  input: UpdateWarpAccountInput,
): Promise<WarpAccount> {
  return request<WarpAccount>(`/api/warp-accounts/${id}`, { method: 'PUT', body: input })
}

export function deleteWarpAccount(id: number): Promise<void> {
  return request(`/api/warp-accounts/${id}`, { method: 'DELETE' })
}

export function probeWarpAccount(
  id: number,
  serverId?: number,
): Promise<{ run: DetectionRun; server_id: number }> {
  const body = serverId !== undefined ? { server_id: serverId } : undefined
  return request<{ run: DetectionRun; server_id: number }>(`/api/warp-accounts/${id}/probe`, {
    method: 'POST',
    body,
  })
}

export type WarpApiParams = {
  api_version: string
  user_agent: string
  cf_client_version: string
}

export type WarpSettings = {
  params: WarpApiParams
  defaults: WarpApiParams
  customised: boolean
  api_url: string
  tos_url: string
  rate_limit_note: string
}

export function getWarpSettings(): Promise<WarpSettings> {
  return request<WarpSettings>('/api/warp-settings')
}

/** 空字段回退默认值；三项全空 = 重置为内置默认。 */
export function putWarpSettings(params: Partial<WarpApiParams>): Promise<{ params: WarpApiParams }> {
  return request<{ params: WarpApiParams }>('/api/warp-settings', { method: 'PUT', body: params })
}
