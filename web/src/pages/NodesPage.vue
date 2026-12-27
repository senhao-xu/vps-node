<script setup lang="ts">
import { computed, onMounted, ref, watch } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import {
  ChevronDown,
  Copy,
  Layers,
  Link2,
  List,
  Pencil,
  Plus,
  QrCode,
  Trash2,
  Users,
  X,
} from 'lucide-vue-next'
import {
  batchDeleteNodes,
  batchSetNodesRate,
  batchSetNodesStatus,
  copyNode,
  deleteNode,
  listNodes,
  updateNode,
} from '@/api/nodes'
import { fetchAllPages } from '@/api/pagination'
import { listServers } from '@/api/servers'
import { errorMessage } from '@/api/http'
import type { NodeBatchSkip, NodeBrief, NodeStatus, Paged, Protocol, Server } from '@/api/types'
import ConfirmDialog from '@/components/ConfirmDialog.vue'
import DataTable, { type Column } from '@/components/DataTable.vue'
import ErrorBanner from '@/components/ErrorBanner.vue'
import NodeHealthLabel from '@/components/NodeHealthLabel.vue'
import BatchDialog from '@/components/BatchDialog.vue'
import NodeFormDialog from '@/components/NodeFormDialog.vue'
import NodeShareDialog from '@/components/NodeShareDialog.vue'
import NodeUserAuthDialog from '@/components/NodeUserAuthDialog.vue'
import StatusBadge from '@/components/StatusBadge.vue'
import TablePaginator from '@/components/TablePaginator.vue'
import FilterChip from '@/components/ui/FilterChip.vue'
import PageHeader from '@/components/ui/PageHeader.vue'
import SearchInput from '@/components/ui/SearchInput.vue'
import ToggleSwitch from '@/components/ui/ToggleSwitch.vue'
import { useToastStore } from '@/stores/toast'
import { protocolClass, protocolShortLabel, regionCode } from '@/utils/avatar'
import { serverStatusInfo } from '@/utils/labels'

const route = useRoute()
const router = useRouter()
const toast = useToastStore()

const items = ref<NodeBrief[]>([])
const total = ref(0)
const page = ref(1)
const pageSize = ref(100)
const loading = ref(false)
const error = ref('')

const NODES_VIEW_KEY = 'vps-node-nodes-view'

function readSavedNodesView(): 'grouped' | 'flat' {
  try {
    const saved = localStorage.getItem(NODES_VIEW_KEY)
    if (saved === 'grouped' || saved === 'flat') return saved
  } catch {
    // ignore storage errors
  }
  return 'grouped'
}

const servers = ref<Server[]>([])
const query = ref('')
const serverFilter = ref('')
const protocolFilter = ref<Protocol | ''>('')
const statusFilter = ref<NodeStatus | ''>('')
const viewMode = ref<'grouped' | 'flat'>(readSavedNodesView())
const collapsedServers = ref<Set<number>>(new Set())
const knownProtocols = ref<Set<Protocol>>(new Set())

function setViewMode(mode: 'grouped' | 'flat') {
  viewMode.value = mode
  try {
    localStorage.setItem(NODES_VIEW_KEY, mode)
  } catch {
    // ignore storage errors
  }
}

const statusUpdatingId = ref<number | null>(null)
const sortKey = ref('')
const sortDir = ref<'asc' | 'desc'>('asc')

const showCreate = ref(false)
const createServerId = ref<number | undefined>(undefined)
const editTarget = ref<NodeBrief | null>(null)
const deleteTarget = ref<NodeBrief | null>(null)
const shareTarget = ref<NodeBrief | null>(null)
const authTarget = ref<NodeBrief | null>(null)
const deleting = ref(false)

const selectedIds = ref<number[]>([])
const batchBusy = ref(false)
const batchError = ref('')
const batchStatus = ref<'active' | 'disabled' | null>(null)
const showBatchDelete = ref(false)
const showBatchRate = ref(false)
const batchRateValue = ref<number>(1)

const protocols: Protocol[] = ['shadowsocks', 'vless', 'trojan', 'vmess', 'naive', 'hysteria2', 'anytls', 'snell', 'socks', 'http']

const statusOptions: Array<{ value: NodeStatus | ''; label: string }> = [
  { value: '', label: '全部状态' },
  { value: 'active', label: '启用' },
  { value: 'disabled', label: '停用' },
]

