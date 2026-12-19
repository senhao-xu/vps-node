<script setup lang="ts">
import { computed, onMounted, onUnmounted, ref, useId, watch } from 'vue'
import { BarChart3, List, RefreshCw, X } from 'lucide-vue-next'
import { getTopHosts, getUserVisits } from '@/api/visits'
import { errorMessage } from '@/api/http'
import type { TopHost, Visit } from '@/api/types'
import DataTable, { type Column } from '@/components/DataTable.vue'
import ErrorBanner from '@/components/ErrorBanner.vue'
import TablePaginator from '@/components/TablePaginator.vue'
import TopHostsRank, { type TopHostMetric, type TopHostRange } from '@/components/TopHostsRank.vue'
import VisitTargetCell from '@/components/VisitTargetCell.vue'
import SearchInput from '@/components/ui/SearchInput.vue'
import SegmentedControl from '@/components/ui/SegmentedControl.vue'
import { formatBytes, formatDateTime, formatRelative } from '@/utils/format'

type VisitsTab = 'top' | 'records'

const props = defineProps<{
  userId: number
}>()

const uid = useId()
const topTabId = `${uid}-tab-top`
const recordsTabId = `${uid}-tab-records`
const topPanelId = `${uid}-panel-top`
const recordsPanelId = `${uid}-panel-records`

const activeTab = ref<VisitsTab>('top')

// Per-site aggregate ranking for this user (GET /api/visits/top?user_id=...).
const topHosts = ref<TopHost[]>([])
const topLoading = ref(false)
const topError = ref('')

// 与访问记录页一致：默认打开即「当天」，可选 当天 / 7天 / 30天。
const topRange = ref<TopHostRange>('1')
const topRangeItems: Array<{ value: TopHostRange; label: string }> = [
  { value: '1', label: '当天' },
  { value: '7', label: '7天' },
  { value: '30', label: '30天' },
]

const rangeLabel = computed(() => (topRange.value === '1' ? '当天' : `近 ${topRange.value} 天`))

const topMetric = ref<TopHostMetric>('traffic')
const topMetricItems: Array<{ value: TopHostMetric; label: string }> = [
  { value: 'traffic', label: '按流量' },
  { value: 'hits', label: '按次数' },
]

// Paginated per-connection visit records for this user (GET /api/users/:id/visits).
const items = ref<Visit[]>([])
const total = ref(0)
const overallTotal = ref<number | null>(null)
const page = ref(1)
const pageSize = ref(20)
const hostFilter = ref('')
const appliedHost = ref('')
// 排行里的合并服务行下钻后生效的服务筛选；与域名筛选互斥。
const appliedService = ref<{ key: string; name: string } | null>(null)
const loading = ref(false)
const error = ref('')

const columns: Column[] = [
  { key: 'created_at', label: '时间', width: '220px' },
  { key: 'target', label: '目标' },
  { key: 'network', label: '协议', width: '72px' },
  { key: 'traffic', label: '流量', align: 'right', width: '104px' },
  { key: 'node_name', label: '节点', width: '175px' },
  { key: 'client_ip', label: '来源 IP', width: '145px' },
]

const headerCount = computed(() => overallTotal.value ?? total.value)

// 当前生效的排行行键：服务筛选为 "service:<key>"，否则为域名筛选值。
const activeKey = computed(() =>
  appliedService.value ? `service:${appliedService.value.key}` : appliedHost.value,
)

const filterTitle = computed(() =>
  appliedService.value
    ? `已按服务 ${appliedService.value.name} 筛选`
    : `已按域名 ${appliedHost.value} 筛选`,
)

const emptyText = computed(() => {
  if (appliedService.value) return `未找到「${appliedService.value.name}」网段内的访问记录`
  if (appliedHost.value) return `未找到包含「${appliedHost.value}」的访问记录`
  return '该用户暂无访问记录'
})

function visitTraffic(row: Visit): string {
  const sum = row.upload + row.download
  return sum > 0 ? formatBytes(sum) : '—'
}

