import { computed } from 'vue'
import { Activity, MonitorSmartphone, Server, Users, Waypoints } from 'lucide-vue-next'
import type { MetricStripItem } from '@/components/ui/MetricStrip.vue'
import { useOverviewStore } from '@/stores/overview'
import { formatBytes } from '@/utils/format'

function splitBytesParts(bytes: number): { value: string; unit: string } {
  const formatted = formatBytes(bytes)
  const [val = '0', unit = 'B'] = formatted.split(' ')
  return { value: val, unit }
}

export function useDashboardMetrics() {
  const overview = useOverviewStore()

  const metrics = computed<MetricStripItem[]>(() => {
    const stats = overview.stats
    const serverHints: string[] = []
    if (stats?.servers_offline) serverHints.push(`${stats.servers_offline} 台离线`)
    if (stats?.servers_pending) serverHints.push(`${stats.servers_pending} 台未连接`)
    if (stats?.servers_disabled) serverHints.push(`${stats.servers_disabled} 台已禁用`)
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
        hint: stats ? serverHints.join(' · ') || (stats.servers_total ? '全部在线' : '暂无服务器') : undefined,
        icon: Server,
        tone: stats?.servers_offline ? 'danger' : 'default',
      },
      {
        key: 'nodes',
        label: '运行节点',
        value: stats?.nodes_online ?? '—',
        subValue: stats ? `/ ${stats.nodes_total}` : undefined,
        hint: '在线服务器的启用节点',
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
        hint: stats ? `${stats.connections_current} 条实时连接` : '按来源 IP 去重',
        icon: MonitorSmartphone,
      },
    ]
  })

  return {
    metrics,
  }
}
