<script setup lang="ts">
import { computed, onMounted, onUnmounted, ref, watch } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { Power, Trash2 } from 'lucide-vue-next'
import { deleteUser, getUser, getUserNodes, getUserTraffic, updateUser } from '@/api/users'
import { fetchAllPages } from '@/api/pagination'
import { listNodes } from '@/api/nodes'
import { getUserCustomNodes, listCustomNodes } from '@/api/customNodes'
import { listServers } from '@/api/servers'
import { listGroups } from '@/api/groups'
import { ApiError, errorMessage } from '@/api/http'
import type {
  CustomNode,
  CustomNodeEntrySelection,
  Group,
  NodeBrief,
  Server,
  TrafficQueryParams,
  UserDetail,
  UserStatus,
} from '@/api/types'
import ConfirmDialog from '@/components/ConfirmDialog.vue'
import CopyText from '@/components/CopyText.vue'
import ErrorBanner from '@/components/ErrorBanner.vue'
import StatusBadge from '@/components/StatusBadge.vue'
import TrafficTrendCard from '@/components/TrafficTrendCard.vue'
import LoadingSpinner from '@/components/ui/LoadingSpinner.vue'
import ResourceHeader from '@/components/ui/ResourceHeader.vue'
import UserDetailBasic from '@/components/user/UserDetailBasic.vue'
import UserDetailExpiry from '@/components/user/UserDetailExpiry.vue'
import UserDetailLimits from '@/components/user/UserDetailLimits.vue'
import UserDetailTraffic from '@/components/user/UserDetailTraffic.vue'
import LiveConnections from '@/components/LiveConnections.vue'
import UserDevices from '@/components/user/UserDevices.vue'
import UserGroupAuth from '@/components/user/UserGroupAuth.vue'
import UserNodeAuth from '@/components/user/UserNodeAuth.vue'
import SubscriptionAccess from '@/components/user/SubscriptionAccess.vue'
import UserVisits from '@/components/user/UserVisits.vue'
import { useToastStore } from '@/stores/toast'
import { avatarColor, nameInitials } from '@/utils/avatar'
import { formatDate } from '@/utils/format'
import { displayUserStatus } from '@/utils/labels'

const route = useRoute()
const router = useRouter()
const toast = useToastStore()

const user = ref<UserDetail | null>(null)
const nodes = ref<NodeBrief[]>([])
const servers = ref<Server[]>([])
const customNodes = ref<CustomNode[]>([])
const authorizedNodeIds = ref<number[]>([])
const authorizedCustomNodeIds = ref<number[]>([])
const customNodeEntries = ref<CustomNodeEntrySelection[]>([])
const groupCustomNodeEntries = ref<CustomNodeEntrySelection[]>([])
const groups = ref<Group[]>([])
const groupNodeIds = ref<number[]>([])
const groupCustomNodeIds = ref<number[]>([])
const loading = ref(false)
const error = ref('')

const statusUpdating = ref(false)
const deleteTarget = ref<{ id: number; username: string } | null>(null)
const showDeleteConfirm = computed(() => deleteTarget.value !== null)
const deleting = ref(false)

const userId = computed(() => {
  const raw = route.params.id
  const id = typeof raw === 'string' ? Number(raw) : NaN
  return Number.isInteger(id) && id > 0 ? id : null
})

const accountStatus = computed(() => (user.value ? displayUserStatus(user.value) : null))

let loadSeq = 0
let groupGrantsSeq = 0
let statusSeq = 0
let deleteSeq = 0

function closeDeleteConfirm() {
  deleteTarget.value = null
}

function openDeleteConfirm() {
  const current = user.value
  if (!current || current.id !== userId.value) return
  deleteTarget.value = { id: current.id, username: current.username }
}

function invalidateRequests() {
  loadSeq += 1
  groupGrantsSeq += 1
  statusSeq += 1
  deleteSeq += 1
}

