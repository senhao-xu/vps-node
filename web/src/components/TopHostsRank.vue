<script setup lang="ts">
import { computed } from 'vue'
import { ChevronRight, Globe, X } from 'lucide-vue-next'
import type { TopHost } from '@/api/types'
import EmptyState from '@/components/ui/EmptyState.vue'
import { formatBytes } from '@/utils/format'

export type TopHostMetric = 'traffic' | 'hits'
export type TopHostRange = '1' | '7' | '30'

const props = withDefaults(
  defineProps<{
    items: TopHost[]
    metric: TopHostMetric
    rangeDays: number
    loading?: boolean
    layout?: 'list' | 'grid'
    /** 当前生效的行键，与行的 dest_host 比较；合并的服务行是占位键 "service:<key>"。 */
    activeKey?: string
    skeletonRows?: number
    emptyTitle?: string
    emptyHint?: string
    showDrillCue?: boolean
  }>(),
  {
    loading: false,
    layout: 'list',
    activeKey: '',
    skeletonRows: 6,
    emptyTitle: '暂无站点聚合数据',
    emptyHint: undefined,
    showDrillCue: false,
  },
)

const emit = defineEmits<{
  (e: 'select', host: TopHost): void
}>()

// 合并的服务行在 title 里最多列出的成员 IP 数。
const MEMBER_TITLE_LIMIT = 20

const totals = computed(() => {
  let upload = 0
  let download = 0
  let total = 0
  let hits = 0
  for (const host of props.items) {
    upload += host.upload
    download += host.download
    total += host.total
    hits += host.hits
  }
  const downPct = total > 0 ? Math.min(100, Math.max(0, (download / total) * 100)) : 0
  const upPct = total > 0 ? Math.max(0, 100 - downPct) : 0
  return { upload, download, total, hits, downPct, upPct }
})

const maxValue = computed(() => {
  if (props.items.length === 0) return 0
  return Math.max(
    ...props.items.map((host) => (props.metric === 'traffic' ? host.total : host.hits)),
    0,
  )
})

const gridRows = computed(() => Math.max(1, Math.ceil(props.items.length / 2)))

// 1 天的窗口在文案上读作「当天」，其余范围保持「近 N 天」。
const rangeLabel = computed(() => (props.rangeDays <= 1 ? '当天' : `近 ${props.rangeDays} 天`))

function clamp(v: number): number {
  if (!Number.isFinite(v)) return 0
  return Math.min(100, Math.max(0, v))
}

function barPercent(host: TopHost): number {
  const max = maxValue.value
  const val = props.metric === 'traffic' ? host.total : host.hits
  if (max <= 0 || val <= 0) return 0
  return Math.max(4, clamp((val / max) * 100))
}

function uploadRatio(host: TopHost): number {
  if (host.total <= 0) return 0
  return clamp((host.upload / host.total) * 100)
}

function formatShare(value: number, sum: number): string {
  if (sum <= 0 || value <= 0) return ''
  const pct = (value / sum) * 100
  if (pct < 0.1) return '<0.1%'
  return pct >= 10 ? `${pct.toFixed(0)}%` : `${pct.toFixed(1)}%`
}

function hostShare(host: TopHost): string {
  if (props.metric === 'traffic') {
    return formatShare(host.total, totals.value.total)
  }
  return formatShare(host.hits, totals.value.hits)
}

function shareTooltip(host: TopHost): string {
  const share = hostShare(host)
  if (!share) return ''
  const dim = props.metric === 'traffic' ? '流量' : '次数'
  return `占前 ${props.items.length} 站点${dim} ${share}`
}

// 合并的服务行显示服务名；此时 dest_host 是占位键，不能直接给用户看。
function displayName(host: TopHost): string {
  return host.service ?? host.dest_host
}

// 合并的服务行的成员 IP 数；普通行为 0。
function memberCount(host: TopHost): number {
  return host.service_key ? host.hosts?.length ?? 0 : 0
}

function memberTitle(host: TopHost): string {
  const hosts = host.hosts ?? []
  const shown = hosts.slice(0, MEMBER_TITLE_LIMIT)
  if (hosts.length > shown.length) shown.push(`……其余 ${hosts.length - shown.length} 个未列出`)
  return `包含的 IP：\n${shown.join('\n')}`
}

function hostTooltip(host: TopHost): string {
  const parts = [displayName(host), `${host.hits.toLocaleString()} 次`]
  if (host.total > 0) {
    parts.push(`合计 ${formatBytes(host.total)}（↓ ${formatBytes(host.download)} / ↑ ${formatBytes(host.upload)}）`)
  } else {
    parts.push('暂无字节统计')
  }
  return parts.join(' · ')
}

