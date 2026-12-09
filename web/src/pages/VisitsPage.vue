<script setup lang="ts">
import { computed, onMounted, ref } from 'vue'
import { X } from 'lucide-vue-next'
import { getTopHosts, listVisits } from '@/api/visits'
import { listUsers } from '@/api/users'
import { fetchAllPages } from '@/api/pagination'
import { listServers } from '@/api/servers'
import { listNodes } from '@/api/nodes'
import { errorMessage } from '@/api/http'
import type { NodeBrief, Server, TopHost, User, Visit } from '@/api/types'
import DataTable, { type Column } from '@/components/DataTable.vue'
import ErrorBanner from '@/components/ErrorBanner.vue'
import ProgressBar from '@/components/ProgressBar.vue'
import TablePaginator from '@/components/TablePaginator.vue'
import AppSelect from '@/components/ui/AppSelect.vue'
import PageHeader from '@/components/ui/PageHeader.vue'
import SearchInput from '@/components/ui/SearchInput.vue'
import SegmentedControl from '@/components/ui/SegmentedControl.vue'
import { avatarColor, nameInitials } from '@/utils/avatar'
import { formatBytes, formatDateTime, localInputToIso } from '@/utils/format'

const items = ref<Visit[]>([])
const total = ref(0)
const page = ref(1)
const pageSize = ref(20)
const loading = ref(false)
const error = ref('')

const users = ref<User[]>([])
const servers = ref<Server[]>([])
const nodes = ref<NodeBrief[]>([])

const userFilter = ref('')
const serverFilter = ref('')
const nodeFilter = ref('')
const hostFilter = ref('')
const fromInput = ref('')
const toInput = ref('')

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
  { key: 'created_at', label: '时间', width: '160px' },
  { key: 'username', label: '用户', width: '140px' },
  { key: 'target', label: '目标' },
  { key: 'network', label: '协议', width: '70px' },
  { key: 'traffic', label: '流量', width: '100px' },
  { key: 'node_name', label: '节点', width: '165px' },
  { key: 'client_ip', label: '来源 IP', width: '140px' },
]

const userOptions = computed(() => [
  { value: '', label: '全部用户' },
  ...users.value.map((user) => ({ value: String(user.id), label: user.username })),
])

const serverOptions = computed(() => [
  { value: '', label: '全部服务器' },
  ...servers.value.map((server) => ({ value: String(server.id), label: server.name })),
])

const nodeOptions = computed(() => [
  { value: '', label: '全部节点' },
  ...nodes.value.map((node) => ({
    value: String(node.id),
    label: `${node.server.name} / ${node.name}`,
  })),
])

const topMaxValue = computed(() =>
  Math.max(
    ...topHosts.value.map((h) => (topMetric.value === 'traffic' ? h.total : h.hits)),
    1,
  ),
)

function topValue(host: TopHost): number {
  return topMetric.value === 'traffic' ? host.total : host.hits
}

function topValueLabel(host: TopHost): string {
  return topMetric.value === 'traffic' ? formatBytes(host.total) : host.hits.toLocaleString()
}

function visitTraffic(row: Visit): string {
  const total = row.upload + row.download
  return total > 0 ? formatBytes(total) : '—'
}

function visitTrafficTitle(row: Visit): string {
  return `↑ ${formatBytes(row.upload)} · ↓ ${formatBytes(row.download)}`
}

const hasFilters = computed(() =>
  Boolean(
    userFilter.value ||
      serverFilter.value ||
      nodeFilter.value ||
      hostFilter.value ||
      fromInput.value ||
      toInput.value,
  ),
)

function numeric(value: string): number | undefined {
  const id = Number(value)
  return Number.isInteger(id) && id > 0 ? id : undefined
}

function formatTarget(row: Visit): string {
  if (row.dest_port <= 0) return row.dest_host
  return row.dest_host.includes(':')
    ? `[${row.dest_host}]:${row.dest_port}`
    : `${row.dest_host}:${row.dest_port}`
}

function filterParams() {
  return {
    userId: numeric(userFilter.value),
    serverId: numeric(serverFilter.value),
    nodeId: numeric(nodeFilter.value),
    host: hostFilter.value.trim() || undefined,
    from: localInputToIso(fromInput.value),
    to: localInputToIso(toInput.value),
  }
}

let listSeq = 0
let topSeq = 0

async function load() {
  const seq = ++listSeq
  loading.value = true
  error.value = ''
  try {
    const result = await listVisits({ ...filterParams(), page: page.value, pageSize: pageSize.value })
    if (seq !== listSeq) return
    items.value = result.items
    total.value = result.total
    if (result.items.length === 0 && result.total > 0 && page.value > 1) {
      page.value = Math.ceil(result.total / pageSize.value)
      void load()
    }
  } catch (err) {
    if (seq !== listSeq) return
    error.value = errorMessage(err)
  } finally {
    if (seq === listSeq) loading.value = false
  }
}

