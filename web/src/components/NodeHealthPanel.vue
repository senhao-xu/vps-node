<script setup lang="ts">
import { computed, onUnmounted, ref } from 'vue'
import { request, errorMessage } from '@/api/http'
import type { HealthConfig, NodeHealth } from '@/api/types'
import { usePolling } from '@/composables/usePolling'
import { useToastStore } from '@/stores/toast'
import { formatDateTime } from '@/utils/format'
import NodeHealthLabel from '@/components/NodeHealthLabel.vue'

const props = defineProps<{ nodeId: number; enabled: boolean }>()
const toast = useToastStore()
const data = ref<NodeHealth>()
const form = ref<HealthConfig>()
const error = ref('')
const busy = ref(false)
const pending = computed(() => props.enabled && data.value?.due === 1)
const history = computed(() => data.value?.history?.slice().reverse() ?? [])
const peak = computed(() => Math.max(1, ...history.value.map(point => point.latency_ms)))
const percent = (value: number | null) => value == null ? '—' : value + '%'
const date = (at: number) => formatDateTime(new Date(at * 1000).toISOString())
let sequence = 0

function clearAutomaticMode() {
  if (form.value && !form.value.interval_minutes) form.value.auto_hide = false
}

async function update(method: 'GET' | 'POST' | 'PUT') {
  if (busy.value) return
  if (method === 'PUT') clearAutomaticMode()
  const id = ++sequence
  busy.value = method !== 'GET'
  try {
    const result = await request<NodeHealth>('/api/nodes/' + props.nodeId + '/health', {
      method,
      body: method === 'PUT' ? form.value : undefined,
    })
    if (sequence !== id) return
    data.value = result
    if (!form.value || method === 'PUT') {
      const { interval_minutes, fail_after, recover_after, auto_hide, notify } = result
      form.value = { interval_minutes, fail_after, recover_after, auto_hide, notify }
    }
    error.value = ''
    if (method === 'PUT') toast.show('健康检查设置已保存', 'success')
  } catch (cause) {
    if (sequence === id) error.value = errorMessage(cause)
  } finally {
    if (sequence === id) busy.value = false
  }
}

usePolling(() => update('GET'), 5000)
onUnmounted(() => {
  sequence += 1
})
</script>

<template>
  <section class="card">
    <header class="card-head">
      <h2 class="card-title">
        节点健康检查
      </h2>
      <button
        class="btn small"
        :disabled="busy || !enabled || pending || !data"
        @click="update('POST')"
      >
        {{ pending ? '等待检测结果…' : '立即检测' }}
      </button>
    </header>
    <p
      v-if="error"
      class="text-danger"
    >
      {{ error }}
    </p>
    <template v-if="data && form">
      <p class="summary">
        <NodeHealthLabel :health="data" />
        <span v-if="data.month != null">30 天可用率 {{ percent(data.month) }}</span>
        <span v-if="data.checked_at">{{ data.mode }} · {{ date(data.checked_at) }}</span>
        <span v-if="data.streak">连续{{ data.streak > 0 ? '成功' : '失败' }} {{ Math.abs(data.streak) }} 次</span>
        <span
          v-if="data.error"
          class="text-danger"
        >{{ data.error }}</span>
      </p>
      <div
        v-if="history.length"
        class="chart"
      >
        <span>延迟</span>
        <div class="bars">
          <i
            v-for="point in history"
            :key="point.at"
            :class="{ failed: !point.ok }"
            :style="{ height: point.ok ? (point.latency_ms / peak * 100) + '%' : '100%' }"
            :title="date(point.at) + ' · ' + (point.ok ? point.latency_ms + ' ms' : '检测失败')"
          />
        </div>
        <span>丢包</span>
        <div class="bars loss">
          <i
            v-for="point in history"
            :key="point.at"
            :class="{ missing: point.loss == null }"
            :style="{ height: (point.loss ?? 0) + '%' }"
            :title="date(point.at) + ' · ' + percent(point.loss)"
          />
        </div>
        <details>
          <summary>最近 {{ history.length }} 次检测明细</summary>
          <div class="samples">
            <div
              v-for="point in data.history"
              :key="point.at"
            >
              <span>{{ date(point.at) }}</span>
              <span>{{ point.ok ? point.latency_ms + ' ms' : '失败' }}</span>
              <span>丢包 {{ percent(point.loss) }}</span>
            </div>
          </div>
        </details>
      </div>
      <form @submit.prevent="update('PUT')">
        <label>间隔（分钟）
          <input
            v-model.number="form.interval_minutes"
            type="number"
            min="0"
            max="1440"
            required
            @change="clearAutomaticMode"
          >
        </label>
        <label>连续失败次数
          <input
            v-model.number="form.fail_after"
            type="number"
            min="1"
            max="20"
            required
          >
        </label>
        <label>连续恢复次数
          <input
            v-model.number="form.recover_after"
            type="number"
            min="1"
            max="20"
            required
          >
        </label>
        <label><input
          v-model="form.auto_hide"
          type="checkbox"
          :disabled="!form.interval_minutes"
        > 自动摘除与恢复</label>
        <label><input
          v-model="form.notify"
          type="checkbox"
        > 故障与恢复通知</label>
        <button
          class="btn secondary small"
          :disabled="busy"
        >
          保存设置
        </button>
      </form>
      <p class="card-sub">
        面板检测节点主地址的公网 TCP、TLS 或 QUIC 入口。间隔为 0 时仅手动检测。自动摘除只影响后续订阅，恢复后自动重新加入。通知使用设置中的告警渠道。
      </p>
      <p class="card-sub">
        可用率按成功检测占比计算。IPv4 丢包率取自 5 次 ICMP 探测，无法测量时显示「—」，不参与故障判定。
      </p>
    </template>
  </section>
</template>

<style scoped>
.card-head, .summary, form, label { display: flex; align-items: center; flex-wrap: wrap; gap: 10px 16px; }
.summary, .chart, form { color: var(--color-text-secondary); font-size: 13px; margin: 14px 0; }
label { gap: 6px; }
input[type="number"] { width: 80px; }
input[type="checkbox"] { width: auto; }
.chart { display: grid; grid-template-columns: auto 1fr; align-items: center; gap: 8px 12px; }
.bars { display: flex; align-items: end; justify-content: end; gap: 2px; height: 46px; background: var(--color-sunken); border-radius: 4px; overflow: hidden; }
.bars i { flex: 1; min-height: 3px; max-width: 24px; background: var(--color-accent); border-radius: 2px; }
.bars .failed { background: var(--color-danger); }
.loss { height: 26px; }
.loss i { background: var(--color-warning); }
.loss .missing { background: var(--color-border); }
details { grid-column: 1 / -1; }
summary { cursor: pointer; }
.samples { overflow-y: auto; max-height: 180px; font-variant-numeric: tabular-nums; }
.samples div { display: flex; justify-content: space-between; padding: 6px 0; }
</style>
