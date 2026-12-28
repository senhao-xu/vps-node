<script setup lang="ts">
import { onMounted, onUnmounted, ref, watch } from 'vue'
import { request, errorMessage } from '@/api/http'
import type { Paged } from '@/api/types'
import DataTable, { type Column } from '@/components/DataTable.vue'
import TablePaginator from '@/components/TablePaginator.vue'
import { formatDateTime } from '@/utils/format'

type Access = {
  id: number
  at: number
  client: string
  subnet: string
  format: 'general' | 'clash-meta' | 'sing-box'
  method: string
  status: number
  nodes: number
}
type AccessPage = Paged<Access> & { last_at: number; recent: number; frequent: boolean }
const props = defineProps<{ userId: number }>()
const data = ref<AccessPage>()
const loading = ref(false)
const error = ref('')
const expanded = ref(false)
const formats = { general: 'Base64', 'clash-meta': 'Clash Meta', 'sing-box': 'sing-box' }
const date = (at: number) => formatDateTime(new Date(at * 1000).toISOString())
const columns: Column[] = [
  { key: 'at', label: '时间' },
  { key: 'client', label: '客户端' },
  { key: 'subnet', label: '来源网段' },
  { key: 'format', label: '格式' },
  { key: 'nodes', label: '返回节点', align: 'right' },
  { key: 'status', label: '请求结果' },
]

let loadSeq = 0

async function load(page = 1, pageSize = 10) {
  const seq = ++loadSeq
  const userId = props.userId
  const safePageSize = Math.max(1, pageSize)
  let requestedPage = Math.max(1, page)
  loading.value = true
  try {
    while (true) {
      const result = await request<AccessPage>('/api/users/' + userId + '/subscription/access', {
        query: { page: requestedPage, page_size: safePageSize },
      })
      if (seq !== loadSeq || userId !== props.userId) return
      if (result.items.length === 0 && result.total > 0 && requestedPage > 1) {
        const lastPage = Math.max(1, Math.ceil(result.total / safePageSize))
        if (lastPage < requestedPage) {
          requestedPage = lastPage
          continue
        }
      }
      data.value = result
      error.value = ''
      return
    }
  } catch (err) {
    if (seq !== loadSeq || userId !== props.userId) return
    error.value = errorMessage(err)
  } finally {
    if (seq === loadSeq) loading.value = false
  }
}
watch(
  () => props.userId,
  () => {
    loadSeq += 1
    data.value = undefined
    error.value = ''
    loading.value = false
    void load()
  },
)
onMounted(() => load())
onUnmounted(() => {
  loadSeq += 1
})
</script>

<template>
  <section class="card">
    <header class="card-head">
      <div>
        <h2 class="card-title">
          订阅访问记录
        </h2>
        <p
          v-if="data"
          class="card-sub"
        >
          {{ data.last_at ? '最近请求 ' + date(data.last_at) : '暂无订阅请求' }}
          · 保留期内 {{ data.total }} 次
          <span :class="{ 'text-warning': data.frequent }">
            · 最近一分钟 {{ data.recent }} 次{{ data.frequent ? '，请求频繁' : '' }}
          </span>
        </p>
      </div>
      <div class="card-head-actions">
        <button
          class="btn secondary small"
          :disabled="loading"
          @click="load(1, data?.page_size)"
        >
          刷新
        </button>
        <button
          class="btn secondary small"
          :aria-expanded="expanded"
          @click="expanded = !expanded"
        >
          {{ expanded ? '收起' : '查看记录' }}
        </button>
      </div>
    </header>
    <p
      v-if="error"
      class="text-danger"
    >
      {{ error }}
    </p>
    <template v-if="data && expanded">
      <DataTable
        :columns="columns"
        :rows="data.items"
        :row-key="row => row.id"
        :loading="loading"
        aria-label="订阅访问记录"
      >
        <template #cell-at="{ row }">
          {{ date(row.at) }}
        </template>
        <template #cell-format="{ row }">
          {{ formats[row.format] }}
        </template>
        <template #cell-nodes="{ row }">
          {{ row.status === 200 && row.method === 'GET' ? row.nodes : '—' }}
        </template>
        <template #cell-status="{ row }">
          <span :class="row.status >= 400 ? 'text-danger' : 'text-success'">
            {{ row.method }} {{ row.status }}
            {{ row.status === 304 ? '未修改' : row.status === 403 ? '订阅不可用' : '' }}
          </span>
        </template>
      </DataTable>
      <TablePaginator
        :page="data.page"
        :page-size="data.page_size"
        :total="data.total"
        @change="load"
      />
    </template>
  </section>
</template>

<style scoped>
.card-head { flex-wrap: wrap; gap: 12px; }
</style>