function rankTier(index: number): string {
  if (index === 0) return 'top-1'
  if (index <= 2) return 'top-3'
  return 'rest'
}

function isActive(host: TopHost): boolean {
  return Boolean(props.activeKey && props.activeKey === host.dest_host)
}
</script>

<template>
  <div
    class="top-hosts"
    :class="[`layout-${props.layout}`, { refreshing: props.loading && props.items.length > 0 }]"
  >
    <div
      v-if="props.loading && props.items.length === 0"
      class="skeleton-wrap"
      role="status"
      aria-label="正在加载站点排行"
    >
      <div
        class="summary-skeleton"
        :class="props.layout"
      >
        <span
          v-for="n in props.layout === 'grid' ? 3 : 2"
          :key="n"
          class="skeleton summary-skel-box"
        />
      </div>
      <div
        class="rows-skeleton"
        :class="props.layout"
      >
        <span
          v-for="n in props.skeletonRows"
          :key="n"
          class="skeleton row-skel"
        />
      </div>
    </div>

    <div
      v-else-if="props.items.length === 0"
      class="empty-wrap"
    >
      <EmptyState
        :icon="Globe"
        :title="props.emptyTitle"
        :hint="props.emptyHint"
      />
    </div>

    <template v-else>
      <!-- Summary strip -->
      <div
        v-if="props.layout === 'list'"
        class="summary-strip list"
      >
        <div
          class="sum-cell"
          :class="{ focused: props.metric === 'traffic' }"
        >
          <div class="sum-head">
            <span class="sum-label">Top {{ props.items.length }} 流量</span>
            <span
              v-if="totals.total > 0"
              class="sum-legend"
              title="深色下载 / 橙色上传"
            >
              <i class="swatch down" />
              <i class="swatch up" />
            </span>
          </div>
          <div class="sum-val mono">
            {{ formatBytes(totals.total) }}
          </div>
          <div class="sum-sub mono">
            <template v-if="totals.total > 0">
              <span>↓ {{ formatBytes(totals.download) }}</span>
              <span class="sep">·</span>
              <span>↑ {{ formatBytes(totals.upload) }}</span>
            </template>
            <template v-else>
              暂无字节统计
            </template>
          </div>
          <div
            v-if="totals.total > 0"
            class="sum-ratio"
            aria-hidden="true"
          >
            <i
              class="seg-down"
              :style="{ width: `${totals.downPct}%` }"
            />
            <i
              class="seg-up"
              :style="{ width: `${totals.upPct}%` }"
            />
          </div>
        </div>

        <div
          class="sum-cell"
          :class="{ focused: props.metric === 'hits' }"
        >
          <div class="sum-head">
            <span class="sum-label">Top {{ props.items.length }} 次数</span>
          </div>
          <div class="sum-val mono">
            {{ totals.hits.toLocaleString() }}
            <span class="sum-unit">次</span>
          </div>
          <div class="sum-sub">
            {{ rangeLabel }}
          </div>
        </div>
      </div>

      <div
        v-else
        class="summary-strip grid"
      >
        <div
          class="sum-cell"
          :class="{ focused: props.metric === 'traffic' }"
        >
          <div class="sum-head">
            <span class="sum-label">Top {{ props.items.length }} 流量合计</span>
            <span class="sum-tag mono">{{ rangeLabel }}</span>
          </div>
          <div class="sum-val mono">
            {{ formatBytes(totals.total) }}
          </div>
          <div
            v-if="totals.total > 0"
            class="sum-ratio wide"
            aria-hidden="true"
          >
            <i
              class="seg-down"
              :style="{ width: `${totals.downPct}%` }"
            />
            <i
              class="seg-up"
              :style="{ width: `${totals.upPct}%` }"
            />
          </div>
          <div
            v-else
            class="sum-sub"
          >
            该时间范围暂无字节统计
          </div>
        </div>

        <div class="sum-cell">
          <div class="sum-head">
            <span class="sum-label">上下行构成</span>
          </div>
          <div class="sum-split-vals mono">
            <span class="split-pair">
              <i class="swatch down" />
              ↓ {{ formatBytes(totals.download) }}
            </span>
            <span class="split-pair">
              <i class="swatch up" />
              ↑ {{ formatBytes(totals.upload) }}
            </span>
          </div>
          <div class="sum-sub mono">
            <template v-if="totals.total > 0">
              下载 {{ totals.downPct.toFixed(0) }}% · 上传 {{ totals.upPct.toFixed(0) }}%
            </template>
            <template v-else>
              下载 — · 上传 —
            </template>
          </div>
        </div>

        <div
          class="sum-cell"
          :class="{ focused: props.metric === 'hits' }"
        >
          <div class="sum-head">
            <span class="sum-label">Top {{ props.items.length }} 连接次数</span>
          </div>
          <div class="sum-val mono">
            {{ totals.hits.toLocaleString() }}
            <span class="sum-unit">次</span>
          </div>
          <div class="sum-sub">
            覆盖 {{ props.items.length }} 个热门站点
          </div>
        </div>
      </div>

      <!-- Ranked host list / 2-column grid -->
      <ol
        class="host-list"
        :class="props.layout"
        :style="props.layout === 'grid' ? { '--grid-rows': String(gridRows) } : undefined"
      >
        <li
          v-for="(host, index) in props.items"
          :key="host.dest_host"
          class="host-item"
        >
          <button
            type="button"
            class="host-btn"
            :class="[props.layout, { active: isActive(host) }]"
            :aria-pressed="isActive(host)"
            :title="hostTooltip(host)"
            @click="emit('select', host)"
          >
            <div class="host-head">
              <span
                class="rank-badge mono"
                :class="rankTier(index)"
                aria-hidden="true"
              >{{ String(index + 1).padStart(2, '0') }}</span>
              <span class="host-name mono">{{ displayName(host) }}</span>
              <span
                v-if="isActive(host)"
                class="active-pill"
              >
                筛选中
                <X :size="10" />
              </span>
              <span
                class="host-primary mono"
                :class="{ muted: props.metric === 'traffic' && host.total === 0 }"
              >
                <template v-if="props.metric === 'traffic'">
                  {{ formatBytes(host.total) }}
                </template>
                <template v-else>
                  {{ host.hits.toLocaleString() }}<span class="primary-unit">次</span>
                </template>
              </span>
              <ChevronRight
                v-if="props.showDrillCue && !isActive(host)"
                :size="13"
                class="drill-icon"
                aria-hidden="true"
              />
            </div>

            <div class="host-bar-track">
              <div
                v-if="props.metric === 'traffic' && host.total > 0"
                class="host-bar-split"
                :style="{ width: `${barPercent(host)}%` }"
              >
                <i
                  class="seg-down"
                  :style="{ width: `${100 - uploadRatio(host)}%` }"
                />
                <i
                  class="seg-up"
                  :style="{ width: `${uploadRatio(host)}%` }"
                />
              </div>
              <div
                v-else-if="props.metric === 'hits' && host.hits > 0"
                class="host-bar-hits"
                :style="{ width: `${barPercent(host)}%` }"
              />
            </div>

            <div class="host-meta">
              <span class="meta-left mono">
                <template v-if="props.metric === 'traffic'">
                  <span>{{ host.hits.toLocaleString() }} 次</span>
                  <template v-if="host.total > 0">
                    <span class="sep">·</span>
                    <span>↓ {{ formatBytes(host.download) }}</span>
                    <span class="sep">·</span>
                    <span>↑ {{ formatBytes(host.upload) }}</span>
                  </template>
                  <template v-else>
                    <span class="sep">·</span>
                    <span>无字节记录</span>
                  </template>
                </template>
                <template v-else>
                  <template v-if="host.total > 0">
                    <span>流量 {{ formatBytes(host.total) }}</span>
                    <template v-if="props.layout === 'grid'">
                      <span class="sep">·</span>
                      <span>↓ {{ formatBytes(host.download) }}</span>
                      <span class="sep">·</span>
                      <span>↑ {{ formatBytes(host.upload) }}</span>
                    </template>
                  </template>
                  <template v-else>
                    <span>暂无流量统计</span>
                  </template>
                </template>
              </span>
              <span
                v-if="memberCount(host) > 0"
                class="meta-members mono"
                :title="memberTitle(host)"
              >{{ memberCount(host) }} 个 IP</span>
              <span
                v-if="hostShare(host)"
                class="meta-share mono"
                :title="shareTooltip(host)"
              >{{ hostShare(host) }}</span>
            </div>
          </button>
        </li>
      </ol>
    </template>
  </div>
