<script setup lang="ts">
import ConfigStatus from '@/components/ConfigStatus.vue'
import LiveConnections from '@/components/LiveConnections.vue'
import ServerMonitor from '@/components/server-detail/ServerMonitor.vue'
import { computed, onMounted, onUnmounted, ref, watch } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import {
  Globe2,
  Activity,
  Cable,
  KeyRound,
  LayoutDashboard,
  Pencil,
  Power,
  Radar,
  Trash2,
  TriangleAlert,
  Waypoints,
} from 'lucide-vue-next'
import { deleteNode, updateNode } from '@/api/nodes'
import { deleteServer, generateAgentKey, resetAgentKey, updateServer } from '@/api/servers'
import { errorMessage } from '@/api/http'
import type { NodeBrief, NodeStatus, ServerStatus } from '@/api/types'
import ConfirmDialog from '@/components/ConfirmDialog.vue'
import ErrorBanner from '@/components/ErrorBanner.vue'
import NodeFormDialog from '@/components/NodeFormDialog.vue'
import NodeShareDialog from '@/components/NodeShareDialog.vue'
import NodeUserAuthDialog from '@/components/NodeUserAuthDialog.vue'
import ServerBillingDialog from '@/components/ServerBillingDialog.vue'
import ServerDetectionsPanel from '@/components/ServerDetectionsPanel.vue'
import ServerFormDialog from '@/components/ServerFormDialog.vue'
import StatusBadge from '@/components/StatusBadge.vue'
import LoadingSpinner from '@/components/ui/LoadingSpinner.vue'
import ResourceHeader from '@/components/ui/ResourceHeader.vue'
import ServerDetailActivity from '@/components/server-detail/ServerDetailActivity.vue'
import ServerDetailAgent from '@/components/server-detail/ServerDetailAgent.vue'
import ServerDetailNodes from '@/components/server-detail/ServerDetailNodes.vue'
import ServerDetailOverview from '@/components/server-detail/ServerDetailOverview.vue'
import type { InstallTab } from '@/components/server-detail/types'
import { useServerDetailData } from '@/composables/useServerDetailData'
import { useToastStore } from '@/stores/toast'
import { regionCode } from '@/utils/avatar'
import { formatRelative } from '@/utils/format'
import { serverStatusInfo } from '@/utils/labels'

type ServerTab = 'monitor' | 'connections' | 'overview' | 'nodes' | 'agent' | 'detect' | 'activity'

const route = useRoute()
const router = useRouter()
const toast = useToastStore()

const serverId = computed(() => {
  const raw = route.params.id
  const id = typeof raw === 'string' ? Number(raw) : NaN
  return Number.isInteger(id) && id > 0 ? id : null
})

const {
  server,
  loading,
  error,
  agentKey,
  agentKeyError,
  agentKeyStatus,
  visits,
  visitTotal,
  visitPage,
  visitPageSize,
  visitsLoading,
  visitsError,
  load,
  loadAgentKey,
  loadVisits,
  ensureVisits,
  onVisitPageChange,
  loadServerTraffic,
  resetSession,
  applyServerUpdate,
  applyAgentKey,
} = useServerDetailData(serverId, router)

const activeTab = ref<ServerTab>('overview')

const showEdit = ref(false)
const showBilling = ref(false)
const deleteServerTarget = ref<{ id: number; name: string } | null>(null)
const showDeleteConfirm = computed(() => deleteServerTarget.value !== null)
const deleting = ref(false)
const statusUpdating = ref(false)

const rotatingAgentKey = ref(false)
const showResetKeyConfirm = ref(false)
let agentKeyMutationSeq = 0
let statusMutationSeq = 0
let nodeStatusMutationSeq = 0
let deleteServerSeq = 0
let deleteNodeSeq = 0

const installTab = ref<InstallTab>('docker')

