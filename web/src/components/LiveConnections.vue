<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { RefreshCw } from 'lucide-vue-next'
import { request, errorMessage } from '@/api/http'
import ConfirmDialog from '@/components/ConfirmDialog.vue'
import ErrorBanner from '@/components/ErrorBanner.vue'
import DataTable, { type Column } from '@/components/DataTable.vue'
import TablePaginator from '@/components/TablePaginator.vue'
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

const filtered = computed(() => {
  const needle = query.value.trim().toLowerCase()
  return (data.value?.items ?? []).filter(c =>
    !needle || [c.username, c.ip, c.host, c.network, c.node, c.server].some(v => v.toLowerCase().includes(needle)),
  )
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

watch([query, mode], () => { page.value = 1 })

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
      <h2 class="card-title">
        实时连接
      </h2>
      <SegmentedControl
        v-model="mode"
        :items="modes"
        aria-label="显示维度"
      />
      <SearchInput
        v-model="query"
        placeholder="用户、IP、节点或目标…"
      />
      <button
        class="btn ghost small"
        :disabled="loading"
        @click="load"
      >
        <RefreshCw :size="13" /> 刷新
      </button>
    </header>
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
.live-actions { flex-wrap: wrap; }
.live-actions h2 { margin-right: auto; }
.live-cell { display: block; overflow-wrap: anywhere; white-space: normal; max-width: 210px; }
.live-cell small { display: block; margin-top: 3px; }
.live-notes { padding: 6px 18px 12px; font-size: 12px; }
</style>
