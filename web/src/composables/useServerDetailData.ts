import { onUnmounted, ref, type Ref } from 'vue'
import type { Router } from 'vue-router'
import { getAgentKey, getServer, getServerTraffic } from '@/api/servers'
import { getServerVisits } from '@/api/visits'
import { errorMessage } from '@/api/http'
import type { ServerDetail, TrafficQueryParams, Visit } from '@/api/types'

/**
 * Shared fetch/refresh state for the server detail page: the server detail
 * itself, its agent key and the activity-tab visit log.
 *
 * Each async lane (`detailSeq`, `agentKeySeq`, `visitsSeq`) keeps its own
 * sequence counter so concurrent loads do not cancel each other; a server
 * switch (`resetSession`) or unmount invalidates every in-flight request.
 */
export function useServerDetailData(serverId: Ref<number | null>, router: Router) {
  const server = ref<ServerDetail | null>(null)
  const loading = ref(false)
  const error = ref('')

  const agentKey = ref('')
  const agentKeyLoading = ref(false)
  const agentKeyError = ref('')

  const visits = ref<Visit[]>([])
  const visitTotal = ref(0)
  const visitPage = ref(1)
  const visitPageSize = ref(20)
  const visitsLoading = ref(false)
  const visitsError = ref('')
  let visitsLoaded = false

  let detailSeq = 0
  let agentKeySeq = 0
  let visitsSeq = 0

  async function load(): Promise<boolean> {
    const id = serverId.value
    if (id === null) {
      error.value = '无效的服务器 ID'
      return false
    }
    const seq = ++detailSeq
    loading.value = true
    error.value = ''
    try {
      const detail = await getServer(id)
      if (seq !== detailSeq || id !== serverId.value) return false
      server.value = detail
      return true
    } catch (err) {
      if (seq !== detailSeq || id !== serverId.value) return false
      error.value = errorMessage(err)
      if ((err as { status?: number }).status === 404) {
        void router.replace('/servers')
      }
      return false
    } finally {
      if (seq === detailSeq) loading.value = false
    }
  }

  async function loadAgentKey() {
    const id = serverId.value
    if (id === null) return
    const seq = ++agentKeySeq
    agentKeyLoading.value = true
    agentKeyError.value = ''
    try {
      const key = (await getAgentKey(id)).agent_key
      if (seq !== agentKeySeq || id !== serverId.value) return
      agentKey.value = key
    } catch (err) {
      if (seq !== agentKeySeq || id !== serverId.value) return
      agentKey.value = ''
      if ((err as { status?: number }).status !== 409) {
        agentKeyError.value = errorMessage(err)
      }
    } finally {
      if (seq === agentKeySeq) agentKeyLoading.value = false
    }
  }

  async function loadVisits() {
    const id = serverId.value
    if (id === null) return
    const seq = ++visitsSeq
    const pageSize = Math.max(1, visitPageSize.value)
    let requestedPage = visitPage.value
    visitsLoading.value = true
    visitsError.value = ''
    try {
      while (true) {
        const result = await getServerVisits(id, { page: requestedPage, pageSize })
        if (seq !== visitsSeq || id !== serverId.value) return
        if (result.items.length === 0 && result.total > 0 && requestedPage > 1) {
          const lastPage = Math.max(1, Math.ceil(result.total / pageSize))
          if (lastPage < requestedPage) {
            requestedPage = lastPage
            visitPage.value = lastPage
            continue
          }
        }
        visits.value = result.items
        visitTotal.value = result.total
        visitsLoaded = true
        return
      }
    } catch (err) {
      if (seq !== visitsSeq || id !== serverId.value) return
      visitsError.value = errorMessage(err)
    } finally {
      if (seq === visitsSeq) visitsLoading.value = false
    }
  }

  function onVisitPageChange(nextPage: number, nextSize: number) {
    visitPage.value = nextPage
    visitPageSize.value = nextSize
    void loadVisits()
  }

  function loadServerTraffic(params: TrafficQueryParams) {
    const id = server.value?.id ?? serverId.value
    if (id === null) return Promise.reject(new Error('无效的服务器 ID'))
    return getServerTraffic(id, params)
  }

  /** Drop per-server session state after the route id changed. */
  function resetSession() {
    detailSeq += 1
    agentKeySeq += 1
    visitsSeq += 1
    server.value = null
    loading.value = false
    error.value = ''
    agentKeyLoading.value = false
    visitsLoading.value = false
    agentKey.value = ''
    agentKeyError.value = ''
    visits.value = []
    visitTotal.value = 0
    visitsError.value = ''
    visitsLoaded = false
    visitPage.value = 1
  }

  onUnmounted(() => {
    detailSeq += 1
    agentKeySeq += 1
    visitsSeq += 1
  })

  /** First visit of the activity tab fetches once; later switches reuse it. */
  function ensureVisits() {
    if (!visitsLoaded) void loadVisits()
  }

  /** Public-IP refresh result replaces the currently displayed detail. */
  function applyServerUpdate(detail: ServerDetail) {
    if (detail.id !== serverId.value) return
    if (server.value && server.value.id !== detail.id) return
    server.value = detail
  }

  // The panel discards the old Agent's report when it issues a new key.
  // Supersede both pending reads before they can restore stale data.
  function applyAgentKey(key: string) {
    agentKeySeq += 1
    agentKeyLoading.value = false
    agentKeyError.value = ''
    agentKey.value = key
    if (server.value) server.value.hy2_status = undefined
    void load()
  }

  return {
    server,
    loading,
    error,
    agentKey,
    agentKeyLoading,
    agentKeyError,
    visits,
    visitTotal,
    visitPage,
    visitPageSize,
    visitsLoading,
    visitsError,
    load,
    loadAgentKey,
    loadVisits,
    ensureVisits,
    onVisitPageChange,
    loadServerTraffic,
    resetSession,
    applyServerUpdate,
    applyAgentKey,
  }
}