const showNodeDialog = ref(false)
const editNode = ref<NodeBrief | null>(null)
const shareNode = ref<NodeBrief | null>(null)
const authNode = ref<NodeBrief | null>(null)
const deleteNodeTarget = ref<NodeBrief | null>(null)
const deletingNode = ref(false)
const nodeStatusUpdatingId = ref<number | null>(null)

const tabs = computed(() => [
  { key: 'overview' as ServerTab, label: '概览', icon: LayoutDashboard, count: null },
  { key: 'nodes' as ServerTab, label: '节点', icon: Waypoints, count: server.value?.nodes.length ?? 0 },
  { key: 'monitor' as ServerTab, label: '运行监控', icon: Activity, count: null },
  { key: 'connections' as ServerTab, label: '实时连接', icon: Cable, count: null },
  { key: 'agent' as ServerTab, label: 'Agent', icon: KeyRound, count: null },
  { key: 'detect' as ServerTab, label: '线路检测', icon: Radar, count: null },
  { key: 'activity' as ServerTab, label: '访问活动', icon: Globe2, count: null },
])

function selectTab(tab: ServerTab) {
  activeTab.value = tab
  void router.replace({ query: tab === 'overview' ? {} : { tab } })
  if (tab === 'activity') {
    ensureVisits()
  }
}

function syncTabFromQuery() {
  const raw = route.query.tab
  if (raw === 'monitor' || raw === 'connections' || raw === 'nodes' || raw === 'agent' || raw === 'detect' || raw === 'activity') {
    activeTab.value = raw
  } else {
    activeTab.value = 'overview'
  }
}

function closeDeleteServerConfirm() {
  deleteServerTarget.value = null
}

function openDeleteServerConfirm() {
  const current = server.value
  if (!current || current.id !== serverId.value) return
  deleteServerTarget.value = { id: current.id, name: current.name }
}

function openDeleteNode(node: NodeBrief) {
  const targetServerId = serverId.value
  if (targetServerId === null || server.value?.id !== targetServerId) return
  if (node.server_id !== targetServerId) return
  deleteNodeTarget.value = node
}

function closeDeleteNode() {
  deleteNodeTarget.value = null
}

function resetPageState() {
  agentKeyMutationSeq += 1
  statusMutationSeq += 1
  nodeStatusMutationSeq += 1
  deleteServerSeq += 1
  deleteNodeSeq += 1
  rotatingAgentKey.value = false
  showResetKeyConfirm.value = false
  showEdit.value = false
  showBilling.value = false
  closeDeleteServerConfirm()
  showNodeDialog.value = false
  editNode.value = null
  shareNode.value = null
  authNode.value = null
  closeDeleteNode()
  deleting.value = false
  deletingNode.value = false
  statusUpdating.value = false
  nodeStatusUpdatingId.value = null
  resetSession()
}

async function toggleStatus() {
  const current = server.value
  if (!current || current.id !== serverId.value || statusUpdating.value) return
  const targetId = current.id
  const next: ServerStatus = current.status === 'disabled' ? 'active' : 'disabled'
  const seq = ++statusMutationSeq
  statusUpdating.value = true
  error.value = ''
  try {
    await updateServer(targetId, { status: next })
    if (seq !== statusMutationSeq || serverId.value !== targetId) return
    toast.show(next === 'active' ? '服务器已启用' : '已请求停用，等待 Agent 确认')
    await load()
  } catch (err) {
    if (seq === statusMutationSeq && serverId.value === targetId) error.value = errorMessage(err)
  } finally {
    if (seq === statusMutationSeq) statusUpdating.value = false
  }
}