function visitTrafficTitle(row: Visit): string {
  return `↑ ${formatBytes(row.upload)} · ↓ ${formatBytes(row.download)}`
}

let loadSeq = 0
let topSeq = 0

async function loadTop() {
  const seq = ++topSeq
  topLoading.value = true
  topError.value = ''
  try {
    const result = await getTopHosts({
      userId: props.userId,
      days: Number(topRange.value),
      limit: 10,
      metric: topMetric.value,
    })
    if (seq !== topSeq) return
    topHosts.value = result.items
  } catch (err) {
    if (seq !== topSeq) return
    topError.value = errorMessage(err)
  } finally {
    if (seq === topSeq) topLoading.value = false
  }
}

async function loadRecords() {
  const seq = ++loadSeq
  const host = appliedHost.value || undefined
  const service = appliedService.value?.key
  loading.value = true
  error.value = ''
  try {
    const result = await getUserVisits(props.userId, {
      host,
      service,
      page: page.value,
      pageSize: pageSize.value,
    })
    if (seq !== loadSeq) return
    items.value = result.items
    total.value = result.total
    if (!host && !service) {
      overallTotal.value = result.total
    }
    if (result.items.length === 0 && result.total > 0 && page.value > 1) {
      page.value = Math.ceil(result.total / pageSize.value)
      void loadRecords()
    }
  } catch (err) {
    if (seq !== loadSeq) return
    error.value = errorMessage(err)
  } finally {
    if (seq === loadSeq) loading.value = false
  }
}

function reload() {
  void loadRecords()
  void loadTop()
}

function onTopRangeChange(value: TopHostRange) {
  topRange.value = value
  void loadTop()
}

function onTopMetricChange(value: TopHostMetric) {
  topMetric.value = value
  void loadTop()
}

// 排行行下钻：合并的服务行按服务筛选，普通行按域名筛选；两者互斥。
function selectHost(host: TopHost) {
  if (host.service_key) {
    appliedService.value = { key: host.service_key, name: host.service ?? host.dest_host }
    hostFilter.value = ''
    appliedHost.value = ''
  } else {
    appliedService.value = null
    hostFilter.value = host.dest_host
    appliedHost.value = host.dest_host
  }
  page.value = 1
  activeTab.value = 'records'
  void loadRecords()
}

function onSearch() {
  // 域名与服务筛选互斥：一次域名搜索即替换服务筛选。
  appliedService.value = null
  appliedHost.value = hostFilter.value.trim()
  page.value = 1
  void loadRecords()
}

function clearHostFilter() {
  hostFilter.value = ''
  appliedHost.value = ''
  page.value = 1
  void loadRecords()
}

function clearServiceFilter() {
  appliedService.value = null
  page.value = 1
  void loadRecords()
}

function onPageChange(nextPage: number, nextSize: number) {
  page.value = nextPage
  pageSize.value = nextSize
  void loadRecords()
}

watch(
  () => props.userId,
  () => {
    activeTab.value = 'top'
    hostFilter.value = ''
    appliedHost.value = ''
    appliedService.value = null
    page.value = 1
    items.value = []
    topHosts.value = []
    total.value = 0
    overallTotal.value = null
    error.value = ''
    topError.value = ''
    reload()
  },
)

onMounted(() => {
  reload()
})

onUnmounted(() => {
  loadSeq += 1
  topSeq += 1
})
</script>

