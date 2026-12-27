<script setup lang="ts">
import { computed, onMounted, ref } from 'vue'
import { useRouter } from 'vue-router'
import { Plus, X } from 'lucide-vue-next'
import { batchDeleteUsers, batchSetStatus as batchSetStatusApi, deleteUser, listUsers, updateUser } from '@/api/users'
import { fetchAllPages } from '@/api/pagination'
import { listGroups } from '@/api/groups'
import { errorMessage } from '@/api/http'
import type { Group, User, UserExpiryFilter, UserStatus } from '@/api/types'
import ConfirmDialog from '@/components/ConfirmDialog.vue'
import DataTable, { type Column } from '@/components/DataTable.vue'
import ErrorBanner from '@/components/ErrorBanner.vue'
import ProgressBar from '@/components/ProgressBar.vue'
import StatusBadge from '@/components/StatusBadge.vue'
import TablePaginator from '@/components/TablePaginator.vue'
import UserCreateDialog from '@/components/UserCreateDialog.vue'
import OverflowMenu, { type OverflowMenuItem } from '@/components/ui/OverflowMenu.vue'
import PageHeader from '@/components/ui/PageHeader.vue'
import SearchInput from '@/components/ui/SearchInput.vue'
import { useToastStore } from '@/stores/toast'
import { avatarColor, nameInitials } from '@/utils/avatar'
import { formatBytes, formatDate, formatRelative, shortUuid } from '@/utils/format'
import { displayUserStatus } from '@/utils/labels'

type QuickFilter = 'all' | 'online' | 'active' | 'expiring' | 'quota' | 'expired' | 'disabled'

const router = useRouter()
const toast = useToastStore()

const items = ref<User[]>([])
const groups = ref<Group[]>([])
const total = ref(0)
const page = ref(1)
const pageSize = ref(20)
const loading = ref(false)
const error = ref('')

const query = ref('')
const activeFilter = ref<QuickFilter>('all')
const showCreate = ref(false)

const deleteTarget = ref<User | null>(null)
const deleting = ref(false)
const selectedIds = ref<number[]>([])
const batchBusy = ref(false)
const showBatchDelete = ref(false)
const batchDeleting = ref(false)

const sortKey = ref('')
const sortDir = ref<'asc' | 'desc'>('asc')

const filterPills: Array<{ key: QuickFilter; label: string }> = [
  { key: 'all', label: '全部' },
  { key: 'online', label: '在线' },
  { key: 'active', label: '正常' },
  { key: 'expiring', label: '7 天内到期' },
  { key: 'quota', label: '流量 >90%' },
  { key: 'expired', label: '已过期' },
  { key: 'disabled', label: '已禁用' },
]

const columns: Column[] = [
  { key: 'username', label: '用户', width: '210px', sortable: true },
  { key: 'status', label: '状态', width: '92px' },
  { key: 'groups', label: '权限组', width: '150px' },
  { key: 'traffic', label: '流量', width: '195px', sortable: true },
  { key: 'expires_at', label: '到期', width: '145px', sortable: true },
  { key: 'nodes', label: '节点', align: 'right', width: '64px' },
  { key: 'online', label: '在线设备', width: '100px' },
  { key: 'speed', label: '限速', width: '92px' },
  { key: 'last_online', label: '最近在线', width: '105px' },
  { key: 'actions', label: '', width: '44px' },
]

const groupNameById = computed(() => new Map(groups.value.map((g) => [g.id, g.name])))

function userGroupNames(user: User): string[] {
  return (user.group_ids ?? [])
    .map((id) => groupNameById.value.get(id))
    .filter((name): name is string => Boolean(name))
}

function daysLeft(iso: string | null): number | null {
  if (!iso) return null
  const ms = new Date(iso).getTime()
  if (Number.isNaN(ms)) return null
  return Math.ceil((ms - Date.now()) / 86_400_000)
}

/** Table cell copy for the expiry column ("0 days" reads wrong for a fresh expiry). */
function expiryCellText(iso: string | null): string {
  const d = daysLeft(iso)
  if (d === null) return ''
  if (d > 0) return `剩 ${d} 天`
  if (d === 0) return '刚刚过期'
  return `已过期 ${Math.abs(d)} 天`
}

function expiryCellTone(iso: string | null): string {
  const d = daysLeft(iso)
  if (d === null) return 'text-secondary'
  if (d <= 0) return 'text-danger'
  if (d <= 7) return 'text-warning'
  return 'text-secondary'
}

function isExpiringSoon(u: User): boolean {
  if (u.status !== 'active') return false
  const d = daysLeft(u.expires_at)
  return d !== null && d > 0 && d <= 7
}

