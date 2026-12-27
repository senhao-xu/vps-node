import { request } from './http'
import type { Settings, SettingsUpdateInput } from './types'

export function getSettings(): Promise<Settings> {
  return request<Settings>('/api/settings')
}

export function updateSettings(input: SettingsUpdateInput): Promise<Settings> {
  return request<Settings>('/api/settings', { method: 'PUT', body: input })
}

export function testOfflineNotification(): Promise<{ ok: boolean }> {
  return request<{ ok: boolean }>('/api/settings/offline-notification/test', { method: 'POST' })
}
