<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { RefreshCw, X } from 'lucide-vue-next'
import { request, errorMessage } from '@/api/http'
import ConfirmDialog from '@/components/ConfirmDialog.vue'
import ErrorBanner from '@/components/ErrorBanner.vue'
import DataTable, { type Column } from '@/components/DataTable.vue'
import TablePaginator from '@/components/TablePaginator.vue'
import AppSelect from '@/components/ui/AppSelect.vue'
import SearchInput from '@/components/ui/SearchInput.vue'
import SegmentedControl from '@/components/ui/SegmentedControl.vue'
import { usePolling } from '@/composables/usePolling'
import { useSnapshot } from '@/composables/useSnapshot'
import { useToastStore } from '@/stores/toast'
import { formatBytes, formatDateTime, formatDuration } from '@/utils/format'

type Connection = {
  server_id: number
  server: string
  node_id: number
  node: string
  user_id: number
  username: string
  id: string
  ip: string
  host: string
  port: number
  network: string
  started: number
  active: number
  upload: number
  download: number
  closing: boolean
}
type Snapshot = { items: Connection[]; waiting: number; unavailable: number; truncated: number }
type Mode = 'connections' | 'users'

const props = defineProps<{ nodeId?: number; serverId?: number; userId?: number }>()
const toast = useToastStore()
const query = ref('')
const userFilter = ref('')
const nodeFilter = ref('')
const mode = ref<Mode>('connections')
const page = ref(1)
const size = ref(20)
const pending = ref<Connection[]>([])
const submitting = ref(false)
const { data, loading, error, load } = useSnapshot(() =>
  request<Snapshot>('/api/connections', {
    query: { node_id: props.nodeId, server_id: props.serverId, user_id: props.userId },
  }),
)
usePolling(load, 4000)

// Keep last-known labels so an active selection stays readable if all its connections drop on poll.
const knownUsers = new Map<string, string>()
const knownNodes = new Map<string, string>()

const userOptions = computed(() => {
  const counts = new Map<string, { label: string; count: number }>()
  for (const item of data.value?.items ?? []) {
    const id = String(item.user_id)
    const label = item.username || `#${item.user_id}`
    knownUsers.set(id, label)
    const entry = counts.get(id)
    if (entry) entry.count += 1
    else counts.set(id, { label, count: 1 })
  }
  if (userFilter.value && !counts.has(userFilter.value)) {
    counts.set(userFilter.value, {
      label: knownUsers.get(userFilter.value) ?? `#${userFilter.value}`,
      count: 0,
    })
  }
  const sorted = Array.from(counts.entries()).sort((a, b) => a[1].label.localeCompare(b[1].label))
  return [
    { value: '', label: '全部用户' },
    ...sorted.map(([value, entry]) => ({ value, label: `${entry.label} (${entry.count})` })),
  ]
})

const nodeOptions = computed(() => {
  const counts = new Map<string, { label: string; count: number }>()
  for (const item of data.value?.items ?? []) {
    const id = String(item.node_id)
    const label = props.serverId
      ? item.node || `#${item.node_id}`
      : item.server ? `${item.node} · ${item.server}` : (item.node || `#${item.node_id}`)
    knownNodes.set(id, label)
    const entry = counts.get(id)
    if (entry) entry.count += 1
    else counts.set(id, { label, count: 1 })
  }
  if (nodeFilter.value && !counts.has(nodeFilter.value)) {
    counts.set(nodeFilter.value, {
      label: knownNodes.get(nodeFilter.value) ?? `#${nodeFilter.value}`,
      count: 0,
    })
  }
  const sorted = Array.from(counts.entries()).sort((a, b) => a[1].label.localeCompare(b[1].label))
  return [
    { value: '', label: '全部节点' },
    ...sorted.map(([value, entry]) => ({ value, label: `${entry.label} (${entry.count})` })),
  ]
})

const hasFilters = computed(() => Boolean(userFilter.value || nodeFilter.value || query.value.trim()))

function resetFilters() {
  userFilter.value = ''
  nodeFilter.value = ''
  query.value = ''
}