</template>

<style scoped>
.top-hosts {
  display: flex;
  flex-direction: column;
  gap: 12px;
  min-width: 0;
  transition: opacity 0.16s ease;
}

.top-hosts.refreshing {
  opacity: 0.6;
}

.skeleton-wrap {
  display: flex;
  flex-direction: column;
  gap: 12px;
}

.summary-skeleton {
  display: grid;
  gap: 8px;
}

.summary-skeleton.list {
  grid-template-columns: minmax(0, 1.35fr) minmax(0, 1fr);
}

.summary-skeleton.grid {
  grid-template-columns: repeat(3, minmax(0, 1fr));
}

.summary-skel-box {
  height: 68px;
}

.rows-skeleton {
  display: grid;
  gap: 8px;
}

.rows-skeleton.list {
  grid-template-columns: minmax(0, 1fr);
}

.rows-skeleton.grid {
  grid-template-columns: repeat(2, minmax(0, 1fr));
}

.row-skel {
  height: 58px;
}

.empty-wrap {
  border: 1px dashed var(--color-border);
  border-radius: var(--radius-md);
  background: var(--color-surface-muted);
}

/* Summary Strip */
.summary-strip {
  display: grid;
  gap: 8px;
}

.summary-strip.list {
  grid-template-columns: minmax(0, 1.35fr) minmax(0, 1fr);
}