async function toggleNodeStatus(node: NodeBrief) {
  if (nodeStatusUpdatingId.value !== null) return
  const targetServerId = serverId.value
  if (targetServerId === null || server.value?.id !== targetServerId) return
  const next: NodeStatus = node.status === 'active' ? 'disabled' : 'active'
  const seq = ++nodeStatusMutationSeq
  nodeStatusUpdatingId.value = node.id
  error.value = ''
  try {
    await updateNode(node.id, { status: next })
    if (seq !== nodeStatusMutationSeq || serverId.value !== targetServerId) return
    toast.show(`${node.name} 已${next === 'active' ? '启用' : '停用'}`)
    await load()
  } catch (err) {
    if (seq === nodeStatusMutationSeq && serverId.value === targetServerId) error.value = errorMessage(err)
  } finally {
    if (seq === nodeStatusMutationSeq) nodeStatusUpdatingId.value = null
  }
}

async function rotateAgentKey(action: 'generate' | 'reset') {
  const current = server.value
  if (!current || current.id !== serverId.value || rotatingAgentKey.value) return
  // A first-time generate is only legitimate when the panel explicitly said
  // the server has no key. In every other state (still reading, read failed,
  // key unreadable or shown) the key may exist, so only the confirmed reset
  // may replace it; the panel refuses a generate over a key anyway.
  if (action === 'generate' && agentKeyStatus.value !== 'missing') return
  const seq = ++agentKeyMutationSeq
  rotatingAgentKey.value = true
  agentKeyError.value = ''
  try {
    const { agent_key } = await (action === 'reset' ? resetAgentKey(current.id) : generateAgentKey(current.id))
    if (seq !== agentKeyMutationSeq || current.id !== serverId.value) return
    applyAgentKey(agent_key)
    if (action === 'reset') {
      showResetKeyConfirm.value = false
      toast.show('Agent Key 已重置，请同步更新节点配置')
    } else {
      toast.show('已生成新的 Agent Key', 'success')
    }
  } catch (err) {
    if (seq !== agentKeyMutationSeq || current.id !== serverId.value) return
    if (action === 'generate' && (err as { status?: number }).status === 409) {
      // The key was created concurrently; reveal it instead of erroring.
      void loadAgentKey()
      return
    }
    agentKeyError.value = errorMessage(err)
  } finally {
    if (seq === agentKeyMutationSeq) rotatingAgentKey.value = false
  }
}

async function confirmDeleteServer() {
  const target = deleteServerTarget.value
  if (!target || deleting.value) return
  const targetId = target.id
  if (targetId !== serverId.value || server.value?.id !== targetId) return
  const seq = ++deleteServerSeq
  deleting.value = true
  error.value = ''
  try {
    await deleteServer(targetId)
    if (seq !== deleteServerSeq || serverId.value !== targetId || server.value?.id !== targetId) return
    closeDeleteServerConfirm()
    toast.show('服务器已删除')
    await router.replace('/servers')
  } catch (err) {
    if (seq === deleteServerSeq && serverId.value === targetId) error.value = errorMessage(err)
  } finally {
    if (seq === deleteServerSeq) deleting.value = false
  }
}

async function confirmDeleteNode() {
  const target = deleteNodeTarget.value
  if (!target || deletingNode.value) return
  const targetServerId = serverId.value
  if (targetServerId === null || target.server_id !== targetServerId || server.value?.id !== targetServerId) return
  const seq = ++deleteNodeSeq
  deletingNode.value = true
  error.value = ''
  try {
    await deleteNode(target.id)
    if (seq !== deleteNodeSeq || serverId.value !== targetServerId || server.value?.id !== targetServerId || deleteNodeTarget.value?.id !== target.id) return
    closeDeleteNode()
    toast.show('节点已删除')
    await load()
  } catch (err) {
    if (seq === deleteNodeSeq && serverId.value === targetServerId) error.value = errorMessage(err)
  } finally {
    if (seq === deleteNodeSeq) deletingNode.value = false
  }
}

watch(serverId, () => {
  resetPageState()
  syncTabFromQuery()
  // load() reads the agent key itself once the detail lands, so a stale
  // dialog callback that happens to reload meanwhile cannot skip it.
  void load()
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
    if (activeTab.value !== before && activeTab.value === 'activity') {
      ensureVisits()
    }
  },
)