<template>
  <section class="card card-flush">
    <div class="card-flush-head">
      <div class="head-title">
        <h2 class="card-title">
          访问站点
        </h2>
        <span class="count-badge">{{ headerCount.toLocaleString() }}</span>
      </div>
      <button
        type="button"
        class="btn ghost small"
        :disabled="loading || topLoading"
        @click="reload"
      >
        <RefreshCw
          :size="13"
          :class="{ spin: loading || topLoading }"
          aria-hidden="true"
        />
        刷新
      </button>
    </div>

    <div
      class="signal-tabs visits-tabs"
      role="tablist"
      aria-label="访问站点视图"
    >
      <button
        :id="topTabId"
        type="button"
        role="tab"
        class="signal-tab"
        :class="{ active: activeTab === 'top' }"
        :aria-selected="activeTab === 'top'"
        :aria-controls="topPanelId"
        @click="activeTab = 'top'"
      >
        <BarChart3
          :size="14"
          aria-hidden="true"
        />
        <span>站点排行</span>
        <span
          v-if="topHosts.length > 0"
          class="tab-count"
        >{{ topHosts.length }}</span>
      </button>
      <button
        :id="recordsTabId"
        type="button"
        role="tab"
        class="signal-tab"
        :class="{ active: activeTab === 'records' }"
        :aria-selected="activeTab === 'records'"
        :aria-controls="recordsPanelId"
        @click="activeTab = 'records'"
      >
        <List
          :size="14"
          aria-hidden="true"
        />
        <span>访问明细</span>
        <span class="tab-count">{{ total.toLocaleString() }}</span>
        <i
          v-if="activeKey"
          class="status-dot primary"
          :title="filterTitle"
        />
      </button>
    </div>

    <!-- Tab 1: Per-site traffic & hits ranking -->
    <div
      v-show="activeTab === 'top'"
      :id="topPanelId"
      role="tabpanel"
      :aria-labelledby="topTabId"
      class="tab-panel top-panel"
    >
      <div class="panel-toolbar">
        <div class="top-controls">
          <SegmentedControl
            :items="topMetricItems"
            :model-value="topMetric"
            aria-label="站点排序指标"
            @update:model-value="onTopMetricChange"
          />
          <SegmentedControl
            :items="topRangeItems"
            :model-value="topRange"
            aria-label="站点时间范围"
            @update:model-value="onTopRangeChange"
          />
        </div>
        <span class="panel-hint">点击站点查看对应访问明细</span>
      </div>

      <ErrorBanner
        v-if="topError"
        :message="topError"
        @dismiss="topError = ''"
      />

      <TopHostsRank
        :items="topHosts"
        :metric="topMetric"
        :range-days="Number(topRange)"
        :loading="topLoading"
        layout="grid"
        :active-key="activeKey"
        :skeleton-rows="6"
        empty-title="暂无站点聚合数据"
        :empty-hint="`该用户${rangeLabel}内暂无上报的站点统计`"
        show-drill-cue
        @select="selectHost"
      />
    </div>

    <!-- Tab 2: Filterable & paginated connection records -->
    <div
      v-show="activeTab === 'records'"
      :id="recordsPanelId"
      role="tabpanel"
      :aria-labelledby="recordsTabId"
      class="tab-panel records-panel"
    >
      <div
        v-if="error"
        class="records-pad"
      >
        <ErrorBanner
          :message="error"
          @dismiss="error = ''"
        />
      </div>

      <div class="records-toolbar">
        <SearchInput
          v-model="hostFilter"
          placeholder="搜索域名…"
          @search="onSearch"
        />
        <button
          v-if="appliedHost"
          type="button"
          class="active-host-chip"
          title="点击清除域名筛选"
          @click="clearHostFilter"
        >
          <span class="chip-label">域名</span>
          <span class="mono chip-val">{{ appliedHost }}</span>
          <X :size="12" />
        </button>
        <button
          v-if="appliedService"
          type="button"
          class="active-host-chip"
          title="点击清除服务筛选"
          @click="clearServiceFilter"
        >
          <span class="chip-label">服务</span>
          <span class="chip-val">{{ appliedService.name }}</span>
          <X :size="12" />
        </button>
        <span class="records-meta text-secondary">
          {{ activeKey ? `匹配 ${total.toLocaleString()} 条` : `共 ${total.toLocaleString()} 条` }}
        </span>
      </div>

      <DataTable
        :columns="columns"
        :rows="items"
        :row-key="(row) => row.id"
        :loading="loading"
        :bordered="false"
        aria-label="用户访问记录"
      >
        <template #cell-created_at="{ row }">
          <span class="mono">{{ formatDateTime(row.created_at) }}</span>
          <span class="text-secondary">（{{ formatRelative(row.created_at) }}）</span>
        </template>
        <template #cell-target="{ row }">
          <VisitTargetCell
            :host="row.dest_host"
            :port="row.dest_port"
            :service="row.service"
          />
        </template>
        <template #cell-network="{ row }">
          <span
            class="net-pill"
            :class="row.network?.toLowerCase()"
          >{{ row.network || '—' }}</span>
        </template>
        <template #cell-traffic="{ row }">
          <span
            class="mono text-secondary"
            :title="visitTrafficTitle(row)"
          >{{ visitTraffic(row) }}</span>
        </template>
        <template #cell-node_name="{ row }">
          <div class="node-col">
            <span>{{ row.node_name || '—' }}</span>
            <RouterLink
              v-if="row.server_name"
              :to="`/servers/${row.server_id}`"
              class="srv-sub"
            >
              {{ row.server_name }}
            </RouterLink>
          </div>
        </template>
        <template #cell-client_ip="{ row }">
          <span
            v-if="row.client_ip"
            class="mono text-secondary"
          >{{ row.client_ip }}</span>
          <span
            v-else
            class="text-secondary"
          >—</span>
        </template>
        <template #empty>
          {{ emptyText }}
        </template>
      </DataTable>

      <div
        v-if="total > 0 || page > 1"
        class="records-footer"
      >
        <TablePaginator
          :page="page"
          :page-size="pageSize"
          :total="total"
          @change="onPageChange"
        />
      </div>
    </div>
  </section>
