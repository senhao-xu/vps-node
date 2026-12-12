import type { Dashboard } from './types'

export type DashboardEventsHandle = { close: () => void }

export type DashboardEventsHandlers = {
  snapshot: (payload: Dashboard) => void
  error: () => void
}

export function openDashboardEvents(handlers: DashboardEventsHandlers): DashboardEventsHandle | null {
  if (typeof EventSource === 'undefined') return null
  const source = new EventSource('/api/events')
  source.addEventListener('snapshot', (event) => {
    let payload: Dashboard
    try {
      payload = JSON.parse((event as MessageEvent<string>).data) as Dashboard
    } catch {
      return
    }
    handlers.snapshot(payload)
  })
  source.onerror = () => handlers.error()
  return {
    close: () => source.close(),
  }
}
