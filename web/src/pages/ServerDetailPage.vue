<script setup lang="ts">
import { computed, onMounted, ref, watch } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import {
  CalendarClock,
  Copy,
  Globe2,
  KeyRound,
  LayoutDashboard,
  Link2,
  Pencil,
  Plus,
  Power,
  QrCode,
  Radar,
  RefreshCw,
  Trash2,
  TriangleAlert,
  Users,
  Waypoints,
} from 'lucide-vue-next'
import { deleteNode, updateNode } from '@/api/nodes'
import { deleteServer, generateAgentKey, getAgentKey, getServer, getServerTraffic, updateServer } from '@/api/servers'
import { getServerVisits } from '@/api/visits'
import { errorMessage } from '@/api/http'
import type { NodeBrief, NodeStatus, ServerDetail, ServerStatus, TrafficQueryParams, Visit } from '@/api/types'
import ConfirmDialog from '@/components/ConfirmDialog.vue'
import CopyText from '@/components/CopyText.vue'
import DataTable, { type Column } from '@/components/DataTable.vue'
import ErrorBanner from '@/components/ErrorBanner.vue'
import NodeFormDialog from '@/components/NodeFormDialog.vue'
import NodeShareDialog from '@/components/NodeShareDialog.vue'
import NodeUserAuthDialog from '@/components/NodeUserAuthDialog.vue'
import ProgressBar from '@/components/ProgressBar.vue'
import ServerBillingDialog from '@/components/ServerBillingDialog.vue'
import ServerDetectionsPanel from '@/components/ServerDetectionsPanel.vue'
import ServerFormDialog from '@/components/ServerFormDialog.vue'
import ServerPublicIPRefreshButton from '@/components/ServerPublicIPRefreshButton.vue'
import StatusBadge from '@/components/StatusBadge.vue'
import TablePaginator from '@/components/TablePaginator.vue'
import TrafficTrendCard from '@/components/TrafficTrendCard.vue'
import LoadingSpinner from '@/components/ui/LoadingSpinner.vue'
import ResourceHeader from '@/components/ui/ResourceHeader.vue'
import SegmentedControl from '@/components/ui/SegmentedControl.vue'
import ToggleSwitch from '@/components/ui/ToggleSwitch.vue'
import { useToastStore } from '@/stores/toast'
import { protocolClass, protocolShortLabel, regionCode } from '@/utils/avatar'
import { useCopyFeedback } from '@/utils/clipboard'
import {
  formatBytes,
  formatDate,
  formatDateTime,
  formatDuration,
  formatPercent,
  formatRelative,
} from '@/utils/format'
import { binaryInstallCommand, dockerInstallCommand } from '@/utils/installCommands'
import { serverStatusInfo, agentPanelVersionMismatch, VERSION_MISMATCH_HINT } from '@/utils/labels'

type ServerTab = 'overview' | 'nodes' | 'agent' | 'detect' | 'activity'
type InstallTab = 'binary' | 'docker'

const route = useRoute()
const router = useRouter()
const toast = useToastStore()

const server = ref<ServerDetail | null>(null)
const loading = ref(false)
const error = ref('')

const activeTab = ref<ServerTab>('overview')

const showEdit = ref(false)
const showBilling = ref(false)
const showDeleteConfirm = ref(false)
const deleting = ref(false)
const statusUpdating = ref(false)

const agentKey = ref('')
const agentKeyLoading = ref(false)
const agentKeyError = ref('')
const generatingAgentKey = ref(false)
const showResetKeyConfirm = ref(false)
const resettingAgentKey = ref(false)

const installTab = ref<InstallTab>('docker')
const installTabItems: Array<{ value: InstallTab; label: string }> = [
  { value: 'docker', label: 'Docker 安装' },
  { value: 'binary', label: '二进制安装' },
]

const { copied: commandCopied, copy: copyCmd } = useCopyFeedback()
const { copied: keyCopied, copy: copyKeyFn } = useCopyFeedback()

const showNodeDialog = ref(false)
const editNode = ref<NodeBrief | null>(null)
const shareNode = ref<NodeBrief | null>(null)
const authNode = ref<NodeBrief | null>(null)
const deleteNodeTarget = ref<NodeBrief | null>(null)
const deletingNode = ref(false)
const nodeStatusUpdatingId = ref<number | null>(null)

const visits = ref<Visit[]>([])
const visitTotal = ref(0)
const visitPage = ref(1)
const visitPageSize = ref(20)
const visitsLoading = ref(false)
const visitsError = ref('')
let visitsLoaded = false

const panelOrigin = window.location.origin
const installNotes: Record<InstallTab, string> = {
  binary: 'install 脚本随 release tarball 分发，脚本地址可按实际发布渠道替换。',
  docker: '使用 host 网络模式，节点端口直接生效无需映射；--cap-add NET_RAW 供镜像内置的 mtr 回程探测使用；镜像从 ghcr.io 拉取。',
}

const serverId = computed(() => {
  const raw = route.params.id
  const id = typeof raw === 'string' ? Number(raw) : NaN
  return Number.isInteger(id) && id > 0 ? id : null
})

