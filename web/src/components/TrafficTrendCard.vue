<script setup lang="ts">
import { computed, onMounted, onUnmounted, ref } from 'vue'
import { errorMessage } from '@/api/http'
import type { TrafficBucket, TrafficQueryParams, TrafficSeries } from '@/api/types'
import ErrorBanner from '@/components/ErrorBanner.vue'
import TrafficChart from '@/components/TrafficChart.vue'
import LoadingSpinner from '@/components/ui/LoadingSpinner.vue'
import SegmentedControl from '@/components/ui/SegmentedControl.vue'
import { formatBytes } from '@/utils/format'

type TrendRange = '6h' | '24h' | '7d' | '30d'

const props = defineProps<{
  title: string
  subtitle: string
  load: (params: TrafficQueryParams) => Promise<TrafficSeries>
}>()

const rangeOptions: Array<{ value: TrendRange; label: string }> = [
  { value: '6h', label: '6h' },
  { value: '24h', label: '24h' },
  { value: '7d', label: '7d' },
  { value: '30d', label: '30d' },
]

const bucketByRange: Record<TrendRange, TrafficBucket> = {
  '6h': 'minute',
  '24h': 'hour',
  '7d': 'day',
  '30d': 'day',
}

const range = ref<TrendRange>('6h')
const data = ref<TrafficSeries | null>(null)
const loading = ref(false)
const error = ref('')
let requestId = 0

const totalDownload = computed(() => {
  if (!data.value) return 0
  return data.value.total_download_bytes ?? data.value.series.reduce((sum, p) => sum + p.download_bytes, 0)
})

const totalUpload = computed(() => {
  if (!data.value) return 0
  return data.value.total_upload_bytes ?? data.value.series.reduce((sum, p) => sum + p.upload_bytes, 0)
})

function toRfc3339(date: Date): string {
  return date.toISOString().replace(/\.\d+Z$/, 'Z')
}

function rangeBounds(): { from: string; to: string } {
  const to = new Date()
  const from = new Date(to)
  if (range.value === '6h') {
    from.setHours(from.getHours() - 6)
  } else if (range.value === '24h') {
    from.setHours(from.getHours() - 24)
  } else {
    from.setDate(from.getDate() - (range.value === '7d' ? 7 : 30))
  }
  return { from: toRfc3339(from), to: toRfc3339(to) }
}

async function refresh() {
  const id = ++requestId
  loading.value = true
  error.value = ''
  try {
    const bounds = rangeBounds()
    const result = await props.load({ ...bounds, bucket: bucketByRange[range.value] })
    if (id !== requestId) return
    data.value = result
  } catch (cause) {
    if (id !== requestId) return
    error.value = errorMessage(cause)
  } finally {
    if (id === requestId) loading.value = false
  }
}

function setRange(next: TrendRange) {
  if (next === range.value) return
  range.value = next
  data.value = null
  void refresh()
}

onMounted(() => {
  void refresh()
})

onUnmounted(() => {
  requestId += 1
})

defineExpose({ refresh })
</script>

<template>
  <section
    class="card trend-card"
    :aria-busy="loading"
  >
    <div class="card-head trend-head">
      <div class="trend-title">
        <h2 class="card-title">
          {{ props.title }}
        </h2>
        <span class="trend-sub">{{ props.subtitle }}</span>
      </div>
      <div class="trend-right">
        <div
          v-if="data"
          class="trend-legend"
        >
          <span class="legend-item">
            <i class="legend-swatch down" />
            下载 <strong class="num">{{ formatBytes(totalDownload) }}</strong>
          </span>
          <span class="legend-item">
            <i class="legend-swatch up" />
            上传 <strong class="num">{{ formatBytes(totalUpload) }}</strong>
          </span>
        </div>
        <SegmentedControl
          :items="rangeOptions"
          :model-value="range"
          aria-label="流量时间范围"
          @update:model-value="setRange"
        />
      </div>
    </div>

    <ErrorBanner
      v-if="error"
      :message="error"
      @dismiss="error = ''"
    />

    <div
      v-if="loading && !data"
      class="trend-loading"
    >
      <LoadingSpinner />
    </div>
    <TrafficChart
      v-else-if="data"
      :series="data.series"
      :bucket="bucketByRange[range]"
      hide-legend
    />
  </section>
</template>

<style scoped>
.trend-head {
  margin-bottom: 14px;
  flex-wrap: wrap;
}

.trend-title {
  display: flex;
  align-items: baseline;
  gap: 10px;
  min-width: 0;
  flex-wrap: wrap;
}

.trend-sub {
  font-size: 12px;
  color: var(--color-text-secondary);
}

.trend-right {
  display: flex;
  align-items: center;
  gap: 14px;
  flex-wrap: wrap;
  margin-left: auto;
}

.trend-legend {
  display: inline-flex;
  align-items: center;
  gap: 12px;
  font-size: 12px;
  color: var(--color-text-secondary);
}

.legend-item {
  display: inline-flex;
  align-items: center;
  gap: 5px;
  white-space: nowrap;
}

.legend-item strong {
  color: var(--color-text);
  font-weight: 600;
}

.legend-swatch {
  display: inline-block;
  width: 10px;
  height: 3px;
  border-radius: 2px;
}

.legend-swatch.down {
  background: var(--color-chart-down);
}

.legend-swatch.up {
  background: var(--color-chart-up);
}

.trend-loading {
  display: grid;
  place-items: center;
  min-height: 234px;
}
</style>
