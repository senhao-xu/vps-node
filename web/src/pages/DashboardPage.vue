<script setup lang="ts">
import { computed, onMounted, onUnmounted, ref, watch } from 'vue'
import { useRouter } from 'vue-router'
import { Plus, RefreshCw } from 'lucide-vue-next'
import { getDashboardTraffic } from '@/api/dashboard'
import { listNodes } from '@/api/nodes'
import type { TrafficQueryParams } from '@/api/types'
import ErrorBanner from '@/components/ErrorBanner.vue'
import ServerFormDialog from '@/components/ServerFormDialog.vue'
import TrafficTrendCard from '@/components/TrafficTrendCard.vue'
import DashboardAttentionPanel from '@/components/dashboard/DashboardAttentionPanel.vue'
import ServerFleetGrid from '@/components/dashboard/ServerFleetGrid.vue'
import TrafficRankCard from '@/components/dashboard/TrafficRankCard.vue'
import UserTrafficPanel from '@/components/dashboard/UserTrafficPanel.vue'
import MetricStrip from '@/components/ui/MetricStrip.vue'
import PageHeader from '@/components/ui/PageHeader.vue'
import type { RankListItem } from '@/components/RankList.vue'
import { useDashboardMetrics } from '@/composables/useDashboardMetrics'
import { useServerFleet } from '@/composables/useServerFleet'
import { useSnapshot } from '@/composables/useSnapshot'
import { useUserTraffic } from '@/composables/useUserTraffic'
import { useAuthStore } from '@/stores/auth'
import { useOverviewStore } from '@/stores/overview'
import { useToastStore } from '@/stores/toast'
import { formatBytes } from '@/utils/format'

const router = useRouter()
const auth = useAuthStore()
const overview = useOverviewStore()
const toast = useToastStore()

const showCreateServer = ref(false)
const refreshing = ref(false)
const overviewErrorVisible = ref(true)
let unmounted = false

const trendCardRef = ref<InstanceType<typeof TrafficTrendCard> | null>(null)

const {
  trafficRange,
  trafficLoading,
  trafficError,
  trafficStatus,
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
} = useUserTraffic()

const {
  servers,
  serversLoading,
  serversError,
  serversStatus,
  usersError,
  usersStatus,
  attentionItems,
  loadServers,
  loadUsersSnapshot,
} = useServerFleet()

const { metrics: baseMetrics } = useDashboardMetrics()

// The metrics loader keeps old counts on failure without reporting the outcome.
// Load this pair once here so it participates in the dashboard refresh result.
const { data: counts, status: countsStatus, load: loadNodeCounts } = useSnapshot(async () => {
  const [active, all] = await Promise.all([
    listNodes({ status: 'active', page: 1, pageSize: 1 }),
    listNodes({ page: 1, pageSize: 1 }),
  ])
  return { active: active.total, total: all.total }
})

const metrics = computed(() => baseMetrics.value.map(item => {
  if (item.key !== 'nodes') return item
  const failed = countsStatus.value === 'stale' || countsStatus.value === 'unavailable'
  return {
    ...item,
    value: counts.value?.active ?? (failed ? '—' : '…'),
    subValue: counts.value ? `/ ${counts.value.total}` : undefined,
    hint: failed ? (counts.value ? '刷新失败，显示上次数据' : '节点统计加载失败') : item.hint,
    tone: failed ? 'warning' as const : item.tone,
  }
}))

const greeting = computed(() => {
  const hr = new Date().getHours()
  const prefix = hr < 6 ? '夜深了' : hr < 12 ? '早上好' : hr < 18 ? '下午好' : '晚上好'
  return `${prefix}，${auth.username || 'admin'}`
})

const headerSubtitle = computed(() => {
  const stats = overview.stats
  if (overview.unavailable) return '概览加载失败，请重试'
  if (!stats) return '正在汇总服务器、节点与流量状态…'
  const prefix = overview.stale ? '概览刷新失败，显示上次数据 · ' : ''
  return `${prefix}${stats.servers_online}/${stats.servers_total} 台服务器在线 · ${stats.users_online} 位用户在线 · 今日已转发 ${formatBytes(stats.traffic_today_bytes)}`
})

