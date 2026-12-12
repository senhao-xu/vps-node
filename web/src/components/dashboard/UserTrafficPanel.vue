<script setup lang="ts">
import { computed } from 'vue'
import { ChevronRight } from 'lucide-vue-next'
import type {
  DashboardUserNodeTraffic,
  DashboardUserTrafficItem,
  DashboardUserTrafficRange,
} from '@/api/types'
import DataTable, { type Column } from '@/components/DataTable.vue'
import ErrorBanner from '@/components/ErrorBanner.vue'
import ProgressBar from '@/components/ProgressBar.vue'
import StatusBadge from '@/components/StatusBadge.vue'
import SearchInput from '@/components/ui/SearchInput.vue'
import SegmentedControl from '@/components/ui/SegmentedControl.vue'
import type { NodeBreakdownEntry, TrafficSortKey } from '@/composables/useUserTraffic'
import { avatarColor, nameInitials } from '@/utils/avatar'
import { formatBytes } from '@/utils/format'
import { userStatusInfo } from '@/utils/labels'

const props = defineProps<{
  range: DashboardUserTrafficRange
  rows: DashboardUserTrafficItem[]
  nodeBreakdown: Map<number, NodeBreakdownEntry>
  totals: { upload: number; download: number; total: number }
  totalUserCount: number
  query: string
  sortKey: TrafficSortKey
  sortDir: 'asc' | 'desc'
  loading: boolean
  initialLoading: boolean
  error: string
  expandedUsers: Set<number>
  allVisibleExpanded: boolean
}>()

const emit = defineEmits<{
  (e: 'update:query', value: string): void
  (e: 'change-range', range: DashboardUserTrafficRange): void
  (e: 'sort', key: string): void
  (e: 'toggle-expand', userId: number): void
  (e: 'toggle-all'): void
  (e: 'dismiss-error'): void
}>()

const trafficRangeOptions: Array<{ value: DashboardUserTrafficRange; label: string }> = [
  { value: 'today', label: '今日' },
  { value: 'total', label: '累计' },
]

const trafficColumns = computed<Column[]>(() => [
  { key: 'username', label: '用户', sortable: true },
  { key: 'status', label: '状态', width: '100px' },
  { key: 'upload_bytes', label: '上传', align: 'right', width: '12%', sortable: true },
  { key: 'download_bytes', label: '下载', align: 'right', width: '12%', sortable: true },
  { key: 'total_bytes', label: '合计', align: 'right', width: '13%', sortable: true },
  {
    key: 'quota',
    label: props.range === 'today' ? '今日占配额' : '配额使用',
    width: '25%',
    sortable: true,
  },
  { key: 'expand', label: '', align: 'center', width: '48px' },
])

function quotaPercent(item: DashboardUserTrafficItem): number {
  if (item.transfer_enable <= 0 || item.total_bytes <= 0) return 0
  return (item.total_bytes / item.transfer_enable) * 100
}

function quotaBarPercent(item: DashboardUserTrafficItem): number {
  const pct = quotaPercent(item)
  if (pct <= 0) return 0
  return Math.min(100, Math.max(2, pct))
}

function quotaTone(item: DashboardUserTrafficItem): 'ok' | 'warning' | 'danger' {
  const pct = quotaPercent(item)
  if (pct >= 90) return 'danger'
  if (pct >= 75) return 'warning'
  return 'ok'
}

function quotaPctToneClass(item: DashboardUserTrafficItem): string {
  const pct = quotaPercent(item)
  if (pct >= 90) return 'danger'
  if (pct >= 75) return 'warning'
  return ''
}

function formatSharePercent(pct: number): string {
  if (!Number.isFinite(pct) || pct <= 0) return '0%'
  if (pct < 0.1) return '<0.1%'
  if (pct >= 100) return `${Math.round(pct)}%`
  if (pct >= 99) return `${Math.min(99.9, Number(pct.toFixed(1)))}%`
  if (pct >= 9.95) return `${Math.round(pct)}%`
  return `${pct.toFixed(1)}%`
}

function userNodeBreakdown(userId: number): NodeBreakdownEntry {
  return props.nodeBreakdown.get(userId) ?? { nodes: [], sum: 0 }
}

function nodeSharePercent(node: DashboardUserNodeTraffic, sum: number): number {
  if (sum <= 0 || node.total_bytes <= 0) return 0
  return Math.min(100, (node.total_bytes / sum) * 100)
}

function nodeShareBarWidth(node: DashboardUserNodeTraffic, sum: number): number {
  const pct = nodeSharePercent(node, sum)
  if (pct <= 0) return 0
  return Math.min(100, Math.max(3, pct))
}