const groupColumns: Column[] = [
  { key: 'name', label: '节点' },
  { key: 'protocol', label: '协议', width: '100px' },
  { key: 'port', label: '端口', width: '76px' },
  { key: 'rate', label: '倍率', width: '68px' },
  { key: 'sni', label: 'SNI / 标签', width: '30%' },
  { key: 'enabled', label: '启用', width: '64px' },
  { key: 'actions', label: '', align: 'right', width: '215px' },
]

const flatColumns: Column[] = [
  { key: 'name', label: '节点', sortable: true },
  { key: 'server', label: '服务器', width: '180px' },
  { key: 'protocol', label: '协议', width: '100px' },
  { key: 'port', label: '端口', width: '76px', sortable: true },
  { key: 'rate', label: '倍率', width: '68px' },
  { key: 'sni', label: 'SNI / 标签' },
  { key: 'enabled', label: '启用', width: '64px' },
  { key: 'actions', label: '', align: 'right', width: '215px' },
]

const serverMap = computed(() => new Map(servers.value.map((s) => [s.id, s])))

const activeCount = computed(() => items.value.filter((n) => n.status === 'active').length)

const presentProtocols = computed(() => {
  const seen = new Set<Protocol>(knownProtocols.value)
  for (const n of items.value) seen.add(n.protocol)
  if (protocolFilter.value) seen.add(protocolFilter.value)
  return seen.size > 0 ? protocols.filter((p) => seen.has(p)) : protocols
})

const serverChipLabel = computed(() => {
  if (!serverFilter.value) return '全部服务器'
  const hit = servers.value.find((s) => String(s.id) === serverFilter.value)
  return hit ? hit.name : '全部服务器'
})

const statusChipLabel = computed(
  () => statusOptions.find((o) => o.value === statusFilter.value)?.label ?? '全部状态',
)

const sortedItems = computed(() => {
  if (!sortKey.value) return items.value
  const dir = sortDir.value === 'asc' ? 1 : -1
  return [...items.value].sort((a, b) => {
    if (sortKey.value === 'name') return a.name.localeCompare(b.name) * dir
    if (sortKey.value === 'port') return (a.port - b.port) * dir
    return 0
  })
})

const serverGroups = computed(() => {
  const map = new Map<
    number,
    {
      serverId: number
      serverName: string
      region: string
      ip: string
      status: Server['status']
      onlineUsers: number
      nodes: NodeBrief[]
    }
  >()

  for (const node of sortedItems.value) {
    let group = map.get(node.server_id)
    if (!group) {
      const full = serverMap.value.get(node.server_id)
      group = {
        serverId: node.server_id,
        serverName: full?.name ?? node.server.name,
        region: full?.region ?? '',
        ip: full?.ip || full?.observed_ip || node.server.ip || node.server.observed_ip || node.address,
        status: full?.status ?? node.server_status ?? 'active',
        onlineUsers: full?.online_users ?? 0,
        nodes: [],
      }
      map.set(node.server_id, group)
    }
    group.nodes.push(node)
  }

  return [...map.values()]
})

function protocolCount(proto: Protocol): number {
  return items.value.filter((n) => n.protocol === proto).length
}

function toggleCollapse(serverId: number) {
  const next = new Set(collapsedServers.value)
  if (next.has(serverId)) next.delete(serverId)
  else next.add(serverId)
  collapsedServers.value = next
}

function routingLabel(row: NodeBrief): string {
  if (row.routing_ruleset) return `分流 · ${row.routing_ruleset.name}`
  return ''
}

function openCreateForServer(sid?: number) {
  createServerId.value = sid
  showCreate.value = true
}

function onSort(key: string) {
  if (sortKey.value === key) {
    if (sortDir.value === 'asc') sortDir.value = 'desc'
    else {
      sortKey.value = ''
      sortDir.value = 'asc'
    }
  } else {
    sortKey.value = key
    sortDir.value = 'asc'
  }
}

let loadSeq = 0

async function load(skipped: NodeBatchSkip[] = []) {
  const seq = ++loadSeq
  loading.value = true
  error.value = skipped.map((s) => `${s.name}：${s.reason}`).join('；')
  selectedIds.value = []
  try {
    const serverId = Number(serverFilter.value)
    const result: Paged<NodeBrief> = await listNodes({
      serverId: Number.isInteger(serverId) && serverId > 0 ? serverId : undefined,
      protocol: protocolFilter.value || undefined,
      status: statusFilter.value || undefined,
      q: query.value.trim() || undefined,
      page: page.value,
      pageSize: pageSize.value,
    })
    if (seq !== loadSeq) return
    items.value = result.items
    total.value = result.total
    if (result.items.length > 0) {
      const next = new Set(knownProtocols.value)
      for (const n of result.items) next.add(n.protocol)
      knownProtocols.value = next
    }
    if (result.items.length === 0 && result.total > 0 && page.value > 1) {
      page.value = Math.ceil(result.total / pageSize.value)
      syncQuery()
      void load(skipped)
    }
  } catch (err) {
    if (seq !== loadSeq) return
    error.value = errorMessage(err)
  } finally {
    if (seq === loadSeq) loading.value = false
  }
}

