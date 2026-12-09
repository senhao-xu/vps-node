<script setup lang="ts">
import { computed, onMounted, ref, watch } from 'vue'
import { RefreshCw } from 'lucide-vue-next'
import { getTopHosts, getUserVisits } from '@/api/visits'
import { errorMessage } from '@/api/http'
import type { TopHost, Visit } from '@/api/types'
import DataTable, { type Column } from '@/components/DataTable.vue'
import ErrorBanner from '@/components/ErrorBanner.vue'
import ProgressBar from '@/components/ProgressBar.vue'
import SegmentedControl from '@/components/ui/SegmentedControl.vue'
import { formatBytes, formatDateTime, formatRelative } from '@/utils/format'

const props = defineProps<{
  userId: number
}>()

const items = ref<Visit[]>([])
const total = ref(0)
const loading = ref(false)
const error = ref('')

// Per-site aggregate ranking for this user, served by GET /api/visits/top
// (user-scoped). Options mirror the visits page「热门站点」card.
const topHosts = ref<TopHost[]>([])
const topLoading = ref(false)
const topError = ref('')

type TopRange = '7' | '30' | '90'
type TopMetric = 'hits' | 'traffic'

const topRange = ref<TopRange>('7')
const topRangeItems: Array<{ value: TopRange; label: string }> = [
  { value: '7', label: '7天' },
  { value: '30', label: '30天' },
  { value: '90', label: '90天' },
]

const topMetric = ref<TopMetric>('hits')
const topMetricItems: Array<{ value: TopMetric; label: string }> = [
  { value: 'hits', label: '次数' },
  { value: 'traffic', label: '流量' },
]

const columns: Column[] = [
  { key: 'created_at', label: '时间', width: '170px' },
  { key: 'node_name', label: '节点' },
  { key: 'target', label: '目标' },
  { key: 'network', label: '网络', width: '76px' },
  { key: 'traffic', label: '流量', width: '100px' },
  { key: 'client_ip', label: '来源 IP', width: '150px' },
]

function formatTarget(row: Visit): string {
  if (row.dest_port <= 0) return row.dest_host
  return row.dest_host.includes(':')
    ? `[${row.dest_host}]:${row.dest_port}`
    : `${row.dest_host}:${row.dest_port}`
}

function visitTraffic(row: Visit): string {
  const total = row.upload + row.download
  return total > 0 ? formatBytes(total) : '—'
}

function topValue(host: TopHost): number {
  return topMetric.value === 'traffic' ? host.total : host.hits
}

function topValueLabel(host: TopHost): string {
  return topMetric.value === 'traffic' ? formatBytes(host.total) : host.hits.toLocaleString()
}

function topValueTitle(host: TopHost): string {
  return `↑ ${formatBytes(host.upload)} · ↓ ${formatBytes(host.download)}`
}

const topMaxValue = computed(() =>
  Math.max(...topHosts.value.map((host) => topValue(host)), 1),
)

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

async function load() {
  const seq = ++loadSeq
  loading.value = true
  error.value = ''
  try {
    const result = await getUserVisits(props.userId, { page: 1, pageSize: 20 })
    if (seq !== loadSeq) return
    items.value = result.items
    total.value = result.total
  } catch (err) {
    if (seq !== loadSeq) return
    error.value = errorMessage(err)
  } finally {
    if (seq === loadSeq) loading.value = false
  }
}

function reload() {
  void load()
  void loadTop()
}

watch(
  () => props.userId,
  () => {
    reload()
  },
)

function onTopRangeChange(value: TopRange) {
  topRange.value = value
  void loadTop()
}

function onTopMetricChange(value: TopMetric) {
  topMetric.value = value
  void loadTop()
}

onMounted(() => {
  reload()
})
</script>

