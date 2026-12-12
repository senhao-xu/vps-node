import { computed, onUnmounted, ref } from 'vue'
import { Clock, Cpu, Database, ServerOff, Users } from 'lucide-vue-next'
import { errorMessage } from '@/api/http'
import { fetchAllPages } from '@/api/pagination'
import { listServers } from '@/api/servers'
import { listUsers } from '@/api/users'
import type { Server as ServerItem, User as UserItem } from '@/api/types'
import { formatBytes, formatRelative } from '@/utils/format'

export type AttentionEntry = {
  id: string
  tone: 'danger' | 'warning' | 'info'
  icon: typeof ServerOff
  title: string
  detail: string
  to: string
  severity: number
}

/**
 * Dashboard server fleet data: full server listing (paged past the backend
 * page cap), an active-user snapshot, and the derived "needs attention"
 * entries. The request id drops responses from superseded loads, and unmount
 * invalidates every in-flight one.
 */
export function useServerFleet() {
  const servers = ref<ServerItem[]>([])
  const serversLoading = ref(false)
  const serversError = ref('')
  const serversLoaded = ref(false)
  let serversRequestId = 0

  const usersSnapshot = ref<UserItem[]>([])

  const attentionItems = computed<AttentionEntry[]>(() => {
    const result: AttentionEntry[] = []
    const now = Date.now()

    for (const s of servers.value) {
      if (s.status === 'offline') {
        result.push({
          id: `srv-off-${s.id}`,
          tone: 'danger',
          icon: ServerOff,
          title: `${s.name} 离线`,
          detail: `最后心跳${s.last_seen_at ? '于 ' + formatRelative(s.last_seen_at) : '从未上报'} · 影响 ${s.node_count} 个节点`,
          to: `/servers/${s.id}`,
          severity: 300,
        })
        continue
      }

      if (s.status === 'active') {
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

  async function loadServers() {
    const requestId = ++serversRequestId
    serversLoading.value = true
    serversError.value = ''
    const loaded: ServerItem[] = []
    try {
      // Page through everything: the attention panel and fleet grid both assume
      // the full server set (offline alerts, expiry warnings) must not be
      // silently truncated at the backend's 100-item page cap.
      const result = await fetchAllPages((page) => listServers({ page, pageSize: 100 }))
      loaded.push(...result.items)
      if (requestId !== serversRequestId) return
      servers.value = loaded
      serversLoaded.value = true
    } catch (cause) {
      if (requestId !== serversRequestId) return
      if (loaded.length > 0) servers.value = loaded
      serversError.value = errorMessage(cause)
    } finally {
      if (requestId === serversRequestId) serversLoading.value = false
    }
  }

  let usersRequestId = 0
  async function loadUsersSnapshot() {
    const requestId = ++usersRequestId
    try {
      // Feeds the "7 天内到期" and "流量超过 90%" attention entries — the whole
      // active population, not just the first page.
      const res = await fetchAllPages((page) => listUsers({ status: 'active', page, pageSize: 100 }))
      if (requestId !== usersRequestId) return
      usersSnapshot.value = res.items
    } catch {
      // Non-critical enrichment for attention panel
    }
  }

  onUnmounted(() => {
    serversRequestId += 1
    usersRequestId += 1
  })

  return {
    servers,
    serversLoading,
    serversError,
    serversLoaded,
    attentionItems,
    loadServers,
    loadUsersSnapshot,
  }
}
