import { onMounted, onUnmounted } from 'vue'

/** Skip hidden tabs and avoid overlapping requests on slow connections. */
export function usePolling(load: () => Promise<unknown>, ms: number) {
  let running = false
  let timer: number
  async function tick() {
    if (document.hidden || running) return
    running = true
    try {
      await load()
    } finally {
      running = false
    }
  }

  onMounted(() => {
    void tick()
    timer = window.setInterval(tick, ms)
    document.addEventListener('visibilitychange', tick)
  })
  onUnmounted(() => {
    window.clearInterval(timer)
    document.removeEventListener('visibilitychange', tick)
  })
}
