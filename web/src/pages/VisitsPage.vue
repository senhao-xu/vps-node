<script setup lang="ts">
import { computed, onMounted, onUnmounted, ref, useId } from 'vue'
import { BarChart3, List, X } from 'lucide-vue-next'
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
import VisitTargetCell from '@/components/VisitTargetCell.vue'
import AppSelect from '@/components/ui/AppSelect.vue'
import PageHeader from '@/components/ui/PageHeader.vue'
import SearchInput from '@/components/ui/SearchInput.vue'
import SegmentedControl from '@/components/ui/SegmentedControl.vue'
import { avatarColor, nameInitials } from '@/utils/avatar'
import { formatBytes, formatDateTime, isoToLocalInput, localInputToIso } from '@/utils/format'

type PeriodValue = TopHostRange | ''
type VisitsTab = 'top' | 'records'

const activeTab = ref<VisitsTab>('top')

const tabIdBase = useId()
const topTabId = `${tabIdBase}-tab-top`
const recordsTabId = `${tabIdBase}-tab-records`
const topPanelId = `${tabIdBase}-panel-top`
const recordsPanelId = `${tabIdBase}-panel-records`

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
// 排行里的合并服务行下钻后生效的服务筛选；与域名筛选互斥。
const appliedService = ref<{ key: string; name: string } | null>(null)
const fromInput = ref('')
const toInput = ref('')

const topHosts = ref<TopHost[]>([])
const topLoading = ref(false)
const topError = ref('')

// 产品默认打开即为「当天」视图；排行与明细时间范围随周期联动。
const topRange = ref<TopHostRange>('1')
const topRangeItems: Array<{ value: PeriodValue; label: string }> = [
  { value: '1', label: '当天' },
  { value: '7', label: '7天' },
  { value: '30', label: '30天' },
]
// 手动编辑起止时间后进入自定义范围：周期分段不再高亮，改回周期会覆盖时间输入。
const customRange = ref(false)

const periodModel = computed<PeriodValue>(() => (customRange.value ? '' : topRange.value))

const periodLabel = computed(() => (topRange.value === '1' ? '当天' : `近 ${topRange.value} 天`))

function periodStartInput(days: number): string {
  const start = new Date()
  start.setHours(0, 0, 0, 0)
  start.setDate(start.getDate() - (days - 1))
  return isoToLocalInput(start.toISOString())
}

function applyPeriodToInputs() {
  fromInput.value = periodStartInput(Number(topRange.value))
  toInput.value = ''
}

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
  if (parts.length === 0) return '全局访问范围 · 点击站点筛选下方明细'
  return `${parts.join(' · ')} · 点击站点筛选下方明细`
})

const hasFilters = computed(() =>
  Boolean(
    userFilter.value ||
      serverFilter.value ||
      nodeFilter.value ||
      hostFilter.value ||
      appliedService.value ||
      customRange.value,
  ),
)

// 当前生效的排行行键：服务筛选为 "service:<key>"，否则为域名筛选值。
const activeKey = computed(() =>
  appliedService.value ? `service:${appliedService.value.key}` : hostFilter.value.trim(),
)

const filterTitle = computed(() =>
  appliedService.value
    ? `已按服务 ${appliedService.value.name} 筛选`
    : `已按域名 ${hostFilter.value.trim()} 筛选`,
)

const emptyText = computed(() => {
  if (appliedService.value) return `未找到「${appliedService.value.name}」网段内的访问记录`
  if (hostFilter.value) return `未找到包含「${hostFilter.value}」的访问记录`
  return '没有符合条件的访问记录'
})

function numeric(value: string): number | undefined {
  const id = Number(value)
  return Number.isInteger(id) && id > 0 ? id : undefined
}

function visitTraffic(row: Visit): string {
  const sum = row.upload + row.download
  return sum > 0 ? formatBytes(sum) : '—'
}

function visitTrafficTitle(row: Visit): string {
  return `↑ ${formatBytes(row.upload)} · ↓ ${formatBytes(row.download)}`
}