const filtered = computed(() => {
  const needle = query.value.trim().toLowerCase()
  return (data.value?.items ?? []).filter(c => {
    if (userFilter.value && String(c.user_id) !== userFilter.value) return false
    if (nodeFilter.value && String(c.node_id) !== nodeFilter.value) return false
    if (!needle) return true
    return [c.username, c.ip, c.host, c.network, c.node, c.server].some(v => v.toLowerCase().includes(needle))
  })
})
const groups = computed(() => {
  const byUser = new Map<number, Connection[]>()
  for (const item of filtered.value) {
    const list = byUser.get(item.user_id) ?? []
    list.push(item)
    byUser.set(item.user_id, list)
  }
  return Array.from(byUser.values())
})
const modes = computed<Array<{ value: Mode; label: string }>>(() => [
  { value: 'connections', label: `连接 ${filtered.value.length}` },
  { value: 'users', label: `在线用户 ${groups.value.length}` },
])
const byUser = computed(() => mode.value === 'users')
const columns = computed<Column[]>(() => [
  { key: 'username', label: '用户' },
  { key: 'ip', label: '来源 IP' },
  { key: 'node', label: '节点' },
  { key: 'target', label: byUser.value ? '连接数' : '访问目标' },
  { key: 'bytes', label: '上传 / 下载' },
  { key: 'started', label: '在线时长' },
  { key: 'active', label: '最后活动' },
  { key: 'action', label: '', align: 'right' },
])
const total = computed(() => byUser.value ? groups.value.length : filtered.value.length)
const currentPage = computed(() => Math.min(page.value, Math.max(1, Math.ceil(total.value / size.value))))
const rows = computed(() => {
  const start = (currentPage.value - 1) * size.value
  const end = start + size.value
  const lists = byUser.value ? groups.value.slice(start, end) : filtered.value.slice(start, end).map(c => [c])
  return lists.map(list => {
    const first = list[0]
    return {
      ...first,
      list,
      ip: Array.from(new Set(list.map(c => c.ip))).join(', '),
      nodes: Array.from(new Map(list.map(c => [c.node_id, c])).values()),
      upload: list.reduce((sum, c) => sum + c.upload, 0),
      download: list.reduce((sum, c) => sum + c.download, 0),
      active: Math.max(...list.map(c => c.active)),
      started: Math.min(...list.map(c => c.started)),
      closing: list.every(c => c.closing),
    }
  })
})

watch([query, mode, userFilter, nodeFilter], () => { page.value = 1 })

function changePage(next: number, pageSize: number) {
  page.value = next
  size.value = pageSize
}

async function disconnect() {
  if (submitting.value || !pending.value.length) return
  submitting.value = true
  try {
    const items = pending.value.map(({ id, server_id }) => ({ id, server_id }))
    const { queued } = await request<{ queued: number }>('/api/connections/close', { method: 'POST', body: { items } })
    toast.show(queued ? `已请求断开 ${queued} 条连接` : '所选连接已结束或已过期')
    pending.value = []
    await load()
  } catch (cause) {
    toast.show(errorMessage(cause), 'danger')
  } finally {
    submitting.value = false
  }
}
</script>

