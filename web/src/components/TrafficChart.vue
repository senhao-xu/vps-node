<script setup lang="ts">
import { computed, ref, useId } from 'vue'
import type { TrafficBucket, TrafficPoint } from '@/api/types'
import { formatBytes, formatDateTimeShort } from '@/utils/format'

const props = withDefaults(
  defineProps<{
    series: TrafficPoint[]
    bucket?: TrafficBucket
    height?: number
    hideLegend?: boolean
  }>(),
  {
    bucket: undefined,
    height: 196,
    hideLegend: false,
  },
)

const chartId = useId()
const WIDTH = 800
const PT = 8
const PB = 4

const plotRef = ref<HTMLElement | null>(null)
const hoverIndex = ref<number | null>(null)
const tooltipStyle = ref<Record<string, string>>({})

const hasData = computed(() =>
  props.series.some((p) => p.upload_bytes > 0 || p.download_bytes > 0),
)

// A single data point renders as a degenerate `M x,y` path (invisible); mark
// it so the template can draw visible dots instead of a blank chart.
const singlePoint = computed(() => props.series.length === 1)

const totals = computed(() => {
  let upload = 0
  let download = 0
  for (const p of props.series) {
    upload += p.upload_bytes
    download += p.download_bytes
  }
  return { upload, download }
})

const maxValue = computed(() => {
  if (props.series.length === 0) return 1
  const peak = Math.max(
    ...props.series.map((p) => Math.max(p.download_bytes, p.upload_bytes)),
    1,
  )
  return peak * 1.15
})

function pad(n: number): string {
  return String(n).padStart(2, '0')
}

function formatBucketLabel(iso: string | undefined): string {
  if (!iso) return '—'
  if (props.bucket === 'day') {
    const d = new Date(iso)
    if (!Number.isNaN(d.getTime())) {
      return `${pad(d.getUTCMonth() + 1)}-${pad(d.getUTCDate())}`
    }
  }
  if (props.bucket === 'minute') {
    const d = new Date(iso)
    if (!Number.isNaN(d.getTime())) {
      return `${pad(d.getHours())}:${pad(d.getMinutes())}`
    }
  }
  if (props.bucket === 'hour') {
    const d = new Date(iso)
    if (!Number.isNaN(d.getTime())) {
      return `${pad(d.getHours())}:00`
    }
  }
  return formatDateTimeShort(iso)
}

function formatTooltipTime(iso: string): string {
  if (props.bucket === 'day') {
    const d = new Date(iso)
    if (!Number.isNaN(d.getTime())) {
      return `${d.getUTCFullYear()}-${pad(d.getUTCMonth() + 1)}-${pad(d.getUTCDate())}`
    }
  }
  return formatDateTimeShort(iso)
}

function xAt(index: number): number {
  const len = props.series.length
  if (len <= 1) return WIDTH / 2
  return (index / (len - 1)) * WIDTH
}

function yAt(value: number): number {
  const usable = props.height - PT - PB
  return PT + (1 - value / maxValue.value) * usable
}

function buildLine(key: 'download_bytes' | 'upload_bytes'): string {
  return props.series
    .map((p, i) => `${i === 0 ? 'M' : 'L'}${xAt(i).toFixed(1)},${yAt(p[key]).toFixed(1)}`)
    .join('')
}

function buildArea(key: 'download_bytes' | 'upload_bytes'): string {
  if (props.series.length === 0) return ''
  const baseY = props.height - PB
  const firstX = xAt(0).toFixed(1)
  const lastX = xAt(props.series.length - 1).toFixed(1)
  return `${buildLine(key)}L${lastX},${baseY}L${firstX},${baseY}Z`
}

const downloadLine = computed(() => buildLine('download_bytes'))
const downloadArea = computed(() => buildArea('download_bytes'))
const uploadLine = computed(() => buildLine('upload_bytes'))
const uploadArea = computed(() => buildArea('upload_bytes'))

const yTicks = computed(() => [1, 0.75, 0.5, 0.25, 0].map((f) => maxValue.value * f))

const xLabels = computed(() => {
  const len = props.series.length
  if (len === 0) return []
  const maxLabels = 7
  if (len <= maxLabels) {
    return props.series.map((p, i) => ({
      index: i,
      label: formatBucketLabel(p.bucket_start),
    }))
  }
  const result: Array<{ index: number; label: string }> = []
  for (let i = 0; i < maxLabels; i += 1) {
    const idx = Math.round((i / (maxLabels - 1)) * (len - 1))
    if (result.length === 0 || result[result.length - 1]?.index !== idx) {
      result.push({
        index: idx,
        label: formatBucketLabel(props.series[idx]?.bucket_start),
      })
    }
  }
  return result
})