function resetDetailState() {
  invalidateRequests()
  user.value = null
  nodes.value = []
  servers.value = []
  customNodes.value = []
  authorizedNodeIds.value = []
  authorizedCustomNodeIds.value = []
  customNodeEntries.value = []
  groupCustomNodeEntries.value = []
  groups.value = []
  groupNodeIds.value = []
  groupCustomNodeIds.value = []
  loading.value = false
  error.value = ''
  statusUpdating.value = false
  deleting.value = false
  closeDeleteConfirm()
}

async function loadCore() {
  const id = userId.value
  if (id === null) {
    error.value = '无效的用户 ID'
    return
  }
  const seq = ++loadSeq
  loading.value = true
  error.value = ''
  try {
    const [detail, nodePage, serverPage, userNodes, customNodeList, userCustomNodes, groupList] =
      await Promise.all([
        getUser(id),
        fetchAllPages((page) => listNodes({ page, pageSize: 100 })),
        fetchAllPages((page) => listServers({ page, pageSize: 100 })),
        getUserNodes(id),
        listCustomNodes(),
        getUserCustomNodes(id),
        listGroups(),
      ])
    if (seq !== loadSeq || id !== userId.value) return
    user.value = detail
    nodes.value = nodePage.items
    servers.value = serverPage.items
    customNodes.value = customNodeList.items
    authorizedNodeIds.value = userNodes.node_ids
    authorizedCustomNodeIds.value = userCustomNodes.custom_node_ids
    customNodeEntries.value = userCustomNodes.custom_node_entries
    groups.value = groupList.items
    groupNodeIds.value = userNodes.group_node_ids
    groupCustomNodeIds.value = userCustomNodes.group_custom_node_ids
    groupCustomNodeEntries.value = userCustomNodes.group_custom_node_entries
  } catch (err) {
    if (seq !== loadSeq || id !== userId.value) return
    error.value = errorMessage(err)
    if (err instanceof ApiError && err.status === 404) {
      void router.replace('/users')
    }
  } finally {
    if (seq === loadSeq) loading.value = false
  }
}

// Refresh inherited markers and materialized traffic template after a group
// save: a full loadCore() would clobber the other panel's unsaved checkboxes.
async function refreshGroupGrants() {
  const id = userId.value
  if (id === null) return
  const seq = ++groupGrantsSeq
  const coreSeq = loadSeq
  try {
    const [detail, userNodes, userCustomNodes] = await Promise.all([
      getUser(id),
      getUserNodes(id),
      getUserCustomNodes(id),
    ])
    if (seq !== groupGrantsSeq || coreSeq !== loadSeq || id !== userId.value) return
    user.value = detail
    groupNodeIds.value = userNodes.group_node_ids
    groupCustomNodeIds.value = userCustomNodes.group_custom_node_ids
    groupCustomNodeEntries.value = userCustomNodes.group_custom_node_entries
  } catch {
    // Non-fatal: the panels keep their current inherited markers.
  }
}

// Feeds the shared trend card. Resolve the id from the loaded user first: while
// a route change is still loading, the keyed card still belongs to the
// previously loaded user and must keep querying that one.
function loadUserTraffic(params: TrafficQueryParams) {
  const id = user.value?.id ?? userId.value
  if (id === null) return Promise.reject(new Error('无效的用户 ID'))
  return getUserTraffic(id, params)
}

function onUserUpdated(updated: UserDetail) {
  if (updated.id !== userId.value || updated.id !== user.value?.id) return
  user.value = updated
}

function onNodesSaved(
  nodeIds: number[],
  customNodeIds: number[],
  customNodeEntriesValue: CustomNodeEntrySelection[],
  groupCustomNodeEntriesValue: CustomNodeEntrySelection[],
) {
  if (!user.value || user.value.id !== userId.value) return
  authorizedNodeIds.value = nodeIds
  authorizedCustomNodeIds.value = customNodeIds
  customNodeEntries.value = customNodeEntriesValue
  groupCustomNodeEntries.value = groupCustomNodeEntriesValue
  toast.show('节点授权已保存', 'success')
}