let serversSeq = 0

async function loadServers() {
  const seq = ++serversSeq
  try {
    // The server FilterChip menu lists every server — fetch all pages so
    // entries beyond the backend's 100-item cap stay selectable.
    const result = await fetchAllPages((page) => listServers({ page, pageSize: 100 }))
    if (seq !== serversSeq) return
    servers.value = result.items
  } catch (err) {
    if (seq !== serversSeq) return
    error.value = errorMessage(err)
  }
}

function syncQuery() {
  const next: Record<string, string> = {}
  if (serverFilter.value) next['server_id'] = serverFilter.value
  if (protocolFilter.value) next['protocol'] = protocolFilter.value
  if (statusFilter.value) next['status'] = statusFilter.value
  if (query.value.trim()) next['q'] = query.value.trim()
  if (page.value > 1) next['page'] = String(page.value)
  void router.replace({ query: next })
}

function applyFilters() {
  page.value = 1
  syncQuery()
  void load()
}

function selectProtocol(proto: Protocol | '') {
  protocolFilter.value = proto
  applyFilters()
}

function resetFilters() {
  query.value = ''
  serverFilter.value = ''
  protocolFilter.value = ''
  statusFilter.value = ''
  applyFilters()
}

function onPageChange(nextPage: number, nextSize: number) {
  page.value = nextPage
  pageSize.value = nextSize
  syncQuery()
  void load()
}

async function toggleStatus(node: NodeBrief) {
  const next: NodeStatus = node.status === 'active' ? 'disabled' : 'active'
  statusUpdatingId.value = node.id
  error.value = ''
  try {
    await updateNode(node.id, { status: next })
    toast.show(`${node.name} 已${next === 'active' ? '启用' : '停用'}`)
    await load()
  } catch (err) {
    error.value = errorMessage(err)
  } finally {
    statusUpdatingId.value = null
  }
}

async function copyRow(node: NodeBrief) {
  error.value = ''
  try {
    const copy = await copyNode(node.id)
    await load()
    toast.show('已复制节点，请调整端口后启用')
    editTarget.value = copy
  } catch (err) {
    error.value = errorMessage(err)
  }
}

async function batchSetStatus(status: NodeStatus) {
  if (selectedIds.value.length === 0 || batchBusy.value) return
  batchBusy.value = true
  batchError.value = ''
  try {
    const res = await batchSetNodesStatus(selectedIds.value, status)
    batchStatus.value = null
    const label = status === 'active' ? '启用' : '停用'
    if (res.skipped.length > 0) {
      toast.show(`已${label} ${res.updated} 个节点，跳过 ${res.skipped.length} 个`, 'default')
    } else {
      toast.show(`已${label} ${res.updated} 个节点`, 'success')
    }
    await load(res.skipped)
  } catch (err) {
    batchError.value = errorMessage(err)
  } finally {
    batchBusy.value = false
  }
}

async function confirmBatchRate() {
  if (selectedIds.value.length === 0 || batchBusy.value) return
  const r = Number(batchRateValue.value)
  if (!Number.isFinite(r) || r <= 0) {
    batchError.value = '倍率必须是大于 0 的数字'
    return
  }
  batchBusy.value = true
  batchError.value = ''
  try {
    const res = await batchSetNodesRate(selectedIds.value, r)
    showBatchRate.value = false
    toast.show(`已将 ${res.updated} 个节点的倍率调整为 ${r}×`, 'success')
    await load()
  } catch (err) {
    batchError.value = errorMessage(err)
  } finally {
    batchBusy.value = false
  }
}

async function confirmBatchDelete() {
  if (selectedIds.value.length === 0 || batchBusy.value) return
  batchBusy.value = true
  batchError.value = ''
  try {
    const res = await batchDeleteNodes(selectedIds.value)
    showBatchDelete.value = false
    if (res.skipped.length > 0) {
      toast.show(`已删除 ${res.deleted} 个节点，跳过 ${res.skipped.length} 个`, 'default')
    } else {
      toast.show(`已删除 ${res.deleted} 个节点`, 'success')
    }
    await load(res.skipped)
  } catch (err) {
    batchError.value = errorMessage(err)
  } finally {
    batchBusy.value = false
  }
}

