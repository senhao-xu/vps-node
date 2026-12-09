<script setup lang="ts">
import { computed, onMounted, onUnmounted, ref, watch } from 'vue'
import { useRouter } from 'vue-router'
import {
  Activity,
  ChevronRight,
  Clock,
  Cpu,
  Database,
  MonitorSmartphone,
  Plus,
  RefreshCw,
  Server,
  ServerOff,
  Users,
  Waypoints,
} from 'lucide-vue-next'
import { getDashboardTraffic, getDashboardUserTraffic } from '@/api/dashboard'
import { errorMessage } from '@/api/http'
import { fetchAllPages } from '@/api/pagination'
import { listNodes } from '@/api/nodes'
import { listServers } from '@/api/servers'
import { listUsers } from '@/api/users'
import type {
  DashboardUserTraffic,
  DashboardUserTrafficItem,
  DashboardUserTrafficRange,
  Server as ServerItem,
  TrafficQueryParams,
  User as UserItem,
} from '@/api/types'
import DataTable, { type Column } from '@/components/DataTable.vue'
import ErrorBanner from '@/components/ErrorBanner.vue'
import ProgressBar from '@/components/ProgressBar.vue'
import RankList, { type RankListItem } from '@/components/RankList.vue'
import ServerFormDialog from '@/components/ServerFormDialog.vue'
import StatusBadge from '@/components/StatusBadge.vue'
import TrafficTrendCard from '@/components/TrafficTrendCard.vue'
import MetricStrip, { type MetricStripItem } from '@/components/ui/MetricStrip.vue'
import PageHeader from '@/components/ui/PageHeader.vue'
import SearchInput from '@/components/ui/SearchInput.vue'
import SegmentedControl from '@/components/ui/SegmentedControl.vue'
import { useAuthStore } from '@/stores/auth'
import { useOverviewStore } from '@/stores/overview'
import { useToastStore } from '@/stores/toast'
import { avatarColor, nameInitials, regionCode } from '@/utils/avatar'
import { formatBytes, formatRelative } from '@/utils/format'
import { serverStatusInfo, userStatusInfo } from '@/utils/labels'

type AttentionEntry = {
  id: string
  tone: 'danger' | 'warning' | 'info'
  icon: typeof ServerOff
  title: string
  detail: string
  to: string
  severity: number
}

const router = useRouter()
const auth = useAuthStore()
const overview = useOverviewStore()
const toast = useToastStore()

const showCreateServer = ref(false)
const refreshing = ref(false)
const overviewErrorVisible = ref(true)

const traffic = ref<DashboardUserTraffic | null>(null)
const trafficRange = ref<DashboardUserTrafficRange>('today')
const trendCardRef = ref<InstanceType<typeof TrafficTrendCard> | null>(null)
const trafficRangeOptions: Array<{ value: DashboardUserTrafficRange; label: string }> = [
  { value: 'today', label: '今日' },
  { value: 'total', label: '累计' },
]
const rankMode = ref<'users' | 'nodes'>('users')
const rankModeOptions: Array<{ value: 'users' | 'nodes'; label: string }> = [
  { value: 'users', label: '用户' },
  { value: 'nodes', label: '节点' },
]

const trafficLoading = ref(false)
const trafficError = ref('')
const trafficQuery = ref('')
const expandedUsers = ref<Set<number>>(new Set())
let trafficRequestId = 0

const servers = ref<ServerItem[]>([])
const serversLoading = ref(false)
const serversError = ref('')
const serversLoaded = ref(false)

const usersSnapshot = ref<UserItem[]>([])
const activeNodeTotal = ref<number | null>(null)
const totalNodeCount = ref<number | null>(null)
const nodeCountLoading = ref(false)

const trafficInitialLoading = computed(() => trafficLoading.value && traffic.value === null)

const greeting = computed(() => {
  const hr = new Date().getHours()
  const prefix = hr < 6 ? '夜深了' : hr < 12 ? '早上好' : hr < 18 ? '下午好' : '晚上好'
  return `${prefix}，${auth.username || 'admin'}`
})