const tabs = computed(() => [
  { key: 'overview' as ServerTab, label: '概览', icon: LayoutDashboard, count: null },
  { key: 'nodes' as ServerTab, label: '节点', icon: Waypoints, count: server.value?.nodes.length ?? 0 },
  { key: 'agent' as ServerTab, label: 'Agent', icon: KeyRound, count: null },
  { key: 'detect' as ServerTab, label: '线路检测', icon: Radar, count: null },
  { key: 'activity' as ServerTab, label: '访问活动', icon: Globe2, count: null },
])

const activeInstallCommand = computed(() =>
  installTab.value === 'docker'
    ? dockerInstallCommand(panelOrigin, server.value?.id ?? 0, agentKey.value)
    : binaryInstallCommand(panelOrigin, server.value?.id ?? 0, agentKey.value),
)

const agentVersionMismatch = computed(() =>
  agentPanelVersionMismatch(server.value?.agent_version, server.value?.panel_version),
)

const nodeColumns: Column[] = [
  { key: 'name', label: '节点名称' },
  { key: 'protocol', label: '协议', width: '100px' },
  { key: 'port', label: '端口', width: '80px' },
  { key: 'rate', label: '倍率', width: '70px' },
  { key: 'tags', label: '标签' },
  { key: 'status', label: '启用', width: '70px' },
  { key: 'actions', label: '', align: 'right', width: '190px' },
]

const visitColumns: Column[] = [
  { key: 'created_at', label: '时间', width: '165px' },
  { key: 'username', label: '用户', width: '130px' },
  { key: 'target', label: '目标' },
  { key: 'network', label: '网络', width: '70px' },
  { key: 'traffic', label: '流量', width: '100px' },
  { key: 'node_name', label: '节点', width: '140px' },
  { key: 'client_ip', label: '来源 IP', width: '145px' },
]

const billingCycleMap: Record<string, string> = {
  monthly: '月付',
  quarterly: '季付',
  semiannual: '半年付',
  yearly: '年付',
  one_time: '一次性',
}

function priceLabel(s: ServerDetail): string {
  if (s.price_cents === 0) return '未设置'
  try {
    return new Intl.NumberFormat('en-US', {
      style: 'currency',
      currency: s.price_currency,
    }).format(s.price_cents / 100)
  } catch {
    return `${s.price_currency} ${(s.price_cents / 100).toFixed(2)}`
  }
}

function daysUntilExpiry(iso: string | null): number | null {
  if (!iso) return null
  const ms = new Date(iso).getTime()
  if (Number.isNaN(ms)) return null
  return Math.ceil((ms - Date.now()) / 86_400_000)
}

function trafficPercent(s: ServerDetail): number {
  if (s.traffic_limit_bytes <= 0) return 0
  return Math.min(100, (s.monthly_used_bytes / s.traffic_limit_bytes) * 100)
}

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

function chainLabel(row: NodeBrief): string {
  if (row.chain_node) return `${row.chain_node.server_name} · ${row.chain_node.name}`
  if (row.chain_custom_node_name) return `自定义 · ${row.chain_custom_node_name}`
  return ''
}

function selectTab(tab: ServerTab) {
  activeTab.value = tab
  void router.replace({ query: tab === 'overview' ? {} : { tab } })
  if (tab === 'activity' && !visitsLoaded) {
    void loadVisits()
  }
}

function syncTabFromQuery() {
  const raw = route.query.tab
  if (raw === 'nodes' || raw === 'agent' || raw === 'detect' || raw === 'activity') {
    activeTab.value = raw
  } else {
    activeTab.value = 'overview'
  }
}

let loadSeq = 0

async function load() {
  const id = serverId.value
  if (id === null) {
    error.value = '无效的服务器 ID'
    return
  }
  const seq = ++loadSeq
  loading.value = true
  error.value = ''
  try {
    const detail = await getServer(id)
    if (seq !== loadSeq || id !== serverId.value) return
    server.value = detail
  } catch (err) {
    if (seq !== loadSeq || id !== serverId.value) return
    error.value = errorMessage(err)
    if ((err as { status?: number }).status === 404) {
      void router.replace('/servers')
    }
  } finally {
    if (seq === loadSeq) loading.value = false
  }
}

async function loadAgentKey() {
  const id = serverId.value
  if (id === null) return
  const seq = ++loadSeq
  agentKeyLoading.value = true
  agentKeyError.value = ''
  try {
    const key = (await getAgentKey(id)).agent_key
    if (seq !== loadSeq || id !== serverId.value) return
    agentKey.value = key
  } catch (err) {
    if (seq !== loadSeq || id !== serverId.value) return
    agentKey.value = ''
    if ((err as { status?: number }).status !== 409) {
      agentKeyError.value = errorMessage(err)
    }
  } finally {
    if (seq === loadSeq) agentKeyLoading.value = false
  }
}

let visitsSeq = 0

async function loadVisits() {
  const id = serverId.value
  if (id === null) return
  const seq = ++visitsSeq
  visitsLoading.value = true
  visitsError.value = ''
  try {
    const result = await getServerVisits(id, { page: visitPage.value, pageSize: visitPageSize.value })
    if (seq !== visitsSeq || id !== serverId.value) return
    visits.value = result.items
    visitTotal.value = result.total
    visitsLoaded = true
  } catch (err) {
    if (seq !== visitsSeq || id !== serverId.value) return
    visitsError.value = errorMessage(err)
  } finally {
    if (seq === visitsSeq) visitsLoading.value = false
  }
}

