import { onUnmounted, ref, type Ref } from 'vue'
import type { Router } from 'vue-router'
import { getAgentKey, getServer, getServerTraffic } from '@/api/servers'
import { getServerVisits } from '@/api/visits'
import { errorMessage } from '@/api/http'
import type { ServerDetail, TrafficQueryParams, Visit } from '@/api/types'

/**
 * How much the page knows about the server's Agent Key:
 * - `idle` / `loading`: not read yet / being read.
 * - `ready`: a key was revealed.
 * - `missing`: the panel explicitly reported no key. The only state in which
 *   a first-time generate is allowed.
 * - `error`: a key may exist but could not be read (failed request, or a key
 *   the panel cannot decrypt). Must never be treated as "not generated".
 */
export type AgentKeyStatus = 'idle' | 'loading' | 'ready' | 'missing' | 'error'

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
  const agentKeyStatus = ref<AgentKeyStatus>('idle')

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
      ensureAgentKeyLoaded()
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
    agentKeyStatus.value = 'loading'
    try {
      const key = (await getAgentKey(id)).agent_key
      if (seq !== agentKeySeq || id !== serverId.value) return
      agentKey.value = key
      if (key) {
        agentKeyStatus.value = 'ready'
      } else {
        // The panel has no "200 with no key" state; an empty value is a bad
        // response, not proof that nothing was generated yet.
        agentKeyStatus.value = 'error'
        agentKeyError.value = '面板未返回 Agent Key，请重试'
      }
    } catch (err) {
      if (seq !== agentKeySeq || id !== serverId.value) return
      agentKey.value = ''
      // Only the panel's explicit "no key for this server" (409 conflict)
      // means absent. A failed read or a key the panel cannot reveal (409
      // agent_key_unreadable) leaves the key unknown; generating then would
      // be refused by the panel and, before that fix, replaced a live key.
      const failure = err as { status?: number; code?: string }
      const conflict = failure.status === 409 && failure.code === 'conflict'
      // Panels from before that split answered plain 409 conflict for both
      // "no key" and "key cannot be decrypted". They do expose the agent row
      // on the server detail whenever a key exists, so a conflict with an
      // agent row present is an unreadable key, never a missing one.
      const agentRowPresent = server.value?.agent != null
      agentKeyStatus.value = conflict && !agentRowPresent ? 'missing' : 'error'
      if (agentKeyStatus.value === 'error') agentKeyError.value = errorMessage(err)
    } finally {
      if (seq === agentKeySeq) agentKeyLoading.value = false
    }
  }

  // Every path that lands a detail — the first load after a route change,
  // polling, a dialog's saved callback, applyAgentKey — goes through load(),
  // so the key is read exactly once per server session here. Chaining it onto
  // one particular load() let a stale dialog callback supersede that load and
  // skip the key read, which showed "尚未生成" for a server that had a key.
  function ensureAgentKeyLoaded() {
    if (agentKeyStatus.value === 'idle') void loadAgentKey()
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
    agentKeyStatus.value = 'idle'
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
    agentKeyStatus.value = 'ready'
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
    agentKeyStatus,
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