<template>
  <section class="card card-flush">
    <header class="card-flush-head live-actions">
      <div class="live-head-left">
        <h2 class="card-title">
          实时连接
        </h2>
        <SegmentedControl
          v-model="mode"
          :items="modes"
          aria-label="显示维度"
        />
      </div>
      <button
        type="button"
        class="btn ghost small"
        :disabled="loading"
        @click="load()"
      >
        <RefreshCw :size="13" /> 刷新
      </button>
    </header>
    <div class="live-toolbar">
      <div
        v-if="!props.userId"
        class="live-filter-sel"
      >
        <AppSelect
          v-model="userFilter"
          :options="userOptions"
          label="筛选用户"
        />
      </div>
      <div
        v-if="!props.nodeId"
        class="live-filter-sel node-sel"
      >
        <AppSelect
          v-model="nodeFilter"
          :options="nodeOptions"
          label="筛选节点"
        />
      </div>
      <SearchInput
        v-model="query"
        class="live-search"
        placeholder="搜索 IP、访问目标或协议…"
      />
      <button
        v-if="hasFilters"
        type="button"
        class="btn ghost small"
        @click="resetFilters"
      >
        <X :size="13" /> 重置
      </button>
    </div>
    <ErrorBanner
      :message="error"
      @dismiss="error = ''"
    />
    <div
      v-if="data && (data.waiting || data.unavailable || data.truncated)"
      class="live-notes text-secondary"
    >
      <span v-if="data.waiting">正在请求 {{ data.waiting }} 台服务器的连接快照…</span>
      <span v-if="data.unavailable">{{ data.unavailable }} 台尚未上报，请确认 Agent 版本及连接状态。</span>
      <span v-if="data.truncated">{{ data.truncated }} 台服务器仅显示最近建立的 1000 条连接。</span>
    </div>
    <DataTable
      :columns="columns"
      :rows="rows"
      :row-key="row => byUser ? row.user_id : row.server_id + '/' + row.id"
      :loading="loading && !data"
      :bordered="false"
      aria-label="实时连接"
    >
      <template #cell-username="{ row }">
        <RouterLink :to="`/users/${row.user_id}`">
          {{ row.username }}
        </RouterLink>
      </template>
      <template #cell-ip="{ row }">
        <div class="live-cell mono">
          {{ row.ip || '—' }}
        </div>
      </template>
      <template #cell-node="{ row }">
        <RouterLink
          v-for="n in row.nodes"
          :key="n.node_id"
          class="live-cell"
          :to="`/nodes/${n.node_id}`"
        >
          {{ n.node }}
          <small class="text-secondary">{{ n.server }}</small>
        </RouterLink>
      </template>
      <template #cell-target="{ row }">
        <span v-if="byUser">{{ row.list.length }}</span>
        <div
          v-else
          class="live-cell mono"
        >
          {{ row.host ? row.host + ':' + row.port : '—' }}
          <small class="text-secondary">{{ row.network.toUpperCase() }}</small>
        </div>
      </template>
      <template #cell-bytes="{ row }">
        <span class="num">↑ {{ formatBytes(row.upload) }}<br>↓ {{ formatBytes(row.download) }}</span>
      </template>
      <template #cell-started="{ row }">
        <span :title="formatDateTime(new Date(row.started * 1000).toISOString())">
          {{ formatDuration(Math.max(0, Math.floor(Date.now() / 1000) - row.started)) }}
        </span>
      </template>
      <template #cell-active="{ row }">
        {{ new Date(row.active * 1000).toLocaleTimeString() }}
      </template>
      <template #cell-action="{ row }">
        <button
          class="btn ghost danger small"
          :disabled="row.closing || !!error"
          @click="pending = row.list.filter(c => !c.closing)"
        >
          {{ row.closing ? '断开中' : '断开' }}
        </button>
      </template>
      <template #empty>
        暂无匹配的实时连接
      </template>
    </DataTable>
    <TablePaginator
      v-if="total > 10"
      flush
      :page="currentPage"
      :page-size="size"
      :total="total"
      @change="changePage"
    />
    <ConfirmDialog
      :open="pending.length > 0"
      title="断开连接"
      :message="`确认断开 ${pending[0]?.username} 当前选中的 ${pending.length} 条连接？客户端可重新连接。`"
      confirm-text="断开"
      danger
      :loading="submitting"
      @confirm="disconnect"
      @cancel="pending = []"
    />
  </section>
</template>

<style scoped>
.live-actions {
  flex-wrap: wrap;
}

.live-head-left {
  display: inline-flex;
  align-items: center;
  gap: 12px;
  flex-wrap: wrap;
}

.live-toolbar {
  display: flex;
  align-items: center;
  gap: 10px;
  flex-wrap: wrap;
  padding: 11px 18px;
  border-bottom: 1px solid var(--color-border);
  background: var(--color-surface);
}

.live-filter-sel {
  width: 168px;
  flex: none;
}

.live-filter-sel.node-sel {
  width: 210px;
}

.live-filter-sel :deep(.app-select) {
  min-height: 32px;
  padding: 5px 10px;
  border-color: var(--color-border-strong);
  border-radius: var(--radius-md);
  font-size: var(--font-size-sm);
  box-shadow: var(--shadow-sm);
}

.live-filter-sel :deep(.app-select:hover:not(:disabled)) {
  border-color: var(--color-text-faint);
}

.live-search {
  width: min(260px, 100%);
}

.live-search :deep(input) {
  font-size: var(--font-size-sm);
}

.live-cell {
  display: block;
  overflow-wrap: anywhere;
  white-space: normal;
  max-width: 210px;
}

.live-cell small {
  display: block;
  margin-top: 3px;
}

.live-notes {
  padding: 8px 18px;
  border-bottom: 1px solid var(--color-border);
  background: var(--color-surface-muted);
  font-size: 12px;
}

@media (max-width: 700px) {
  .live-toolbar {
    padding: 10px 14px;
  }

  .live-filter-sel,
  .live-filter-sel.node-sel,
  .live-search {
    width: 100%;
  }

  .live-notes {
    padding: 8px 14px;
  }
}
</style>
