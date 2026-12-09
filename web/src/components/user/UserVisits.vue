<script setup lang="ts">
import { onMounted, ref, watch } from 'vue'
import { RefreshCw } from 'lucide-vue-next'
import { getUserVisits } from '@/api/visits'
import { errorMessage } from '@/api/http'
import type { Visit } from '@/api/types'
import DataTable, { type Column } from '@/components/DataTable.vue'
import ErrorBanner from '@/components/ErrorBanner.vue'
import { formatBytes, formatDateTime, formatRelative } from '@/utils/format'

const props = defineProps<{
  userId: number
}>()

const items = ref<Visit[]>([])
const total = ref(0)
const loading = ref(false)
const error = ref('')

const columns: Column[] = [
  { key: 'created_at', label: '时间', width: '170px' },
  { key: 'node_name', label: '节点' },
  { key: 'target', label: '目标' },
  { key: 'network', label: '网络', width: '76px' },
  { key: 'traffic', label: '流量', width: '100px' },
  { key: 'client_ip', label: '来源 IP', width: '150px' },
]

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

let loadSeq = 0

async function load() {
  const seq = ++loadSeq
  loading.value = true
  error.value = ''
  try {
    const result = await getUserVisits(props.userId, { page: 1, pageSize: 20 })
    if (seq !== loadSeq) return
    items.value = result.items
    total.value = result.total
  } catch (err) {
    if (seq !== loadSeq) return
    error.value = errorMessage(err)
  } finally {
    if (seq === loadSeq) loading.value = false
  }
}

watch(
  () => props.userId,
  () => {
    void load()
  },
)

onMounted(() => {
  void load()
})
</script>

<template>
  <section class="card card-flush">
    <div class="card-flush-head">
      <div class="head-title">
        <h2 class="card-title">
          访问站点
        </h2>
        <span class="count-badge">{{ total }}</span>
      </div>
      <button
        type="button"
        class="btn ghost small"
        :disabled="loading"
        @click="load"
      >
        <RefreshCw :size="13" />
        刷新
      </button>
    </div>
    <div
      v-if="error"
      class="flush-pad"
    >
      <ErrorBanner
        :message="error"
        @dismiss="error = ''"
      />
    </div>
    <DataTable
      :columns="columns"
      :rows="items"
      :row-key="(row) => row.id"
      :loading="loading"
      :bordered="false"
      aria-label="用户访问记录"
    >
      <template #cell-created_at="{ row }">
        <span class="mono">{{ formatDateTime(row.created_at) }}</span>
        <span class="text-secondary">（{{ formatRelative(row.created_at) }}）</span>
      </template>
      <template #cell-node_name="{ row }">
        {{ row.node_name || '—' }}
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
      <template #cell-client_ip="{ row }">
        <span
          v-if="row.client_ip"
          class="mono"
        >{{ row.client_ip }}</span>
        <span
          v-else
          class="text-secondary"
        >—</span>
      </template>
      <template #empty>
        该用户暂无访问记录
      </template>
    </DataTable>
  </section>
</template>

<style scoped>
.head-title {
  display: inline-flex;
  align-items: center;
  gap: 8px;
}

.flush-pad {
  padding: 14px 18px 0;
}
</style>
