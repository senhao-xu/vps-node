import { computed, onUnmounted, ref } from 'vue'
import { Activity, MonitorSmartphone, Server, Users, Waypoints } from 'lucide-vue-next'
import { listNodes } from '@/api/nodes'
import type { MetricStripItem } from '@/components/ui/MetricStrip.vue'
import { useOverviewStore } from '@/stores/overview'
import { formatBytes } from '@/utils/format'

function splitBytesParts(bytes: number): { value: string; unit: string } {
  const formatted = formatBytes(bytes)
  const [val = '0', unit = 'B'] = formatted.split(' ')
  return { value: val, unit }
}

/**
 * Dashboard metric strip: node-count enrichment fetch plus the derived
 * `MetricStripItem` list built from the shared overview store snapshot.
 * `loadNodeCounts` failures keep the last good values.
 */
export function useDashboardMetrics() {
  const overview = useOverviewStore()

  const activeNodeTotal = ref<number | null>(null)
  const totalNodeCount = ref<number | null>(null)
  const nodeCountLoading = ref(false)
  let nodeCountsRequestId = 0

  async function loadNodeCounts() {
    const requestId = ++nodeCountsRequestId
    nodeCountLoading.value = true
    try {
      const [activeRes, allRes] = await Promise.all([
        listNodes({ status: 'active', page: 1, pageSize: 1 }),
        listNodes({ page: 1, pageSize: 1 }),
      ])
      if (requestId !== nodeCountsRequestId) return
      activeNodeTotal.value = activeRes.total
      totalNodeCount.value = allRes.total
    } catch {
      // Keep last good value
    } finally {
      if (requestId === nodeCountsRequestId) nodeCountLoading.value = false
    }
  }

  onUnmounted(() => {
    nodeCountsRequestId += 1
  })

  const metrics = computed<MetricStripItem[]>(() => {
    const stats = overview.stats
    const offlineCount = stats ? Math.max(0, stats.servers_total - stats.servers_online) : 0
    const todayParts = stats ? splitBytesParts(stats.traffic_today_bytes) : null
    const activeRatio = stats && stats.users_total > 0 ? Math.round((stats.users_online / stats.users_total) * 100) : 0

    return [
      {
        key: 'users',
        label: '用户总数',
        value: stats?.users_total ?? '—',
        hint: stats ? `活跃占比 ${activeRatio}%` : undefined,
        icon: Users,
      },
      {
        key: 'online-users',
        label: '在线用户',
        value: stats?.users_online ?? '—',
        subValue: stats ? `/ ${stats.users_total}` : undefined,
        hint: '当前活跃会话',
        tone: stats && stats.users_online > 0 ? 'success' : 'default',
      },
      {
        key: 'servers',
        label: '服务器',
        value: stats?.servers_online ?? '—',
        subValue: stats ? `/ ${stats.servers_total}` : undefined,
        hint: stats ? (offlineCount > 0 ? `${offlineCount} 台离线` : '全部在线') : undefined,
        icon: Server,
        tone: offlineCount > 0 ? 'danger' : 'default',
      },
      {
        key: 'nodes',
        label: '运行节点',
        value: nodeCountLoading.value ? '…' : (activeNodeTotal.value ?? '—'),
        subValue: totalNodeCount.value !== null ? `/ ${totalNodeCount.value}` : undefined,
        hint: '当前启用 inbound',
        icon: Waypoints,
      },
      {
        key: 'traffic',
        label: '今日流量',
        value: todayParts ? todayParts.value : '—',
        subValue: todayParts ? todayParts.unit : undefined,
        hint: 'UTC 0 点起累计',
        icon: Activity,
      },
      {
        key: 'devices',
        label: '当前设备',
        value: stats?.devices_current ?? '—',
        hint: '按来源 IP 去重',
        icon: MonitorSmartphone,
      },
    ]
  })

  return {
    metrics,
    loadNodeCounts,
  }
}
