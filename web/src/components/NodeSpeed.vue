<script setup lang="ts">
import { computed, onUnmounted, ref } from 'vue'
import { Gauge } from 'lucide-vue-next'
import { request, errorMessage } from '@/api/http'
import { usePolling } from '@/composables/usePolling'
import { useToastStore } from '@/stores/toast'
import { formatDateTime } from '@/utils/format'

type Speed = {
  interval_hours: number
  next_at: number
  started_at: number
  finished_at: number
  state: 'idle' | 'queued' | 'running' | 'timeout' | 'done'
  result?: { latency_ms: number; failures: number; icmp_lost?: number; bytes_per_second: number; error?: string }
}
const props = defineProps<{ nodeId: number; enabled: boolean }>()
const toast = useToastStore()
const url = computed(() => `/api/nodes/${props.nodeId}/speed`)
const data = ref<Speed | null>(null)
const busy = ref(false)
const error = ref('')
const running = computed(() => data.value?.state === 'running' || data.value?.state === 'queued')
const result = computed(() => data.value?.result)
let sequence = 0

async function update(method: 'GET' | 'POST' | 'PUT', hours?: number) {
  if (busy.value) return
  const id = ++sequence
  busy.value = method !== 'GET'
  try {
    const response = await request<Speed>(url.value, {
      method,
      body: method === 'PUT' ? { interval_hours: hours } : undefined,
    })
    if (sequence !== id) return
    data.value = response
    error.value = ''
    if (method === 'PUT') toast.show('测速周期已保存')
  } catch (cause) {
    if (sequence !== id) return
    if (method !== 'GET') toast.show(errorMessage(cause), 'danger')
    else error.value = errorMessage(cause)
  } finally {
    if (sequence === id) busy.value = false
  }
}

function changeInterval(select: { value: string }) {
  const hours = Number(select.value)
  select.value = String(data.value?.interval_hours ?? 0)
  void update('PUT', hours)
}

usePolling(() => update('GET'), 4000)
onUnmounted(() => {
  sequence += 1
})
</script>

<template>
  <section class="card">
    <header class="card-head">
      <h2 class="card-title">
        节点出口测速
      </h2>
      <div class="card-head-actions">
        <select
          aria-label="自动测速周期"
          :value="data?.interval_hours ?? 0"
          :disabled="busy || !data"
          @change="changeInterval($event.target as HTMLSelectElement)"
        >
          <option value="0">
            仅手动
          </option>
          <option
            v-for="hours in [1, 6, 12, 24, 168]"
            :key="hours"
            :value="hours"
          >
            每 {{ hours }} 小时
          </option>
        </select>
        <button
          class="btn small"
          :disabled="!enabled || running || busy || !data"
          @click="update('POST')"
        >
          <Gauge :size="14" />
          {{ data?.state === 'queued' ? '排队中' : data?.state === 'running' ? '测速中' : '立即测速' }}
        </button>
      </div>
    </header>
    <div class="speed-grid">
      <div>
        平均延迟
        <strong>{{ result && result.failures < 5 ? result.latency_ms.toFixed(1) + ' ms' : '—' }}</strong>
      </div>
      <div>
        请求失败率
        <strong>{{ result ? result.failures * 20 + '%' : '—' }}</strong>
      </div>
      <div>
        直连丢包率
        <strong>{{ result?.icmp_lost == null ? '—' : result.icmp_lost * 20 + '%' }}</strong>
      </div>
      <div>
        下载速率
        <strong>{{ result?.bytes_per_second ? (result.bytes_per_second * 8 / 1e6).toFixed(2) + ' Mbps' : '—' }}</strong>
      </div>
    </div>
    <p class="card-sub">
      Agent 按该节点的分流策略向 Cloudflare 发起 5 次 HTTPS 探测并下载 4 MiB。直连丢包率由服务器向 1.1.1.1 发送 5 次 ICMP 探测得出，无法发送时显示「—」。
    </p>
    <p class="card-sub">
      <span v-if="data?.finished_at">上次测速 {{ formatDateTime(new Date(data.finished_at * 1000).toISOString()) }}</span>
      <span v-if="data && data.next_at > 0">下次计划 {{ formatDateTime(new Date(data.next_at * 1000).toISOString()) }}</span>
    </p>
    <p
      v-if="error || data?.state === 'timeout' || result?.error"
      class="text-danger"
    >
      {{ error || (data?.state === 'timeout' ? '任务超时，请确认 Agent 运行状态' : result?.error) }}
    </p>
  </section>
</template>

<style scoped>
.card-head, .card-head-actions { flex-wrap: wrap; }
select { width: auto; min-height: 30px; font-size: 12px; }
.card-sub span + span { margin-inline-start: 1em; }
.speed-grid {
  display: grid;
  gap: 16px;
  grid-template-columns: repeat(auto-fit, minmax(120px, 1fr));
  margin: 20px 0;
  color: var(--color-text-secondary);
  font-size: 12px;
}
.speed-grid strong {
  display: block;
  color: var(--color-text);
  font-size: 22px;
  margin-top: 6px;
  font-variant-numeric: tabular-nums;
}
</style>
