import { onMounted, onUnmounted } from 'vue'

/**
 * Skip hidden tabs and avoid overlapping requests on slow connections.
 * `immediate: false` leaves the first load to the caller (for example a route
 * watcher that already loads during setup) and only starts the interval.
 */
export function usePolling(load: () => Promise<unknown>, ms: number, options: { immediate?: boolean } = {}) {
  let running = false
  let timer: number
  async function tick() {
    if (document.hidden || running) return
    running = true
    try {
      await load()
    } catch {
      // Callers handle and surface load errors; avoid unhandled rejections on timer ticks.
    } finally {
      running = false
    }
  }

  onMounted(() => {
    if (options.immediate !== false) void tick()
    timer = window.setInterval(tick, ms)
    document.addEventListener('visibilitychange', tick)
  })
  onUnmounted(() => {
    window.clearInterval(timer)
    document.removeEventListener('visibilitychange', tick)
  })
}