function onVisitPageChange(nextPage: number, nextSize: number) {
  visitPage.value = nextPage
  visitPageSize.value = nextSize
  void loadVisits()
}

function loadServerTraffic(params: TrafficQueryParams) {
  const id = server.value?.id ?? serverId.value
  if (id === null) return Promise.reject(new Error('无效的服务器 ID'))
  return getServerTraffic(id, params)
}

async function toggleStatus() {
  const current = server.value
  if (!current) return
  const next: ServerStatus = current.status === 'disabled' ? 'active' : 'disabled'
  statusUpdating.value = true
  error.value = ''
  try {
    await updateServer(current.id, { status: next })
    toast.show(next === 'active' ? '服务器已启用' : '服务器已禁用')
    await load()
  } catch (err) {
    error.value = errorMessage(err)
  } finally {
    statusUpdating.value = false
  }
}

async function toggleNodeStatus(node: NodeBrief) {
  const next: NodeStatus = node.status === 'active' ? 'disabled' : 'active'
  nodeStatusUpdatingId.value = node.id
  error.value = ''
  try {
    await updateNode(node.id, { status: next })
    toast.show(`${node.name} 已${next === 'active' ? '启用' : '停用'}`)
    await load()
  } catch (err) {
    error.value = errorMessage(err)
  } finally {
    nodeStatusUpdatingId.value = null
  }
}

async function generateAgentKeyNow() {
  const current = server.value
  if (!current) return
  generatingAgentKey.value = true
  agentKeyError.value = ''
  try {
    agentKey.value = (await generateAgentKey(current.id)).agent_key
    toast.show('已生成新的 Agent Key', 'success')
  } catch (err) {
    agentKeyError.value = errorMessage(err)
  } finally {
    generatingAgentKey.value = false
  }
}

async function confirmResetAgentKey() {
  const current = server.value
  if (!current) return
  resettingAgentKey.value = true
  agentKeyError.value = ''
  try {
    agentKey.value = (await generateAgentKey(current.id)).agent_key
    showResetKeyConfirm.value = false
    toast.show('Agent Key 已重置，请同步更新节点配置')
  } catch (err) {
    agentKeyError.value = errorMessage(err)
  } finally {
    resettingAgentKey.value = false
  }
}

async function copyInstallCommand() {
  await copyCmd(activeInstallCommand.value)
  toast.show('安装命令已复制')
}

async function copyAgentKey() {
  await copyKeyFn(agentKey.value)
  toast.show('Agent Key 已复制')
}

async function confirmDeleteServer() {
  const current = server.value
  if (!current) return
  deleting.value = true
  error.value = ''
  try {
    await deleteServer(current.id)
    toast.show('服务器已删除')
    await router.replace('/servers')
  } catch (err) {
    error.value = errorMessage(err)
  } finally {
    deleting.value = false
  }
}

async function confirmDeleteNode() {
  const target = deleteNodeTarget.value
  if (!target) return
  deletingNode.value = true
  error.value = ''
  try {
    await deleteNode(target.id)
    deleteNodeTarget.value = null
    toast.show('节点已删除')
    await load()
  } catch (err) {
    error.value = errorMessage(err)
  } finally {
    deletingNode.value = false
  }
}

watch(serverId, () => {
  agentKey.value = ''
  visitsLoaded = false
  visitPage.value = 1
  syncTabFromQuery()
  void load().then(() => {
    void loadAgentKey()
  })
  if (activeTab.value === 'activity') void loadVisits()
})

// In-page ⌘K jumps and browser back/forward change only the query; keep the
// active tab in sync instead of showing a stale tab after the URL moved.
watch(
  () => route.query,
  () => {
    if (serverId.value === null) return
    const before = activeTab.value
    syncTabFromQuery()
    if (activeTab.value !== before && activeTab.value === 'activity' && !visitsLoaded) {
      void loadVisits()
    }
  },
)

onMounted(() => {
  syncTabFromQuery()
  void load().then(() => {
    void loadAgentKey()
  })
  if (activeTab.value === 'activity') void loadVisits()
})
</script>