.summary-strip.grid {
  grid-template-columns: repeat(3, minmax(0, 1fr));
  gap: 10px;
}

.sum-cell {
  display: flex;
  flex-direction: column;
  gap: 4px;
  min-width: 0;
  padding: 9px 11px;
  border: 1px solid var(--color-border);
  border-radius: var(--radius-md);
  background: var(--color-surface-muted);
  transition: border-color 0.14s ease, background-color 0.14s ease;
}

.sum-cell.focused {
  border-color: var(--color-border-strong);
  background: var(--color-surface);
  box-shadow: var(--shadow-sm);
}

.sum-head {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 6px;
}

.sum-label {
  font-size: 11px;
  font-weight: 560;
  color: var(--color-text-secondary);
  white-space: nowrap;
}

.sum-tag {
  font-size: 10.5px;
  color: var(--color-text-faint);
}

.sum-legend {
  display: inline-flex;
  align-items: center;
  gap: 4px;
}

.swatch {
  display: inline-block;
  flex: none;
  width: 7px;
  height: 7px;
  border-radius: 2px;
}

.swatch.down {
  background: var(--color-chart-down);
}

.swatch.up {
  background: var(--color-chart-up);
}

.sum-val {
  font-size: 15px;
  font-weight: 700;
  line-height: 1.25;
  color: var(--color-text);
  white-space: nowrap;
  overflow: hidden;
  text-overflow: ellipsis;
}

.sum-unit {
  margin-left: 2px;
  font-family: var(--font-family);
  font-size: 11px;
  font-weight: 500;
  color: var(--color-text-secondary);
}

.sum-split-vals {
  display: flex;
  align-items: center;
  flex-wrap: wrap;
  gap: 4px 12px;
  font-size: 13.5px;
  font-weight: 650;
  line-height: 1.35;
  color: var(--color-text);
}

.split-pair {
  display: inline-flex;
  align-items: center;
  gap: 5px;
  white-space: nowrap;
}

.sum-sub {
  display: flex;
  align-items: center;
  gap: 4px;
  font-size: 11px;
  color: var(--color-text-secondary);
  white-space: nowrap;
  overflow: hidden;
  text-overflow: ellipsis;
}

.sum-ratio {
  display: flex;
  height: 3px;
  margin-top: 2px;
  border-radius: var(--radius-full);
  background: var(--color-sunken);
  overflow: hidden;
}

.sum-ratio.wide {
  height: 4px;
  margin-top: 4px;
}

/* Ranked Host List & Grid */
.host-list {
  display: grid;
  margin: 0;
  padding: 0;
  list-style: none;
}

.host-list.list {
  grid-template-columns: minmax(0, 1fr);
  gap: 2px;
}

.host-list.grid {
  grid-template-columns: repeat(2, minmax(0, 1fr));
  grid-template-rows: repeat(var(--grid-rows, 5), auto);
  grid-auto-flow: column;
  gap: 10px;
}

.host-item {
  min-width: 0;
}

.host-btn {
  display: flex;
  flex-direction: column;
  gap: 6px;
  width: 100%;
  min-width: 0;
  border: 1px solid transparent;
  border-radius: var(--radius-md);
  background: transparent;
  color: var(--color-text);
  text-align: left;
  cursor: pointer;
  transition: background-color 0.14s ease, border-color 0.14s ease, box-shadow 0.14s ease;
}