async function confirmDelete() {
  const target = deleteTarget.value
  if (!target) return
  deleting.value = true
  error.value = ''
  try {
    await deleteNode(target.id)
    deleteTarget.value = null
    toast.show('节点已删除')
    await load()
  } catch (err) {
    error.value = errorMessage(err)
  } finally {
    deleting.value = false
  }
}

function restoreFromQuery() {
  const raw = route.query
  const serverId = typeof raw['server_id'] === 'string' ? Number(raw['server_id']) : NaN
  serverFilter.value = Number.isInteger(serverId) && serverId > 0 ? String(serverId) : ''
  const protocol = raw['protocol']
  protocolFilter.value = protocols.find((value) => value === protocol) ?? ''
  const status = raw['status']
  statusFilter.value = status === 'active' || status === 'disabled' ? status : ''
  query.value = typeof raw['q'] === 'string' ? raw['q'] : ''
  const rawPage = typeof raw['page'] === 'string' ? Number(raw['page']) : NaN
  page.value = Number.isInteger(rawPage) && rawPage > 0 ? rawPage : 1
}

/**
 * True when the URL query already reflects the current filters. `syncQuery()`
 * uses router.replace, which re-triggers a query watcher; this guard keeps
 * that self-induced change from reloading the list twice.
 */
function queryMatchesFilters(): boolean {
  const raw = route.query
  const want: Record<string, string> = {}
  if (serverFilter.value) want['server_id'] = serverFilter.value
  if (protocolFilter.value) want['protocol'] = protocolFilter.value
  if (statusFilter.value) want['status'] = statusFilter.value
  if (query.value.trim()) want['q'] = query.value.trim()
  if (page.value > 1) want['page'] = String(page.value)
  const keys = new Set([...Object.keys(raw), ...Object.keys(want)])
  for (const key of keys) {
    const current = typeof raw[key] === 'string' ? (raw[key] as string) : ''
    if (current !== (want[key] ?? '')) return false
  }
  return true
}

// React to in-page ⌘K jumps (/nodes?q=…) and browser back/forward instead of
// leaving stale filters on screen after the URL changed underneath us.
watch(
  () => route.query,
  () => {
    if (queryMatchesFilters()) return
    restoreFromQuery()
    void load()
  },
)

onMounted(() => {
  restoreFromQuery()
  void load()
  void loadServers()
})
</script>