const activePoint = computed(() =>
  hoverIndex.value !== null ? (props.series[hoverIndex.value] ?? null) : null,
)

const cursorX = computed(() =>
  hoverIndex.value !== null ? xAt(hoverIndex.value) : 0,
)

/** Tooltip footprint estimate used to keep it inside the viewport. */
const TOOLTIP_WIDTH = 190
const TOOLTIP_HEIGHT = 110

function tooltipPosition(clientX: number, clientY: number): { left: string; top: string } {
  const left = Math.max(12, Math.min(clientX + 14, window.innerWidth - TOOLTIP_WIDTH))
  // Clamp both edges: near the bottom of the viewport the tooltip would
  // otherwise be cut off by the window edge.
  const maxTop = Math.max(12, window.innerHeight - TOOLTIP_HEIGHT)
  const top = Math.min(Math.max(clientY - 12, 12), maxTop)
  return { left: `${Math.round(left)}px`, top: `${Math.round(top)}px` }
}

function onMouseMove(event: MouseEvent) {
  const el = plotRef.value
  if (!el || props.series.length === 0) return
  const rect = el.getBoundingClientRect()
  if (rect.width <= 0) return
  const ratio = (event.clientX - rect.left) / rect.width
  const rawIdx = Math.round(ratio * Math.max(props.series.length - 1, 1))
  hoverIndex.value = Math.max(0, Math.min(props.series.length - 1, rawIdx))
  tooltipStyle.value = tooltipPosition(event.clientX, event.clientY)
}

function onMouseLeave() {
  hoverIndex.value = null
}
</script>

<template>
  <div class="signal-chart">
    <div
      v-if="!props.hideLegend"
      class="chart-legend"
    >
      <span class="legend-item">
        <i class="legend-swatch down" />
        下载 <strong class="mono">{{ formatBytes(totals.download) }}</strong>
      </span>
      <span class="legend-item">
        <i class="legend-swatch up" />
        上传 <strong class="mono">{{ formatBytes(totals.upload) }}</strong>
      </span>
    </div>

    <div
      v-if="props.series.length === 0 || !hasData"
      class="empty-chart"
      :style="{ minHeight: `${props.height + 24}px` }"
    >
      所选时间范围内暂无流量数据
    </div>

    <div
      v-else
      class="chart-frame"
    >
      <div
        class="y-axis mono"
        :style="{ height: `${props.height}px` }"
        aria-hidden="true"
      >
        <span
          v-for="(tick, idx) in yTicks"
          :key="idx"
        >{{ idx === yTicks.length - 1 ? '0' : formatBytes(tick) }}</span>
      </div>

      <div class="plot-col">
        <div
          ref="plotRef"
          class="svg-wrap"
        >
          <svg
            class="svg"
            :viewBox="`0 0 ${WIDTH} ${props.height}`"
            preserveAspectRatio="none"
            :style="{ height: `${props.height}px` }"
            role="img"
            aria-label="流量趋势面积图"
            @mousemove="onMouseMove"
            @mouseleave="onMouseLeave"
          >
            <defs>
              <linearGradient
                :id="`grad-down-${chartId}`"
                x1="0"
                x2="0"
                y1="0"
                y2="1"
              >
                <stop
                  offset="0%"
                  stop-color="var(--color-chart-down)"
                  stop-opacity="0.16"
                />
                <stop
                  offset="100%"
                  stop-color="var(--color-chart-down)"
                  stop-opacity="0"
                />
              </linearGradient>
              <linearGradient
                :id="`grad-up-${chartId}`"
                x1="0"
                x2="0"
                y1="0"
                y2="1"
              >
                <stop
                  offset="0%"
                  stop-color="var(--color-chart-up)"
                  stop-opacity="0.24"
                />
                <stop
                  offset="100%"
                  stop-color="var(--color-chart-up)"
                  stop-opacity="0"
                />
              </linearGradient>
            </defs>

            <line
              v-for="(tick, idx) in yTicks"
              :key="idx"
              x1="0"
              :x2="WIDTH"
              :y1="yAt(tick)"
              :y2="yAt(tick)"
              class="grid-line"
              :stroke-dasharray="idx === yTicks.length - 1 ? '' : '3 4'"
              vector-effect="non-scaling-stroke"
            />

            <path
              :d="downloadArea"
              :fill="`url(#grad-down-${chartId})`"
            />
            <path
              :d="downloadLine"
              fill="none"
              stroke="var(--color-chart-down)"
              stroke-width="1.8"
              vector-effect="non-scaling-stroke"
            />
            <path
              :d="uploadArea"
              :fill="`url(#grad-up-${chartId})`"
            />
            <path
              :d="uploadLine"
              fill="none"
              stroke="var(--color-chart-up)"
              stroke-width="1.8"
              vector-effect="non-scaling-stroke"
            />

            <!-- A lone bucket has no line to draw; show its values as dots. -->
            <template v-if="singlePoint">
              <circle
                :cx="xAt(0)"
                :cy="yAt(props.series[0]?.download_bytes ?? 0)"
                r="4"
                class="point-dot"
                fill="var(--color-chart-down)"
              />
              <circle
                :cx="xAt(0)"
                :cy="yAt(props.series[0]?.upload_bytes ?? 0)"
                r="4"
                class="point-dot"
                fill="var(--color-chart-up)"
              />
            </template>

            <line
              v-if="hoverIndex !== null"
              :x1="cursorX"
              :x2="cursorX"
              :y1="PT"
              :y2="props.height - PB"
              class="cursor-line"
              vector-effect="non-scaling-stroke"
            />
          </svg>
        </div>

        <div
          class="x-axis mono"
          aria-hidden="true"
        >
          <span
            v-for="item in xLabels"
            :key="item.index"
          >{{ item.label }}</span>
        </div>
      </div>

      <Teleport to="body">
        <div
          v-if="activePoint"
          class="chart-tooltip mono"
          :style="tooltipStyle"
        >
          <div class="tip-time">
            {{ formatTooltipTime(activePoint.bucket_start) }}
          </div>
          <div>↓ 下载 {{ formatBytes(activePoint.download_bytes) }}</div>
          <div>↑ 上传 {{ formatBytes(activePoint.upload_bytes) }}</div>
        </div>
      </Teleport>
    </div>
  </div>
