import { computed, onUnmounted, ref } from 'vue'
import { getDashboardUserTraffic } from '@/api/dashboard'
import { errorMessage } from '@/api/http'
import type {
  DashboardUserNodeTraffic,
  DashboardUserTraffic,
  DashboardUserTrafficItem,
  DashboardUserTrafficRange,
} from '@/api/types'

export type TrafficSortKey = 'username' | 'upload_bytes' | 'download_bytes' | 'total_bytes' | 'quota'

export type NodeBreakdownEntry = {
  nodes: DashboardUserNodeTraffic[]
  sum: number
}

/**
 * Dashboard per-user traffic workspace: fetching (with a stale-response guard),
 * range switching, client-side filter + sort, and row expansion state. Every
 * in-flight response from a superseded request — or after unmount — is dropped
 * instead of overwriting fresher state.
 */
export function useUserTraffic() {
  const traffic = ref<DashboardUserTraffic | null>(null)
  const trafficRange = ref<DashboardUserTrafficRange>('today')
  const trafficLoading = ref(false)
  const trafficError = ref('')
  const trafficQuery = ref('')
  const trafficSortKey = ref<TrafficSortKey>('total_bytes')
  const trafficSortDir = ref<'asc' | 'desc'>('desc')
  const expandedUsers = ref<Set<number>>(new Set())
  let trafficRequestId = 0

  const trafficInitialLoading = computed(() => trafficLoading.value && traffic.value === null)
  const trafficItems = computed<DashboardUserTrafficItem[]>(() => traffic.value?.items ?? [])
  const totalTrafficUserCount = computed(() => traffic.value?.items.length ?? 0)

  const filteredTraffic = computed(() => {
    const items = traffic.value?.items ?? []
    const query = trafficQuery.value.trim().toLowerCase()
    const matched = query ? items.filter((item) => item.username.toLowerCase().includes(query)) : items

    const dir = trafficSortDir.value === 'asc' ? 1 : -1
    return matched.slice().sort((a, b) => {
      let diff = 0
      switch (trafficSortKey.value) {
        case 'username':
          diff = a.username.localeCompare(b.username)
          break
        case 'upload_bytes':
          diff = a.upload_bytes - b.upload_bytes
          break
        case 'download_bytes':
          diff = a.download_bytes - b.download_bytes
          break
        case 'total_bytes':
          diff = a.total_bytes - b.total_bytes
          break
        case 'quota': {
          const aRatio = a.transfer_enable > 0 ? a.total_bytes / a.transfer_enable : -1
          const bRatio = b.transfer_enable > 0 ? b.total_bytes / b.transfer_enable : -1
          diff = aRatio - bRatio
          if (diff === 0) diff = a.total_bytes - b.total_bytes
          break
        }
      }
      if (diff !== 0) return diff * dir
      return a.user_id - b.user_id
    })
  })

  const visibleTrafficTotals = computed(() => {
    let upload = 0
    let download = 0
    let total = 0
    for (const item of filteredTraffic.value) {
      upload += item.upload_bytes
      download += item.download_bytes
      total += item.total_bytes
    }
    return { upload, download, total }
  })

  const nodeBreakdownByUser = computed<Map<number, NodeBreakdownEntry>>(() => {
    const map = new Map<number, NodeBreakdownEntry>()
    for (const item of traffic.value?.items ?? []) {
      const nodes = item.nodes
        .slice()
        .sort((a, b) => b.total_bytes - a.total_bytes || a.node_id - b.node_id)
      const sum = nodes.reduce((acc, node) => acc + node.total_bytes, 0)
      map.set(item.user_id, { nodes, sum })
    }
    return map
  })

  const allVisibleExpanded = computed(
    () =>
      filteredTraffic.value.length > 0 &&
      filteredTraffic.value.every((item) => expandedUsers.value.has(item.user_id)),
  )

  async function loadTraffic() {
    const requestId = ++trafficRequestId
    trafficLoading.value = true
    trafficError.value = ''
    try {
      const result = await getDashboardUserTraffic(trafficRange.value)
      if (requestId === trafficRequestId) traffic.value = result
    } catch (cause) {
      if (requestId === trafficRequestId) trafficError.value = errorMessage(cause)
    } finally {
      if (requestId === trafficRequestId) trafficLoading.value = false
    }
  }

  function setRange(range: DashboardUserTrafficRange) {
    if (range === trafficRange.value) return
    trafficRange.value = range
    expandedUsers.value = new Set()
    void loadTraffic()
  }

  function toggleExpand(userId: number) {
    const next = new Set(expandedUsers.value)
    if (next.has(userId)) next.delete(userId)
    else next.add(userId)
    expandedUsers.value = next
  }

  function onTrafficSort(key: string) {
    const nextKey = key as TrafficSortKey
    if (trafficSortKey.value === nextKey) {
      trafficSortDir.value = trafficSortDir.value === 'desc' ? 'asc' : 'desc'
    } else {
      trafficSortKey.value = nextKey
      trafficSortDir.value = nextKey === 'username' ? 'asc' : 'desc'
    }
  }

  function toggleExpandAll() {
    const next = new Set(expandedUsers.value)
    if (allVisibleExpanded.value) {
      for (const item of filteredTraffic.value) next.delete(item.user_id)
    } else {
      for (const item of filteredTraffic.value) next.add(item.user_id)
    }
    expandedUsers.value = next
  }

  onUnmounted(() => {
    trafficRequestId += 1
  })

  return {
    trafficRange,
    trafficLoading,
    trafficError,
    trafficQuery,
    trafficSortKey,
    trafficSortDir,
    expandedUsers,
    trafficInitialLoading,
    trafficItems,
    totalTrafficUserCount,
    filteredTraffic,
    visibleTrafficTotals,
    nodeBreakdownByUser,
    allVisibleExpanded,
    loadTraffic,
    setRange,
    toggleExpand,
    toggleExpandAll,
    onTrafficSort,
  }
}