<template>
  <section class="page">
    <ResourceHeader
      :title="server ? server.name : '服务器详情'"
      back-to="/servers"
      back-label="返回服务器列表"
      :monogram="server ? regionCode(server.region, server.name) : 'SV'"
    >
      <template #status>
        <StatusBadge
          v-if="server"
          v-bind="serverStatusInfo(server.status)"
        />
      </template>
      <template #meta>
        <span
          v-if="server?.region"
          class="resource-meta-item"
        >{{ server.region }}</span>
        <span
          v-if="server && (server.ip || server.observed_ip)"
          class="resource-meta-item mono"
        >{{ server.ip || server.observed_ip }}</span>
        <span
          v-if="server?.agent"
          class="resource-meta-item mono"
        >Agent v{{ server.agent.version || '—' }}</span>
        <span
          v-if="server"
          class="resource-meta-item mono"
        >r{{ server.revision }}</span>
        <span
          v-if="server"
          class="resource-meta-item"
        >心跳 {{ formatRelative(server.last_seen_at) }}</span>
      </template>
      <template #actions>
        <template v-if="server">
          <button
            type="button"
            class="btn secondary"
            @click="selectTab('detect')"
          >
            <Radar :size="14" />
            线路检测
          </button>
          <button
            type="button"
            class="btn secondary"
            @click="showEdit = true"
          >
            <Pencil :size="14" />
            编辑
          </button>
          <button
            type="button"
            class="btn secondary"
            :class="{ danger: server.status !== 'disabled' }"
            :disabled="statusUpdating"
            @click="toggleStatus"
          >
            <Power :size="14" />
            {{ server.status === 'disabled' ? '启用' : '禁用' }}
          </button>
          <button
            type="button"
            class="btn ghost danger"
            aria-label="删除服务器"
            title="删除服务器"
            @click="showDeleteConfirm = true"
          >
            <Trash2 :size="15" />
          </button>
        </template>
      </template>
    </ResourceHeader>

    <ErrorBanner
      :message="error"
      @dismiss="error = ''"
    />

    <div
      v-if="loading && !server"
      class="loading-block"
    >
      <LoadingSpinner size="lg" />
    </div>

    <template v-else-if="server">
      <!-- Agent-reported config apply failure (heartbeat field, empty = healthy). -->
      <div
        v-if="server.last_apply_error"
        class="apply-error-banner"
        role="alert"
      >
        <TriangleAlert
          :size="16"
          class="apply-error-icon"
        />
        <div class="apply-error-body">
          <strong>配置应用失败</strong>
          <span class="apply-error-text mono">{{ server.last_apply_error }}</span>
        </div>
      </div>

      <nav
        class="signal-tabs"
        aria-label="服务器详情标签"
      >
        <button
          v-for="tab in tabs"
          :key="tab.key"
          type="button"
          class="signal-tab"
          :class="{ active: activeTab === tab.key }"
          @click="selectTab(tab.key)"
        >
          <component
            :is="tab.icon"
            :size="14"
            aria-hidden="true"
          />
          <span>{{ tab.label }}</span>
          <span
            v-if="tab.count !== null"
            class="tab-count"
          >{{ tab.count }}</span>
        </button>
      </nav>

      <!-- Tab: Overview -->
      <div
        v-if="activeTab === 'overview'"
        class="overview-grid"
      >
        <div class="overview-col">
          <section class="card">
            <div class="card-head section-hd">
              <div class="title-inline">
                <h2 class="card-title">
                  资源
                </h2>
                <span class="card-sub">Agent 心跳上报 · r{{ server.revision }}</span>
              </div>
              <span class="online-stat">在线用户 <strong class="num">{{ server.online_users }}</strong></span>
            </div>

            <div class="res-grid">
              <div class="res-box">
                <span class="res-label">CPU</span>
                <strong class="res-val num">{{ server.status === 'offline' ? '—' : formatPercent(server.cpu_percent) }}</strong>
                <ProgressBar
                  :percent="server.status === 'offline' ? 0 : server.cpu_percent"
                  compact
                />
              </div>
              <div class="res-box">
                <span class="res-label">内存</span>
                <strong class="res-val num">{{ server.status === 'offline' ? '—' : formatPercent(server.memory_percent) }}</strong>
                <ProgressBar
                  :percent="server.status === 'offline' ? 0 : server.memory_percent"
                  compact
                />
              </div>
              <div class="res-box">
                <span class="res-label">磁盘</span>
                <strong class="res-val num">{{ formatPercent(server.disk_percent) }}</strong>
                <ProgressBar
                  :percent="server.disk_percent"
                  compact
                />
              </div>
              <div class="res-box">
                <span class="res-label">运行时间</span>
                <strong class="res-val res-val-text">{{ server.uptime_seconds ? formatDuration(server.uptime_seconds) : '—' }}</strong>
                <span class="res-foot mono">{{ server.agent ? `Agent v${server.agent.version || '—'}` : 'Agent 未连接' }}</span>
              </div>
            </div>
          </section>

          <TrafficTrendCard
            :key="server.id"
            title="流量趋势"
            subtitle="该服务器节点合计"
            :load="loadServerTraffic"
          />
        </div>

        <div class="overview-col">
          <section class="card">
            <div class="card-head section-hd">
              <h2 class="card-title">
                账单与流量
              </h2>
              <button
                type="button"
                class="btn ghost small"
                @click="showBilling = true"
              >
                <CalendarClock :size="13" />
                编辑
              </button>
            </div>

            <div class="bw-block">
              <div class="bw-row">
                <span>本月已用 · {{ server.traffic_accounting === 'max' ? '取最大计费' : '双向计费' }}</span>
                <strong class="num">{{ server.traffic_limit_bytes > 0 ? `${Math.round(trafficPercent(server))}%` : '不限额' }}</strong>
              </div>
              <ProgressBar :percent="trafficPercent(server)" />
              <div class="bw-row bw-nums mono">
                <span>
                  {{ formatBytes(server.monthly_used_bytes) }}
                  <span
                    v-if="server.monthly_used_bytes > 0"
                    class="bw-ud"
                  >(↑{{ formatBytes(server.monthly_upload_bytes) }} / ↓{{ formatBytes(server.monthly_download_bytes) }})</span>
                </span>
                <span>{{ server.traffic_limit_bytes > 0 ? formatBytes(server.traffic_limit_bytes) : '不限' }}</span>
              </div>
            </div>

            <dl class="kv-compact">
              <dt>价格</dt>
              <dd class="num">
                <span :class="{ 'text-faint': server.price_cents <= 0 }">{{ priceLabel(server) }}</span>
                <span
                  v-if="server.price_cents > 0"
                  class="kv-suffix"
                >/ {{ billingCycleMap[server.billing_cycle] || server.billing_cycle }}</span>
              </dd>
              <dt>到期</dt>
              <dd class="mono">
                <span :class="{ 'text-faint': !server.expires_at }">{{ server.expires_at ? formatDate(server.expires_at) : '未设置' }}</span>
                <span
                  v-if="daysUntilExpiry(server.expires_at) !== null"
                  class="exp-pill"
                  :class="{
                    danger: (daysUntilExpiry(server.expires_at) ?? 0) <= 0,
                    warn: (daysUntilExpiry(server.expires_at) ?? 99) > 0 && (daysUntilExpiry(server.expires_at) ?? 99) <= 10,
                  }"
                >
                  {{ (daysUntilExpiry(server.expires_at) ?? 0) <= 0 ? '已到期' : `${daysUntilExpiry(server.expires_at)} 天` }}
                </span>
              </dd>
              <dt>流量重置</dt>
              <dd>每月 {{ server.traffic_reset_day || 1 }} 日</dd>
              <dt>离线通知</dt>
              <dd>
                <StatusBadge
                  variant="tag"
                  :label="server.offline_notify ? '开启' : '关闭'"
                  :tone="server.offline_notify ? 'success' : 'muted'"
                />
              </dd>
              <dt>公开可见</dt>
              <dd>
                <StatusBadge
                  variant="tag"
                  :label="server.public_visible ? '公开' : '隐藏'"
                  :tone="server.public_visible ? 'primary' : 'muted'"
                />
              </dd>
            </dl>
          </section>

          <section class="card">
            <div class="card-head section-hd">
              <h2 class="card-title">
                网络与标识
              </h2>
              <div class="card-head-actions">
                <span
                  v-if="server.region"
                  class="flag-badge"
                >{{ regionCode(server.region, server.name) }}</span>
                <!-- Keyed per server so a switch remounts it and cancels the
                  wait; the old server stays displayed until the new detail
                  loads, hence the id guard. -->
                <ServerPublicIPRefreshButton
                  v-if="server.id === serverId"
                  :key="server.id"
                  :server-id="server.id"
                  :synced-at="server.public_ip_refreshed_at"
                  @updated="server = $event"
                />
              </div>
            </div>

            <dl class="kv-compact">
              <dt>IPv4</dt>
              <dd>
                <CopyText
                  v-if="server.ip"
                  class="mono"
                  :text="server.ip"
                />
                <span
                  v-else
                  class="text-faint"
                >—</span>
              </dd>
              <dt>IPv6</dt>
              <dd>
                <CopyText
                  v-if="server.ipv6"
                  class="mono"
                  :text="server.ipv6"
                />
                <span
                  v-else
                  class="text-faint"
                >—</span>
              </dd>
              <dt>观测 IPv4</dt>
              <dd>
                <CopyText
                  v-if="server.observed_ip"
                  class="mono text-secondary"
                  :text="server.observed_ip"
                />
                <span
                  v-else
                  class="text-faint"
                >—</span>
              </dd>
              <template v-if="server.observed_ipv6">
                <dt>观测 IPv6</dt>
                <dd>
                  <CopyText
                    class="mono text-secondary"
                    :text="server.observed_ipv6"
                  />
                </dd>
              </template>
              <dt>地区</dt>
              <dd :class="{ 'text-faint': !server.region }">
                {{ server.region || '—' }}
              </dd>
              <dt>创建时间</dt>
              <dd class="mono text-secondary">
                {{ formatDateTime(server.created_at) }}
              </dd>
            </dl>

            <div
              v-if="server.notes"
              class="notes-box"
            >
              <span class="notes-label">备注</span>
              <p class="notes-text">
                {{ server.notes }}
              </p>
            </div>
          </section>
        </div>
      </div>

      <!-- Tab: Nodes -->
      <div v-else-if="activeTab === 'nodes'">
        <div class="table-toolbar">
          <span class="text-secondary">该服务器承载的 sing-box inbound；修改后配置版本自动 +1，Agent 下次轮询生效。</span>
          <div class="toolbar-spacer" />
          <button
            type="button"
            class="btn"
            @click="showNodeDialog = true"
          >
            <Plus :size="14" />
            添加节点
          </button>
        </div>

        <DataTable
          :columns="nodeColumns"
          :rows="server.nodes"
          :row-key="(row) => row.id"
          :loading="loading"
          aria-label="服务器节点列表"
        >
          <template #cell-name="{ row }">
            <div class="node-name-col">
              <strong>{{ row.name }}</strong>
              <span
                v-if="chainLabel(row)"
                class="chain-meta"
              >
                <Link2 :size="12" />
                链式 → {{ chainLabel(row) }}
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
          <template #cell-tags="{ row }">
            <div
              v-if="row.tags.length > 0"
              class="tag-list"
            >
              <span
                v-for="tag in row.tags"
                :key="tag"
                class="chip"
              >{{ tag }}</span>
            </div>
            <span
              v-else
              class="text-faint"
            >—</span>
          </template>
          <template #cell-status="{ row }">
            <ToggleSwitch
              :model-value="row.status === 'active'"
              :disabled="nodeStatusUpdatingId === row.id"
              :label="`${row.status === 'active' ? '停用' : '启用'}节点 ${row.name}`"
              @update:model-value="toggleNodeStatus(row)"
            />
          </template>
          <template #cell-actions="{ row }">
            <div class="row-actions">
              <button
                type="button"
                class="btn ghost small"
                @click="shareNode = row"
              >
                <QrCode :size="13" />
                分享
              </button>
              <button
                type="button"
                class="btn ghost small"
                @click="authNode = row"
              >
                <Users :size="13" />
                授权
              </button>
              <button
                type="button"
                class="icon-btn"
                title="编辑"
                aria-label="编辑节点"
                @click="editNode = row"
              >
                <Pencil :size="14" />
              </button>
              <button
                type="button"
                class="icon-btn danger"
                title="删除"
                aria-label="删除节点"
                @click="deleteNodeTarget = row"
              >
                <Trash2 :size="14" />
              </button>
            </div>
          </template>
          <template #empty>
            该服务器还没有节点，点击右上角添加
          </template>
        </DataTable>
      </div>

      <!-- Tab: Agent -->
      <div
        v-else-if="activeTab === 'agent'"
        class="agent-grid"
      >
        <section class="card">
          <div class="card-head section-hd">
            <h2 class="card-title">
              Agent 状态
            </h2>
            <StatusBadge v-bind="serverStatusInfo(server.status)" />
          </div>
          <dl
            v-if="server.agent"
            class="kv-compact"
          >
            <dt>Agent ID</dt>
            <dd class="mono">
              #{{ server.agent.id }}
            </dd>
            <dt>版本</dt>
            <dd class="mono">
              <span class="ver-inline">
                v{{ server.agent.version || '—' }}
                <span
                  v-if="agentVersionMismatch"
                  class="ver-warn-wrap"
                  :title="VERSION_MISMATCH_HINT"
                >
                  <StatusBadge
                    variant="tag"
                    tone="warning"
                    label="版本不一致"
                  />
                </span>
              </span>
            </dd>
            <dt>最后心跳</dt>
            <dd>
              <span>{{ server.agent.last_seen_at ? formatRelative(server.agent.last_seen_at) : '从未' }}</span>
              <small
                v-if="server.agent.last_seen_at"
                class="text-secondary mono"
              >
                ({{ formatDateTime(server.agent.last_seen_at) }})
              </small>
            </dd>
            <dt>配置版本</dt>
            <dd class="mono">
              r{{ server.revision }}
            </dd>
            <dt>连接时间</dt>
            <dd class="mono text-secondary">
              {{ formatDateTime(server.agent.connected_at) }}
            </dd>
          </dl>
          <div
            v-else
            class="agent-empty-note"
          >
            该服务器尚未有 Agent 接入。请生成 Agent Key 后在目标 VPS 上运行右侧的安装命令。
          </div>
        </section>

        <section class="card">
          <div class="card-head section-hd">
            <h2 class="card-title">
              安装与凭证
            </h2>
            <SegmentedControl
              v-model="installTab"
              :items="installTabItems"
              aria-label="安装方式"
            />
          </div>

          <ErrorBanner
            v-if="agentKeyError"
            :message="agentKeyError"
            @dismiss="agentKeyError = ''"
          />

          <div class="key-banner">
            <KeyRound
              :size="16"
              class="key-ic"
            />
            <div class="key-copy">
              <strong>Agent Key</strong>
              <span
                v-if="agentKey"
                class="mono key-val"
              >{{ agentKey }}</span>
              <span v-else-if="agentKeyLoading">正在读取 Agent Key…</span>
              <span v-else>尚未生成；重置会使旧 Key 立即失效</span>
            </div>
            <div class="key-acts">
              <button
                v-if="agentKey"
                type="button"
                class="btn secondary small"
                @click="copyAgentKey"
              >
                <Copy :size="13" />
                {{ keyCopied ? '已复制' : '复制' }}
              </button>
              <button
                v-if="agentKey"
                type="button"
                class="btn secondary small"
                :disabled="generatingAgentKey"
                @click="showResetKeyConfirm = true"
              >
                <RefreshCw :size="13" />
                重置
              </button>
              <button
                v-else
                type="button"
                class="btn small"
                :disabled="generatingAgentKey"
                @click="generateAgentKeyNow"
              >
                {{ generatingAgentKey ? '生成中…' : '生成 Key' }}
              </button>
            </div>
          </div>

          <div class="code-box">
            <button
              type="button"
              class="btn secondary small code-copy-btn"
              @click="copyInstallCommand"
            >
              <Copy :size="12" />
              {{ commandCopied ? '已复制' : '复制命令' }}
            </button>
            <pre class="mono">{{ activeInstallCommand }}</pre>
          </div>
          <p class="form-help install-note">
            {{ installNotes[installTab] }}
          </p>
        </section>
      </div>

      <!-- Tab: Detect -->
      <div v-else-if="activeTab === 'detect'">
        <ServerDetectionsPanel :server-id="server.id" />
      </div>

      <!-- Tab: Activity -->
      <div v-else-if="activeTab === 'activity'">
        <ErrorBanner
          :message="visitsError"
          @dismiss="visitsError = ''"
        />
        <DataTable
          :columns="visitColumns"
          :rows="visits"
          :row-key="(row) => row.id"
          :loading="visitsLoading"
          aria-label="服务器访问记录"
        >
          <template #cell-created_at="{ row }">
            <span class="mono text-secondary">{{ formatDateTime(row.created_at) }}</span>
          </template>
          <template #cell-username="{ row }">
            <RouterLink
              :to="`/users/${row.user_id}`"
              class="user-link"
            >
              {{ row.username }}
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
            <span class="mono text-secondary">{{ visitTraffic(row) }}</span>
          </template>
          <template #cell-node_name="{ row }">
            <span class="text-secondary">{{ row.node_name || '—' }}</span>
          </template>
          <template #cell-client_ip="{ row }">
            <span class="mono text-secondary">{{ row.client_ip || '—' }}</span>
          </template>
          <template #empty>
            该服务器暂无访问记录
          </template>
        </DataTable>
        <TablePaginator
          :page="visitPage"
          :page-size="visitPageSize"
          :total="visitTotal"
          @change="onVisitPageChange"
        />
      </div>
    </template>

    <!-- Dialogs -->
    <ServerFormDialog
      :open="showEdit"
      :server="server"
      @close="showEdit = false"
      @saved="load"
    />
    <ServerBillingDialog
      :open="showBilling"
      :server="server"
      @close="showBilling = false"
      @saved="load"
    />
    <NodeFormDialog
      :open="showNodeDialog"
      :server-id="server?.id"
      @close="showNodeDialog = false"
      @saved="load"
    />
    <NodeFormDialog
      :open="editNode !== null"
      :node="editNode"
      @close="editNode = null"
      @saved="load"
    />
    <NodeShareDialog
      :open="shareNode !== null"
      :node="shareNode"
      @close="shareNode = null"
    />
    <NodeUserAuthDialog
      :open="authNode !== null"
      :node="authNode"
      @close="authNode = null"
      @saved="load"
    />
    <ConfirmDialog
      :open="showDeleteConfirm"
      title="删除服务器"
      :message="`确定删除服务器「${server?.name ?? ''}」吗？\n将同时删除其 Agent、节点、节点授权和当前连接。`"
      danger
      confirm-text="删除"
      :loading="deleting"
      @cancel="showDeleteConfirm = false"
      @confirm="confirmDeleteServer"
    />
    <ConfirmDialog
      :open="deleteNodeTarget !== null"
      title="删除节点"
      :message="`确定删除节点「${deleteNodeTarget?.name ?? ''}」吗？\n将同时移除用户授权并更新配置版本。`"
      danger
      confirm-text="删除"
      :loading="deletingNode"
      @cancel="deleteNodeTarget = null"
      @confirm="confirmDeleteNode"
    />
    <ConfirmDialog
      :open="showResetKeyConfirm"
      title="重置 Agent Key"
      message="重置后旧 Agent Key 将立即失效，正在运行的 Agent 需要更新 Key 后才能重新连接。"
      danger
      confirm-text="重置"
      :loading="resettingAgentKey"
      @cancel="showResetKeyConfirm = false"
      @confirm="confirmResetAgentKey"
    />
  </section>