.host-btn.list {
  padding: 8px 9px;
}

.host-btn.list:hover {
  background: var(--color-surface-muted);
  border-color: var(--color-border);
}

.host-btn.grid {
  padding: 10px 12px;
  border-color: var(--color-border);
  background: var(--color-surface);
}

.host-btn.grid:hover {
  border-color: var(--color-border-strong);
  background: var(--color-surface-muted);
}

.host-btn.active {
  border-color: var(--color-accent-border);
  background: var(--color-accent-soft);
}

.host-btn.active:hover {
  border-color: var(--color-accent);
  background: var(--color-accent-soft);
}

.host-head {
  display: flex;
  align-items: center;
  gap: 7px;
  min-width: 0;
}

.rank-badge {
  display: inline-grid;
  place-items: center;
  flex: none;
  min-width: 21px;
  height: 19px;
  padding: 0 4px;
  border-radius: var(--radius-xs);
  font-size: 10.5px;
  font-weight: 700;
  line-height: 1;
}

.rank-badge.top-1 {
  background: var(--color-accent);
  color: var(--color-on-accent);
}

.rank-badge.top-3 {
  background: var(--color-primary);
  color: var(--color-on-primary);
}

.rank-badge.rest {
  background: var(--color-sunken);
  color: var(--color-text-secondary);
}

.host-name {
  flex: 1;
  min-width: 0;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
  font-size: 12.5px;
  font-weight: 560;
  color: var(--color-text);
}

.active-pill {
  display: inline-flex;
  align-items: center;
  gap: 2px;
  flex: none;
  height: 18px;
  padding: 0 5px;
  border-radius: var(--radius-full);
  background: var(--color-accent);
  color: var(--color-on-accent);
  font-size: 10px;
  font-weight: 600;
  line-height: 1;
}

.host-primary {
  flex: none;
  font-size: 12.5px;
  font-weight: 650;
  color: var(--color-text);
  white-space: nowrap;
}

.host-primary.muted {
  color: var(--color-text-secondary);
  font-weight: 500;
}

.primary-unit {
  margin-left: 2px;
  font-family: var(--font-family);
  font-size: 11px;
  font-weight: 500;
  color: var(--color-text-secondary);
}

.drill-icon {
  flex: none;
  color: var(--color-text-faint);
  transition: transform 0.14s ease, color 0.14s ease;
}

.host-btn:hover .drill-icon {
  color: var(--color-accent);
  transform: translateX(2px);
}

/* Progress Bar */
.host-bar-track {
  height: 5px;
  border-radius: var(--radius-full);
  background: var(--color-sunken);
  overflow: hidden;
}

.host-btn.active .host-bar-track {
  background: var(--color-surface);
}

.host-bar-split {
  display: flex;
  height: 100%;
  border-radius: var(--radius-full);
  overflow: hidden;
  transition: width 0.2s ease;
}

.seg-down {
  display: block;
  height: 100%;
  background: var(--color-chart-down);
}

.seg-up {
  display: block;
  height: 100%;
  background: var(--color-chart-up);
}

.host-bar-hits {
  height: 100%;
  border-radius: var(--radius-full);
  background: var(--color-accent);
  transition: width 0.2s ease;
}

/* Meta Row */
.host-meta {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
  font-size: 11px;
  line-height: 1.3;
  color: var(--color-text-secondary);
}

.meta-left {
  display: block;
  flex: 1;
  min-width: 0;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.sep {
  margin: 0 4px;
  color: var(--color-text-faint);
}

.meta-share {
  flex: none;
  font-size: 11px;
  font-weight: 560;
  color: var(--color-text-faint);
}

/* 合并的服务行：成员 IP 数量，title 列出成员 */
.meta-members {
  flex: none;
  font-size: 11px;
  font-weight: 560;
  color: var(--color-text-secondary);
  white-space: nowrap;
  cursor: help;
}

.host-btn.active .meta-share,
.host-btn.active .meta-members {
  color: var(--color-accent);
}

@media (max-width: 860px) {
  .host-list.grid {
    grid-template-columns: minmax(0, 1fr);
    grid-template-rows: auto;
    grid-auto-flow: row;
  }

  .rows-skeleton.grid {
    grid-template-columns: minmax(0, 1fr);
  }
}

@media (max-width: 720px) {
  .summary-strip.grid,
  .summary-skeleton.grid {
    grid-template-columns: minmax(0, 1fr);
  }
}
</style>