const headerSubtitle = computed(() => {
  const stats = overview.stats
  if (!stats) return '正在汇总服务器、节点与流量状态…'
  return `${stats.servers_online}/${stats.servers_total} 台服务器在线 · ${stats.users_online} 位用户在线 · 今日已转发 ${formatBytes(stats.traffic_today_bytes)}`
})

const trafficColumns = computed<Column[]>(() => [
  { key: 'username', label: '用户', width: '22%' },
  { key: 'status', label: '状态', width: '12%' },
  { key: 'upload_bytes', label: '↑ 上传', align: 'right', width: '13%' },
  { key: 'download_bytes', label: '↓ 下载', align: 'right', width: '13%' },
  { key: 'total_bytes', label: '合计', align: 'right', width: '13%' },
  { key: 'quota', label: trafficRange.value === 'today' ? '今日占配额' : '配额使用', width: '22%' },
  { key: 'expand', label: '', width: '5%' },
])

function splitBytesParts(bytes: number): { value: string; unit: string } {
  const formatted = formatBytes(bytes)
  const [val = '0', unit = 'B'] = formatted.split(' ')
  return { value: val, unit }
}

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

const filteredTraffic = computed(() => {
  const items = traffic.value?.items ?? []
  const query = trafficQuery.value.trim().toLowerCase()
  if (!query) return items
  return items.filter((item) => item.username.toLowerCase().includes(query))
})

const RANK_LIMIT = 8

const userRankItems = computed<RankListItem[]>(() => {
  const users = (traffic.value?.items ?? []).filter((item) => item.total_bytes > 0)
  const sorted = users.slice().sort((a, b) => b.total_bytes - a.total_bytes || a.user_id - b.user_id).slice(0, RANK_LIMIT)
  const topMax = sorted[0]?.total_bytes ?? 1
  return sorted.map((item) => ({
    key: item.user_id,
    name: item.username,
    sub: item.transfer_enable > 0 ? `配额 ${formatBytes(item.transfer_enable)}` : '不限配额',
    value: formatBytes(item.total_bytes),
    percent: (item.total_bytes / topMax) * 100,
    uploadRatio: item.total_bytes > 0 ? (item.upload_bytes / item.total_bytes) * 100 : 0,
    to: `/users/${item.user_id}`,
    avatarText: nameInitials(item.username),
    avatarBg: avatarColor(item.user_id),
  }))
})

const nodeRankItems = computed<RankListItem[]>(() => {
  const byNode = new Map<number, { name: string; server: string; up: number; down: number; total: number }>()
  for (const user of traffic.value?.items ?? []) {
    for (const node of user.nodes) {
      const existing = byNode.get(node.node_id)
      if (existing) {
        existing.up += node.upload_bytes
        existing.down += node.download_bytes
        existing.total += node.total_bytes
      } else {
        byNode.set(node.node_id, {
          name: node.node_name,
          server: node.server_name,
          up: node.upload_bytes,
          down: node.download_bytes,
          total: node.total_bytes,
        })
      }
    }
  }
  const sorted = [...byNode.entries()]
    .filter(([, entry]) => entry.total > 0)
    .sort((a, b) => b[1].total - a[1].total || a[0] - b[0])
    .slice(0, RANK_LIMIT)
  const topMax = sorted[0]?.[1].total ?? 1
  return sorted.map(([nodeId, entry]) => ({
    key: nodeId,
    name: entry.name,
    sub: entry.server,
    value: formatBytes(entry.total),
    percent: (entry.total / topMax) * 100,
    uploadRatio: entry.total > 0 ? (entry.up / entry.total) * 100 : 0,
  }))
})

const activeRankItems = computed(() => (rankMode.value === 'users' ? userRankItems.value : nodeRankItems.value))