function nodeUploadRatio(node: DashboardUserNodeTraffic): number {
  if (node.total_bytes <= 0) return 0
  return Math.min(100, Math.max(0, (node.upload_bytes / node.total_bytes) * 100))
}

function onRangeChange(range: DashboardUserTrafficRange) {
  emit('change-range', range)
}

function onSort(key: string) {
  emit('sort', key)
}

function onRowClick(item: DashboardUserTrafficItem) {
  emit('toggle-expand', item.user_id)
}
</script>

<template>
  <section
    class="card traffic-card"
    aria-labelledby="traffic-workspace-title"
  >
    <div class="traffic-head">
      <div class="panel-head-left">
        <h2
          id="traffic-workspace-title"
          class="card-title"
        >
          用户流量明细
        </h2>
        <span class="panel-sub">{{ range === 'today' ? '今日 · UTC 0 点起' : '累计使用量' }}</span>
      </div>
      <div class="traffic-controls">
        <SearchInput
          :model-value="query"
          placeholder="搜索用户"
          @update:model-value="emit('update:query', $event)"
        />
        <SegmentedControl
          :items="trafficRangeOptions"
          :model-value="range"
          aria-label="流量时间范围"
          @update:model-value="onRangeChange"
        />
      </div>
    </div>

    <ErrorBanner
      v-if="error"
      :message="error"
      @dismiss="emit('dismiss-error')"
    />

    <div
      class="traffic-table-wrap"
      :class="{ refreshing: loading && !initialLoading }"
    >
      <DataTable
        :columns="trafficColumns"
        :rows="rows"
        :row-key="(row) => row.user_id"
        :loading="initialLoading"
        :bordered="false"
        :sort-key="sortKey"
        :sort-dir="sortDir"
        min-width="780px"
        clickable
        aria-label="用户流量表格"
        @sort="onSort"
        @row-click="onRowClick"
      >
        <template #cell-username="{ row }">
          <div class="user-cell">
            <span
              class="mono-avatar small"
              :style="{ background: avatarColor(row.user_id) }"
            >{{ nameInitials(row.username) }}</span>
            <RouterLink
              :to="`/users/${row.user_id}`"
              class="user-link"
              :title="row.username"
              @click.stop
            >
              {{ row.username }}
            </RouterLink>
            <span
              v-if="row.nodes.length > 0"
              class="user-node-count mono"
            >{{ row.nodes.length }} 节点</span>
          </div>
        </template>
        <template #cell-status="{ row }">
          <StatusBadge v-bind="userStatusInfo(row.status)" />
        </template>
        <template #cell-upload_bytes="{ row }">
          <span
            class="mono traffic-num"
            :class="{ zero: row.upload_bytes === 0 }"
          >{{ formatBytes(row.upload_bytes) }}</span>
        </template>
        <template #cell-download_bytes="{ row }">
          <span
            class="mono traffic-num"
            :class="{ zero: row.download_bytes === 0 }"
          >{{ formatBytes(row.download_bytes) }}</span>
        </template>
        <template #cell-total_bytes="{ row }">
          <strong
            class="mono traffic-total"
            :class="{ zero: row.total_bytes === 0 }"
          >{{ formatBytes(row.total_bytes) }}</strong>
        </template>
        <template #cell-quota="{ row }">
          <div
            v-if="row.transfer_enable > 0"
            class="quota-cell"
          >
            <ProgressBar
              :percent="quotaBarPercent(row)"
              :tone="quotaTone(row)"
              compact
            />
            <div class="quota-meta mono">
              <span class="quota-ratio">
                <span class="quota-used">{{ formatBytes(row.total_bytes) }}</span>
                <span class="quota-sep">/</span>
                <span>{{ formatBytes(row.transfer_enable) }}</span>
              </span>
              <span
                class="quota-pct"
                :class="quotaPctToneClass(row)"
              >{{ formatSharePercent(quotaPercent(row)) }}</span>
            </div>
          </div>
          <span
            v-else
            class="quota-unlimited"
          >不限配额</span>
        </template>
        <template #cell-expand="{ row }">
          <button
            type="button"
            class="expand-btn"
            :class="{ open: expandedUsers.has(row.user_id) }"
            :aria-expanded="expandedUsers.has(row.user_id)"
            :aria-label="(expandedUsers.has(row.user_id) ? '收起 ' : '展开 ') + row.username + ' 的节点明细'"
            @click.stop="emit('toggle-expand', row.user_id)"
          >
            <ChevronRight
              :size="14"
              class="chevron"
              :class="{ open: expandedUsers.has(row.user_id) }"
            />
          </button>
        </template>
        <template #row-extra="{ row, colspan }">
          <tr
            v-if="expandedUsers.has(row.user_id)"
            class="detail-row"
          >
            <td :colspan="colspan">
              <p
                v-if="row.nodes.length === 0"
                class="empty-tip"
              >
                该范围内无节点流量记录
              </p>
              <div
                v-else
                class="node-subtable-wrap"
              >
                <table class="node-subtable">
                  <colgroup>
                    <col class="col-node">
                    <col class="col-server">
                    <col class="col-up">
                    <col class="col-down">
                    <col class="col-total">
                    <col class="col-share">
                  </colgroup>
                  <thead>
                    <tr>
                      <th>节点</th>
                      <th>服务器</th>
                      <th class="r">
                        <span
                          class="dir-up"
                          aria-hidden="true"
                        >↑</span> 上传
                      </th>
                      <th class="r">
                        <span
                          class="dir-down"
                          aria-hidden="true"
                        >↓</span> 下载
                      </th>
                      <th class="r">
                        合计
                      </th>
                      <th class="share-col">
                        节点占比
                      </th>
                    </tr>
                  </thead>
                  <tbody>
                    <tr
                      v-for="node in userNodeBreakdown(row.user_id).nodes"
                      :key="node.node_id"
                    >
                      <td
                        class="sub-node-name"
                        :title="node.node_name"
                      >
                        {{ node.node_name }}
                      </td>
                      <td class="sub-server-cell">
                        <RouterLink
                          :to="`/servers/${node.server_id}`"
                          class="sub-server-link"
                          :title="node.server_name"
                          @click.stop
                        >
                          {{ node.server_name }}
                        </RouterLink>
                      </td>
                      <td
                        class="r mono traffic-num"
                        :class="{ zero: node.upload_bytes === 0 }"
                      >
                        {{ formatBytes(node.upload_bytes) }}
                      </td>
                      <td
                        class="r mono traffic-num"
                        :class="{ zero: node.download_bytes === 0 }"
                      >
                        {{ formatBytes(node.download_bytes) }}
                      </td>
                      <td
                        class="r mono sub-total"
                        :class="{ zero: node.total_bytes === 0 }"
                      >
                        {{ formatBytes(node.total_bytes) }}
                      </td>
                      <td class="share-col">
                        <div class="share-cell">
                          <div
                            class="share-track"
                            aria-hidden="true"
                          >
                            <div
                              v-if="node.total_bytes > 0"
                              class="share-split"
                              :style="{ width: `${nodeShareBarWidth(node, userNodeBreakdown(row.user_id).sum)}%` }"
                            >
                              <i
                                class="split-down"
                                :style="{ width: `${100 - nodeUploadRatio(node)}%` }"
                              />
                              <i
                                class="split-up"
                                :style="{ width: `${nodeUploadRatio(node)}%` }"
                              />
                            </div>
                          </div>
                          <span class="share-pct mono">{{ formatSharePercent(nodeSharePercent(node, userNodeBreakdown(row.user_id).sum)) }}</span>
                        </div>
                      </td>
                    </tr>
                  </tbody>
                </table>
              </div>
            </td>
          </tr>
        </template>
        <template #empty>
          {{ query ? '没有匹配的用户' : '暂无用户流量数据' }}
        </template>
      </DataTable>
    </div>

    <div class="traffic-foot">
      <span class="traffic-foot-summary">
        <template v-if="query.trim()">
          匹配 {{ rows.length }} / {{ totalUserCount }} 位用户
        </template>
        <template v-else>
          共 {{ rows.length }} 位用户
        </template>
        <template v-if="rows.length > 0">
          <span class="foot-sep">·</span>
          <span class="mono">合计 {{ formatBytes(totals.total) }}</span>
          <span class="foot-split mono">（↑ {{ formatBytes(totals.upload) }} / ↓ {{ formatBytes(totals.download) }}）</span>
        </template>
      </span>
      <button
        v-if="rows.length > 1"
        type="button"
        class="btn link foot-toggle"
        @click="emit('toggle-all')"
      >
        {{ allVisibleExpanded ? '全部收起' : '全部展开' }}
      </button>
      <span v-else>点击行可展开节点明细</span>
    </div>
  </section>
