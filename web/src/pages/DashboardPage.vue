<script setup lang="ts">
import { computed, onMounted, ref, watch } from 'vue'
import { useRouter } from 'vue-router'
import { Plus, RefreshCw } from 'lucide-vue-next'
import { getDashboardTraffic } from '@/api/dashboard'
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

const trendCardRef = ref<InstanceType<typeof TrafficTrendCard> | null>(null)

const {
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
} = useUserTraffic()

const {
  servers,
  serversLoading,
  serversError,
  serversLoaded,
  attentionItems,
  loadServers,
  loadUsersSnapshot,
} = useServerFleet()

const { metrics, loadNodeCounts } = useDashboardMetrics()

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

watch(
  () => overview.error,
  (message) => {
    if (message) overviewErrorVisible.value = true
  },
)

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

      <DashboardAttentionPanel
        :items="attentionItems"
        :loading="serversLoading && !serversLoaded"
      />
    </div>

    <div class="dash-grid">
      <ServerFleetGrid
        :servers="servers"
        :loading="serversLoading"
        :error="serversError"
        @dismiss-error="serversError = ''"
      />

      <TrafficRankCard
        :items="trafficItems"
        :loading="trafficInitialLoading"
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
        :error="trafficError"
        :expanded-users="expandedUsers"
        :all-visible-expanded="allVisibleExpanded"
        @change-range="setRange"
        @sort="onTrafficSort"
        @toggle-expand="toggleExpand"
        @toggle-all="toggleExpandAll"
        @dismiss-error="trafficError = ''"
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