async function loadTop() {
  const seq = ++topSeq
  topLoading.value = true
  topError.value = ''
  try {
    const result = await getTopHosts({
      ...filterParams(),
      days: Number(topRange.value),
      limit: 15,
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

function applyFilters() {
  page.value = 1
  void load()
  void loadTop()
}

function pickHost(host: string) {
  hostFilter.value = hostFilter.value === host ? '' : host
  applyFilters()
}

function onPageChange(nextPage: number, nextSize: number) {
  page.value = nextPage
  pageSize.value = nextSize
  void load()
}

function onUserFilter(value: string) {
  userFilter.value = value
  applyFilters()
}

function onServerFilter(value: string) {
  serverFilter.value = value
  nodeFilter.value = ''
  void loadNodes()
  applyFilters()
}

function onNodeFilter(value: string) {
  nodeFilter.value = value
  applyFilters()
}

function onTopRangeChange(value: TopRange) {
  topRange.value = value
  void loadTop()
}

function onTopMetricChange(value: TopMetric) {
  topMetric.value = value
  void loadTop()
}

function resetFilters() {
  userFilter.value = ''
  serverFilter.value = ''
  nodeFilter.value = ''
  hostFilter.value = ''
  fromInput.value = ''
  toInput.value = ''
  void loadNodes()
  applyFilters()
}

let usersSeq = 0
let serversSeq = 0
let nodesSeq = 0

async function loadUsers() {
  const seq = ++usersSeq
  try {
    const result = await fetchAllPages((page) => listUsers({ page, pageSize: 100 }))
    if (seq !== usersSeq) return
    users.value = result.items
  } catch (err) {
    if (seq !== usersSeq) return
    error.value = errorMessage(err)
  }
}

async function loadServers() {
  const seq = ++serversSeq
  try {
    const result = await fetchAllPages((page) => listServers({ page, pageSize: 100 }))
    if (seq !== serversSeq) return
    servers.value = result.items
  } catch (err) {
    if (seq !== serversSeq) return
    error.value = errorMessage(err)
  }
}

async function loadNodes() {
  const seq = ++nodesSeq
  try {
    // Page through the full list: the node filter dropdown must offer every
    // node, and a node selected earlier must stay matched after reload.
    const result = await fetchAllPages((page) =>
      listNodes({
        serverId: numeric(serverFilter.value),
        page,
        pageSize: 100,
      }),
    )
    if (seq !== nodesSeq) return
    nodes.value = result.items
    if (nodeFilter.value && !result.items.some((node) => String(node.id) === nodeFilter.value)) {
      nodeFilter.value = ''
    }
  } catch (err) {
    if (seq !== nodesSeq) return
    error.value = errorMessage(err)
  }
}

onMounted(() => {
  void loadUsers()
  void loadServers()
  void loadNodes()
  void load()
  void loadTop()
})
</script>

<template>
  <section class="page">
    <PageHeader
      title="访问记录"
      :subtitle="`Agent 上报的连接目标 · 共 ${total.toLocaleString()} 条匹配记录`"
    />

    <ErrorBanner
      :message="error"
      @dismiss="error = ''"
    />

    <div class="visits-layout">
      <!-- Left sticky Top Hosts card -->
      <aside
        class="card top-card"
        aria-labelledby="top-hosts-title"
      >
        <div class="card-head top-head">
          <h2
            id="top-hosts-title"
            class="card-title"
          >
            热门站点
          </h2>
          <div class="top-controls">
            <SegmentedControl
              :items="topRangeItems"
              :model-value="topRange"
              aria-label="热门站点时间范围"
              @update:model-value="onTopRangeChange"
            />
            <SegmentedControl
              :items="topMetricItems"
              :model-value="topMetric"
              aria-label="热门站点排序指标"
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
            v-for="n in 6"
            :key="n"
            class="skeleton top-skel"
          />
        </div>
        <div
          v-else-if="topHosts.length === 0"
          class="empty-tip"
        >
          暂无聚合数据
        </div>
        <div
          v-else
          class="hbar-list"
        >
          <button
            v-for="host in topHosts"
            :key="host.dest_host"
            type="button"
            class="hbar-row"
            :class="{ active: hostFilter === host.dest_host }"
            @click="pickHost(host.dest_host)"
          >
            <div class="hbar-top">
              <span
                class="mono hbar-host"
                :title="host.dest_host"
              >{{ host.dest_host }}</span>
              <span class="num hbar-hits">{{ topValueLabel(host) }}</span>
            </div>
            <ProgressBar
              :percent="(topValue(host) / topMaxValue) * 100"
              tone="accent"
              compact
            />
          </button>
        </div>
      </aside>

      <!-- Right main visits table & filters -->
      <div class="visits-main">
        <div class="table-toolbar">
          <SearchInput
            v-model="hostFilter"
            placeholder="搜索域名…"
            @search="applyFilters"
          />
          <div class="filter-sel">
            <AppSelect
              :model-value="userFilter"
              :options="userOptions"
              label="筛选用户"
              @update:model-value="onUserFilter"
            />
          </div>
          <div class="filter-sel">
            <AppSelect
              :model-value="serverFilter"
              :options="serverOptions"
              label="筛选服务器"
              @update:model-value="onServerFilter"
            />
          </div>
          <div class="filter-sel">
            <AppSelect
              :model-value="nodeFilter"
              :options="nodeOptions"
              label="筛选节点"
              @update:model-value="onNodeFilter"
            />
          </div>
          <input
            v-model="fromInput"
            type="datetime-local"
            class="dt-inp"
            aria-label="开始时间"
            title="开始时间"
            @change="applyFilters"
          >
          <input
            v-model="toInput"
            type="datetime-local"
            class="dt-inp"
            aria-label="结束时间"
            title="结束时间"
            @change="applyFilters"
          >
          <button
            v-if="hasFilters"
            type="button"
            class="btn ghost small"
            @click="resetFilters"
          >
            <X :size="13" />
            重置
          </button>
        </div>

        <DataTable
          :columns="columns"
          :rows="items"
          :row-key="(row) => row.id"
          :loading="loading"
          aria-label="访问明细表格"
        >
          <template #cell-created_at="{ row }">
            <span class="mono text-secondary">{{ formatDateTime(row.created_at) }}</span>
          </template>
          <template #cell-username="{ row }">
            <RouterLink
              :to="`/users/${row.user_id}`"
              class="user-cell"
            >
              <span
                class="mono-avatar tiny"
                :style="{ background: avatarColor(row.user_id) }"
              >{{ nameInitials(row.username) }}</span>
              <span>{{ row.username }}</span>
            </RouterLink>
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
            <span
              class="mono text-secondary"
              :title="visitTrafficTitle(row)"
            >{{ visitTraffic(row) }}</span>
          </template>
          <template #cell-node_name="{ row }">
            <div class="node-col">
              <span>{{ row.node_name || '—' }}</span>
              <RouterLink
                :to="`/servers/${row.server_id}`"
                class="srv-sub"
              >
                {{ row.server_name }}
              </RouterLink>
            </div>
          </template>
          <template #cell-client_ip="{ row }">
            <span class="mono text-secondary">{{ row.client_ip || '—' }}</span>
          </template>
          <template #empty>
            没有符合条件的访问记录
          </template>
        </DataTable>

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
.visits-layout {
  display: grid;
  grid-template-columns: 310px minmax(0, 1fr);
  gap: 16px;
  align-items: start;
}

.top-card {
  position: sticky;
  top: calc(var(--shell-toolbar-offset) + 16px);
}

.top-head {
  margin-bottom: 12px;
}

.top-controls {
  display: flex;
  flex-direction: column;
  align-items: flex-end;
  gap: 6px;
}

.top-loading {
  display: flex;
  flex-direction: column;
  gap: 10px;
}

.top-skel {
  height: 28px;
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
  width: 100%;
  padding: 7px 8px;
  border: 0;
  border-radius: var(--radius-sm);
  background: transparent;
  text-align: left;
  cursor: pointer;
  transition: background-color 0.12s ease;
}

.hbar-row:hover {
  background: var(--color-surface-muted);
}

.hbar-row.active {
  background: var(--color-accent-soft);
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

.hbar-hits {
  flex: none;
  color: var(--color-text-secondary);
  font-size: 12px;
}

.visits-main {
  min-width: 0;
}

.filter-sel {
  width: 145px;
}

.dt-inp {
  width: 175px;
  min-height: 32px;
  padding: 4px 8px;
  font-size: 12px;
}

.user-cell {
  display: inline-flex;
  align-items: center;
  gap: 8px;
  font-weight: 560;
}

.mono-avatar.tiny {
  width: 21px;
  height: 21px;
  font-size: 10px;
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

@media (max-width: 1180px) {
  .visits-layout {
    grid-template-columns: minmax(0, 1fr);
  }

  .top-card {
    position: static;
  }
}

@media (max-width: 700px) {
  .filter-sel,
  .dt-inp {
    width: 100%;
  }
}
</style>
