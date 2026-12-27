<script setup lang="ts">
import ConfigStatus from '@/components/ConfigStatus.vue'
import { computed, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { useRouter } from 'vue-router'
import {
  CalendarClock,
  Check,
  Copy,
  Download,
  GripVertical,
  LayoutGrid,
  List,
  Pencil,
  Plus,
  RefreshCw,
  Trash2,
} from 'lucide-vue-next'
import { deleteServer, listServers, queueAgentUpdates, reorderServers } from '@/api/servers'
import { fetchAllPages } from '@/api/pagination'
import { errorMessage } from '@/api/http'
import type { AgentUpdateRequest, Server as ServerItem, ServerStatus } from '@/api/types'
import AgentUpdateStatus from '@/components/AgentUpdateStatus.vue'
import ConfirmDialog from '@/components/ConfirmDialog.vue'
import DataTable, { type Column } from '@/components/DataTable.vue'
import ErrorBanner from '@/components/ErrorBanner.vue'
import ProgressBar from '@/components/ProgressBar.vue'
import ServerBillingDialog from '@/components/ServerBillingDialog.vue'
import ServerFormDialog from '@/components/ServerFormDialog.vue'
import StatusBadge from '@/components/StatusBadge.vue'
import PageHeader from '@/components/ui/PageHeader.vue'
import SearchInput from '@/components/ui/SearchInput.vue'
import { useOverviewStore } from '@/stores/overview'
import { useToastStore } from '@/stores/toast'
import { regionCode } from '@/utils/avatar'
import { copyText } from '@/utils/clipboard'
import { formatBytes, formatDate, formatRelative } from '@/utils/format'
import { serverStatusInfo, VERSION_MISMATCH_HINT } from '@/utils/labels'

const router = useRouter()
const overview = useOverviewStore()
const toast = useToastStore()

const items = ref<ServerItem[]>([])
const loading = ref(false)
const error = ref('')

const SERVERS_VIEW_KEY = 'vps-node-servers-view'

function readSavedViewMode(): 'table' | 'grid' {
  try {
    const saved = localStorage.getItem(SERVERS_VIEW_KEY)
    if (saved === 'grid' || saved === 'table') return saved
  } catch {
    // ignore storage errors
  }
  return 'table'
}

const query = ref('')
const statusFilter = ref<'all' | ServerStatus>('all')
const onlyVersionMismatch = ref(false)
const viewMode = ref<'grid' | 'table'>(readSavedViewMode())

function setViewMode(mode: 'grid' | 'table') {
  viewMode.value = mode
  try {
    localStorage.setItem(SERVERS_VIEW_KEY, mode)
  } catch {
    // ignore storage errors
  }
}

const showCreate = ref(false)
const editTarget = ref<ServerItem | null>(null)
const billingTarget = ref<ServerItem | null>(null)
const deleteTarget = ref<ServerItem | null>(null)
const deleting = ref(false)
const ordering = ref(false)
const copiedIpKey = ref('')
let copiedIpTimer: ReturnType<typeof setTimeout> | null = null

const columns: Column[] = [
  { key: 'name', label: '服务器', width: '21%' },
  { key: 'status', label: '状态', width: '8%' },
  { key: 'agent', label: 'Agent 版本', width: '13%' },
  { key: 'ip', label: 'IP', width: '16%' },
  { key: 'cpu', label: 'CPU', width: '9%' },
  { key: 'mem', label: '内存', width: '9%' },
  { key: 'traffic', label: '月流量', width: '14%' },
  { key: 'nodes', label: '节点', align: 'right', width: '6%' },
  { key: 'online', label: '在线', align: 'right', width: '6%' },
  { key: 'expiry', label: '续费', width: '10%' },
  { key: 'actions', label: '', align: 'right', width: '96px' },
]

const statusFilters: Array<{ value: 'all' | ServerStatus; label: string }> = [
  { value: 'all', label: '全部' },
  { value: 'active', label: '在线' },
  { value: 'offline', label: '离线' },
  { value: 'disabled', label: '已禁用' },
]

function statusCount(key: 'all' | ServerStatus): number {
  if (key === 'all') return items.value.length
  return items.value.filter((s) => s.status === key).length
}

// 是否需要更新由面板按 Agent 代码摘要判定：面板更新而 Agent 代码没变时，版本号不同也不算
function versionMismatch(row: ServerItem): boolean {
  return row.agent_outdated
}

const versionMismatchCount = computed(() => items.value.filter((s) => versionMismatch(s)).length)

const filteredItems = computed(() => {
  const q = query.value.trim().toLowerCase()
  return items.value.filter((s) => {
    if (statusFilter.value !== 'all' && s.status !== statusFilter.value) return false
    if (onlyVersionMismatch.value && !versionMismatch(s)) return false
    if (!q) return true
    const hay = `${s.name} ${s.region} ${s.notes} ${s.ip} ${s.observed_ip} ${s.ipv6}`.toLowerCase()
    return hay.includes(q)
  })
})

const totalCount = computed(() => items.value.length)

const selected = ref<Array<string | number>>([])
const updateTarget = ref<{ request: AgentUpdateRequest; message: string } | null>(null)
const submittingUpdate = ref(false)
const updateError = ref('')
const selectedServers = computed(() => {
  const ids = new Set(selected.value)
  return filteredItems.value.filter((server) => ids.has(server.id))
})
const updateCandidates = computed(() =>
  (selected.value.length ? selectedServers.value : filteredItems.value).filter(canUpdate),
)
const updatingCount = computed(() => items.value.filter(({ agent_update }) =>
  ['queued', 'downloading', 'restarting'].includes(agent_update?.state ?? ''),
).length)

function canUpdate(server: ServerItem) {
  return server.agent_update?.eligible === true
}

watch(filteredItems, () => {
  selected.value = selectedServers.value.map((server) => server.id)
})

function requestUpdate(servers: ServerItem[]) {
  if (submittingUpdate.value || !servers.length) return
  const target = servers[0]?.panel_version
  if (!target || servers.some((server) => !canUpdate(server) || server.panel_version !== target)) {
    updateError.value = '更新条件已变化，请刷新服务器列表后重试。'
    return
  }
  const ids = [...new Set(servers.map((server) => server.id))]
  if (ids.length > 500) {
    updateError.value = '每次最多提交 500 台服务器，请缩小筛选范围或分次勾选。'
    return
  }
  updateError.value = ''
  const scope = ids.length === 1 ? `「${servers[0]?.name}」` : ` ${ids.length} 台服务器`
  updateTarget.value = {
    request: { ids, target_version: target },
    message: `将${scope}的 Agent 更新至面板版本 ${target}。\n最多同时更新 5 台。若更新失败，本次尚未下发的任务将取消。\n重启 Agent 会短暂中断该服务器上的代理连接。`,
  }
}

async function confirmUpdate() {
  const target = updateTarget.value
  if (!target || submittingUpdate.value) return
  submittingUpdate.value = true
  try {
    const { queued, skipped } = await queueAgentUpdates(target.request)
    toast.show(`已提交 ${queued} 台 Agent 更新${skipped ? `，跳过 ${skipped} 台` : ''}`, 'success')
    awaitingUpdateList = true
    const ids = new Set<number | string>(target.request.ids)
    selected.value = selected.value.filter((id) => !ids.has(id))
  } catch (err) {
    updateError.value = errorMessage(err)
  } finally {
    updateTarget.value = null
    submittingUpdate.value = false
  }
  await load()
}

function primaryIpv4(row: ServerItem): string {
  return row.ip || row.observed_ip || ''
}

function primaryIpv6(row: ServerItem): string {
  return row.ipv6 || row.observed_ipv6 || ''
}

function trafficPercent(row: ServerItem): number {
  if (row.traffic_limit_bytes <= 0) return 0
  return Math.min(100, (row.monthly_used_bytes / row.traffic_limit_bytes) * 100)
}

function accountingLabel(row: ServerItem): string {
  return row.traffic_accounting === 'max' ? '取最大' : '双向'
}

function daysUntilExpiry(iso: string | null): number | null {
  if (!iso) return null
  const ms = new Date(iso).getTime()
  if (Number.isNaN(ms)) return null
  return Math.ceil((ms - Date.now()) / 86_400_000)
}

function priceLabel(row: ServerItem): string {
  if (row.price_cents === 0) return '—'
  try {
    return new Intl.NumberFormat('en-US', {
      style: 'currency',
      currency: row.price_currency,
    }).format(row.price_cents / 100)
  } catch {
    return `${row.price_currency} ${(row.price_cents / 100).toFixed(2)}`
  }
}

async function copyIp(key: string, value: string) {
  if (!value) return
  const ok = await copyText(value)
  if (!ok) return
  copiedIpKey.value = key
  toast.show('已复制 IP 地址')
  if (copiedIpTimer) clearTimeout(copiedIpTimer)
  copiedIpTimer = setTimeout(() => {
    if (copiedIpKey.value === key) copiedIpKey.value = ''
  }, 1500)
}

async function onRowDrop(from: ServerItem, to: ServerItem) {
  if (ordering.value) return
  ordering.value = true
  error.value = ''
  try {
    const all = (await fetchAllPages((page) => listServers({ page, pageSize: 100 }))).items
    const fromIndex = all.findIndex((row) => row.id === from.id)
    const toIndex = all.findIndex((row) => row.id === to.id)
    if (fromIndex < 0 || toIndex < 0) return
    const [moved] = all.splice(fromIndex, 1)
    if (!moved) return
    all.splice(toIndex, 0, moved)
    await reorderServers(all.map((row) => row.id))
    await load()
    toast.show('排序已更新')
  } catch (err) {
    error.value = errorMessage(err)
  } finally {
    ordering.value = false
  }
}

let loadSeq = 0
let updateTimer: ReturnType<typeof setTimeout> | undefined
let awaitingUpdateList = false
let unmounted = false

function onVisibilityChange() {
  clearTimeout(updateTimer)
  if (!document.hidden && !loading.value) void load()
}

function scheduleRefresh() {
  if (document.hidden || unmounted) return
  if (awaitingUpdateList || updatingCount.value) {
    updateTimer = setTimeout(load, 5000)
  } else if (items.value.some(s => s.activity || s.config_status === 'pending' || (s.status === 'disabled' && !s.agent_stopped))) {
    updateTimer = setTimeout(load, 10000)
  }
}

async function load() {
  if (unmounted) return
  clearTimeout(updateTimer)
  const seq = ++loadSeq
  loading.value = true
  error.value = ''
  try {
    // Search and status filtering happen client-side, so the table needs the
    // full list; a single page-20 request would hide every later server and
    // skew the filter-pill counts.
    const result = await fetchAllPages((page) => listServers({ page, pageSize: 100 }))
    if (seq !== loadSeq) return
    items.value = result.items
    awaitingUpdateList = false
  } catch (err) {
    if (seq !== loadSeq) return
    error.value = errorMessage(err)
  } finally {
    if (seq === loadSeq) {
      loading.value = false
      scheduleRefresh()
    }
  }
}

async function reload() {
  await load()
  void overview.refresh().catch(() => undefined)
}

function onServerCreated(id: number) {
  toast.show('服务器已创建，前往 Agent 页安装', 'success')
  void router.push({ path: `/servers/${id}`, query: { tab: 'agent' } })
}

async function confirmDelete() {
  const target = deleteTarget.value
  if (!target) return
  deleting.value = true
  error.value = ''
  try {
    await deleteServer(target.id)
    deleteTarget.value = null
    toast.show('服务器已删除')
    await reload()
  } catch (err) {
    error.value = errorMessage(err)
  } finally {
    deleting.value = false
  }
}

onMounted(() => {
  document.addEventListener('visibilitychange', onVisibilityChange)
  void load()
})

onBeforeUnmount(() => {
  unmounted = true
  loadSeq++
  clearTimeout(updateTimer)
  document.removeEventListener('visibilitychange', onVisibilityChange)
  if (copiedIpTimer) clearTimeout(copiedIpTimer)
})
</script>

<template>
  <section class="page">
    <PageHeader
      title="服务器"
      :subtitle="`共 ${totalCount} 台服务器 · 每台 VPS 运行一个 Agent，可承载多个协议节点`"
    >
      <template #actions>
        <span
          v-if="updatingCount"
          role="status"
          class="text-secondary"
        >{{ updatingCount }} 台等待或更新中</span>
        <span
          v-if="selected.length > updateCandidates.length"
          role="status"
          class="text-secondary"
        >已选 {{ selected.length }} 台，其中 {{ updateCandidates.length }} 台可更新</span>
        <button
          type="button"
          class="btn secondary"
          :disabled="!updateCandidates.length || submittingUpdate"
          @click="requestUpdate(updateCandidates)"
        >
          <Download :size="14" />
          {{ selected.length ? '更新选中' : filteredItems.length === items.length ? '更新全部' : '更新筛选结果' }} Agent（{{ updateCandidates.length }}）
        </button>
        <button
          type="button"
          class="btn"
          @click="showCreate = true"
        >
          <Plus :size="14" />
          添加服务器
        </button>
      </template>
    </PageHeader>

    <ErrorBanner
      :message="error"
      @dismiss="error = ''"
    />
    <ErrorBanner
      :message="updateError"
      @dismiss="updateError = ''"
    />

    <div class="table-toolbar">
      <SearchInput
        v-model="query"
        placeholder="搜索名称、IP、地区…"
      />
      <div
        class="pill-group"
        role="group"
        aria-label="状态筛选"
      >
        <button
          v-for="f in statusFilters"
          :key="f.value"
          type="button"
          class="pill-btn"
          :class="{ active: statusFilter === f.value }"
          @click="statusFilter = f.value"
        >
          <span>{{ f.label }}</span>
          <span class="pill-count">{{ statusCount(f.value) }}</span>
        </button>
      </div>
      <div
        class="pill-group"
        role="group"
        aria-label="版本一致性筛选"
      >
        <button
          type="button"
          class="pill-btn"
          :class="{ active: onlyVersionMismatch }"
          :title="VERSION_MISMATCH_HINT"
          @click="onlyVersionMismatch = !onlyVersionMismatch"
        >
          <span>版本不一致</span>
          <span class="pill-count">{{ versionMismatchCount }}</span>
        </button>
      </div>
      <div class="toolbar-spacer" />
      <button
        type="button"
        class="btn secondary icon"
        title="刷新服务器和 Agent 状态"
        aria-label="刷新服务器和 Agent 状态"
        :disabled="loading"
        @click="load()"
      >
        <RefreshCw :size="14" />
      </button>
      <div
        class="view-switch"
        role="group"
        aria-label="视图切换"
      >
        <button
          type="button"
          class="view-btn"
          :class="{ active: viewMode === 'table' }"
          title="列表视图（支持拖拽排序）"
          aria-label="列表视图"
          @click="setViewMode('table')"
        >
          <List :size="14" />
        </button>
        <button
          type="button"
          class="view-btn"
          :class="{ active: viewMode === 'grid' }"
          title="卡片视图"
          aria-label="卡片视图"
          @click="setViewMode('grid')"
        >
          <LayoutGrid :size="14" />
        </button>
      </div>
    </div>

    <!-- Grid View -->
    <template v-if="viewMode === 'grid'">
      <div
        v-if="loading && items.length === 0"
        class="srv-grid"
      >
        <div
          v-for="n in 6"
          :key="n"
          class="card srv-card"
        >
          <span class="skeleton srv-skel" />
        </div>
      </div>

      <div
        v-else-if="filteredItems.length === 0"
        class="card empty-tip"
      >
        {{ items.length === 0 ? '还没有服务器，点击右上角添加' : '没有符合筛选条件的服务器' }}
      </div>

      <div
        v-else
        class="srv-grid"
      >
        <article
          v-for="srv in filteredItems"
          :key="srv.id"
          class="card srv-card"
          :class="{ muted: srv.status !== 'active' }"
          @click="router.push(`/servers/${srv.id}`)"
        >
          <div class="srv-hd">
            <input
              v-model="selected"
              type="checkbox"
              :value="srv.id"
              :aria-label="`选择 ${srv.name}`"
              @click.stop
            >
            <span class="flag-badge">{{ regionCode(srv.region, srv.name) }}</span>
            <div class="srv-title-wrap">
              <h3>{{ srv.name }}</h3>
              <p>{{ srv.region || srv.notes || `Server #${srv.id}` }}</p>
            </div>
            <div class="srv-st">
              <StatusBadge
                v-bind="serverStatusInfo(srv.status)"
              />
              <span
                v-if="versionMismatch(srv)"
                class="ver-warn-wrap"
                :title="VERSION_MISMATCH_HINT"
              >
                <StatusBadge
                  variant="tag"
                  tone="warning"
                  label="版本不一致"
                />
              </span>
            </div>
          </div>

          <ConfigStatus :server="srv" />
          <AgentUpdateStatus
            :server="srv"
            @update="requestUpdate([srv])"
          />

          <div class="srv-gauges">
            <div class="gauge">
              <div class="gauge-l">
                <span>CPU</span>
                <span class="num">{{ srv.status === 'offline' ? '—' : `${Math.round(srv.cpu_percent)}%` }}</span>
              </div>
              <ProgressBar
                :percent="srv.status === 'offline' ? 0 : srv.cpu_percent"
                compact
              />
            </div>
            <div class="gauge">
              <div class="gauge-l">
                <span>内存</span>
                <span class="num">{{ srv.status === 'offline' ? '—' : `${Math.round(srv.memory_percent)}%` }}</span>
              </div>
              <ProgressBar
                :percent="srv.status === 'offline' ? 0 : srv.memory_percent"
                compact
              />
            </div>
            <div class="gauge">
              <div class="gauge-l">
                <span>磁盘</span>
                <span class="num">{{ `${Math.round(srv.disk_percent)}%` }}</span>
              </div>
              <ProgressBar
                :percent="srv.disk_percent"
                compact
              />
            </div>
          </div>

          <div
            v-if="srv.activity?.network"
            class="gauge-l num"
          >
            <span>↑ {{ formatBytes(srv.activity.network.tx) }}/s</span>
            <span>↓ {{ formatBytes(srv.activity.network.rx) }}/s</span>
          </div>
          <div class="srv-traffic">
            <div class="gauge-l">
              <span>本月流量 · {{ accountingLabel(srv) }}</span>
              <span class="num">
                {{ formatBytes(srv.monthly_used_bytes) }}
                <template v-if="srv.traffic_limit_bytes > 0">
                  / {{ formatBytes(srv.traffic_limit_bytes) }}
                </template>
                <template v-else> / 不限</template>
              </span>
            </div>
            <ProgressBar
              :percent="trafficPercent(srv)"
              compact
            />
          </div>

          <div
            class="srv-ft"
            @click.stop
          >
            <span>节点 <strong class="num">{{ srv.node_count }}</strong></span>
            <span>在线 <strong class="num">{{ srv.online_users }}</strong></span>
            <button
              v-if="primaryIpv4(srv)"
              type="button"
              class="ip-chip mono"
              :title="copiedIpKey === `${srv.id}:v4` ? '已复制' : '复制 IPv4'"
              @click="copyIp(`${srv.id}:v4`, primaryIpv4(srv))"
            >
              <span>{{ primaryIpv4(srv) }}</span>
              <Check
                v-if="copiedIpKey === `${srv.id}:v4`"
                :size="11"
              />
              <Copy
                v-else
                :size="11"
              />
            </button>
            <div class="srv-ft-right">
              <span
                v-if="daysUntilExpiry(srv.expires_at) !== null"
                class="exp-label"
                :class="{ warn: (daysUntilExpiry(srv.expires_at) ?? 99) <= 10 }"
              >
                {{ (daysUntilExpiry(srv.expires_at) ?? 0) <= 0 ? '已到期' : `${daysUntilExpiry(srv.expires_at)} 天` }}
              </span>
              <button
                type="button"
                class="icon-action"
                title="编辑"
                :aria-label="`编辑 ${srv.name}`"
                @click="editTarget = srv"
              >
                <Pencil :size="14" />
              </button>
              <button
                type="button"
                class="icon-action"
                title="账单与到期"
                :aria-label="`设置 ${srv.name} 的账单`"
                @click="billingTarget = srv"
              >
                <CalendarClock :size="14" />
              </button>
              <button
                type="button"
                class="icon-action danger"
                title="删除"
                :aria-label="`删除 ${srv.name}`"
                @click="deleteTarget = srv"
              >
                <Trash2 :size="14" />
              </button>
            </div>
          </div>
        </article>
      </div>
    </template>

    <!-- Table View -->
    <div
      v-else
      class="table-card"
    >
      <DataTable
        v-model:selected="selected"
        selectable
        :columns="columns"
        :rows="filteredItems"
        :row-key="(row) => row.id"
        :loading="loading && !items.length"
        :total-count="totalCount"
        draggable
        clickable
        aria-label="服务器列表"
        @row-drop="onRowDrop"
        @row-click="(row) => router.push(`/servers/${row.id}`)"
      >
        <template #cell-name="{ row }">
          <div class="server-identity">
            <span
              class="drag-handle"
              draggable="true"
            >
              <GripVertical
                :size="15"
                aria-hidden="true"
              />
            </span>
            <span class="flag-badge">{{ regionCode(row.region, row.name) }}</span>
            <div class="server-name-col">
              <RouterLink
                :to="`/servers/${row.id}`"
                class="server-name"
                @click.stop
              >
                {{ row.name }}
              </RouterLink>
              <small class="text-secondary">{{ row.region ? `${row.region} · ` : '' }}{{ formatRelative(row.last_seen_at) }}</small>
            </div>
          </div>
        </template>
        <template #cell-status="{ row }">
          <div class="status-cell">
            <StatusBadge v-bind="serverStatusInfo(row.status)" />
            <span
              v-if="versionMismatch(row)"
              class="ver-warn-wrap"
              :title="VERSION_MISMATCH_HINT"
            >
              <StatusBadge
                variant="tag"
                tone="warning"
                label="版本不一致"
              />
            </span>
          </div>
        </template>
        <template #cell-agent="{ row }">
          <ConfigStatus :server="row" />
          <AgentUpdateStatus
            :server="row"
            @update="requestUpdate([row])"
          />
        </template>
        <template #cell-ip="{ row }">
          <div
            class="ip-cell"
            @click.stop
          >
            <div class="ip-line">
              <span class="mono ip-text">{{ primaryIpv4(row) || '—' }}</span>
              <button
                v-if="primaryIpv4(row)"
                type="button"
                class="ip-copy-btn"
                :class="{ copied: copiedIpKey === `${row.id}:v4` }"
                :aria-label="`复制 ${row.name} 的 IPv4`"
                @click="copyIp(`${row.id}:v4`, primaryIpv4(row))"
              >
                <Check
                  v-if="copiedIpKey === `${row.id}:v4`"
                  :size="12"
                />
                <Copy
                  v-else
                  :size="12"
                />
              </button>
            </div>
            <div
              v-if="primaryIpv6(row)"
              class="ip-line"
            >
              <span
                class="mono ip-v6"
                :title="primaryIpv6(row)"
              >{{ primaryIpv6(row) }}</span>
              <button
                type="button"
                class="ip-copy-btn"
                :class="{ copied: copiedIpKey === `${row.id}:v6` }"
                :aria-label="`复制 ${row.name} 的 IPv6`"
                @click="copyIp(`${row.id}:v6`, primaryIpv6(row))"
              >
                <Check
                  v-if="copiedIpKey === `${row.id}:v6`"
                  :size="12"
                />
                <Copy
                  v-else
                  :size="12"
                />
              </button>
            </div>
          </div>
        </template>
        <template #cell-cpu="{ row }">
          <div class="mini-bar-cell">
            <ProgressBar
              :percent="row.status === 'offline' ? 0 : row.cpu_percent"
              compact
            />
            <small class="num text-secondary">{{ row.status === 'offline' ? '—' : `${Math.round(row.cpu_percent)}%` }}</small>
          </div>
        </template>
        <template #cell-mem="{ row }">
          <div class="mini-bar-cell">
            <ProgressBar
              :percent="row.status === 'offline' ? 0 : row.memory_percent"
              compact
            />
            <small class="num text-secondary">{{ row.status === 'offline' ? '—' : `${Math.round(row.memory_percent)}%` }}</small>
          </div>
        </template>
        <template #cell-traffic="{ row }">
          <div class="mini-bar-cell">
            <ProgressBar
              :percent="trafficPercent(row)"
              compact
            />
            <small class="num text-secondary">
              {{ formatBytes(row.monthly_used_bytes) }} / {{ row.traffic_limit_bytes ? formatBytes(row.traffic_limit_bytes) : '不限' }}
            </small>
            <small
              v-if="row.activity?.network"
              class="num"
            >↑ {{ formatBytes(row.activity.network.tx) }}/s ↓ {{ formatBytes(row.activity.network.rx) }}/s</small>
          </div>
        </template>
        <template #cell-nodes="{ row }">
          <span class="num">{{ row.node_count }}</span>
        </template>
        <template #cell-online="{ row }">
          <span class="num">{{ row.online_users }}</span>
        </template>
        <template #cell-expiry="{ row }">
          <div class="exp-col">
            <span class="num">{{ priceLabel(row) }}</span>
            <small class="text-secondary mono">{{ row.expires_at ? formatDate(row.expires_at) : '—' }}</small>
          </div>
        </template>
        <template #cell-actions="{ row }">
          <div
            class="row-actions"
            @click.stop
          >
            <button
              type="button"
              class="icon-action"
              title="编辑"
              :aria-label="`编辑 ${row.name}`"
              @click="editTarget = row"
            >
              <Pencil :size="15" />
            </button>
            <button
              type="button"
              class="icon-action"
              title="设置到期时间"
              :aria-label="`设置 ${row.name} 的到期时间`"
              @click="billingTarget = row"
            >
              <CalendarClock :size="15" />
            </button>
            <button
              type="button"
              class="icon-action danger"
              title="删除"
              :aria-label="`删除 ${row.name}`"
              @click="deleteTarget = row"
            >
              <Trash2 :size="15" />
            </button>
          </div>
        </template>
        <template #empty>
          {{ items.length === 0 ? '还没有服务器，点击右上角添加' : '没有符合筛选条件的服务器' }}
        </template>
      </DataTable>
    </div>

    <ServerFormDialog
      :open="showCreate"
      @close="showCreate = false"
      @saved="reload"
      @created="onServerCreated"
    />
    <ServerFormDialog
      :open="editTarget !== null"
      :server="editTarget"
      @close="editTarget = null"
      @saved="reload"
    />
    <ServerBillingDialog
      :open="billingTarget !== null"
      :server="billingTarget"
      @close="billingTarget = null"
      @saved="reload"
    />

    <ConfirmDialog
      :open="updateTarget !== null"
      title="更新 Agent"
      :message="updateTarget?.message ?? ''"
      confirm-text="确认更新"
      :loading="submittingUpdate"
      @cancel="!submittingUpdate && (updateTarget = null)"
      @confirm="confirmUpdate"
    />
    <ConfirmDialog
      :open="deleteTarget !== null"
      title="删除服务器"
      :message="`确定删除服务器「${deleteTarget?.name ?? ''}」吗？\n将同时删除其 Agent、节点、节点授权和当前连接；历史流量与连接日志按保留策略清理。`"
      danger
      confirm-text="删除"
      :loading="deleting"
      @cancel="deleteTarget = null"
      @confirm="confirmDelete"
    />
  </section>
</template>

<style scoped>
.view-switch {
  display: inline-flex;
  padding: 2px;
  gap: 2px;
  border-radius: var(--radius-md);
  background: var(--color-sunken);
}

.view-btn {
  display: inline-grid;
  width: 28px;
  height: 26px;
  place-items: center;
  border: 0;
  border-radius: 6px;
  background: transparent;
  color: var(--color-text-secondary);
  cursor: pointer;
}

.view-btn.active {
  background: var(--color-surface);
  color: var(--color-text);
  box-shadow: var(--shadow-sm);
}

.srv-grid {
  display: grid;
  grid-template-columns: repeat(auto-fill, minmax(320px, 1fr));
  gap: 14px;
}

.srv-grid > .card + .card {
  margin-top: 0;
}

.srv-card {
  display: flex;
  flex-direction: column;
  gap: 14px;
  cursor: pointer;
  transition: border-color 0.15s ease, box-shadow 0.15s ease, transform 0.15s ease;
}

.srv-card:hover {
  border-color: var(--color-border-strong);
  box-shadow: var(--shadow-hover);
  transform: translateY(-1px);
}

.srv-card.muted {
  opacity: 0.72;
}

.srv-skel {
  display: block;
  height: 168px;
}

.srv-hd {
  display: flex;
  align-items: flex-start;
  gap: 10px;
}

.srv-hd .flag-badge {
  margin-top: 2px;
}

.srv-title-wrap {
  min-width: 0;
  flex: 1;
}

.srv-title-wrap h3 {
  margin: 0;
  font-size: 14.5px;
  font-weight: 630;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.srv-title-wrap p {
  margin: 2px 0 0;
  font-size: 12px;
  color: var(--color-text-secondary);
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.srv-st {
  margin-left: auto;
  flex: none;
  display: inline-flex;
  flex-direction: column;
  align-items: flex-end;
  gap: 3px;
}

.ver-warn-wrap {
  display: inline-flex;
  cursor: help;
}

.status-cell {
  display: inline-flex;
  flex-direction: column;
  align-items: flex-start;
  gap: 3px;
}

.srv-gauges {
  display: grid;
  grid-template-columns: repeat(3, minmax(0, 1fr));
  gap: 12px;
}

.gauge-l {
  display: flex;
  justify-content: space-between;
  gap: 6px;
  font-size: 11.5px;
  color: var(--color-text-secondary);
  margin-bottom: 5px;
}

.gauge-l .num {
  color: var(--color-text);
}

.srv-ft {
  display: flex;
  align-items: center;
  gap: 12px;
  flex-wrap: wrap;
  padding-top: 12px;
  border-top: 1px dashed var(--color-border);
  font-size: 12px;
  color: var(--color-text-secondary);
}

.srv-ft strong {
  color: var(--color-text);
  font-weight: 600;
}

.ip-chip {
  display: inline-flex;
  align-items: center;
  gap: 5px;
  padding: 2px 6px;
  border: 0;
  border-radius: var(--radius-xs);
  background: transparent;
  color: var(--color-text-secondary);
  font-size: 11.5px;
  cursor: pointer;
}

.ip-chip:hover {
  background: var(--color-sunken);
  color: var(--color-text);
}

.srv-ft-right {
  margin-left: auto;
  display: inline-flex;
  align-items: center;
  gap: 2px;
}

.exp-label {
  margin-right: 4px;
  font-size: 11.5px;
  color: var(--color-text-secondary);
}

.exp-label.warn {
  color: var(--color-warning);
  font-weight: 600;
}

/* Table view specifics */
.table-card {
  min-width: 0;
}

.table-card :deep(.data-table) {
  min-width: 1140px;
}

.server-identity {
  display: flex;
  align-items: center;
  gap: 8px;
  min-width: 0;
}

.drag-handle {
  display: inline-flex;
  flex: none;
  align-items: center;
  color: var(--color-text-faint);
  cursor: grab;
}

.server-name-col {
  display: flex;
  flex-direction: column;
  min-width: 0;
}

.server-name {
  font-weight: 620;
  color: var(--color-text);
}

.server-name:hover {
  color: var(--color-accent);
}

.ip-cell {
  display: flex;
  flex-direction: column;
  gap: 2px;
}

.ip-line {
  display: inline-flex;
  align-items: center;
  gap: 4px;
  max-width: 100%;
}

.ip-text {
  overflow: hidden;
  text-overflow: ellipsis;
}

.ip-v6 {
  overflow: hidden;
  text-overflow: ellipsis;
  color: var(--color-text-secondary);
  font-size: 11px;
}

.ip-copy-btn {
  display: inline-grid;
  width: 20px;
  height: 20px;
  place-items: center;
  border: 0;
  border-radius: var(--radius-xs);
  background: transparent;
  color: var(--color-text-secondary);
  cursor: pointer;
}

.ip-copy-btn:hover {
  background: var(--color-sunken);
  color: var(--color-text);
}

.ip-copy-btn.copied {
  color: var(--color-success);
}

.mini-bar-cell {
  display: flex;
  flex-direction: column;
  gap: 3px;
}

.exp-col {
  display: flex;
  flex-direction: column;
}

.row-actions {
  display: flex;
  justify-content: flex-end;
  gap: 2px;
}

.icon-action {
  display: inline-grid;
  width: 26px;
  height: 26px;
  place-items: center;
  border: 0;
  border-radius: 6px;
  background: transparent;
  color: var(--color-text-secondary);
  cursor: pointer;
}

.icon-action:hover {
  background: var(--color-sunken);
  color: var(--color-text);
}

.icon-action.danger:hover {
  background: var(--color-danger-soft);
  color: var(--color-danger);
}
</style>