</template>

<style scoped>
.loading-block {
  display: flex;
  justify-content: center;
  padding: 64px 0;
}

.section-hd {
  margin-bottom: 14px;
}

/* Agent-reported config apply failure (last_apply_error, shown while non-empty). */
.apply-error-banner {
  display: flex;
  align-items: flex-start;
  gap: 10px;
  margin-bottom: 16px;
  padding: 11px 14px;
  border: 1px solid var(--color-warning-border);
  border-radius: var(--radius-md);
  background: var(--color-warning-soft);
  color: var(--color-warning);
}

.apply-error-icon {
  flex: none;
  margin-top: 1px;
}

.apply-error-body {
  display: flex;
  flex-direction: column;
  gap: 2px;
  min-width: 0;
}

.apply-error-body strong {
  font-size: 12.5px;
}

.apply-error-text {
  color: var(--color-text);
  font-size: 12.5px;
  line-height: 1.55;
  overflow-wrap: anywhere;
  white-space: pre-wrap;
}

.title-inline {
  display: flex;
  align-items: baseline;
  gap: 10px;
  min-width: 0;
  flex-wrap: wrap;
}

.online-stat {
  font-size: 12px;
  color: var(--color-text-secondary);
  white-space: nowrap;
}

.online-stat strong {
  color: var(--color-text);
  font-weight: 600;
}