</template>

<style scoped>
.head-title {
  display: inline-flex;
  align-items: center;
  gap: 8px;
}

.visits-tabs {
  margin-bottom: 0;
  padding: 0 18px;
  background: var(--color-surface);
}

.tab-panel {
  min-width: 0;
}

.top-panel {
  display: flex;
  flex-direction: column;
  gap: 14px;
  padding: 16px 18px 18px;
}

.panel-toolbar {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 10px;
  flex-wrap: wrap;
}

.top-controls {
  display: inline-flex;
  align-items: center;
  gap: 8px;
  flex-wrap: wrap;
}

.panel-hint {
  font-size: 12px;
  color: var(--color-text-secondary);
}

.records-pad {
  padding: 14px 18px 0;
}

.records-toolbar {
  display: flex;
  align-items: center;
  gap: 10px;
  flex-wrap: wrap;
  padding: 14px 18px;
  border-bottom: 1px solid var(--color-border);
}

.active-host-chip {
  display: inline-flex;
  align-items: center;
  gap: 6px;
  max-width: 100%;
  height: 28px;
  padding: 0 9px;
  border: 1px solid var(--color-accent-border);
  border-radius: var(--radius-full);
  background: var(--color-accent-soft);
  color: var(--color-accent);
  font-size: 12px;
  font-weight: 560;
  cursor: pointer;
  transition: border-color 0.14s ease, background-color 0.14s ease;
}

.active-host-chip:hover {
  border-color: var(--color-accent);
}

.chip-label {
  flex: none;
  font-size: 11px;
  opacity: 0.85;
}

.chip-val {
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
  max-width: 240px;
}

.records-meta {
  margin-left: auto;
  font-size: 12px;
  white-space: nowrap;
}

.node-col {
  display: flex;
  flex-direction: column;
  line-height: 1.3;
}

.srv-sub {
  font-size: 11px;
  color: var(--color-text-secondary);
}

.records-footer {
  padding: 0 18px 14px;
  border-top: 1px solid var(--color-border);
}

.spin {
  animation: spin 0.9s linear infinite;
}

@keyframes spin {
  to {
    transform: rotate(360deg);
  }
}

@media (max-width: 700px) {
  .visits-tabs {
    padding: 0 12px;
  }

  .top-panel {
    padding: 14px 14px 16px;
  }

  .records-toolbar {
    padding: 12px 14px;
  }

  .records-meta {
    margin-left: 0;
  }

  .records-footer {
    padding: 0 14px 12px;
  }
}
</style>