</template>

<style scoped>
.signal-chart {
  display: flex;
  flex-direction: column;
  gap: 10px;
}

.chart-legend {
  display: flex;
  align-items: center;
  gap: 16px;
  font-size: 12px;
  color: var(--color-text-secondary);
}

.legend-item {
  display: inline-flex;
  align-items: center;
  gap: 6px;
}

.legend-item strong {
  color: var(--color-text);
  font-weight: 600;
}

.legend-swatch {
  width: 10px;
  height: 3px;
  border-radius: 2px;
  display: inline-block;
}

.legend-swatch.down {
  background: var(--color-chart-down);
}

.legend-swatch.up {
  background: var(--color-chart-up);
}

.chart-frame {
  display: grid;
  grid-template-columns: auto minmax(0, 1fr);
  gap: 8px;
  align-items: start;
}

.y-axis {
  display: flex;
  flex-direction: column;
  justify-content: space-between;
  padding: 2px 0;
  text-align: right;
  font-size: 10.5px;
  line-height: 1;
  color: var(--color-text-faint);
  user-select: none;
  white-space: nowrap;
}

.plot-col {
  min-width: 0;
  display: flex;
  flex-direction: column;
  gap: 6px;
}

.svg-wrap {
  position: relative;
}

.svg {
  width: 100%;
  display: block;
}

.grid-line {
  stroke: var(--color-border);
  stroke-width: 1;
}

.cursor-line {
  stroke: var(--color-text);
  stroke-opacity: 0.35;
  stroke-width: 1;
}

.point-dot {
  stroke: var(--color-surface);
  stroke-width: 1.5;
}

.x-axis {
  display: flex;
  justify-content: space-between;
  gap: 8px;
  font-size: 10.5px;
  color: var(--color-text-faint);
  user-select: none;
  white-space: nowrap;
  overflow: hidden;
}

.chart-tooltip {
  position: fixed;
  z-index: 350;
  pointer-events: none;
  padding: 7px 10px;
  border-radius: var(--radius-sm);
  background: var(--color-primary);
  color: var(--color-on-primary);
  font-size: 11.5px;
  line-height: 1.6;
  box-shadow: var(--shadow-dialog);
}

.tip-time {
  opacity: 0.72;
  margin-bottom: 2px;
}

.empty-chart {
  display: grid;
  place-items: center;
  color: var(--color-text-secondary);
  font-size: 13px;
}
</style>