<template>
  <section class="page">
    <PageHeader
      title="节点"
      :subtitle="`按服务器分组的 sing-box inbound · 共 ${total} 个节点，当前页 ${activeCount} 个启用`"
    >
      <template #actions>
        <button
          type="button"
          class="btn"
          @click="openCreateForServer(undefined)"
        >
          <Plus :size="14" />
          添加节点
        </button>
      </template>
    </PageHeader>

    <ErrorBanner
      :message="error"
      @dismiss="error = ''"
    />

    <div class="table-toolbar">
      <SearchInput
        v-model="query"
        placeholder="搜索节点名…"
        @search="applyFilters"
      />
      <div
        class="pill-group"
        role="group"
        aria-label="协议筛选"
      >
        <button
          type="button"
          class="pill-btn"
          :class="{ active: protocolFilter === '' }"
          @click="selectProtocol('')"
        >
          <span>全部协议</span>
          <span
            v-if="protocolFilter === ''"
            class="pill-count"
          >{{ total }}</span>
        </button>
        <button
          v-for="proto in presentProtocols"
          :key="proto"
          type="button"
          class="pill-btn"
          :class="{ active: protocolFilter === proto }"
          @click="selectProtocol(proto)"
        >
          <span>{{ protocolShortLabel(proto) }}</span>
          <span
            v-if="protocolFilter === ''"
            class="pill-count"
          >{{ protocolCount(proto) }}</span>
        </button>
      </div>

      <FilterChip
        :label="serverChipLabel"
        :active="serverFilter !== ''"
      >
        <template #default="{ close }">
          <div class="menu-list">
            <button
              type="button"
              class="menu-list-item"
              :class="{ selected: serverFilter === '' }"
              @click="serverFilter = ''; applyFilters(); close()"
            >
              全部服务器
            </button>
            <button
              v-for="srv in servers"
              :key="srv.id"
              type="button"
              class="menu-list-item"
              :class="{ selected: serverFilter === String(srv.id) }"
              @click="serverFilter = String(srv.id); applyFilters(); close()"
            >
              {{ srv.name }}
            </button>
          </div>
        </template>
      </FilterChip>

      <FilterChip
        :label="statusChipLabel"
        :active="statusFilter !== ''"
      >
        <template #default="{ close }">
          <div class="menu-list">
            <button
              v-for="opt in statusOptions"
              :key="opt.value"
              type="button"
              class="menu-list-item"
              :class="{ selected: statusFilter === opt.value }"
              @click="statusFilter = opt.value; applyFilters(); close()"
            >
              {{ opt.label }}
            </button>
          </div>
        </template>
      </FilterChip>

      <button
        v-if="serverFilter || protocolFilter || statusFilter || query"
        type="button"
        class="btn ghost small"
        @click="resetFilters"
      >
        <X :size="13" />
        重置
      </button>

      <div class="toolbar-spacer" />

      <div
        class="view-switch"
        role="group"
        aria-label="布局切换"
      >
        <button
          type="button"
          class="view-btn"
          :class="{ active: viewMode === 'grouped' }"
          title="按服务器分组"
          aria-label="按服务器分组"
          @click="setViewMode('grouped')"
        >
          <Layers :size="14" />
        </button>
        <button
          type="button"
          class="view-btn"
          :class="{ active: viewMode === 'flat' }"
          title="扁平表格"
          aria-label="扁平表格"
          @click="setViewMode('flat')"
        >
          <List :size="14" />
        </button>
      </div>
    </div>

    <!-- Grouped by Server View -->
    <template v-if="viewMode === 'grouped'">
      <div
        v-if="loading && items.length === 0"
        class="card"
      >
        <span class="skeleton group-skel" />
      </div>

      <div
        v-else-if="serverGroups.length === 0"
        class="card empty-tip"
      >
        没有符合条件的节点
      </div>

      <section
        v-for="group in serverGroups"
        :key="group.serverId"
        class="card node-group-card"
      >
        <header
          class="node-group-head"
          :class="{ collapsed: collapsedServers.has(group.serverId) }"
          @click="toggleCollapse(group.serverId)"
        >
          <ChevronDown
            :size="15"
            class="collapse-chevron"
            :class="{ collapsed: collapsedServers.has(group.serverId) }"
          />
          <span class="flag-badge">{{ regionCode(group.region, group.serverName) }}</span>
          <RouterLink
            :to="`/servers/${group.serverId}`"
            class="group-server-name"
            @click.stop
          >
            {{ group.serverName }}
          </RouterLink>
          <StatusBadge v-bind="serverStatusInfo(group.status)" />
          <div class="group-right">
            <span class="mono text-secondary">{{ group.ip }}</span>
            <span class="text-secondary">{{ group.nodes.length }} 节点</span>
            <span class="text-secondary">{{ group.onlineUsers }} 在线</span>
            <button
              type="button"
              class="btn secondary small"
              @click.stop="openCreateForServer(group.serverId)"
            >
              <Plus :size="12" />
              节点
            </button>
          </div>
        </header>

        <div v-if="!collapsedServers.has(group.serverId)">
          <DataTable
            :columns="groupColumns"
            :rows="group.nodes"
            :row-key="(row) => row.id"
            :bordered="false"
            selectable
            :selected="selectedIds"
            :aria-label="`${group.serverName} 节点列表`"
            @update:selected="selectedIds = $event.map(Number)"
          >
            <template #cell-name="{ row }">
              <div class="node-name-col">
                <RouterLink :to="`/nodes/${row.id}`">
                  <strong>{{ row.name }}</strong>
                </RouterLink>
                <NodeHealthLabel
                  v-if="row.health && row.status === 'active'"
                  :health="row.health"
                />
                <span
                  v-if="routingLabel(row)"
                  class="chain-meta"
                >
                  <Link2 :size="12" />
                  {{ routingLabel(row) }}
                </span>
              </div>
            </template>
            <template #cell-protocol="{ row }">
              <span :class="protocolClass(row.protocol)">{{ protocolShortLabel(row.protocol) }}</span>
            </template>
            <template #cell-port="{ row }">
              <span class="mono">{{ row.port }}</span>
            </template>
            <template #cell-rate="{ row }">
              <span class="num">{{ row.rate }}×</span>
            </template>
            <template #cell-sni="{ row }">
              <div class="sni-tags-cell">
                <span
                  v-if="row.sni"
                  class="mono sni-text"
                >{{ row.sni }}</span>
                <span
                  v-for="tag in row.tags"
                  :key="tag"
                  class="chip"
                >{{ tag }}</span>
                <span
                  v-if="!row.sni && row.tags.length === 0"
                  class="text-faint"
                >—</span>
              </div>
            </template>
            <template #cell-enabled="{ row }">
              <ToggleSwitch
                :model-value="row.status === 'active'"
                :disabled="statusUpdatingId === row.id"
                :label="`${row.status === 'active' ? '停用' : '启用'}节点 ${row.name}`"
                @update:model-value="toggleStatus(row)"
              />
            </template>
            <template #cell-actions="{ row }">
              <div class="row-actions">
                <button
                  type="button"
                  class="btn ghost small"
                  @click="shareTarget = row"
                >
                  <QrCode :size="13" />
                  分享
                </button>
                <button
                  type="button"
                  class="btn ghost small"
                  @click="authTarget = row"
                >
                  <Users :size="13" />
                  授权
                </button>
                <button
                  type="button"
                  class="icon-btn"
                  title="复制节点"
                  aria-label="复制节点"
                  @click="copyRow(row)"
                >
                  <Copy :size="13" />
                </button>
                <button
                  type="button"
                  class="icon-btn"
                  title="编辑"
                  aria-label="编辑节点"
                  @click="editTarget = row"
                >
                  <Pencil :size="13" />
                </button>
                <button
                  type="button"
                  class="icon-btn danger"
                  title="删除"
                  aria-label="删除节点"
                  @click="deleteTarget = row"
                >
                  <Trash2 :size="13" />
                </button>
              </div>
            </template>
          </DataTable>
        </div>
      </section>
    </template>

    <!-- Flat Table View -->
    <DataTable
      v-else
      :columns="flatColumns"
      :rows="sortedItems"
      :row-key="(row) => row.id"
      :loading="loading"
      selectable
      :selected="selectedIds"
      :sort-key="sortKey"
      :sort-dir="sortDir"
      :total-count="total"
      aria-label="节点列表"
      @update:selected="selectedIds = $event.map(Number)"
      @sort="onSort"
    >
      <template #cell-name="{ row }">
        <div class="node-name-col">
          <RouterLink :to="`/nodes/${row.id}`">
            <strong>{{ row.name }}</strong>
          </RouterLink>
          <NodeHealthLabel
            v-if="row.health && row.status === 'active'"
            :health="row.health"
          />
          <span
            v-if="routingLabel(row)"
            class="chain-meta"
          >
            <Link2 :size="12" />
            {{ routingLabel(row) }}
          </span>
        </div>
      </template>
      <template #cell-server="{ row }">
        <RouterLink
          :to="`/servers/${row.server.id}`"
          class="flat-server-link"
        >
          <i
            class="status-dot"
            :class="serverStatusInfo(row.server_status ?? 'active').tone"
          />
          <span>{{ row.server.name }}</span>
        </RouterLink>
      </template>
      <template #cell-protocol="{ row }">
        <span :class="protocolClass(row.protocol)">{{ protocolShortLabel(row.protocol) }}</span>
      </template>
      <template #cell-port="{ row }">
        <span class="mono">{{ row.port }}</span>
      </template>
      <template #cell-rate="{ row }">
        <span class="num">{{ row.rate }}×</span>
      </template>
      <template #cell-sni="{ row }">
        <div class="sni-tags-cell">
          <span
            v-if="row.sni"
            class="mono sni-text"
          >{{ row.sni }}</span>
          <span
            v-for="tag in row.tags"
            :key="tag"
            class="chip"
          >{{ tag }}</span>
          <span
            v-if="!row.sni && row.tags.length === 0"
            class="text-faint"
          >—</span>
        </div>
      </template>
      <template #cell-enabled="{ row }">
        <ToggleSwitch
          :model-value="row.status === 'active'"
          :disabled="statusUpdatingId === row.id"
          :label="`${row.status === 'active' ? '停用' : '启用'}节点 ${row.name}`"
          @update:model-value="toggleStatus(row)"
        />
      </template>
      <template #cell-actions="{ row }">
        <div class="row-actions">
          <button
            type="button"
            class="btn ghost small"
            @click="shareTarget = row"
          >
            <QrCode :size="13" />
            分享
          </button>
          <button
            type="button"
            class="btn ghost small"
            @click="authTarget = row"
          >
            <Users :size="13" />
            授权
          </button>
          <button
            type="button"
            class="icon-btn"
            title="复制节点"
            aria-label="复制节点"
            @click="copyRow(row)"
          >
            <Copy :size="13" />
          </button>
          <button
            type="button"
            class="icon-btn"
            title="编辑"
            aria-label="编辑节点"
            @click="editTarget = row"
          >
            <Pencil :size="13" />
          </button>
          <button
            type="button"
            class="icon-btn danger"
            title="删除"
            aria-label="删除节点"
            @click="deleteTarget = row"
          >
            <Trash2 :size="13" />
          </button>
        </div>
      </template>
      <template #empty>
        没有符合条件的节点
      </template>
    </DataTable>

    <TablePaginator
      :page="page"
      :page-size="pageSize"
      :total="total"
      @change="onPageChange"
    />

    <Teleport to="body">
      <div
        v-if="selectedIds.length > 0"
        class="floating-batch"
        role="region"
        aria-label="节点批量操作"
      >
        <strong>已选 {{ selectedIds.length }} 个节点</strong>
        <span class="batch-sep">|</span>
        <button
          type="button"
          class="batch-btn"
          :disabled="batchBusy"
          @click="batchError = ''; batchStatus = 'active'"
        >
          批量启用
        </button>
        <button
          type="button"
          class="batch-btn"
          :disabled="batchBusy"
          @click="batchError = ''; batchStatus = 'disabled'"
        >
          批量停用
        </button>
        <button
          type="button"
          class="batch-btn"
          :disabled="batchBusy"
          @click="batchError = ''; batchRateValue = 1; showBatchRate = true"
        >
          调整倍率
        </button>
        <button
          type="button"
          class="batch-btn danger"
          :disabled="batchBusy"
          @click="batchError = ''; showBatchDelete = true"
        >
          批量删除
        </button>
        <button
          type="button"
          class="batch-close"
          aria-label="清除选择"
          @click="selectedIds = []"
        >
          <X :size="15" />
        </button>
      </div>
    </Teleport>

    <BatchDialog
      v-if="batchStatus"
      scope="nodes"
      :ids="selectedIds"
      :action="batchStatus"
      :title="batchStatus === 'active' ? '批量启用节点' : '批量停用节点'"
      :subtitle="'已选 ' + selectedIds.length + ' 项，以下为本次变更涉及的对象'"
      :confirm-text="batchStatus === 'active' ? '确认启用' : '确认停用'"
      :loading="batchBusy"
      :submit-error="batchError"
      @clear-error="batchError = ''"
      @close="batchError = ''; batchStatus = null"
      @confirm="batchSetStatus(batchStatus)"
    />

    <BatchDialog
      v-if="showBatchRate"
      scope="nodes"
      :ids="selectedIds"
      action="rate"
      title="批量调整节点倍率"
      :subtitle="`为已选的 ${selectedIds.length} 个节点统一设置流量倍率`"
      confirm-text="确认调整"
      :loading="batchBusy"
      :submit-error="batchError"
      @clear-error="batchError = ''"
      @close="batchError = ''; showBatchRate = false"
      @confirm="confirmBatchRate"
    >
      <div class="batch-modal-body">
        <div class="preset-row">
          <button
            v-for="r in [0.5, 1, 1.5, 2]"
            :key="r"
            type="button"
            class="btn secondary small"
            @click="batchRateValue = r; batchError = ''"
          >
            {{ r }}×
          </button>
        </div>
        <div class="field">
          <label for="batch-node-rate">流量倍率（> 0）</label>
          <input
            id="batch-node-rate"
            v-model.number="batchRateValue"
            class="num"
            type="number"
            min="0.01"
            step="any"
            @input="batchError = ''"
          >
        </div>
      </div>
    </BatchDialog>

    <BatchDialog
      v-if="showBatchDelete"
      scope="nodes"
      :ids="selectedIds"
      action="delete"
      title="批量删除节点"
      :subtitle="`确定删除已选的 ${selectedIds.length} 个节点吗？ 正在被分流规则引用为落地出口的节点将自动跳过。`"
      confirm-text="删除"
      :loading="batchBusy"
      :submit-error="batchError"
      @clear-error="batchError = ''"
      @close="batchError = ''; showBatchDelete = false"
      @confirm="confirmBatchDelete"
    />

    <NodeFormDialog
      :open="showCreate"
      :server-id="createServerId"
      @close="showCreate = false; createServerId = undefined"
      @saved="load()"
    />
    <NodeFormDialog
      :open="editTarget !== null"
      :node="editTarget"
      @close="editTarget = null"
      @saved="load()"
    />
    <NodeShareDialog
      :open="shareTarget !== null"
      :node="shareTarget"
      @close="shareTarget = null"
    />
    <NodeUserAuthDialog
      :open="authTarget !== null"
      :node="authTarget"
      @close="authTarget = null"
      @saved="load()"
    />
    <ConfirmDialog
      :open="deleteTarget !== null"
      title="删除节点"
      :message="`确定删除节点「${deleteTarget?.name ?? ''}」吗？\n将同时移除所有用户对该节点的授权并递增配置版本。`"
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