</template>

<style scoped>
/* Traffic card */
.traffic-card {
  padding: 0;
  overflow: hidden;
}

.traffic-table-wrap {
  transition: opacity 0.16s ease;
}

.traffic-table-wrap.refreshing {
  opacity: 0.62;
}

.traffic-card :deep(.data-table) {
  /* Fixed layout distributes columns evenly across the wide card while letting
     the user column absorb remaining space cleanly. */
  table-layout: fixed;
}

/* Give breathing room between right-aligned 合计 and left-aligned 配额列. */
.traffic-card :deep(.data-table > thead > tr > th:nth-child(6)),
.traffic-card :deep(.data-table > tbody > tr:not(.detail-row) > td:nth-child(6)) {
  padding-left: 28px;
}

.traffic-card :deep(.data-table > thead > tr > th:last-child),
.traffic-card :deep(.data-table > tbody > tr:not(.detail-row) > td:last-child:not(.empty-cell)) {
  padding-inline: 8px;
}

/* Visually couple an expanded user row with its node breakdown panel. */
.traffic-card :deep(.data-table > tbody > tr:has(+ tr.detail-row)) {
  background: var(--color-surface-muted);
}

.traffic-card :deep(.data-table > tbody > tr:has(+ tr.detail-row) > td) {
  border-bottom-color: transparent;
}

