<script setup lang="ts">
import { onMounted, onUnmounted, ref, watch } from 'vue'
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

let loadSeq = 0

async function load() {
  const seq = ++loadSeq
  loading.value = true
  error.value = ''
  try {
    const { from, to } = rangeBounds()
    const result = await getUserTraffic(props.userId, { from, to, bucket: bucket.value })
    if (seq !== loadSeq) return
    data.value = result
  } catch (err) {
    if (seq !== loadSeq) return
    error.value = errorMessage(err)
  } finally {
    if (seq === loadSeq) loading.value = false
  }
}

watch([range, bucket], () => {
  // The old series was fetched with the previous bucket; keeping it around
  // would format the same timestamps under the new granularity until the
  // request lands.
  data.value = null
  void load()
})

watch(
  () => props.userId,
  () => {
    data.value = null
    void load()
  },
)

onMounted(() => {
  void load()
})

onUnmounted(() => {
  loadSeq += 1
})
</script>

<template>
  <section class="card">
    <div class="card-head">
      <div class="title-inline">
        <h2 class="card-title">
          流量统计
        </h2>
        <span
          v-if="data"
          class="card-sub"
        >合计 <strong class="num">{{ formatBytes(data.total_upload_bytes + data.total_download_bytes) }}</strong></span>
      </div>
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
    <TrafficChart
      v-if="data"
      :series="data.series"
      :bucket="bucket"
    />
    <div
      v-else-if="loading"
      class="loading-block"
    >
      <LoadingSpinner />
    </div>
  </section>
</template>

<style scoped>
.card-head {
  margin-bottom: 14px;
}

.title-inline {
  display: flex;
  align-items: baseline;
  gap: 10px;
  min-width: 0;
  flex-wrap: wrap;
}

.title-inline strong {
  color: var(--color-text);
  font-weight: 600;
}

.controls {
  display: flex;
  flex-wrap: wrap;
  gap: var(--spacing-sm);
}

.loading-block {
  display: flex;
  justify-content: center;
  padding: 56px 0;
}
</style>