.overview-grid {
  display: grid;
  grid-template-columns: minmax(0, 2fr) minmax(300px, 1fr);
  gap: 16px;
  align-items: start;
}

.overview-col {
  display: flex;
  flex-direction: column;
  gap: 16px;
  min-width: 0;
}

.overview-col > .card + .card {
  margin-top: 0;
}

.res-grid {
  display: grid;
  grid-template-columns: repeat(4, minmax(0, 1fr));
  gap: 18px;
}

.res-box {
  display: flex;
  flex-direction: column;
  gap: 6px;
  min-width: 0;
}

.res-label {
  font-size: 12px;
  color: var(--color-text-secondary);
}

.res-val {
  font-size: 22px;
  font-weight: 600;
  letter-spacing: -0.03em;
  line-height: 1.15;
  margin-bottom: 2px;
}

.res-val-text {
  font-family: var(--font-family);
  font-variant-numeric: tabular-nums;
  font-size: 20px;
  letter-spacing: -0.02em;
}

.res-foot {
  font-size: 11.5px;
  color: var(--color-text-secondary);
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

/* Billing & monthly bandwidth block */
.bw-block {
  display: flex;
  flex-direction: column;
  gap: 6px;
  margin-bottom: 16px;
}

.bw-row {
  display: flex;
  align-items: baseline;
  justify-content: space-between;
  gap: 8px;
  font-size: 11.5px;
  color: var(--color-text-secondary);
}

.bw-row strong {
  color: var(--color-text);
  font-weight: 600;
}

.bw-nums {
  font-size: 11.5px;
}

.bw-ud {
  color: var(--color-text-faint);
  font-size: 11px;
  margin-left: 3px;
}

.kv-suffix {
  font-weight: 450;
  font-size: 12px;
  color: var(--color-text-secondary);
}

.exp-pill {
  padding: 1px 6px;
  border-radius: 5px;
  background: var(--color-sunken);
  color: var(--color-text-secondary);
  font-size: 11px;
  font-weight: 560;
}

.exp-pill.warn {
  background: var(--color-warning-soft);
  color: var(--color-warning);
}

.exp-pill.danger {
  background: var(--color-danger-soft);
  color: var(--color-danger);
}

.notes-box {
  margin-top: 12px;
  padding: 10px 12px;
  border: 1px solid var(--color-border);
  border-radius: var(--radius-md);
  background: var(--color-surface-muted);
}

.notes-label {
  display: block;
  margin-bottom: 4px;
  font-size: 11px;
  font-weight: 600;
  color: var(--color-text-secondary);
}

.notes-text {
  margin: 0;
  font-size: 12.5px;
  line-height: 1.55;
  color: var(--color-text);
  white-space: pre-wrap;
  overflow-wrap: anywhere;
}

.agent-empty-note {
  padding: 12px 14px;
  border: 1px dashed var(--color-border-strong);
  border-radius: var(--radius-md);
  background: var(--color-surface-muted);
  color: var(--color-text-secondary);
  font-size: 12.5px;
  line-height: 1.6;
}

/* Nodes tab */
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

.tag-list {
  display: flex;
  gap: 4px;
  flex-wrap: wrap;
}

.row-actions {
  display: inline-flex;
  align-items: center;
  justify-content: flex-end;
  gap: 4px;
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

/* Agent tab */
.ver-inline {
  display: inline-flex;
  align-items: center;
  gap: 8px;
}

.ver-warn-wrap {
  display: inline-flex;
  cursor: help;
}

.agent-grid {
  display: grid;
  grid-template-columns: minmax(280px, 1fr) minmax(0, 1.6fr);
  gap: 16px;
  align-items: start;
}

.agent-grid > .card + .card {
  margin-top: 0;
}

.key-banner {
  display: flex;
  align-items: center;
  gap: 10px;
  flex-wrap: wrap;
  padding: 11px 14px;
  border: 1px dashed var(--color-border-strong);
  border-radius: var(--radius-md);
  background: var(--color-surface-muted);
  margin-bottom: 12px;
}

.key-ic {
  flex: none;
  color: var(--color-text-secondary);
}

.key-copy {
  flex: 1;
  min-width: 160px;
  display: flex;
  flex-direction: column;
  gap: 2px;
}

.key-copy strong {
  font-size: 12.5px;
}

.key-copy span {
  font-size: 12px;
  color: var(--color-text-secondary);
  word-break: break-all;
}

.key-val {
  color: var(--color-accent) !important;
}

.key-acts {
  display: inline-flex;
  gap: 6px;
}

.code-box {
  position: relative;
  border: 1px solid var(--color-code-border);
  border-radius: var(--radius-md);
  background: var(--color-code-bg);
  padding: 12px 14px;
}

.code-box pre {
  margin: 0;
  padding-right: 92px;
  font-size: 12px;
  line-height: 1.6;
  white-space: pre-wrap;
  word-break: break-all;
  color: var(--color-text-ink-2);
}

.code-copy-btn {
  position: absolute;
  top: 8px;
  right: 8px;
}

.install-note {
  margin-top: 10px;
}

.user-link {
  font-weight: 580;
}

.user-link:hover {
  color: var(--color-accent);
}

@media (max-width: 1024px) {
  .overview-grid,
  .agent-grid {
    grid-template-columns: minmax(0, 1fr);
  }
}

@media (max-width: 640px) {
  .res-grid {
    grid-template-columns: repeat(2, minmax(0, 1fr));
  }
}
</style>