const retryNeeded = computed(() => overview.error || serversError.value || usersError.value ||
  trafficError.value || countsStatus.value === 'stale' || countsStatus.value === 'unavailable')

watch(
  () => overview.error,
  (message) => {
    if (message) overviewErrorVisible.value = true
  },
)

function loadGlobalTraffic(params: TrafficQueryParams) {
  return getDashboardTraffic(params)
}

function retryAttention() {
  if (serversError.value) void loadServers()
  if (usersError.value) void loadUsersSnapshot()
}

async function refreshDashboard() {
  if (refreshing.value) return
  refreshing.value = true
  overviewErrorVisible.value = true
  try {
    const requests = {
      概览: overview.refresh(),
      用户流量: loadTraffic(),
      流量趋势: trendCardRef.value?.refresh(),
      服务器: loadServers(),
      节点统计: loadNodeCounts(),
      用户: loadUsersSnapshot(),
    }
    const results = await Promise.allSettled(Object.values(requests))
    if (unmounted) return
    const failed = Object.keys(requests).filter((_, index) => {
      const result = results[index]
      return result.status === 'rejected' || result.value === false
    })
    if (failed.length) {
      toast.show(`${failed.join('、')}刷新失败，请重试`, 'danger')
    } else if (results.every(result => result.status === 'fulfilled' && result.value !== undefined)) {
      toast.show('已刷新数据')
    }
  } finally {
    refreshing.value = false
  }
}

function onRankSelect(item: RankListItem) {
  if (item.to) void router.push(item.to)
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
  unmounted = true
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
          <span>{{ refreshing ? '刷新中' : retryNeeded ? '重试刷新' : '刷新' }}</span>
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
      v-if="(overview.unavailable || overview.stale) && overviewErrorVisible"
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

      <DashboardAttentionPanel
        :items="attentionItems"
        :servers-status="serversStatus"
        :users-status="usersStatus"
        @retry="retryAttention"
      />
    </div>

    <div class="dash-grid">
      <ServerFleetGrid
        :servers="servers"
        :loading="serversLoading"
        :status="serversStatus"
        :error="serversError"
        @retry="loadServers"
      />

      <TrafficRankCard
        :items="trafficItems"
        :loading="trafficInitialLoading"
        :status="trafficStatus"
        @select="onRankSelect"
      />
    </div>

    <div class="dash-grid single">
      <UserTrafficPanel
        v-model:query="trafficQuery"
        :range="trafficRange"
        :rows="filteredTraffic"
        :node-breakdown="nodeBreakdownByUser"
        :totals="visibleTrafficTotals"
        :total-user-count="totalTrafficUserCount"
        :sort-key="trafficSortKey"
        :sort-dir="trafficSortDir"
        :loading="trafficLoading"
        :initial-loading="trafficInitialLoading"
        :status="trafficStatus"
        :error="trafficError"
        :expanded-users="expandedUsers"
        :all-visible-expanded="allVisibleExpanded"
        @change-range="setRange"
        @sort="onTrafficSort"
        @toggle-expand="toggleExpand"
        @toggle-all="toggleExpandAll"
        @retry="loadTraffic"
      />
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

/* Panel-head variants live inside the dashboard section components; style them
   from the grid owner so the definitions stay single-sourced. */
.dash-grid :deep(.panel-head) {
  margin-bottom: 14px;
}

.dash-grid :deep(.panel-head-left) {
  display: flex;
  align-items: baseline;
  gap: 10px;
  min-width: 0;
  flex-wrap: wrap;
}

.dash-grid :deep(.panel-sub) {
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

@media (max-width: 1024px) {
  .dash-grid {
    grid-template-columns: minmax(0, 1fr);
  }
}
</style>
