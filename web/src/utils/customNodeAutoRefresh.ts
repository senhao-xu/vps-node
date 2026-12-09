export const MIN_AUTO_REFRESH_MINUTES = 5
export const MAX_AUTO_REFRESH_MINUTES = 43200
export const DEFAULT_AUTO_REFRESH_MINUTES = 360
export const CUSTOM_AUTO_REFRESH_CHOICE = '__custom__'

export type AutoRefreshUnit = 'minutes' | 'hours'

export const AUTO_REFRESH_PRESETS: Array<{ value: string; minutes: number; label: string }> = [
  { value: '30', minutes: 30, label: '每 30 分钟' },
  { value: '60', minutes: 60, label: '每 1 小时' },
  { value: '360', minutes: 360, label: '每 6 小时（推荐）' },
  { value: '720', minutes: 720, label: '每 12 小时' },
  { value: '1440', minutes: 1440, label: '每 24 小时' },
]

export function isAutoRefreshPreset(minutes: number): boolean {
  return AUTO_REFRESH_PRESETS.some((preset) => preset.minutes === minutes)
}

export function splitCustomInterval(minutes: number): { value: number; unit: AutoRefreshUnit } {
  if (minutes >= 60 && minutes % 60 === 0) {
    return { value: minutes / 60, unit: 'hours' }
  }
  return { value: minutes > 0 ? minutes : DEFAULT_AUTO_REFRESH_MINUTES, unit: 'minutes' }
}

export function formatAutoRefreshInterval(minutes: number): string {
  if (!Number.isFinite(minutes) || minutes <= 0) return '—'
  if (minutes >= 2880 && minutes % 1440 === 0) return `${minutes / 1440} 天`
  if (minutes >= 60 && minutes % 60 === 0) return `${minutes / 60} 小时`
  return `${minutes} 分钟`
}