// Silent counterpart of onNodesSaved: after a partially failed save the panel
// refetches the server state and echoes it here so the parent keeps matching
// what is actually stored (no success toast — the panel shows the failure).
function onNodesResynced(
  nodeIds: number[],
  customNodeIds: number[],
  customNodeEntriesValue: CustomNodeEntrySelection[],
  groupCustomNodeEntriesValue: CustomNodeEntrySelection[],
) {
  if (!user.value || user.value.id !== userId.value) return
  authorizedNodeIds.value = nodeIds
  authorizedCustomNodeIds.value = customNodeIds
  customNodeEntries.value = customNodeEntriesValue
  groupCustomNodeEntries.value = groupCustomNodeEntriesValue
}

function onGroupsSaved(groupIds: number[]) {
  if (!user.value || user.value.id !== userId.value) return
  user.value = { ...user.value, group_ids: groupIds }
  toast.show('权限组已保存', 'success')
  void refreshGroupGrants()
}

async function toggleUserStatus() {
  const current = user.value
  if (!current || current.id !== userId.value || statusUpdating.value) return
  const targetId = current.id
  // Decide by `active`, not `disabled`: an expired user must toggle to
  // active (「启用」), never flip into a disabled state by accident.
  const next: UserStatus = current.status === 'active' ? 'disabled' : 'active'
  const seq = ++statusSeq
  statusUpdating.value = true
  error.value = ''
  try {
    const updated = await updateUser(targetId, { status: next })
    if (seq !== statusSeq || targetId !== userId.value || targetId !== user.value?.id) return
    user.value = updated
    if (updated.status === 'expired') toast.show('用户已过期，请延长有效期')
    else toast.show(next === 'active' ? '用户已启用' : '用户已禁用')
  } catch (err) {
    if (seq !== statusSeq || targetId !== userId.value) return
    error.value = errorMessage(err)
  } finally {
    if (seq === statusSeq) statusUpdating.value = false
  }
}

async function confirmDeleteUser() {
  const target = deleteTarget.value
  if (!target || deleting.value) return
  const targetId = target.id
  if (targetId !== userId.value || user.value?.id !== targetId) return
  const seq = ++deleteSeq
  deleting.value = true
  error.value = ''
  try {
    await deleteUser(targetId)
    if (seq !== deleteSeq || targetId !== userId.value || user.value?.id !== targetId) return
    closeDeleteConfirm()
    toast.show('用户已删除')
    await router.replace('/users')
  } catch (err) {
    if (seq !== deleteSeq || targetId !== userId.value) return
    error.value = errorMessage(err)
  } finally {
    if (seq === deleteSeq) deleting.value = false
  }
}

onUnmounted(invalidateRequests)

watch(userId, () => {
  resetDetailState()
  void loadCore()
})

onMounted(() => {
  void loadCore()
})
</script>

