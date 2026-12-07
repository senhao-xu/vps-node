<script setup lang="ts">
import { onMounted, ref, watch } from 'vue'
import { getUserTraffic } from '@/api/users'
import { errorMessage } from '@/api/http'
import type { TrafficBucket, TrafficSeries } from '@/api/types'
import ErrorBanner from '@/components/ErrorBanner.vue'
import TrafficChart from '@/components/TrafficChart.vue'
import LoadingSpinner from '@/components/ui/LoadingSpinner.vue'
import SegmentedControl from '@/components/ui/SegmentedControl.vue'
import { formatBytes } from '@/utils/format'

type RangeKey = '7d' | '30d' | '90d'

const props = defineProps<{
  userId: number
}>()

const range = ref<RangeKey>('30d')
const bucket = ref<TrafficBucket>('day')
const data = ref<TrafficSeries | null>(null)
const loading = ref(false)
const error = ref('')

const rangeOptions: Array<{ value: RangeKey; label: string }> = [
  { value: '7d', label: '近 7 天' },
  { value: '30d', label: '近 30 天' },
  { value: '90d', label: '近 90 天' },
]

const bucketOptions: Array<{ value: TrafficBucket; label: string }> = [
  { value: 'day', label: '按天' },
  { value: 'hour', label: '按小时' },
]

function toRfc3339(date: Date): string {
  return date.toISOString().replace(/\.\d+Z$/, 'Z')
}

function rangeBounds(): { from: string; to: string } {
  const to = new Date()
  const from = new Date()
  const days = range.value === '7d' ? 7 : range.value === '30d' ? 30 : 90
  from.setDate(from.getDate() - days)
  return { from: toRfc3339(from), to: toRfc3339(to) }
}

async function load() {
  loading.value = true
  error.value = ''
  try {
    const { from, to } = rangeBounds()
    data.value = await getUserTraffic(props.userId, { from, to, bucket: bucket.value })
  } catch (err) {
    error.value = errorMessage(err)
  } finally {
    loading.value = false
  }
}

watch([range, bucket], () => {
  void load()
})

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
  <div class="card">
    <div class="card-head">
      <h2 class="card-title">
        流量统计
      </h2>
      <div class="controls">
        <SegmentedControl
          v-model="range"
          :items="rangeOptions"
          aria-label="统计时间范围"
        />
        <SegmentedControl
          v-model="bucket"
          :items="bucketOptions"
          aria-label="统计粒度"
        />
      </div>
    </div>
    <ErrorBanner
      :message="error"
      @dismiss="error = ''"
    />
    <div
      v-if="data"
      class="totals"
    >
      <div class="total-item">
        <span class="total-label">
          <i class="status-dot primary" />
          上行合计
        </span>
        <strong>{{ formatBytes(data.total_upload_bytes) }}</strong>
      </div>
      <div class="total-item">
        <span class="total-label">
          <i class="status-dot purple" />
          下行合计
        </span>
        <strong>{{ formatBytes(data.total_download_bytes) }}</strong>
      </div>
      <div class="total-item">
        <span class="total-label">
          总计
        </span>
        <strong>{{ formatBytes(data.total_upload_bytes + data.total_download_bytes) }}</strong>
      </div>
    </div>
    <TrafficChart
      v-if="data"
      :series="data.series"
    />
    <div
      v-else-if="loading"
      class="loading-block"
    >
      <LoadingSpinner />
    </div>
  </div>
</template>

<style scoped>
.card-head {
  margin-bottom: var(--spacing-md);
}

.controls {
  display: flex;
  flex-wrap: wrap;
  gap: var(--spacing-sm);
}

.loading-block {
  display: flex;
  justify-content: center;
  padding: var(--spacing-lg) 0;
}

.totals {
  display: grid;
  grid-template-columns: repeat(3, minmax(0, 1fr));
  gap: 10px;
  margin-bottom: var(--spacing-md);
}

.total-item {
  display: flex;
  flex-direction: column;
  gap: 4px;
  padding: 11px 14px;
  border: 1px solid var(--color-border);
  border-radius: var(--radius-md);
  background: var(--color-surface-muted);
}

.total-label {
  display: inline-flex;
  align-items: center;
  gap: 6px;
  color: var(--color-text-secondary);
  font-size: var(--font-size-xs);
}

.total-item strong {
  font-size: 16px;
  font-weight: 720;
  font-variant-numeric: tabular-nums;
  letter-spacing: -0.01em;
}

@media (max-width: 560px) {
  .totals {
    grid-template-columns: minmax(0, 1fr);
  }

  .total-item {
    flex-direction: row;
    align-items: center;
    justify-content: space-between;
  }
}
</style>
