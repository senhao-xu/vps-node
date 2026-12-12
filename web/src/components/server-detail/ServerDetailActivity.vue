<script setup lang="ts">
import type { Visit } from '@/api/types'
import DataTable, { type Column } from '@/components/DataTable.vue'
import ErrorBanner from '@/components/ErrorBanner.vue'
import TablePaginator from '@/components/TablePaginator.vue'
import { formatBytes, formatDateTime } from '@/utils/format'

defineProps<{
  visits: Visit[]
  loading: boolean
  error: string
  page: number
  pageSize: number
  total: number
}>()

const emit = defineEmits<{
  (e: 'dismiss-error'): void
  (e: 'page-change', nextPage: number, nextSize: number): void
}>()

const visitColumns: Column[] = [
  { key: 'created_at', label: '时间', width: '165px' },
  { key: 'username', label: '用户', width: '130px' },
  { key: 'target', label: '目标' },
  { key: 'network', label: '网络', width: '70px' },
  { key: 'traffic', label: '流量', width: '100px' },
  { key: 'node_name', label: '节点', width: '140px' },
  { key: 'client_ip', label: '来源 IP', width: '145px' },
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

function onPageChange(nextPage: number, nextSize: number) {
  emit('page-change', nextPage, nextSize)
}
</script>

<template>
  <div>
    <ErrorBanner
      :message="error"
      @dismiss="$emit('dismiss-error')"
    />
    <DataTable
      :columns="visitColumns"
      :rows="visits"
      :row-key="(row) => row.id"
      :loading="loading"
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
      :page="page"
      :page-size="pageSize"
      :total="total"
      @change="onPageChange"
    />
  </div>
</template>

<style scoped>
.user-link {
  font-weight: 580;
}

.user-link:hover {
  color: var(--color-accent);
}
</style>