<template>
  <section class="page">
    <ResourceHeader
      :title="user ? user.username : '用户详情'"
      back-to="/users"
      back-label="返回用户列表"
      :monogram="user ? nameInitials(user.username) : 'US'"
      :avatar-bg="user ? avatarColor(user.id) : undefined"
    >
      <template #status>
        <StatusBadge
          v-if="accountStatus"
          v-bind="accountStatus"
        />
      </template>
      <template #meta>
        <span
          v-if="user"
          class="resource-meta-item mono"
        >ID {{ user.id }}</span>
        <CopyText
          v-if="user"
          :text="user.uuid"
        />
        <span
          v-if="user"
          class="resource-meta-item"
        >创建于 {{ formatDate(user.created_at) }}</span>
      </template>
      <template #actions>
        <template v-if="user">
          <button
            type="button"
            class="btn secondary"
            :class="{ danger: user.status === 'active' }"
            :disabled="statusUpdating"
            @click="toggleUserStatus"
          >
            <Power :size="14" />
            {{ user.status === 'active' ? '禁用' : '启用' }}
          </button>
          <button
            type="button"
            class="btn ghost danger"
            title="删除用户"
            aria-label="删除用户"
            @click="openDeleteConfirm"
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
      v-if="loading && !user"
      class="loading-block"
    >
      <LoadingSpinner size="lg" />
    </div>

    <div
      v-else-if="user"
      class="user-sections"
    >
      <!-- Top summary row: Quota Ring, Expiry Timeline, Connection Limits -->
      <div class="user-summary-grid">
        <UserDetailTraffic
          :user="user"
          @updated="onUserUpdated"
        />
        <UserDetailExpiry
          :user="user"
          @updated="onUserUpdated"
        />
        <UserDetailLimits
          :user="user"
          @updated="onUserUpdated"
        />
      </div>

      <!-- Full-width detail panels: Subscription & Account, Node Auth, Online Devices, Traffic Area Chart, Recent Visits -->
      <UserDetailBasic
        :user="user"
        @updated="onUserUpdated"
      />
      <SubscriptionAccess
        :key="`subscription-${user.id}`"
        :user-id="user.id"
      />
      <UserGroupAuth
        :user-id="user.id"
        :groups="groups"
        :group-ids="user.group_ids"
        @saved="onGroupsSaved"
      />
      <UserNodeAuth
        :user-id="user.id"
        :nodes="nodes"
        :servers="servers"
        :node-ids="authorizedNodeIds"
        :custom-nodes="customNodes"
        :custom-node-ids="authorizedCustomNodeIds"
        :custom-node-entries="customNodeEntries"
        :group-node-ids="groupNodeIds"
        :group-custom-node-ids="groupCustomNodeIds"
        :group-custom-node-entries="groupCustomNodeEntries"
        @saved="onNodesSaved"
        @resynced="onNodesResynced"
      />
      <LiveConnections
        :key="`connections-${user.id}`"
        :user-id="user.id"
      />
      <UserDevices
        :user-id="user.id"
        :nodes="nodes"
        :servers="servers"
      />
      <TrafficTrendCard
        :key="user.id"
        title="流量统计"
        subtitle="该用户全部节点合计"
        :load="loadUserTraffic"
      />
      <UserVisits :user-id="user.id" />
    </div>

    <ConfirmDialog
      :open="showDeleteConfirm"
      title="删除用户"
      :message="`确定删除用户「${deleteTarget?.username ?? ''}」(#${deleteTarget?.id ?? ''}) 吗？\n将同时移除其节点授权和当前连接，Agent 下次同步后删除本地配置。`"
      danger
      confirm-text="删除"
      :loading="deleting"
      @cancel="closeDeleteConfirm"
      @confirm="confirmDeleteUser"
    />
  </section>
</template>

<style scoped>
.loading-block {
  display: flex;
  justify-content: center;
  padding: 64px 0;
}

.user-sections {
  display: flex;
  flex-direction: column;
  gap: 16px;
  min-width: 0;
}

.user-sections > :deep(.card + .card),
.user-sections > .card + .card {
  margin-top: 0;
}

.user-summary-grid {
  display: grid;
  grid-template-columns: repeat(3, minmax(0, 1fr));
  gap: 16px;
  align-items: stretch;
}

.user-summary-grid > :deep(.card) {
  display: flex;
  flex-direction: column;
  min-width: 0;
  margin-top: 0;
}

@media (max-width: 1220px) {
  .user-summary-grid {
    grid-template-columns: repeat(2, minmax(0, 1fr));
  }

  .user-summary-grid > :deep(:first-child) {
    grid-column: 1 / -1;
  }
}

@media (max-width: 700px) {
  .user-summary-grid {
    grid-template-columns: minmax(0, 1fr);
  }

  .user-summary-grid > :deep(:first-child) {
    grid-column: auto;
  }
}
</style>