.traffic-card :deep(.data-table > tbody > tr:has(+ tr.detail-row) > td:first-child) {
  box-shadow: inset 3px 0 0 var(--color-accent);
}

.traffic-head {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 12px;
  flex-wrap: wrap;
  padding: 14px 16px;
  border-bottom: 1px solid var(--color-border);
}

.traffic-head .card-title {
  margin: 0;
}

.traffic-controls {
  display: flex;
  align-items: center;
  gap: 8px;
  flex-wrap: wrap;
}

.traffic-controls :deep(.search-input) {
  width: 170px;
}

.traffic-card :deep(.error-banner) {
  margin: 12px 16px;
}

.user-cell {
  display: flex;
  align-items: center;
  gap: 8px;
  min-width: 0;
}

.mono-avatar.small {
  width: 24px;
  height: 24px;
  font-size: 10px;
}

.user-link {
  min-width: 0;
  overflow: hidden;
  font-weight: 600;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.user-link:hover {
  color: var(--color-accent);
}

.user-node-count {
  flex: none;
  padding: 1px 6px;
  border-radius: var(--radius-xs);
  background: var(--color-sunken);
  color: var(--color-text-secondary);
  font-size: 11px;
  font-weight: 540;
  line-height: 1.45;
  white-space: nowrap;
}

.traffic-num {
  color: var(--color-text-ink-2);
  white-space: nowrap;
}

.traffic-total {
  font-weight: 650;
  color: var(--color-text);
  white-space: nowrap;
}

.traffic-num.zero,
.traffic-total.zero,
.sub-total.zero {
  color: var(--color-text-faint);
  font-weight: 400;
}

.quota-cell {
  display: flex;
  flex-direction: column;
  gap: 5px;
  min-width: 0;
}

.quota-meta {
  display: flex;
  align-items: baseline;
  justify-content: space-between;
  gap: 8px;
  font-size: 11.5px;
  line-height: 1.3;
  color: var(--color-text-secondary);
}

.quota-ratio {
  display: inline-flex;
  align-items: baseline;
  gap: 4px;
  min-width: 0;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.quota-used {
  color: var(--color-text-ink-2);
  font-weight: 540;
}

.quota-sep {
  color: var(--color-text-faint);
}

.quota-pct {
  flex: none;
  font-weight: 600;
  color: var(--color-text-secondary);
}

.quota-pct.warning {
  color: var(--color-warning);
}

.quota-pct.danger {
  color: var(--color-danger);
}

.quota-unlimited {
  font-size: 12px;
  color: var(--color-text-faint);
}

.expand-btn {
  display: inline-grid;
  width: 26px;
  height: 26px;
  place-items: center;
  border: 0;
  border-radius: var(--radius-sm);
  background: transparent;
  color: var(--color-text-secondary);
  cursor: pointer;
  transition: background-color 0.12s ease, color 0.12s ease;
}

.expand-btn:hover,
.expand-btn.open {
  background: var(--color-sunken);
  color: var(--color-text);
}

.chevron {
  transition: transform 0.14s ease;
}

.chevron.open {
  transform: rotate(90deg);
}

.detail-row > td {
  padding: 0 !important;
  text-align: left;
  background: var(--color-surface-muted);
  border-bottom: 1px solid var(--color-border);
  box-shadow: inset 3px 0 0 var(--color-accent-border);
}

.detail-row:last-child > td {
  border-bottom: 0;
}

.node-subtable-wrap {
  padding: 6px 20px 14px 48px;
  overflow-x: auto;
}

.node-subtable {
  width: 100%;
  min-width: 600px;
  table-layout: fixed;
  border-collapse: separate;
  border-spacing: 0;
  font-size: 12.5px;
  font-variant-numeric: tabular-nums;
  background: var(--color-surface);
  border: 1px solid var(--color-border);
  border-radius: var(--radius-md);
  box-shadow: var(--shadow-sm);
}

.node-subtable .col-node {
  width: 26%;
}

.node-subtable .col-server {
  width: 15%;
}

.node-subtable .col-up,
.node-subtable .col-down {
  width: 12%;
}

.node-subtable .col-total {
  width: 13%;
}

.node-subtable .col-share {
  width: 22%;
}

.node-subtable th {
  padding: 7px 12px;
  background: var(--color-surface-muted);
  color: var(--color-text-secondary);
  font-size: 11px;
  font-weight: 600;
  text-align: left;
  white-space: nowrap;
  border-bottom: 1px solid var(--color-border);
}

.node-subtable thead th:first-child {
  border-top-left-radius: calc(var(--radius-md) - 1px);
}

.node-subtable thead th:last-child {
  border-top-right-radius: calc(var(--radius-md) - 1px);
}

.node-subtable td {
  padding: 8px 12px;
  text-align: left;
  vertical-align: middle;
  border-bottom: 1px solid var(--color-border);
}

.node-subtable tbody tr:hover td {
  background: var(--color-surface-muted);
}

.node-subtable tbody tr:last-child td {
  border-bottom: 0;
}

.node-subtable tbody tr:last-child td:first-child {
  border-bottom-left-radius: calc(var(--radius-md) - 1px);
}

.node-subtable tbody tr:last-child td:last-child {
  border-bottom-right-radius: calc(var(--radius-md) - 1px);
}

.node-subtable .r {
  text-align: right;
  white-space: nowrap;
}

.node-subtable .share-col {
  padding-left: 24px;
}

.dir-up {
  color: var(--color-chart-up);
}

.dir-down {
  color: var(--color-chart-down);
}

.sub-node-name {
  overflow: hidden;
  font-weight: 560;
  color: var(--color-text);
  text-overflow: ellipsis;
  white-space: nowrap;
}

.sub-server-cell {
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.sub-server-link {
  color: var(--color-text-secondary);
  transition: color 0.12s ease;
}

.sub-server-link:hover {
  color: var(--color-accent);
}

.sub-total {
  font-weight: 620;
  color: var(--color-text);
}

.share-cell {
  display: flex;
  align-items: center;
  gap: 10px;
  min-width: 0;
}

.share-track {
  flex: 1;
  min-width: 48px;
  height: 4px;
  border-radius: var(--radius-full);
  background: var(--color-sunken);
  overflow: hidden;
}

.share-split {
  display: flex;
  height: 100%;
  border-radius: var(--radius-full);
  overflow: hidden;
}

.share-split .split-down {
  display: block;
  height: 100%;
  background: var(--color-chart-down);
}

.share-split .split-up {
  display: block;
  height: 100%;
  background: var(--color-chart-up);
}

.share-pct {
  flex: none;
  min-width: 38px;
  font-size: 11.5px;
  color: var(--color-text-secondary);
  text-align: right;
  white-space: nowrap;
}

.detail-row .empty-tip {
  margin: 6px 20px 14px 48px;
  padding: 18px 0;
  font-size: 12.5px;
  color: var(--color-text-faint);
  background: var(--color-surface);
  border: 1px dashed var(--color-border-strong);
  border-radius: var(--radius-md);
}

.traffic-foot {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 6px 12px;
  flex-wrap: wrap;
  padding: 10px 16px;
  border-top: 1px solid var(--color-border);
  background: var(--color-surface-muted);
  color: var(--color-text-secondary);
  font-size: 12px;
}

.traffic-foot-summary {
  display: inline-flex;
  align-items: center;
  flex-wrap: wrap;
  gap: 4px;
}

.foot-sep {
  margin: 0 2px;
  color: var(--color-text-faint);
}

.foot-split {
  color: var(--color-text-faint);
}

.foot-toggle {
  font-size: 12px;
}

@media (max-width: 700px) {
  .node-subtable-wrap {
    padding: 6px 12px 12px 16px;
  }

  .detail-row .empty-tip {
    margin: 6px 12px 12px 16px;
  }

  .foot-split {
    display: none;
  }
}
</style>
