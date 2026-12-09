<script setup lang="ts">
import { computed, onMounted, onUnmounted, ref } from 'vue'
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
import TablePaginator from '@/components/TablePaginator.vue'
import TopHostsRank, { type TopHostMetric, type TopHostRange } from '@/components/TopHostsRank.vue'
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

const topRange = ref<TopHostRange>('7')
const topRangeItems: Array<{ value: TopHostRange; label: string }> = [
  { value: '7', label: '7天' },
  { value: '30', label: '30天' },
  { value: '90', label: '90天' },
]

const topMetric = ref<TopHostMetric>('traffic')
const topMetricItems: Array<{ value: TopHostMetric; label: string }> = [
  { value: 'traffic', label: '按流量' },
  { value: 'hits', label: '按次数' },
]

const columns: Column[] = [
  { key: 'created_at', label: '时间', width: '160px' },
  { key: 'username', label: '用户', width: '140px' },
  { key: 'target', label: '目标' },
  { key: 'network', label: '协议', width: '70px' },
  { key: 'traffic', label: '流量', align: 'right', width: '104px' },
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

const topScopeHint = computed(() => {
  const parts: string[] = []
  if (userFilter.value) {
    const match = users.value.find((u) => String(u.id) === userFilter.value)
    if (match) parts.push(`用户 ${match.username}`)
  }
  if (nodeFilter.value) {
    const match = nodes.value.find((n) => String(n.id) === nodeFilter.value)
    if (match) parts.push(`节点 ${match.name}`)
  } else if (serverFilter.value) {
    const match = servers.value.find((s) => String(s.id) === serverFilter.value)
    if (match) parts.push(`服务器 ${match.name}`)
  }
  return parts.length > 0 ? parts.join(' · ') : '点击站点筛选右侧明细'
})

function visitTraffic(row: Visit): string {
  const sum = row.upload + row.download
  return sum > 0 ? formatBytes(sum) : '—'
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
    // Scope the leaderboard by user/server/node (not hostFilter) so clicking a
    // ranked site filters the table without collapsing the rest of the ranking.
    const result = await getTopHosts({
      userId: numeric(userFilter.value),
      serverId: numeric(serverFilter.value),
      nodeId: numeric(nodeFilter.value),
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

function applyListFilters() {
  page.value = 1
  void load()
}

function applyScopeFilters() {
  page.value = 1
  void load()
  void loadTop()
}

function pickHost(host: string) {
  hostFilter.value = hostFilter.value === host ? '' : host
  applyListFilters()
}

function onPageChange(nextPage: number, nextSize: number) {
  page.value = nextPage
  pageSize.value = nextSize
  void load()
}

function onUserFilter(value: string) {
  userFilter.value = value
  applyScopeFilters()
}

function onServerFilter(value: string) {
  serverFilter.value = value
  nodeFilter.value = ''
  void loadNodes()
  applyScopeFilters()
}

function onNodeFilter(value: string) {
  nodeFilter.value = value
  applyScopeFilters()
}

function onTopRangeChange(value: TopHostRange) {
  topRange.value = value
  void loadTop()
}

function onTopMetricChange(value: TopHostMetric) {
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
  applyScopeFilters()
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

onUnmounted(() => {
  listSeq += 1
  topSeq += 1
  usersSeq += 1
  serversSeq += 1
  nodesSeq += 1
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
        <div class="top-header">
          <div class="top-title-row">
            <div class="top-title-group">
              <h2
                id="top-hosts-title"
                class="card-title"
              >
                热门站点
              </h2>
              <span
                v-if="topHosts.length > 0"
                class="count-badge"
              >{{ topHosts.length }}</span>
            </div>
            <SegmentedControl
              :items="topRangeItems"
              :model-value="topRange"
              aria-label="热门站点时间范围"
              @update:model-value="onTopRangeChange"
            />
          </div>

          <SegmentedControl
            block
            :items="topMetricItems"
            :model-value="topMetric"
            aria-label="热门站点排序指标"
            @update:model-value="onTopMetricChange"
          />

          <p class="top-scope">
            {{ topScopeHint }}
          </p>
        </div>

        <ErrorBanner
          v-if="topError"
          :message="topError"
          @dismiss="topError = ''"
        />

        <div class="top-scroll">
          <TopHostsRank
            :items="topHosts"
            :metric="topMetric"
            :range-days="Number(topRange)"
            :loading="topLoading"
            layout="list"
            :active-host="hostFilter.trim()"
            :skeleton-rows="6"
            empty-title="暂无站点聚合数据"
            :empty-hint="`近 ${topRange} 天内暂无匹配的访问统计`"
            @select="pickHost"
          />
        </div>
      </aside>

      <!-- Right main visits table & filters -->
      <div class="visits-main">
        <div class="table-toolbar">
          <SearchInput
            v-model="hostFilter"
            placeholder="搜索域名…"
            @search="applyListFilters"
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
            @change="applyListFilters"
          >
          <input
            v-model="toInput"
            type="datetime-local"
            class="dt-inp"
            aria-label="结束时间"
            title="结束时间"
            @change="applyListFilters"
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
  grid-template-columns: 344px minmax(0, 1fr);
  gap: 16px;
  align-items: start;
}

.top-card {
  position: sticky;
  top: calc(var(--shell-toolbar-offset) + 16px);
  display: flex;
  flex-direction: column;
  gap: 12px;
  max-height: calc(100vh - var(--shell-toolbar-offset) - 32px);
}

.top-header {
  display: flex;
  flex-direction: column;
  gap: 10px;
  flex: none;
}

.top-title-row {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 10px;
}

.top-title-group {
  display: inline-flex;
  align-items: center;
  gap: 7px;
  min-width: 0;
}

.top-title-group .card-title {
  margin: 0;
}

.top-scope {
  margin: -2px 0 0;
  font-size: 11.5px;
  color: var(--color-text-secondary);
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.top-scroll {
  min-height: 0;
  overflow-y: auto;
  overscroll-behavior: contain;
  margin: 0 -4px;
  padding: 0 4px 2px;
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

@media (max-width: 1220px) {
  .visits-layout {
    grid-template-columns: minmax(0, 1fr);
  }

  .top-card {
    position: static;
    max-height: none;
  }

  .top-scroll {
    overflow: visible;
    margin: 0;
    padding: 0;
  }
}

@media (max-width: 700px) {
  .filter-sel,
  .dt-inp {
    width: 100%;
  }
}
</style>