function isNearQuota(u: User): boolean {
  return u.transfer_enable > 0 && u.used_bytes / u.transfer_enable >= 0.9
}

function backendFilterParams(): { status?: UserStatus; expiry?: UserExpiryFilter } {
  switch (activeFilter.value) {
    // "正常" and the client-side quick filters must exclude already-expired
    // accounts, whose status still reads "active" until the backend flips it.
    case 'active':
    case 'expiring':
    case 'online':
      return { status: 'active', expiry: 'valid' }
    case 'disabled':
      return { status: 'disabled' }
    case 'expired':
      return { expiry: 'expired' }
    default:
      return {}
  }
}

const visibleItems = computed(() => {
  let list = items.value
  if (activeFilter.value === 'online') {
    list = list.filter((u) => u.online_count > 0)
  } else if (activeFilter.value === 'expiring') {
    list = list.filter((u) => isExpiringSoon(u))
  } else if (activeFilter.value === 'quota') {
    list = list.filter((u) => isNearQuota(u))
  }

  if (!sortKey.value) return list
  const dir = sortDir.value === 'asc' ? 1 : -1
  return [...list].sort((a, b) => {
    switch (sortKey.value) {
      case 'username':
        return a.username.localeCompare(b.username) * dir
      case 'traffic':
        return (a.used_bytes - b.used_bytes) * dir
      case 'expires_at':
        return (a.expires_at ?? '').localeCompare(b.expires_at ?? '') * dir
      default:
        return 0
    }
  })
})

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

function rowActions(row: User): OverflowMenuItem[] {
  return [
    { label: '查看详情', onSelect: () => void router.push(`/users/${row.id}`) },
    {
      label: row.status === 'active' ? '禁用' : '启用',
      onSelect: () => void toggleStatus(row),
    },
    { label: '删除', danger: true, onSelect: () => (deleteTarget.value = row) },
  ]
}

let loadSeq = 0

async function load() {
  const seq = ++loadSeq
  loading.value = true
  error.value = ''
  selectedIds.value = []
  try {
    const params = backendFilterParams()
    // online/expiring/quota are decided client-side, so the backend filter can
    // only narrow the candidates — the full active list has to be loaded,
    // otherwise rows past the first page (or the 100-item cap) vanish.
    const isClientFilter =
      activeFilter.value === 'online' ||
      activeFilter.value === 'expiring' ||
      activeFilter.value === 'quota'
    const listRequest = isClientFilter
      ? fetchAllPages((reqPage) =>
          listUsers({
            query: query.value.trim() || undefined,
            status: params.status,
            expiry: params.expiry,
            page: reqPage,
            pageSize: 100,
          }),
        )
      : listUsers({
          query: query.value.trim() || undefined,
          status: params.status,
          expiry: params.expiry,
          page: page.value,
          pageSize: pageSize.value,
        })
    const result = await listRequest
    if (seq !== loadSeq) return
    items.value = result.items
    total.value = result.total
    if (result.items.length === 0 && result.total > 0 && page.value > 1) {
      page.value = Math.ceil(result.total / pageSize.value)
      void load()
    }
  } catch (err) {
    if (seq !== loadSeq) return
    error.value = errorMessage(err)
  } finally {
    if (seq === loadSeq) loading.value = false
  }
}

// Group names decorate the table only: load them once instead of re-fetching
// on every search keystroke or page turn, and never let a group-list failure
// fail the whole user list.
async function loadGroups() {
  try {
    groups.value = (await listGroups()).items
  } catch {
    // Non-fatal: group chips render as "—" until the next successful load.
  }
}

function selectFilter(filter: QuickFilter) {
  activeFilter.value = filter
  page.value = 1
  void load()
}

function applySearch() {
  page.value = 1
  void load()
}

function resetFilters() {
  query.value = ''
  activeFilter.value = 'all'
  page.value = 1
  void load()
}

function onPageChange(nextPage: number, nextSize: number) {
  page.value = nextPage
  pageSize.value = nextSize
  void load()
}

function trafficPercent(user: User): number {
  if (user.transfer_enable <= 0) return 0
  return Math.min(100, (user.used_bytes / user.transfer_enable) * 100)
}

async function toggleStatus(user: User) {
  const next: UserStatus = user.status === 'active' ? 'disabled' : 'active'
  error.value = ''
  try {
    const updated = await updateUser(user.id, { status: next })
    if (updated.status === 'expired') toast.show('用户已过期，请在用户详情中延长有效期')
    else toast.show(`${user.username} 已${next === 'active' ? '启用' : '禁用'}`)
    await load()
  } catch (err) {
    error.value = errorMessage(err)
  }
}

