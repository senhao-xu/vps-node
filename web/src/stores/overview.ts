import { computed, ref } from 'vue'
import { defineStore } from 'pinia'
import { getDashboard } from '@/api/dashboard'
import { openDashboardEvents, type DashboardEventsHandle } from '@/api/events'
import { errorMessage } from '@/api/http'
import type { Dashboard } from '@/api/types'

const REFRESH_INTERVAL_MS = 30_000
const SSE_RETRY_DELAY_MS = 60_000

export const useOverviewStore = defineStore('overview', () => {
  const stats = ref<Dashboard | null>(null)
  const loading = ref(false)
  const error = ref('')
  const lastUpdatedAt = ref<Date | null>(null)

  let inFlight: Promise<Dashboard> | null = null
  let pollTimer: ReturnType<typeof setTimeout> | null = null
  let polling = false
  let events: DashboardEventsHandle | null = null
  let eventsHealthy = false
  let eventsRetryTimer: ReturnType<typeof setTimeout> | null = null
  let eventsFailed = false
  let snapshotGen = 0
  let sessionGen = 0

  const unavailable = computed(() => stats.value === null && error.value !== '')
  const stale = computed(() => stats.value !== null && error.value !== '')

  function applySnapshot(result: Dashboard) {
    snapshotGen += 1
    stats.value = result
    error.value = ''
    lastUpdatedAt.value = new Date()
  }

  function refresh(): Promise<Dashboard> {
    if (inFlight) return inFlight

    const startSession = sessionGen
    const startSnap = snapshotGen
    loading.value = true
    const request = getDashboard()
      .then((result) => {
        // Ignore responses superseded by a newer SSE snapshot or a session stop.
        if (startSession === sessionGen && startSnap === snapshotGen) {
          applySnapshot(result)
        }
        return result
      })
      .catch((cause: unknown) => {
        if (startSession === sessionGen) {
          error.value = errorMessage(cause)
        }
        throw cause
      })
      .finally(() => {
        if (startSession === sessionGen) loading.value = false
        if (inFlight === request) inFlight = null
      })

    inFlight = request
    return request
  }

  function clearPollTimer() {
    if (pollTimer) clearTimeout(pollTimer)
    pollTimer = null
  }

  function scheduleNext() {
    clearPollTimer()
    if (!polling || document.hidden || eventsHealthy) return
    pollTimer = setTimeout(() => {
      void refresh()
        .catch(() => undefined)
        .finally(scheduleNext)
    }, REFRESH_INTERVAL_MS)
  }

  function refreshAndSchedule() {
    clearPollTimer()
    if (!polling || document.hidden) return
    void refresh()
      .catch(() => undefined)
      .finally(scheduleNext)
  }

  function onVisibilityChange() {
    if (document.hidden) {
      clearPollTimer()
      return
    }
    if (events) {
      void refresh().catch(() => undefined)
      return
    }
    refreshAndSchedule()
  }

  function clearEventsRetryTimer() {
    if (eventsRetryTimer) clearTimeout(eventsRetryTimer)
    eventsRetryTimer = null
  }

  function closeEvents() {
    eventsHealthy = false
    if (!events) return
    events.close()
    events = null
  }

  function openEvents(isRetry = false) {
    if (eventsFailed || events || !polling) return
    const currentSession = sessionGen
    let receivedSnapshot = false
    eventsHealthy = false
    events = openDashboardEvents({
      snapshot: (payload) => {
        if (currentSession !== sessionGen || !polling) return
        receivedSnapshot = true
        eventsHealthy = true
        applySnapshot(payload)
        clearPollTimer()
      },
      error: () => {
        if (currentSession !== sessionGen) return
        onEventsError(isRetry && !receivedSnapshot)
      },
    })
  }

  function onEventsError(isRetry: boolean) {
    closeEvents()
    if (!polling) return
    if (!document.hidden) {
      refreshAndSchedule()
    }
    if (isRetry) {
      eventsFailed = true
      return
    }
    clearEventsRetryTimer()
    eventsRetryTimer = setTimeout(() => {
      eventsRetryTimer = null
      openEvents(true)
    }, SSE_RETRY_DELAY_MS)
  }

  function startPolling() {
    if (polling) return
    polling = true
    eventsFailed = false
    document.addEventListener('visibilitychange', onVisibilityChange)
    if (!document.hidden) refreshAndSchedule()
    openEvents()
  }

  function reconnectEvents() {
    if (!polling) return
    eventsFailed = false
    clearEventsRetryTimer()
    closeEvents()
    openEvents()
  }

  function stopPolling() {
    if (!polling) return
    polling = false
    sessionGen += 1
    snapshotGen += 1
    eventsFailed = false
    inFlight = null
    loading.value = false
    stats.value = null
    error.value = ''
    lastUpdatedAt.value = null
    clearPollTimer()
    clearEventsRetryTimer()
    closeEvents()
    document.removeEventListener('visibilitychange', onVisibilityChange)
  }

  return {
    stats,
    loading,
    error,
    lastUpdatedAt,
    stale,
    unavailable,
    refresh,
    startPolling,
    reconnectEvents,
    stopPolling,
  }
})