watch(
  () => overview.error,
  (message) => {
    if (message) overviewErrorVisible.value = true
  },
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

let serversRequestId = 0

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

async function loadUsersSnapshot() {
  try {
    // Feeds the "7 天内到期" and "流量超过 90%" attention entries — the whole
    // active population, not just the first page.
    const res = await fetchAllPages((page) => listUsers({ status: 'active', page, pageSize: 100 }))
    usersSnapshot.value = res.items
  } catch {
    // Non-critical enrichment for attention panel
  }
}

async function loadNodeCounts() {
  nodeCountLoading.value = true
  try {
    const [activeRes, allRes] = await Promise.all([
      listNodes({ status: 'active', page: 1, pageSize: 1 }),
      listNodes({ page: 1, pageSize: 1 }),
    ])
    activeNodeTotal.value = activeRes.total
    totalNodeCount.value = allRes.total
  } catch {
    // Keep last good value
  } finally {
    nodeCountLoading.value = false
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

function onRowClick(item: DashboardUserTrafficItem) {
  toggleExpand(item.user_id)
}

function onRankSelect(item: RankListItem) {
  if (item.to) void router.push(item.to)
}

function quotaPercent(item: DashboardUserTrafficItem): number {
  if (item.transfer_enable <= 0) return 0
  return Math.min(100, (item.total_bytes / item.transfer_enable) * 100)
}

function quotaText(item: DashboardUserTrafficItem): string {
  if (item.transfer_enable <= 0) return `${formatBytes(item.total_bytes)} / 不限`
  return `${formatBytes(item.total_bytes)} / ${formatBytes(item.transfer_enable)}`
}

function serverTrafficPercent(s: ServerItem): number {
  if (s.traffic_limit_bytes <= 0) return 0
  return Math.min(100, Math.round((s.monthly_used_bytes / s.traffic_limit_bytes) * 100))
}

function loadGlobalTraffic(params: TrafficQueryParams) {
  return getDashboardTraffic(params)
}

async function refreshDashboard() {
  if (refreshing.value) return
  refreshing.value = true
  try {
    await Promise.allSettled([
      overview.refresh(),
      loadTraffic(),
      trendCardRef.value?.refresh(),
      loadServers(),
      loadNodeCounts(),
      loadUsersSnapshot(),
    ])
    toast.show('已刷新数据')
  } finally {
    refreshing.value = false
  }
}

function handleServerCreated(id: number) {
  toast.show('服务器已创建，前往 Agent 页安装', 'success')
  void router.push({ path: `/servers/${id}`, query: { tab: 'agent' } })
}

onMounted(() => {
  void loadTraffic()
  void loadServers()
  void loadNodeCounts()
  void loadUsersSnapshot()
})

onUnmounted(() => {
  trafficRequestId += 1
  serversRequestId += 1
})
</script>

<template>
  <section class="page">
    <PageHeader
      :title="greeting"
      :subtitle="headerSubtitle"
    >
      <template #actions>
        <button
          type="button"
          class="btn secondary"
          :disabled="refreshing"
          @click="refreshDashboard"
        >
          <RefreshCw
            :size="14"
            :class="{ spin: refreshing }"
            aria-hidden="true"
          />
          <span>{{ refreshing ? '刷新中' : '刷新' }}</span>
        </button>
        <button
          type="button"
          class="btn"
          @click="showCreateServer = true"
        >
          <Plus :size="14" />
          <span>添加服务器</span>
        </button>
      </template>
    </PageHeader>

    <ErrorBanner
      v-if="overview.unavailable && overviewErrorVisible"
      :message="overview.error"
      @dismiss="overviewErrorVisible = false"
    />

    <MetricStrip
      :items="metrics"
      :loading="overview.loading && !overview.stats"
      aria-label="运营关键指标"
    />

    <div class="dash-grid">
      <TrafficTrendCard
        ref="trendCardRef"
        title="流量趋势"
        subtitle="全部节点合计"
        :load="loadGlobalTraffic"
      />

      <aside
        class="card attention-card"
        aria-labelledby="attention-title"
      >
        <div class="attention-head">
          <h2
            id="attention-title"
            class="card-title"
          >
            需要关注
          </h2>
          <span
            class="attention-badge mono"
            :class="attentionItems.length > 0 ? 'alert' : 'ok'"
          >{{ attentionItems.length }}</span>
          <span class="attention-sub">自动汇总</span>
        </div>

        <div
          v-if="serversLoading && !serversLoaded"
          class="attention-loading"
        >
          <span
            v-for="n in 3"
            :key="n"
            class="skeleton attention-skeleton"
          />
        </div>
        <div
          v-else-if="attentionItems.length === 0"
          class="attention-empty"
        >
          一切正常 ✓
        </div>
        <div
          v-else
          class="attention-list"
        >
          <RouterLink
            v-for="item in attentionItems"
            :key="item.id"
            :to="item.to"
            class="attention-row"
          >
            <span
              class="attention-ic"
              :class="item.tone"
            >
              <component
                :is="item.icon"
                :size="15"
                aria-hidden="true"
              />
            </span>
            <span class="attention-copy">
              <strong>{{ item.title }}</strong>
              <span>{{ item.detail }}</span>
            </span>
            <ChevronRight
              :size="15"
              class="attention-go"
              aria-hidden="true"
            />
          </RouterLink>
        </div>
      </aside>
    </div>

    <div class="dash-grid">
      <section
        class="card fleet-card"
        aria-labelledby="fleet-title"
      >
        <div class="card-head panel-head">
          <div class="panel-head-left">
            <h2
              id="fleet-title"
              class="card-title"
            >
              服务器舰队
            </h2>
            <span class="panel-sub">实时负载与月流量</span>
          </div>
          <RouterLink
            class="btn ghost small"
            to="/servers"
          >
            全部
            <ChevronRight :size="14" />
          </RouterLink>
        </div>

        <ErrorBanner
          v-if="serversError"
          :message="serversError"
          @dismiss="serversError = ''"
        />

        <div
          v-if="serversLoading && servers.length === 0"
          class="fleet-grid"
        >
          <span
            v-for="n in 4"
            :key="n"
            class="skeleton fleet-skeleton"
          />
        </div>
        <div
          v-else-if="servers.length === 0"
          class="empty-tip"
        >
          还没有服务器，点击右上角添加
        </div>
        <div
          v-else
          class="fleet-grid"
        >
          <RouterLink
            v-for="srv in servers.slice(0, 8)"
            :key="srv.id"
            :to="`/servers/${srv.id}`"
            class="fleet-tile"
            :class="{ muted: srv.status !== 'active' }"
          >
            <div class="tile-top">
              <span class="flag-badge">{{ regionCode(srv.region, srv.name) }}</span>
              <span class="tile-name">{{ srv.name }}</span>
              <i
                class="status-dot"
                :class="serverStatusInfo(srv.status).tone"
                :title="serverStatusInfo(srv.status).label"
              />
            </div>
            <div class="tile-metrics">
              <div class="tile-met">
                <div class="tile-met-row">
                  <span>CPU</span>
                  <span class="num">{{ srv.status === 'offline' ? '—' : `${Math.round(srv.cpu_percent)}%` }}</span>
                </div>
                <ProgressBar
                  :percent="srv.status === 'offline' ? 0 : srv.cpu_percent"
                  compact
                />
              </div>
              <div class="tile-met">
                <div class="tile-met-row">
                  <span>内存</span>
                  <span class="num">{{ srv.status === 'offline' ? '—' : `${Math.round(srv.memory_percent)}%` }}</span>
                </div>
                <ProgressBar
                  :percent="srv.status === 'offline' ? 0 : srv.memory_percent"
                  compact
                />
              </div>
              <div class="tile-met">
                <div class="tile-met-row">
                  <span>月流量</span>
                  <span class="num">{{ srv.traffic_limit_bytes > 0 ? `${serverTrafficPercent(srv)}%` : formatBytes(srv.monthly_used_bytes) }}</span>
                </div>
                <ProgressBar
                  :percent="srv.traffic_limit_bytes > 0 ? serverTrafficPercent(srv) : 0"
                  compact
                />
              </div>
              <div class="tile-met-meta">
                <span>在线 <strong class="num">{{ srv.online_users }}</strong></span>
                <span>节点 <strong class="num">{{ srv.node_count }}</strong></span>
              </div>
            </div>
          </RouterLink>
        </div>
      </section>

      <section
        class="card rank-card"
        aria-labelledby="rank-title"
      >
        <div class="card-head panel-head">
          <div class="panel-head-left">
            <h2
              id="rank-title"
              class="card-title"
            >
              流量排行
            </h2>
            <span
              v-if="activeRankItems.length > 0"
              class="rank-legend-inline"
            >
              <span><i class="swatch-down" />下载</span>
              <span><i class="swatch-up" />上传</span>
            </span>
          </div>
          <SegmentedControl
            v-model="rankMode"
            :items="rankModeOptions"
            aria-label="排行维度"
          />
        </div>
        <RankList
          :items="activeRankItems"
          :loading="trafficInitialLoading"
          :empty-text="rankMode === 'users' ? '该范围内暂无用户流量' : '该范围内暂无节点流量'"
          @select="onRankSelect"
        />
      </section>
    </div>

    <div class="dash-grid single">
      <section
        class="card traffic-card"
        aria-labelledby="traffic-workspace-title"
      >
        <div class="traffic-head">
          <div class="panel-head-left">
            <h2
              id="traffic-workspace-title"
              class="card-title"
            >
              用户流量明细
            </h2>
            <span class="panel-sub">{{ trafficRange === 'today' ? '今日 · UTC 0 点起' : '累计使用量' }}</span>
          </div>
          <div class="traffic-controls">
            <SearchInput
              v-model="trafficQuery"
              placeholder="搜索用户"
            />
            <SegmentedControl
              :items="trafficRangeOptions"
              :model-value="trafficRange"
              aria-label="流量时间范围"
              @update:model-value="setRange"
            />
          </div>
        </div>

        <ErrorBanner
          v-if="trafficError"
          :message="trafficError"
          @dismiss="trafficError = ''"
        />

        <DataTable
          :columns="trafficColumns"
          :rows="filteredTraffic"
          :row-key="(row) => row.user_id"
          :loading="trafficInitialLoading"
          :bordered="false"
          clickable
          aria-label="用户流量表格"
          @row-click="onRowClick"
        >
          <template #cell-username="{ row }">
            <div class="user-cell">
              <span
                class="mono-avatar small"
                :style="{ background: avatarColor(row.user_id) }"
              >{{ nameInitials(row.username) }}</span>
              <RouterLink
                :to="`/users/${row.user_id}`"
                class="user-link"
                @click.stop
              >
                {{ row.username }}
              </RouterLink>
            </div>
          </template>
          <template #cell-status="{ row }">
            <StatusBadge v-bind="userStatusInfo(row.status)" />
          </template>
          <template #cell-upload_bytes="{ row }">
            <span class="mono">{{ formatBytes(row.upload_bytes) }}</span>
          </template>
          <template #cell-download_bytes="{ row }">
            <span class="mono">{{ formatBytes(row.download_bytes) }}</span>
          </template>
          <template #cell-total_bytes="{ row }">
            <strong class="mono">{{ formatBytes(row.total_bytes) }}</strong>
          </template>
          <template #cell-quota="{ row }">
            <div class="quota-cell">
              <ProgressBar
                v-if="row.transfer_enable > 0"
                :percent="quotaPercent(row)"
                compact
              />
              <span class="quota-text mono">{{ quotaText(row) }}</span>
            </div>
          </template>
          <template #cell-expand="{ row }">
            <button
              type="button"
              class="expand-btn"
              :aria-expanded="expandedUsers.has(row.user_id)"
              :aria-label="'展开 ' + row.username + ' 的节点明细'"
              @click.stop="toggleExpand(row.user_id)"
            >
              <ChevronRight
                :size="14"
                class="chevron"
                :class="{ open: expandedUsers.has(row.user_id) }"
              />
            </button>
          </template>
          <template #row-extra="{ row, colspan }">
            <tr
              v-if="expandedUsers.has(row.user_id)"
              class="detail-row"
            >
              <td :colspan="colspan">
                <p
                  v-if="row.nodes.length === 0"
                  class="empty-tip"
                >
                  该范围内无节点流量记录
                </p>
                <div
                  v-else
                  class="node-subtable-wrap"
                >
                  <table class="node-subtable">
                    <thead>
                      <tr>
                        <th>节点</th>
                        <th>服务器</th>
                        <th class="r">
                          ↑ 上传
                        </th>
                        <th class="r">
                          ↓ 下载
                        </th>
                        <th class="r">
                          合计
                        </th>
                      </tr>
                    </thead>
                    <tbody>
                      <tr
                        v-for="node in row.nodes"
                        :key="node.node_id"
                      >
                        <td>{{ node.node_name }}</td>
                        <td class="text-secondary">
                          {{ node.server_name }}
                        </td>
                        <td class="r mono">
                          {{ formatBytes(node.upload_bytes) }}
                        </td>
                        <td class="r mono">
                          {{ formatBytes(node.download_bytes) }}
                        </td>
                        <td class="r mono">
                          {{ formatBytes(node.total_bytes) }}
                        </td>
                      </tr>
                    </tbody>
                  </table>
                </div>
              </td>
            </tr>
          </template>
          <template #empty>
            {{ trafficQuery ? '没有匹配的用户' : '暂无用户流量数据' }}
          </template>
        </DataTable>

        <div class="traffic-foot">
          <span>共 {{ filteredTraffic.length }} 位用户</span>
          <span>点击行可展开节点明细</span>
        </div>
      </section>
    </div>

    <ServerFormDialog
      :open="showCreateServer"
      @close="showCreateServer = false"
      @saved="loadServers"
      @created="handleServerCreated"
    />
  </section>
</template>

<style scoped>
.dash-grid {
  display: grid;
  grid-template-columns: minmax(0, 2fr) minmax(300px, 1fr);
  gap: 16px;
  margin-bottom: 16px;
  align-items: stretch;
}

.dash-grid.single {
  grid-template-columns: minmax(0, 1fr);
}

.dash-grid > .card + .card {
  margin-top: 0;
}

.panel-head {
  margin-bottom: 14px;
}

.panel-head-left {
  display: flex;
  align-items: baseline;
  gap: 10px;
  min-width: 0;
  flex-wrap: wrap;
}

.panel-sub {
  font-size: 12px;
  color: var(--color-text-secondary);
}

.spin {
  animation: spin 0.8s linear infinite;
}

@keyframes spin {
  to {
    transform: rotate(360deg);
  }
}

/* Fleet tiles */
.fleet-grid {
  display: grid;
  grid-template-columns: repeat(4, minmax(0, 1fr));
  gap: 10px;
}

.fleet-skeleton {
  height: 112px;
  border-radius: 9px;
}

.fleet-tile {
  display: flex;
  flex-direction: column;
  gap: 10px;
  padding: 12px;
  border: 1px solid var(--color-border);
  border-radius: 9px;
  background: var(--color-surface-muted);
  color: var(--color-text);
  transition: border-color 0.14s ease, background-color 0.14s ease, transform 0.14s ease;
}

.fleet-tile:hover {
  border-color: var(--color-border-strong);
  background: var(--color-surface);
  color: var(--color-text);
  transform: translateY(-1px);
}

.fleet-tile.muted {
  opacity: 0.62;
}

.tile-top {
  display: flex;
  align-items: center;
  gap: 7px;
  min-width: 0;
}

.tile-name {
  flex: 1;
  min-width: 0;
  overflow: hidden;
  font-size: 12.5px;
  font-weight: 600;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.tile-metrics {
  display: grid;
  grid-template-columns: repeat(2, minmax(0, 1fr));
  gap: 7px 10px;
}

.tile-met {
  display: flex;
  flex-direction: column;
  gap: 3px;
  min-width: 0;
}

.tile-met-row {
  display: flex;
  justify-content: space-between;
  gap: 4px;
  font-size: 11px;
  color: var(--color-text-secondary);
}

.tile-met-row .num {
  color: var(--color-text-ink-2);
}

.tile-met-meta {
  display: flex;
  flex-direction: column;
  justify-content: space-between;
  font-size: 11px;
  color: var(--color-text-secondary);
}

.tile-met-meta span {
  display: flex;
  justify-content: space-between;
}

.tile-met-meta strong {
  color: var(--color-text);
  font-weight: 600;
}

/* Attention card */
.attention-card {
  display: flex;
  flex-direction: column;
  padding: 0;
  overflow: hidden;
}

.attention-head {
  display: flex;
  align-items: center;
  gap: 8px;
  padding: 14px 16px 12px;
}

.attention-head .card-title {
  margin: 0;
}

.attention-badge {
  display: inline-flex;
  align-items: center;
  height: 20px;
  padding: 0 7px;
  border-radius: 5px;
  font-size: 11px;
  font-weight: 600;
}

.attention-badge.alert {
  background: var(--color-danger-soft);
  color: var(--color-danger);
}

.attention-badge.ok {
  background: var(--color-success-soft);
  color: var(--color-success);
}

.attention-sub {
  margin-left: auto;
  font-size: 12px;
  color: var(--color-text-secondary);
}

.attention-loading {
  display: flex;
  flex-direction: column;
  gap: 8px;
  padding: 0 16px 16px;
}

.attention-skeleton {
  height: 44px;
}

.attention-empty {
  flex: 1;
  display: grid;
  place-items: center;
  min-height: 180px;
  padding: 24px 16px;
  border-top: 1px solid var(--color-border);
  text-align: center;
  color: var(--color-text-secondary);
  font-size: 13px;
}

.attention-row {
  display: flex;
  align-items: flex-start;
  gap: 11px;
  padding: 11px 16px;
  border-top: 1px solid var(--color-border);
  color: var(--color-text);
  transition: background-color 0.12s ease;
}

.attention-row:hover {
  background: var(--color-surface-muted);
  color: var(--color-text);
}

.attention-ic {
  display: grid;
  width: 28px;
  height: 28px;
  flex: none;
  place-items: center;
  border-radius: 7px;
}

.attention-ic.danger {
  background: var(--color-danger-soft);
  color: var(--color-danger);
}

.attention-ic.warning {
  background: var(--color-warning-soft);
  color: var(--color-warning);
}

.attention-ic.info {
  background: var(--color-info-soft);
  color: var(--color-info);
}

.attention-copy {
  flex: 1;
  min-width: 0;
  display: flex;
  flex-direction: column;
  gap: 2px;
}

.attention-copy strong {
  font-size: 13px;
  font-weight: 600;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.attention-copy span {
  font-size: 12px;
  color: var(--color-text-secondary);
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.attention-go {
  flex: none;
  align-self: center;
  color: var(--color-text-faint);
}

/* Traffic card */
.traffic-card {
  padding: 0;
  overflow: hidden;
}

.traffic-card :deep(.data-table) {
  min-width: 660px;
  /* Fixed layout + percentage columns spreads content evenly across the
     wide card instead of packing everything to the right of 用户. */
  table-layout: fixed;
}

.traffic-card :deep(.data-table td:last-child) {
  text-align: center;
}

.traffic-head {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 12px;
  flex-wrap: wrap;
  padding: 14px 16px;
  border-bottom: 1px solid var(--color-border);
}

.traffic-head .card-title {
  margin: 0;
}

.traffic-controls {
  display: flex;
  align-items: center;
  gap: 8px;
  flex-wrap: wrap;
}

.traffic-controls :deep(.search-input) {
  width: 170px;
}

.traffic-card :deep(.error-banner) {
  margin: 12px 16px;
}

.user-cell {
  display: inline-flex;
  align-items: center;
  gap: 8px;
}

.mono-avatar.small {
  width: 22px;
  height: 22px;
  font-size: 10px;
}

.user-link {
  font-weight: 600;
}

.user-link:hover {
  color: var(--color-accent);
}

.quota-cell {
  display: flex;
  flex-direction: column;
  gap: 4px;
  min-width: 135px;
}

.quota-text {
  font-size: 11.5px;
  color: var(--color-text-secondary);
}

.expand-btn {
  display: inline-grid;
  width: 24px;
  height: 24px;
  place-items: center;
  border: 0;
  border-radius: var(--radius-xs);
  background: transparent;
  color: var(--color-text-secondary);
  cursor: pointer;
}

.expand-btn:hover {
  background: var(--color-sunken);
  color: var(--color-text);
}

.chevron {
  transition: transform 0.14s ease;
}

.chevron.open {
  transform: rotate(90deg);
}

.detail-row td {
  padding: 0 !important;
  background: var(--color-surface-muted);
}

.node-subtable-wrap {
  padding: 2px 16px 14px 44px;
  overflow-x: auto;
}

/* Inset panel: keeps columns readable on wide cards instead of stretching edge to edge. */
.node-subtable {
  width: 100%;
  max-width: 760px;
  border-collapse: separate;
  border-spacing: 0;
  font-size: 12.5px;
  background: var(--color-surface);
  border: 1px solid var(--color-border);
  border-radius: var(--radius-md);
  box-shadow: var(--shadow-sm);
}

.node-subtable th {
  padding: 7px 12px;
  background: var(--color-surface-muted);
  color: var(--color-text-secondary);
  font-size: 11px;
  font-weight: 600;
  text-align: left;
  white-space: nowrap;
  border-bottom: 1px solid var(--color-border);
}

.node-subtable thead th:first-child {
  border-top-left-radius: calc(var(--radius-md) - 1px);
}

.node-subtable thead th:last-child {
  border-top-right-radius: calc(var(--radius-md) - 1px);
}

.node-subtable td {
  padding: 8px 12px;
  border-bottom: 1px solid var(--color-border);
}

.node-subtable tbody tr:hover td {
  background: var(--color-surface-muted);
}

.node-subtable tbody tr:last-child td {
  border-bottom: 0;
}

.node-subtable tbody tr:last-child td:first-child {
  border-bottom-left-radius: calc(var(--radius-md) - 1px);
}

.node-subtable tbody tr:last-child td:last-child {
  border-bottom-right-radius: calc(var(--radius-md) - 1px);
}

.node-subtable .r {
  text-align: right;
  white-space: nowrap;
}

.node-subtable td.r:last-child {
  font-weight: 600;
}

.detail-row .empty-tip {
  margin: 2px 16px 14px 44px;
  padding: 18px 0;
  font-size: 12.5px;
  color: var(--color-text-faint);
  background: var(--color-surface);
  border: 1px dashed var(--color-border-strong);
  border-radius: var(--radius-md);
}

.traffic-foot {
  display: flex;
  justify-content: space-between;
  padding: 10px 16px;
  border-top: 1px solid var(--color-border);
  background: var(--color-surface-muted);
  color: var(--color-text-secondary);
  font-size: 12px;
}

/* Rank card */
.rank-card {
  display: flex;
  flex-direction: column;
}

.rank-legend-inline {
  display: inline-flex;
  align-items: center;
  gap: 10px;
  font-size: 11px;
  color: var(--color-text-secondary);
}

.rank-legend-inline span {
  display: inline-flex;
  align-items: center;
  gap: 4px;
}

.swatch-down,
.swatch-up {
  display: inline-block;
  width: 10px;
  height: 3px;
  border-radius: 2px;
}

.swatch-down {
  background: var(--color-chart-down);
}

.swatch-up {
  background: var(--color-chart-up);
}

@media (max-width: 1240px) {
  .fleet-grid {
    grid-template-columns: repeat(2, minmax(0, 1fr));
  }
}

@media (max-width: 1024px) {
  .dash-grid {
    grid-template-columns: minmax(0, 1fr);
  }
}

@media (max-width: 560px) {
  .fleet-grid {
    grid-template-columns: minmax(0, 1fr);
  }
}
</style>
