import { computed } from 'vue'
import { Clock, Cpu, Database, Server, ServerOff, Users } from 'lucide-vue-next'
import { fetchAllPages } from '@/api/pagination'
import { listServers } from '@/api/servers'
import { listUsers } from '@/api/users'
import type { Paged } from '@/api/types'
import { useSnapshot } from '@/composables/useSnapshot'
import { formatBytes, formatRelative } from '@/utils/format'
import { serverDisplayStatus } from '@/utils/labels'

export type AttentionEntry = {
  id: string
  tone: 'danger' | 'warning' | 'info'
  icon: typeof ServerOff
  title: string
  detail: string
  to: string
  severity: number
}

async function loadAll<T>(fetchPage: (page: number) => Promise<Paged<T>>) {
  const { items, total } = await fetchAllPages(fetchPage)
  // An early empty page or the pagination limit can leave the snapshot incomplete.
  if (items.length < total) throw new Error('分页数据不完整，请重试')
  return items
}

export function useServerFleet() {
  const fleet = useSnapshot(() => loadAll(page => listServers({ page, pageSize: 100 })))
  const users = useSnapshot(() => loadAll(page => listUsers({ status: 'active', page, pageSize: 100 })))
  const servers = computed(() => fleet.data.value ?? [])
  const usersSnapshot = computed(() => users.data.value ?? [])

  const attentionItems = computed<AttentionEntry[]>(() => {
    const result: AttentionEntry[] = []
    const now = Date.now()

    for (const s of servers.value) {
      const status = serverDisplayStatus(s)
      if (status === 'pending') {
        result.push({
          id: `srv-pending-${s.id}`,
          tone: 'info',
          icon: Server,
          title: `${s.name} 未连接`,
          detail: '尚未收到 Agent 心跳，请检查安装和连接状态',
          to: `/servers/${s.id}?tab=agent`,
          severity: 70,
        })
        continue
      }

      if (status === 'offline') {
        result.push({
          id: `srv-off-${s.id}`,
          tone: 'danger',
          icon: ServerOff,
          title: `${s.name} 离线`,
          detail: `最后心跳于 ${formatRelative(s.last_seen_at)} · 影响 ${s.node_count} 个节点`,
          to: `/servers/${s.id}`,
          severity: 300,
        })
        continue
      }

      if (status === 'active') {
        const peak = Math.max(s.cpu_percent, s.memory_percent, s.disk_percent)
        if (peak >= 80) {
          const highParts = [
            ['CPU', s.cpu_percent],
            ['内存', s.memory_percent],
            ['磁盘', s.disk_percent],
          ]
            .filter(([, v]) => Number(v) >= 80)
            .map(([k, v]) => `${k} ${Number(v).toFixed(0)}%`)
          result.push({
            id: `srv-load-${s.id}`,
            tone: peak >= 90 ? 'danger' : 'warning',
            icon: Cpu,
            title: `${s.name} 负载偏高`,
            detail: highParts.join(' · '),
            to: `/servers/${s.id}`,
            severity: 200 + peak,
          })
        }

        if (s.traffic_limit_bytes > 0) {
          const pct = (s.monthly_used_bytes / s.traffic_limit_bytes) * 100
          if (pct >= 85) {
            result.push({
              id: `srv-bw-${s.id}`,
              tone: pct >= 95 ? 'danger' : 'warning',
              icon: Database,
              title: `${s.name} 月流量 ${Math.round(pct)}%`,
              detail: `${formatBytes(s.monthly_used_bytes)} / ${formatBytes(s.traffic_limit_bytes)}`,
              to: `/servers/${s.id}`,
              severity: 150 + pct,
            })
          }
        }

        if (s.expires_at) {
          const days = Math.ceil((new Date(s.expires_at).getTime() - now) / 86_400_000)
          if (days <= 10) {
            result.push({
              id: `srv-exp-${s.id}`,
              tone: days <= 3 ? 'danger' : 'warning',
              icon: Clock,
              title: days <= 0 ? `${s.name} 已到期` : `${s.name} ${days} 天后到期`,
              detail: '建议及时续费避免节点中断',
              to: `/servers/${s.id}`,
              severity: 140 - days,
            })
          }
        }
      }
    }

    const expiringUsers = usersSnapshot.value.filter((u) => {
      if (u.status !== 'active' || !u.expires_at) return false
      const diff = new Date(u.expires_at).getTime() - now
      return diff > 0 && diff <= 7 * 86_400_000
    })
    if (expiringUsers.length > 0) {
      const names = expiringUsers.slice(0, 3).map((u) => u.username).join('、')
      result.push({
        id: 'usr-expiring',
        tone: 'info',
        icon: Users,
        title: `${expiringUsers.length} 位用户 7 天内到期`,
        detail: expiringUsers.length > 3 ? `${names} 等` : names,
        to: '/users',
        severity: 90,
      })
    }

    const nearQuotaUsers = usersSnapshot.value.filter(
      (u) => u.status === 'active' && u.transfer_enable > 0 && u.used_bytes / u.transfer_enable >= 0.9,
    )
    if (nearQuotaUsers.length > 0) {
      const names = nearQuotaUsers.slice(0, 3).map((u) => u.username).join('、')
      result.push({
        id: 'usr-quota',
        tone: 'info',
        icon: Database,
        title: `${nearQuotaUsers.length} 位用户流量超过 90%`,
        detail: nearQuotaUsers.length > 3 ? `${names} 等` : names,
        to: '/users',
        severity: 80,
      })
    }

    return result.sort((a, b) => b.severity - a.severity).slice(0, 8)
  })

  return {
    servers,
    serversLoading: fleet.loading,
    serversError: fleet.error,
    serversLoaded: computed(() => fleet.data.value !== null),
    serversStatus: fleet.status,
    usersError: users.error,
    usersStatus: users.status,
    attentionItems,
    loadServers: fleet.load,
    loadUsersSnapshot: users.load,
  }
}
