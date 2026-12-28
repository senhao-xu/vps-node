import { computed, onUnmounted, ref, shallowRef } from 'vue'
import { errorMessage } from '@/api/http'

export type SnapshotStatus = 'loading' | 'refreshing' | 'unavailable' | 'stale' | 'ready'

/** Keep the last complete snapshot. Superseded loads have no result. */
export function useSnapshot<T>(fetchSnapshot: () => Promise<T>) {
  const data = shallowRef<T | null>(null)
  const loading = ref(false)
  const error = ref('')
  let requestId = 0

  const status = computed<SnapshotStatus>(() => {
    if (loading.value) return data.value === null ? 'loading' : 'refreshing'
    if (error.value) return data.value === null ? 'unavailable' : 'stale'
    return data.value === null ? 'loading' : 'ready'
  })

  // A background load (polling) reports nothing while in flight once a snapshot
  // is on screen: the status stays `ready` instead of flashing `refreshing`, and
  // an earlier error is only cleared by a successful response. A first load has
  // nothing to show, so it reports loading like any other.
  async function load(options: { background?: boolean } = {}) {
    const id = ++requestId
    const quiet = options.background === true && data.value !== null
    if (!quiet) {
      loading.value = true
      error.value = ''
    }
    try {
      const result = await fetchSnapshot()
      if (id !== requestId) return
      if (result == null) throw new Error('响应数据为空')
      data.value = result
      error.value = ''
      return true
    } catch (cause) {
      if (id !== requestId) return
      error.value = errorMessage(cause) || '请求失败'
      return false
    } finally {
      if (id === requestId) loading.value = false
    }
  }

  onUnmounted(() => {
    requestId += 1
  })

  return { data, loading, error, status, load }
}
