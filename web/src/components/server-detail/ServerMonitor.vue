<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import type { Server } from '@/api/types'
import { request } from '@/api/http'
import { useSnapshot } from '@/composables/useSnapshot'
import { usePolling } from '@/composables/usePolling'
import ErrorBanner from '@/components/ErrorBanner.vue'
import SegmentedControl from '@/components/ui/SegmentedControl.vue'
import { formatBytes, formatDateTime, formatDuration } from '@/utils/format'

type Metric = 'cpu' | 'memory' | 'disk' | 'load' | 'tx' | 'rx' | 'tcp' | 'udp'
type Point = Record<Metric, number | null> & { at: number }
type Range = '1h' | '24h' | '7d'
type History = {
  from: number
  to: number
  availability: number | null
  points: Point[]
  outages: { start: number; end: number }[]
}
const props = defineProps<{ server: Server }>()
const range = ref<Range>('24h')
const ranges: Array<{ value: Range; label: string }> = [
  { value: '1h', label: '1 小时' },
  { value: '24h', label: '24 小时' },
  { value: '7d', label: '7 天' },
]
const names: Record<Metric, string> = {
  tx: '发送速率', rx: '接收速率', cpu: 'CPU', memory: '内存', disk: '磁盘',
  load: '系统负载 · 1 分钟', tcp: 'TCP 连接', udp: 'UDP 连接',
}
const { data, loading, load, error } = useSnapshot(() =>
  request<History>(`/api/servers/${props.server.id}/monitor`, { query: { range: range.value } }),
)
watch(range, () => {
  data.value = null
  void load()
})
usePolling(load, 30000)

function at(ts: number) {
  return formatDateTime(new Date(ts * 1000).toISOString())
}

function format(key: Metric, n: number | null | undefined) {
  if (n == null) return '—'
  if (key === 'tx' || key === 'rx') return formatBytes(Math.round(n)) + '/s'
  if (key === 'tcp' || key === 'udp') return Math.round(n).toString()
  if (key === 'load') return n.toFixed(2)
  return n.toFixed(1) + '%'
}

const charts = computed(() => {
  const rows = data.value?.points ?? []
  const { activity, cpu_percent, memory_percent, disk_percent, status } = props.server
  const live = {
    ...activity?.network,
    cpu: status === 'active' ? cpu_percent : null,
    memory: status === 'active' ? memory_percent : null,
    disk: status === 'active' ? disk_percent : null,
    tcp: activity?.tcp,
    udp: activity?.udp,
  }
  const start = data.value?.from ?? 0
  const duration = (data.value?.to ?? 0) - start
  const step = { '1h': 60, '24h': 600, '7d': 3600 }[range.value]
  return (Object.keys(names) as Metric[]).map(key => {
    const percent = ['cpu', 'memory', 'disk'].includes(key)
    const current = live[key]
    const max = percent ? 100 : Math.max(1, ...rows.map(p => p[key] ?? 0))
    const bars = rows.flatMap(p => {
      const value = p[key]
      if (value == null) return []
      return [{
        at: p.at,
        title: `${at(p.at)} · ${format(key, value)}`,
        style: {
          left: `${(p.at - start) * 100 / duration}%`,
          width: `${step * 100 / duration}%`,
          height: `${100 * value / max}%`,
        },
      }]
    })
    return { key, current: format(key, current), bars, peak: format(key, max) }
  })
})
</script>

<template>
  <div>
    <header class="card-head monitor-header">
      <div>
        <h2 class="card-title">
          服务器运行监控
        </h2>
        <span class="card-sub">网速汇总非回环接口，趋势按心跳采样</span>
      </div>
      <SegmentedControl
        v-model="range"
        :items="ranges"
        aria-label="历史时间范围"
      />
    </header>
    <ErrorBanner
      :message="error"
      @dismiss="error = ''"
    />
    <div
      v-if="data"
      class="monitor-grid"
    >
      <section
        v-for="chart in charts"
        :key="chart.key"
        class="card compact"
      >
        <div class="card-head">
          <h3 class="card-title">
            {{ names[chart.key] }}
          </h3>
          <strong class="num">{{ chart.current }}</strong>
        </div>
        <div
          v-if="chart.bars.length"
          class="plot"
          :aria-label="names[chart.key] + '历史趋势'"
        >
          <i
            v-for="bar in chart.bars"
            :key="bar.at"
            :style="bar.style"
            :title="bar.title"
          />
        </div>
        <div
          v-else
          class="plot no-samples"
        >
          等待 Agent 采样
        </div>
        <div class="plot-scale">
          <span>{{ ranges.find(item => item.value === range)?.label }}前</span>
          <span v-if="chart.bars.length">纵轴上限 {{ chart.peak }}</span>
          <span>现在</span>
        </div>
      </section>
    </div>
    <section class="card">
      <h2 class="card-title">
        心跳在线率 {{ data?.availability == null ? '—' : data.availability.toFixed(2) + '%' }}
      </h2>
      <p class="card-sub">
        {{ loading && !data ? '正在读取…' : '从首次记录心跳起计算，超过离线判定时间的间隔计为离线。' }}
      </p>
      <div
        v-if="data?.outages.length"
        class="outages"
      >
        <div
          v-for="gap in data.outages.slice().reverse()"
          :key="gap.start"
        >
          <span>{{ at(gap.start) }} — {{ gap.end === data.to ? '至今' : at(gap.end) }}</span>
          <strong class="text-danger">{{ formatDuration(gap.end - gap.start) }}</strong>
        </div>
      </div>
      <p
        v-else-if="data?.availability != null"
        class="text-success"
      >
        所选时间内无离线记录
      </p>
    </section>
  </div>
</template>

<style scoped>
.monitor-header { margin: 18px 0; flex-wrap: wrap; }
.monitor-grid {
  display: grid;
  gap: 14px;
  grid-template-columns: repeat(auto-fit, minmax(min(290px, 100%), 1fr));
  margin-bottom: 16px;
}
.monitor-grid .card { margin-top: 0; }
.plot {
  height: 90px;
  margin: 16px 0 8px;
  border-block: 1px solid var(--color-border);
  background: repeating-linear-gradient(0deg, transparent 0 21px, var(--color-sunken) 21px 22px);
  position: relative;
  overflow: hidden;
}
.plot i {
  position: absolute;
  bottom: 0;
  min-height: 2px;
  background: var(--color-info);
  opacity: .75;
}
.monitor-grid section:nth-child(odd) i { background: var(--color-accent); }
.plot i:hover { opacity: 1; }
.no-samples { display: grid; place-items: center; color: var(--color-text-secondary); font-size: 12px; }
.plot-scale, .outages > div { display: flex; justify-content: space-between; flex-wrap: wrap; gap: 8px; }
.plot-scale { color: var(--color-text-secondary); font-size: 11px; }
.outages { max-height: 360px; overflow: auto; }
.outages > div { padding: 12px 0; border-bottom: 1px solid var(--color-border); font-size: 13px; }
</style>