function filterParams() {
  return {
    userId: numeric(userFilter.value),
    serverId: numeric(serverFilter.value),
    nodeId: numeric(nodeFilter.value),
    host: hostFilter.value.trim() || undefined,
    service: appliedService.value?.key,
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
    // Scope the leaderboard by user/server/node, not hostFilter, so drilling into
    // a ranked site does not collapse the comparison set.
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

function onHostSearch() {
  // 域名搜索的结果在明细表里，直接切到明细 Tab；域名与服务筛选互斥，搜索即替换服务筛选。
  appliedService.value = null
  activeTab.value = 'records'
  applyListFilters()
}

// 排行行下钻：合并的服务行按服务筛选，普通行按域名筛选；再次点击已生效的行则清除。
function pickHost(host: TopHost) {
  const active = activeKey.value === host.dest_host
  if (host.service_key) {
    appliedService.value = active
      ? null
      : { key: host.service_key, name: host.service ?? host.dest_host }
    hostFilter.value = ''
  } else {
    appliedService.value = null
    hostFilter.value = active ? '' : host.dest_host
  }
  applyListFilters()
  if (activeKey.value) activeTab.value = 'records'
}

function clearHostFilter() {
  hostFilter.value = ''
  page.value = 1
  void load()
}

function clearServiceFilter() {
  appliedService.value = null
  page.value = 1
  void load()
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

function onPeriodChange(value: PeriodValue) {
  if (!value || (!customRange.value && value === topRange.value)) return
  topRange.value = value
  customRange.value = false
  applyPeriodToInputs()
  // 周期同时驱动排行聚合与明细的时间范围。
  applyScopeFilters()
}

function onTimeInputChange() {
  customRange.value = true
  applyListFilters()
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
  appliedService.value = null
  customRange.value = false
  topRange.value = '1'
  applyPeriodToInputs()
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
    // Page through the full list: the node filter dropdown must offer every node.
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
  applyPeriodToInputs()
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
  <section class="page visits-page">
    <PageHeader
      title="访问分析"
      :subtitle="`站点使用分布与连接明细 · 当前筛选匹配 ${total.toLocaleString()} 条记录`"
    />

    <ErrorBanner
      :message="error"
      @dismiss="error = ''"
    />

    <section class="analysis-toolbar card compact">
      <div class="toolbar-row">
        <div class="toolbar-copy">
          <span class="section-kicker">分析范围</span>
          <strong>{{ topScopeHint }}</strong>
        </div>
        <div class="analysis-switches">
          <div class="switch-group">
            <span class="switch-label">周期</span>
            <SegmentedControl
              :items="topRangeItems"
              :model-value="periodModel"
              aria-label="统计周期"
              @update:model-value="onPeriodChange"
            />
          </div>
        </div>
      </div>

      <div class="filter-row">
        <SearchInput
          v-model="hostFilter"
          placeholder="搜索域名…"
          @search="onHostSearch"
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
          title="自定义开始时间"
          @change="onTimeInputChange"
        >
        <input
          v-model="toInput"
          type="datetime-local"
          class="dt-inp"
          aria-label="结束时间"
          title="自定义结束时间"
          @change="onTimeInputChange"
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
    </section>

    <section class="visits-workspace card card-flush">
      <div
        class="signal-tabs visits-tabs"
        role="tablist"
        aria-label="访问分析视图"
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
          <span>热点分析</span>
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

      <!-- Tab 1: 热点分析（站点排行） -->
      <div
        v-show="activeTab === 'top'"
        :id="topPanelId"
        role="tabpanel"
        :aria-labelledby="topTabId"
        class="tab-panel top-panel"
      >
        <div class="panel-toolbar">
          <div class="top-controls">
            <span class="switch-label">排行</span>
            <SegmentedControl
              :items="topMetricItems"
              :model-value="topMetric"
              aria-label="站点排行指标"
              @update:model-value="onTopMetricChange"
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
          :empty-hint="`${periodLabel}内暂无匹配的站点统计，可切换到访问明细查看记录`"
          show-drill-cue
          @select="pickHost"
        />
      </div>

      <!-- Tab 2: 访问明细 -->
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

        <div
          v-if="hostFilter || appliedService"
          class="records-toolbar"
        >
          <button
            v-if="hostFilter && !appliedService"
            type="button"
            class="active-host-chip"
            title="清除域名筛选"
            @click="clearHostFilter"
          >
            <span class="chip-label">域名</span>
            <span class="mono chip-val">{{ hostFilter }}</span>
            <X :size="12" />
          </button>
          <button
            v-if="appliedService"
            type="button"
            class="active-host-chip"
            title="清除服务筛选"
            @click="clearServiceFilter"
          >
            <span class="chip-label">服务</span>
            <span class="chip-val">{{ appliedService.name }}</span>
            <X :size="12" />
          </button>
        </div>

        <DataTable
          :columns="columns"
          :rows="items"
          :row-key="(row) => row.id"
          :loading="loading"
          :bordered="false"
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
  </section>
</template>

<style scoped>
.visits-page {
  min-width: 0;
}

.analysis-toolbar {
  display: flex;
  flex-direction: column;
  gap: 14px;
  margin-bottom: 16px;
}

.toolbar-row,
.filter-row {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 12px;
}

.toolbar-copy {
  display: flex;
  min-width: 0;
  flex-direction: column;
  gap: 2px;
}

.toolbar-copy strong {
  overflow: hidden;
  color: var(--color-text);
  font-size: 12.5px;
  font-weight: 560;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.toolbar-copy .section-kicker {
  margin-bottom: 0;
}

.analysis-switches {
  display: inline-flex;
  align-items: center;
  gap: 16px;
  flex: none;
}

.switch-group {
  display: inline-flex;
  align-items: center;
  gap: 7px;
}

.switch-label {
  color: var(--color-text-secondary);
  font-size: 11.5px;
  white-space: nowrap;
}

.filter-row {
  justify-content: flex-start;
  flex-wrap: wrap;
  padding-top: 12px;
  border-top: 1px solid var(--color-border);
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

/* Tab 工作区：热点分析 / 访问明细 */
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
  max-width: min(360px, 100%);
  min-height: 28px;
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

.records-footer {
  padding: 0 18px 14px;
  border-top: 1px solid var(--color-border);
}

@media (max-width: 900px) {
  .toolbar-row {
    align-items: flex-start;
    flex-direction: column;
  }

  .analysis-switches {
    width: 100%;
    justify-content: space-between;
  }

  .panel-toolbar {
    align-items: flex-start;
    flex-direction: column;
  }

  .active-host-chip {
    max-width: 100%;
  }
}

@media (max-width: 700px) {
  .analysis-toolbar {
    padding: 14px;
  }

  .analysis-switches {
    align-items: flex-start;
    flex-direction: column;
    gap: 9px;
  }

  .switch-group {
    justify-content: space-between;
    width: 100%;
  }

  .filter-sel,
  .dt-inp {
    width: 100%;
  }
}
</style>