.group-skel {
  display: block;
  height: 120px;
}

.node-group-card {
  padding: 0;
  overflow: hidden;
}

/* Fixed layout keeps column x-positions identical across every server group card. */
.node-group-card :deep(.data-table) {
  table-layout: fixed;
}

.node-group-head {
  display: flex;
  align-items: center;
  gap: 10px;
  flex-wrap: wrap;
  padding: 12px 16px;
  border-bottom: 1px solid var(--color-border);
  cursor: pointer;
  user-select: none;
  transition: background-color 0.12s ease;
}

.node-group-head:hover {
  background: var(--color-surface-muted);
}

.node-group-head.collapsed {
  border-bottom: 0;
}

.collapse-chevron {
  color: var(--color-text-secondary);
  transition: transform 0.15s ease;
}

.collapse-chevron.collapsed {
  transform: rotate(-90deg);
}

.group-server-name {
  font-size: 13.5px;
  font-weight: 630;
  color: var(--color-text);
}

.group-server-name:hover {
  color: var(--color-accent);
}

.group-right {
  margin-left: auto;
  display: inline-flex;
  align-items: center;
  gap: 14px;
  font-size: 12px;
}

.node-name-col {
  display: flex;
  flex-direction: column;
  gap: 2px;
}

.chain-meta {
  display: inline-flex;
  align-items: center;
  gap: 4px;
  font-size: 11.5px;
  color: var(--color-badge-purple);
}