async function batchSetStatus(status: UserStatus) {
  if (selectedIds.value.length === 0 || batchBusy.value) return
  batchBusy.value = true
  error.value = ''
  try {
    const result = await batchSetStatusApi(selectedIds.value, status)
    const missing = result.missing_ids.length
    if (missing > 0) {
      toast.show(`已${status === 'active' ? '启用' : '禁用'} ${result.updated} 位用户，${missing} 位用户不存在`, 'success')
    } else {
      toast.show(`已${status === 'active' ? '启用' : '禁用'} ${result.updated} 位用户`, 'success')
    }
    await load()
  } catch (err) {
    error.value = errorMessage(err)
  } finally {
    batchBusy.value = false
  }
}

async function confirmBatchDelete() {
  if (selectedIds.value.length === 0 || batchDeleting.value) return
  batchDeleting.value = true
  error.value = ''
  try {
    const result = await batchDeleteUsers(selectedIds.value)
    showBatchDelete.value = false
    const missing = result.missing_ids.length
    if (missing > 0) {
      toast.show(`已删除 ${result.deleted} 位用户，${missing} 位用户不存在`, 'success')
    } else {
      toast.show(`已删除 ${result.deleted} 位用户`, 'success')
    }
    await load()
  } catch (err) {
    error.value = errorMessage(err)
  } finally {
    batchDeleting.value = false
  }
}

async function confirmDelete() {
  const target = deleteTarget.value
  if (!target) return
  deleting.value = true
  error.value = ''
  try {
    await deleteUser(target.id)
    deleteTarget.value = null
    toast.show('用户已删除')
    await load()
  } catch (err) {
    error.value = errorMessage(err)
  } finally {
    deleting.value = false
  }
}

onMounted(() => {
  void loadGroups()
  void load()
})
</script>