let refreshTimer: number
onUnmounted(() => {
  window.clearInterval(refreshTimer)
  deleteServerSeq += 1
  deleteNodeSeq += 1
})
onMounted(() => {
  refreshTimer = window.setInterval(() => {
    if (!document.hidden && !error.value && !loading.value && !statusUpdating.value && !showEdit.value && !showBilling.value && !rotatingAgentKey.value) void load()
  }, 10000)
  syncTabFromQuery()
  void load()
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
            @click="openDeleteServerConfirm"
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
      <ConfigStatus
        :server="server"
        detail
      />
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
      <ServerDetailOverview
        v-if="activeTab === 'overview'"
        :server="server"
        :server-id="serverId"
        :load="loadServerTraffic"
        @edit-billing="showBilling = true"
        @updated="applyServerUpdate"
      />

      <!-- Tab: Nodes -->
      <ServerDetailNodes
        v-else-if="activeTab === 'nodes'"
        :nodes="server.nodes"
        :loading="loading"
        :updating-id="nodeStatusUpdatingId"
        @create="showNodeDialog = true"
        @toggle="toggleNodeStatus"
        @share="shareNode = $event"
        @auth="authNode = $event"
        @edit="editNode = $event"
        @remove="openDeleteNode"
      />

      <ServerMonitor
        v-else-if="activeTab === 'monitor'"
        :key="server.id"
        :server="server"
      />
      <LiveConnections
        v-else-if="activeTab === 'connections'"
        :key="server.id"
        :server-id="server.id"
      />
      <!-- Tab: Agent -->
      <ServerDetailAgent
        v-else-if="activeTab === 'agent'"
        v-model:install-tab="installTab"
        :server="server"
        :agent-key="agentKey"
        :agent-key-error="agentKeyError"
        :agent-key-status="agentKeyStatus"
        :generating-agent-key="rotatingAgentKey"
        @generate="rotateAgentKey('generate')"
        @request-reset="showResetKeyConfirm = true"
        @retry-load="loadAgentKey"
        @dismiss-key-error="agentKeyError = ''"
      />

      <!-- Tab: Detect -->
      <div v-else-if="activeTab === 'detect'">
        <ServerDetectionsPanel :server-id="server.id" />
      </div>

      <!-- Tab: Activity -->
      <ServerDetailActivity
        v-else-if="activeTab === 'activity'"
        :visits="visits"
        :loading="visitsLoading"
        :error="visitsError"
        :page="visitPage"
        :page-size="visitPageSize"
        :total="visitTotal"
        @dismiss-error="visitsError = ''"
        @page-change="onVisitPageChange"
      />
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
      :preset-server="server ?? undefined"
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
      :message="`确定删除服务器「${deleteServerTarget?.name ?? ''}」吗？\n将同时删除其 Agent、节点、节点授权和当前连接。`"
      danger
      confirm-text="删除"
      :loading="deleting"
      @cancel="closeDeleteServerConfirm"
      @confirm="confirmDeleteServer"
    />
    <ConfirmDialog
      :open="deleteNodeTarget !== null"
      title="删除节点"
      :message="`确定删除节点「${deleteNodeTarget?.name ?? ''}」吗？\n将同时移除用户授权并更新配置版本。`"
      danger
      confirm-text="删除"
      :loading="deletingNode"
      @cancel="closeDeleteNode"
      @confirm="confirmDeleteNode"
    />
    <ConfirmDialog
      :open="showResetKeyConfirm"
      title="重置 Agent Key"
      message="重置后旧 Agent Key 将立即失效，正在运行的 Agent 需要更新 Key 后才能重新连接。"
      danger
      confirm-text="重置"
      :loading="rotatingAgentKey"
      @cancel="showResetKeyConfirm = false"
      @confirm="rotateAgentKey('reset')"
    />
  </section>
</template>

<style scoped>
.loading-block {
  display: flex;
  justify-content: center;
  padding: 64px 0;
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
</style>