.sni-tags-cell {
  display: flex;
  align-items: center;
  gap: 5px;
  flex-wrap: wrap;
}

.sni-text {
  font-size: 12px;
  color: var(--color-text-secondary);
}

.flat-server-link {
  display: inline-flex;
  align-items: center;
  gap: 7px;
  font-weight: 540;
}

.row-actions {
  display: inline-flex;
  align-items: center;
  justify-content: flex-end;
  gap: 3px;
}

.icon-btn {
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

.icon-btn:hover {
  background: var(--color-sunken);
  color: var(--color-text);
}

.icon-btn.danger:hover {
  background: var(--color-danger-soft);
  color: var(--color-danger);
}

@media (max-width: 700px) {
  .group-right {
    width: 100%;
    margin-left: 0;
    justify-content: space-between;
  }
}

.floating-batch {
  position: fixed;
  bottom: 24px;
  left: 50%;
  transform: translateX(-50%);
  z-index: 60;
  display: flex;
  align-items: center;
  gap: 8px;
  padding: 8px 10px 8px 16px;
  border-radius: 12px;
  background: var(--color-primary);
  color: var(--color-on-primary);
  font-size: 13px;
  box-shadow: var(--shadow-dialog);
}

.batch-sep {
  opacity: 0.35;
  margin: 0 2px;
}

.batch-btn {
  height: 28px;
  padding: 0 10px;
  border: 1px solid color-mix(in srgb, var(--color-on-primary) 24%, transparent);
  border-radius: 6px;
  background: transparent;
  color: var(--color-on-primary);
  font-size: 12px;
  font-weight: 550;
  cursor: pointer;
}

.batch-btn:hover:not(:disabled) {
  background: color-mix(in srgb, var(--color-on-primary) 12%, transparent);
}

.batch-btn:disabled {
  opacity: 0.5;
  cursor: not-allowed;
}

.batch-btn.danger {
  border-color: color-mix(in srgb, var(--color-danger) 55%, transparent);
  color: var(--color-danger);
}

.batch-btn.danger:hover:not(:disabled) {
  background: color-mix(in srgb, var(--color-danger) 18%, transparent);
}

.batch-close {
  display: inline-grid;
  width: 28px;
  height: 28px;
  place-items: center;
  border: 0;
  border-radius: 6px;
  background: transparent;
  color: var(--color-on-primary);
  opacity: 0.75;
  cursor: pointer;
}

.batch-close:hover {
  opacity: 1;
  background: color-mix(in srgb, var(--color-on-primary) 12%, transparent);
}

.batch-modal-body {
  display: flex;
  flex-direction: column;
  gap: 12px;
}

.preset-row {
  display: flex;
  flex-wrap: wrap;
  gap: 6px;
}
</style>