<template>
  <section class="card card-flush">
    <div class="card-flush-head">
      <div class="head-title">
        <h2 class="card-title">
          访问站点
        </h2>
        <span class="count-badge">{{ total }}</span>
      </div>
      <button
        type="button"
        class="btn ghost small"
        :disabled="loading || topLoading"
        @click="reload"
      >
        <RefreshCw :size="13" />
        刷新
      </button>
    </div>
    <div
      v-if="error"
      class="flush-pad"
    >
      <ErrorBanner
        :message="error"
        @dismiss="error = ''"
      />
    </div>

    <div class="top-block">
      <div class="top-head">
        <h3 class="top-title">
          站点流量
        </h3>
        <div class="top-controls">
          <SegmentedControl
            :items="topRangeItems"
            :model-value="topRange"
            aria-label="站点时间范围"
            @update:model-value="onTopRangeChange"
          />
          <SegmentedControl
            :items="topMetricItems"
            :model-value="topMetric"
            aria-label="站点排序指标"
            @update:model-value="onTopMetricChange"
          />
        </div>
      </div>

      <ErrorBanner
        v-if="topError"
        :message="topError"
        @dismiss="topError = ''"
      />

      <div
        v-if="topLoading && topHosts.length === 0"
        class="top-loading"
      >
        <span
          v-for="n in 5"
          :key="n"
          class="skeleton top-skel"
        />
      </div>
      <div
        v-else-if="topHosts.length === 0"
        class="top-empty text-secondary"
      >
        暂无站点聚合数据
      </div>
      <div
        v-else
        class="hbar-list"
      >
        <div
          v-for="host in topHosts"
          :key="host.dest_host"
          class="hbar-row"
        >
          <div class="hbar-top">
            <span
              class="mono hbar-host"
              :title="host.dest_host"
            >{{ host.dest_host }}</span>
            <span
              class="mono hbar-value"
              :title="topValueTitle(host)"
            >{{ topValueLabel(host) }}</span>
          </div>
          <ProgressBar
            :percent="(topValue(host) / topMaxValue) * 100"
            tone="accent"
            compact
          />
        </div>
      </div>
    </div>

    <div class="records-divider" />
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
      <template #cell-node_name="{ row }">
        {{ row.node_name || '—' }}
      </template>
      <template #cell-target="{ row }">
        <span class="mono">{{ formatTarget(row) }}</span>
      </template>
      <template #cell-network="{ row }">
        <span
          class="net-pill"
          :class="row.network?.toLowerCase()"
        >{{ row.network || '—' }}</span>
      </template>
      <template #cell-traffic="{ row }">
        <span class="mono text-secondary">{{ visitTraffic(row) }}</span>
      </template>
      <template #cell-client_ip="{ row }">
        <span
          v-if="row.client_ip"
          class="mono"
        >{{ row.client_ip }}</span>
        <span
          v-else
          class="text-secondary"
        >—</span>
      </template>
      <template #empty>
        该用户暂无访问记录
      </template>
    </DataTable>
  </section>
</template>

<style scoped>
.head-title {
  display: inline-flex;
  align-items: center;
  gap: 8px;
}

.flush-pad {
  padding: 14px 18px 0;
}

.top-block {
  padding: 14px 18px 4px;
}

.top-head {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: var(--spacing-sm);
  flex-wrap: wrap;
  margin-bottom: var(--spacing-sm);
}

.top-title {
  margin: 0;
  font-size: var(--font-size-sm);
  font-weight: 600;
}

.top-controls {
  display: flex;
  gap: 6px;
  flex-wrap: wrap;
}

.top-loading {
  display: flex;
  flex-direction: column;
  gap: 10px;
}

.top-skel {
  height: 28px;
}

.top-empty {
  padding: 10px 0 6px;
  font-size: var(--font-size-sm);
}

.hbar-list {
  display: flex;
  flex-direction: column;
  gap: 2px;
}

.hbar-row {
  display: flex;
  flex-direction: column;
  gap: 5px;
  padding: 7px 8px;
  border-radius: var(--radius-sm);
}

.hbar-row:hover {
  background: var(--color-surface-muted);
}

.hbar-top {
  display: flex;
  justify-content: space-between;
  gap: 8px;
  font-size: 12.5px;
}

.hbar-host {
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
  color: var(--color-text);
}

.hbar-value {
  flex: none;
  color: var(--color-text-secondary);
  font-size: 12px;
}

.records-divider {
  height: 1px;
  margin: 8px 18px 0;
  background: var(--color-border);
}
</style>