<template>
  <section class="page">
    <PageHeader
      title="用户"
      :subtitle="`共 ${total} 位用户 · 管理流量额度、有效期与节点授权`"
    >
      <template #actions>
        <button
          type="button"
          class="btn"
          @click="showCreate = true"
        >
          <Plus :size="14" />
          新建用户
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
        placeholder="用户名 / UUID / Token"
        @search="applySearch"
      />
      <div
        class="pill-group"
        role="group"
        aria-label="快捷筛选"
      >
        <button
          v-for="pill in filterPills"
          :key="pill.key"
          type="button"
          class="pill-btn"
          :class="{ active: activeFilter === pill.key }"
          @click="selectFilter(pill.key)"
        >
          {{ pill.label }}
        </button>
      </div>
      <button
        v-if="query || activeFilter !== 'all'"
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
      :rows="visibleItems"
      :row-key="(row) => row.id"
      :loading="loading"
      selectable
      clickable
      :selected="selectedIds"
      :sort-key="sortKey"
      :sort-dir="sortDir"
      :total-count="total"
      aria-label="用户列表"
      @update:selected="selectedIds = $event.map(Number)"
      @sort="onSort"
      @row-click="(row) => router.push(`/users/${row.id}`)"
    >
      <template #cell-username="{ row }">
        <div class="ucell">
          <span
            class="mono-avatar"
            :style="{ background: avatarColor(row.id) }"
          >{{ nameInitials(row.username) }}</span>
          <div class="ucell-copy">
            <RouterLink
              :to="`/users/${row.id}`"
              class="uname"
              @click.stop
            >
              {{ row.username }}
            </RouterLink>
            <small class="mono text-secondary">{{ shortUuid(row.uuid) }}…</small>
          </div>
        </div>
      </template>

      <template #cell-status="{ row }">
        <StatusBadge v-bind="displayUserStatus(row)" />
      </template>

      <template #cell-groups="{ row }">
        <div
          v-if="userGroupNames(row).length > 0"
          class="group-tags"
        >
          <span
            v-for="gname in userGroupNames(row)"
            :key="gname"
            class="chip group-tag"
            :title="gname"
          >{{ gname }}</span>
        </div>
        <span
          v-else
          class="text-faint"
        >—</span>
      </template>

      <template #cell-traffic="{ row }">
        <div class="traffic-cell">
          <ProgressBar
            v-if="row.transfer_enable > 0"
            :percent="trafficPercent(row)"
            compact
          />
          <div class="traffic-nums num">
            <span>{{ formatBytes(row.used_bytes) }}</span>
            <span class="text-secondary">{{ row.transfer_enable > 0 ? formatBytes(row.transfer_enable) : '不限' }}</span>
          </div>
        </div>
      </template>

      <template #cell-expires_at="{ row }">
        <div
          v-if="row.expires_at"
          class="exp-cell"
        >
          <span class="num">{{ formatDate(row.expires_at) }}</span>
          <small :class="expiryCellTone(row.expires_at)">
            {{ expiryCellText(row.expires_at) }}
          </small>
        </div>
        <span
          v-else
          class="text-secondary"
        >长期有效</span>
      </template>

      <template #cell-nodes="{ row }">
        <span class="num">{{ row.node_count }}</span>
      </template>

      <template #cell-online="{ row }">
        <span
          v-if="row.online_count > 0"
          class="online-cell"
        >
          <i class="status-dot success" />
          <span class="num">{{ row.online_count }}{{ row.device_limit > 0 ? ` / ${row.device_limit}` : '' }}</span>
        </span>
        <span
          v-else
          class="text-faint num"
        >0{{ row.device_limit > 0 ? ` / ${row.device_limit}` : '' }}</span>
      </template>

      <template #cell-speed="{ row }">
        <span class="num text-secondary">{{ row.speed_limit > 0 ? `${row.speed_limit} Mbps` : '不限' }}</span>
      </template>

      <template #cell-last_online="{ row }">
        <span
          v-if="row.online_count > 0"
          class="text-success"
        >现在</span>
        <span
          v-else
          class="text-secondary"
        >{{ row.last_online_at ? formatRelative(row.last_online_at) : '从未' }}</span>
      </template>

      <template #cell-actions="{ row }">
        <div @click.stop>
          <OverflowMenu
            :items="rowActions(row)"
            :label="`用户 ${row.username} 的操作`"
          />
        </div>
      </template>

      <template #empty>
        没有符合条件的用户
      </template>
    </DataTable>

    <TablePaginator
      v-if="activeFilter !== 'online' && activeFilter !== 'expiring' && activeFilter !== 'quota'"
      :page="page"
      :page-size="pageSize"
      :total="total"
      @change="onPageChange"
    />

    <!-- Floating dark batch action bar -->
    <Teleport to="body">
      <div
        v-if="selectedIds.length > 0"
        class="floating-batch"
        role="region"
        aria-label="批量操作"
      >
        <strong>已选 {{ selectedIds.length }} 位</strong>
        <span class="batch-sep">|</span>
        <button
          type="button"
          class="batch-btn"
          :disabled="batchBusy"
          @click="batchSetStatus('active')"
        >
          批量启用
        </button>
        <button
          type="button"
          class="batch-btn"
          :disabled="batchBusy"
          @click="batchSetStatus('disabled')"
        >
          批量禁用
        </button>
        <button
          type="button"
          class="batch-btn danger"
          :disabled="batchBusy"
          @click="showBatchDelete = true"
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

    <UserCreateDialog
      :open="showCreate"
      @close="showCreate = false"
      @created="load"
    />

    <ConfirmDialog
      :open="deleteTarget !== null"
      title="删除用户"
      :message="`确定删除用户「${deleteTarget?.username ?? ''}」(#${deleteTarget?.id ?? ''}) 吗？\n将同时移除其节点授权和当前连接，Agent 下一次同步后删除本地配置。`"
      danger
      confirm-text="删除"
      :loading="deleting"
      @cancel="deleteTarget = null"
      @confirm="confirmDelete"
    />

    <ConfirmDialog
      :open="showBatchDelete"
      title="批量删除用户"
      :message="`确定删除已选的 ${selectedIds.length} 位用户吗？\n将同时移除其节点授权和当前连接，Agent 下一次同步后删除本地配置。`"
      danger
      confirm-text="删除"
      :loading="batchDeleting"
      @cancel="showBatchDelete = false"
      @confirm="confirmBatchDelete"
    />
  </section>
</template>

<style scoped>
.ucell {
  display: flex;
  align-items: center;
  gap: 10px;
  min-width: 0;
}

.ucell-copy {
  display: flex;
  flex-direction: column;
  min-width: 0;
}

.uname {
  font-weight: 600;
  color: var(--color-text);
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.uname:hover {
  color: var(--color-accent);
}

.ucell-copy small {
  font-size: 11px;
}

.traffic-cell {
  display: flex;
  flex-direction: column;
  gap: 4px;
  min-width: 145px;
}

.traffic-nums {
  display: flex;
  justify-content: space-between;
  font-size: 11.5px;
}

.exp-cell {
  display: flex;
  flex-direction: column;
  line-height: 1.35;
}

.exp-cell small {
  font-size: 11.5px;
}

.online-cell {
  display: inline-flex;
  align-items: center;
  gap: 6px;
}

.group-tags {
  display: flex;
  flex-wrap: wrap;
  gap: 4px;
}

.group-tag {
  max-width: 120px;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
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
</style>
