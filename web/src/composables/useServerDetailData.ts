import { ref, type Ref } from 'vue'
import type { Router } from 'vue-router'
import { getAgentKey, getServer, getServerTraffic } from '@/api/servers'
import { getServerVisits } from '@/api/visits'
import { errorMessage } from '@/api/http'
import type { ServerDetail, TrafficQueryParams, Visit } from '@/api/types'

/**
 * Shared fetch/refresh state for the server detail page: the server detail
 * itself, its agent key and the activity-tab visit log.
 *
 * The detail and agent-key loads share one `loadSeq` guard so a server switch
 * invalidates every in-flight request; visit loads keep their own sequence.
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

  let loadSeq = 0

  async function load() {
    const id = serverId.value
    if (id === null) {
      error.value = '无效的服务器 ID'
      return
    }
    const seq = ++loadSeq
    loading.value = true
    error.value = ''
    try {
      const detail = await getServer(id)
      if (seq !== loadSeq || id !== serverId.value) return
      server.value = detail
    } catch (err) {
      if (seq !== loadSeq || id !== serverId.value) return
      error.value = errorMessage(err)
      if ((err as { status?: number }).status === 404) {
        void router.replace('/servers')
      }
    } finally {
      if (seq === loadSeq) loading.value = false
    }
  }

  async function loadAgentKey() {
    const id = serverId.value
    if (id === null) return
    const seq = ++loadSeq
    agentKeyLoading.value = true
    agentKeyError.value = ''
    try {
      const key = (await getAgentKey(id)).agent_key
      if (seq !== loadSeq || id !== serverId.value) return
      agentKey.value = key
    } catch (err) {
      if (seq !== loadSeq || id !== serverId.value) return
      agentKey.value = ''
      if ((err as { status?: number }).status !== 409) {
        agentKeyError.value = errorMessage(err)
      }
    } finally {
      if (seq === loadSeq) agentKeyLoading.value = false
    }
  }

  let visitsSeq = 0

  async function loadVisits() {
    const id = serverId.value
    if (id === null) return
    const seq = ++visitsSeq
    visitsLoading.value = true
    visitsError.value = ''
    try {
      const result = await getServerVisits(id, { page: visitPage.value, pageSize: visitPageSize.value })
      if (seq !== visitsSeq || id !== serverId.value) return
      visits.value = result.items
      visitTotal.value = result.total
      visitsLoaded = true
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
    agentKey.value = ''
    visitsLoaded = false
    visitPage.value = 1
  }

  /** First visit of the activity tab fetches once; later switches reuse it. */
  function ensureVisits() {
    if (!visitsLoaded) void loadVisits()
  }

  /** Public-IP refresh result replaces the currently displayed detail. */
  function applyServerUpdate(detail: ServerDetail) {
    server.value = detail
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
  }
}
