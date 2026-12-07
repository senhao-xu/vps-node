<script setup lang="ts">
import { computed, onMounted, onUnmounted, ref, watch } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { Activity, Radar, RefreshCw, Server as ServerIcon } from 'lucide-vue-next'
import { getServerDetections, runServerDetection } from '@/api/detections'
import { getServer } from '@/api/servers'
import { ApiError, errorMessage } from '@/api/http'
import type {
  DetectionRun,
  DetectionsOverview,
  IPDetectionResult,
  ServerDetail,
} from '@/api/types'
import DataTable, { type Column } from '@/components/DataTable.vue'
import ErrorBanner from '@/components/ErrorBanner.vue'
import StatusBadge from '@/components/StatusBadge.vue'
import AppSelect from '@/components/ui/AppSelect.vue'
import LoadingSpinner from '@/components/ui/LoadingSpinner.vue'
import ResourceHeader from '@/components/ui/ResourceHeader.vue'
import { formatDateTime, formatRelative } from '@/utils/format'
import {
  detectionRunStateInfo,
  detectionTypeLabel,
  ipDetectionTypeLabel,
  ipNativeInfo,
} from '@/utils/labels'

const POLL_INTERVAL_MS = 5000
const POLL_TIMEOUT_MS = 120000

const SOURCE_OPTIONS = [
  { value: 'ip.net.coffee', label: 'ip.net.coffee（默认）' },
  { value: 'ip-api.com', label: 'ip-api.com' },
  { value: 'ippure.com', label: 'ippure.com' },
  { value: 'ip2location.io', label: 'ip2location.io' },
]

const route = useRoute()
const router = useRouter()

const serverId = computed(() => {
  const raw = route.params.id
  const id = typeof raw === 'string' ? Number(raw) : NaN
  return Number.isInteger(id) && id > 0 ? id : null
})

const server = ref<ServerDetail | null>(null)
const overview = ref<DetectionsOverview | null>(null)
const loading = ref(false)
const error = ref('')

const selectedSource = ref<string>(SOURCE_OPTIONS[0]?.value ?? 'ip.net.coffee')
const starting = ref(false)
const detecting = ref(false)
const actionError = ref('')
const notice = ref('')

const backPath = computed(() => (serverId.value !== null ? `/servers/${serverId.value}` : '/servers'))

const ipSnapshots = computed<IPDetectionResult[]>(() => overview.value?.ip ?? [])
const runs = computed<DetectionRun[]>(() => overview.value?.runs ?? [])

const lastDetectedLabel = computed(() => {
  let latest = ''
  for (const snapshot of ipSnapshots.value) {
    if (snapshot.detected_at > latest) latest = snapshot.detected_at
  }
  return latest
})

const activeRun = computed(() =>
  runs.value.find((run) => run.type === 'ip' && (run.state === 'pending' || run.state === 'running')) ?? null,
)

const ipColumns: Column[] = [
  { key: 'source', label: '数据源', width: '150px' },
  { key: 'ip', label: 'IP 地址', width: '140px' },
  { key: 'country', label: '国家', width: '70px' },
  { key: 'city', label: '城市', width: '110px' },
  { key: 'asn', label: 'ASN', width: '90px' },
  { key: 'as_org', label: 'AS 组织' },
  { key: 'ip_type', label: '类型', width: '100px' },
  { key: 'native', label: '原生性', width: '90px' },
  { key: 'location', label: '经纬度', width: '160px' },
  { key: 'detected_at', label: '检测时间', width: '170px' },
]

const runColumns: Column[] = [
  { key: 'requested_at', label: '发起时间', width: '170px' },
  { key: 'type', label: '类型', width: '220px' },
  { key: 'state', label: '状态', width: '100px' },
  { key: 'finished_at', label: '完成时间', width: '170px' },
  { key: 'error', label: '错误信息' },
]

let pollTimer: ReturnType<typeof setTimeout> | null = null
let pollDeadline = 0
let watchedRunId: number | null = null

function formatLocation(row: IPDetectionResult): string {
  if (row.latitude === 0 && row.longitude === 0) return '—'
  return `${row.latitude.toFixed(4)}, ${row.longitude.toFixed(4)}`
}

function runTypeLabel(run: DetectionRun): string {
  const label = detectionTypeLabel(run.type)
  const source = run.params?.source
  return source ? `${label}（${source}）` : label
}

function findWatchedRun(result: DetectionsOverview): DetectionRun | null {
  if (watchedRunId !== null) {
    return result.runs.find((run) => run.id === watchedRunId) ?? null
  }
  return (
    result.runs.find((run) => run.type === 'ip' && (run.state === 'pending' || run.state === 'running')) ??
    null
  )
}

function stopPolling(): void {
  if (pollTimer !== null) {
    clearTimeout(pollTimer)
    pollTimer = null
  }
  watchedRunId = null
  detecting.value = false
}

function schedulePoll(): void {
  pollTimer = setTimeout(() => {
    void pollOnce()
  }, POLL_INTERVAL_MS)
}

function beginPolling(runId: number | null): void {
  stopPolling()
  watchedRunId = runId
  pollDeadline = Date.now() + POLL_TIMEOUT_MS
  detecting.value = true
  schedulePoll()
}

function finishPolling(terminalRun: DetectionRun | null): void {
  stopPolling()
  if (terminalRun && terminalRun.state === 'failed') {
    actionError.value = terminalRun.error ? `检测失败：${terminalRun.error}` : '检测失败'
    notice.value = ''
    return
  }
  notice.value = '检测完成，结果已更新。'
}

async function pollOnce(): Promise<void> {
  pollTimer = null
  const id = serverId.value
  if (id === null) {
    stopPolling()
    return
  }
  try {
    const result = await getServerDetections(id)
    overview.value = result
    const run = findWatchedRun(result)
    if (run && (run.state === 'pending' || run.state === 'running')) {
      if (Date.now() >= pollDeadline) {
        stopPolling()
        notice.value = '检测仍在进行中，已停止自动刷新；可稍后手动刷新页面查看结果。'
        return
      }
      schedulePoll()
      return
    }
    const fallback = run ?? (watchedRunId === null ? (result.runs.find((item) => item.type === 'ip') ?? null) : null)
    finishPolling(fallback)
  } catch {
    if (Date.now() >= pollDeadline) {
      stopPolling()
      notice.value = '检测仍在进行中，已停止自动刷新；可稍后手动刷新页面查看结果。'
      return
    }
    schedulePoll()
  }
}

async function startDetection(): Promise<void> {
  const id = serverId.value
  if (id === null || starting.value || detecting.value) return
  starting.value = true
  actionError.value = ''
  notice.value = ''
  try {
    const run = await runServerDetection(id, 'ip', { params: { source: selectedSource.value } })
    notice.value = '检测任务已下发，等待 Agent 执行…'
    beginPolling(run.id)
  } catch (err) {
    if (err instanceof ApiError && err.status === 409) {
      notice.value = '已有 IP 检测任务进行中，正在等待其完成…'
      beginPolling(null)
    } else {
      actionError.value = errorMessage(err)
    }
  } finally {
    starting.value = false
  }
}

async function load(): Promise<void> {
  const id = serverId.value
  if (id === null) {
    error.value = '无效的服务器 ID'
    return
  }
  loading.value = true
  error.value = ''
  try {
    const [serverResult, detectionsResult] = await Promise.all([getServer(id), getServerDetections(id)])
    server.value = serverResult
    overview.value = detectionsResult
  } catch (err) {
    error.value = errorMessage(err)
    if ((err as { status?: number }).status === 404) {
      void router.replace('/servers')
    }
  } finally {
    loading.value = false
  }
}

watch(serverId, () => {
  stopPolling()
  actionError.value = ''
  notice.value = ''
  void load()
})

onMounted(() => {
  void load()
})

onUnmounted(() => {
  stopPolling()
})
</script>

<template>
  <section class="page detections-page">
    <ResourceHeader
      :title="server ? server.name : '线路检测'"
      eyebrow="服务器检测"
      subtitle="查询服务器出口 IP 的归属地、ASN、类型与线路信息"
      :back-to="backPath"
      back-label="返回服务器详情"
      :icon="Radar"
    >
      <template #meta>
        <span class="resource-meta-item">
          <ServerIcon :size="15" />
          Server ID <strong>#{{ serverId ?? '—' }}</strong>
        </span>
        <span class="resource-meta-item">
          <RefreshCw :size="15" />
          检测代次 <strong>#{{ overview?.epoch ?? '—' }}</strong>
        </span>
        <span class="resource-meta-item">
          <Activity :size="15" />
          最后检测 <strong>{{ lastDetectedLabel ? formatDateTime(lastDetectedLabel) : '从未' }}</strong>
        </span>
      </template>
    </ResourceHeader>
    <ErrorBanner
      :message="error"
      @dismiss="error = ''"
    />

    <div
      v-if="loading && !overview"
      class="loading-block"
    >
      <LoadingSpinner size="lg" />
    </div>
    <template v-else>
      <section class="card">
        <div class="card-head detection-head">
          <div class="detection-head-copy">
            <h2 class="card-title">
              IP 检测
            </h2>
            <p class="detection-hint">
              数据源下拉可选检测出口；同一时刻每台服务器只允许一个进行中的检测。
            </p>
          </div>
          <div class="detection-actions">
            <AppSelect
              v-model="selectedSource"
              class="source-select"
              :options="SOURCE_OPTIONS"
              :disabled="starting || detecting"
              label="数据源"
            />
            <button
              type="button"
              class="btn small"
              :disabled="starting || detecting"
              @click="startDetection"
            >
              <Radar :size="15" />
              {{ detecting ? '检测中…' : starting ? '提交中…' : '开始检测' }}
            </button>
          </div>
        </div>

        <p
          v-if="detecting || notice"
          class="detection-notice"
          :class="{ muted: !detecting }"
          role="status"
        >
          <LoadingSpinner
            v-if="detecting"
            size="sm"
          />
          <span>{{ detecting ? '检测任务执行中，每 5 秒自动刷新结果…' : notice }}</span>
        </p>
        <ErrorBanner
          :message="actionError"
          @dismiss="actionError = ''"
        />

        <DataTable
          :columns="ipColumns"
          :rows="ipSnapshots"
          :row-key="(row) => row.source"
          :loading="loading"
          :bordered="false"
          aria-label="IP 检测快照"
        >
          <template #cell-source="{ row }">
            <span class="mono">{{ row.source }}</span>
          </template>
          <template #cell-ip="{ row }">
            <span class="mono">{{ row.ip || '—' }}</span>
          </template>
          <template #cell-country="{ row }">
            <span class="mono">{{ row.country || '—' }}</span>
          </template>
          <template #cell-city="{ row }">
            {{ row.city || '—' }}
          </template>
          <template #cell-asn="{ row }">
            <span class="mono">{{ row.asn || '—' }}</span>
          </template>
          <template #cell-as_org="{ row }">
            {{ row.as_org || '—' }}
          </template>
          <template #cell-ip_type="{ row }">
            {{ ipDetectionTypeLabel(row.ip_type) }}
          </template>
          <template #cell-native="{ row }">
            <StatusBadge v-bind="ipNativeInfo(row.native)" />
          </template>
          <template #cell-location="{ row }">
            <span class="mono">{{ formatLocation(row) }}</span>
          </template>
          <template #cell-detected_at="{ row }">
            {{ formatDateTime(row.detected_at) }}
          </template>
          <template #empty>
            还没有 IP 检测结果，选择数据源后点击开始检测
          </template>
        </DataTable>
        <p class="detection-footnote">
          最后检测时间：
          <strong>{{ lastDetectedLabel ? formatDateTime(lastDetectedLabel) : '从未' }}</strong>
          <span
            v-if="lastDetectedLabel"
            class="text-secondary"
          >
            （{{ formatRelative(lastDetectedLabel) }}）
          </span>
        </p>
      </section>

      <div class="detections-row">
        <section class="card placeholder-card">
          <div class="card-head detection-head">
            <div class="detection-head-copy">
              <h2 class="card-title">
                流媒体解锁检测
              </h2>
              <p class="detection-hint">
                检测常用流媒体与 AI 服务在该服务器出口的可用性。
              </p>
            </div>
          </div>
          <div class="placeholder-body">
            <p class="placeholder-text">
              暂未开放
            </p>
            <button
              type="button"
              class="btn secondary small"
              disabled
            >
              <Radar :size="15" />
              开始检测
            </button>
          </div>
        </section>

        <section class="card placeholder-card">
          <div class="card-head detection-head">
            <div class="detection-head-copy">
              <h2 class="card-title">
                回程路由检测
              </h2>
              <p class="detection-hint">
                检测电信、联通、移动三网回程线路类型（CN2 GIA / 9929 / CMIN2 等）。
              </p>
            </div>
          </div>
          <div class="placeholder-body">
            <p class="placeholder-text">
              暂未开放
            </p>
            <button
              type="button"
              class="btn secondary small"
              disabled
            >
              <Radar :size="15" />
              开始检测
            </button>
          </div>
        </section>
      </div>

      <section class="card">
        <div class="card-head detection-head">
          <div class="detection-head-copy">
            <h2 class="card-title">
              最近运行（{{ runs.length }}）
            </h2>
            <p class="detection-hint">
              检测任务的状态流转：进行中 → 已完成 / 失败。
            </p>
          </div>
          <span
            v-if="activeRun"
            class="run-active-hint"
          >有任务进行中</span>
        </div>
        <DataTable
          :columns="runColumns"
          :rows="runs"
          :row-key="(run) => run.id"
          :loading="loading"
          :bordered="false"
          aria-label="检测运行记录"
        >
          <template #cell-requested_at="{ row }">
            {{ formatDateTime(row.requested_at) }}
          </template>
          <template #cell-type="{ row }">
            {{ runTypeLabel(row) }}
          </template>
          <template #cell-state="{ row }">
            <StatusBadge v-bind="detectionRunStateInfo(row.state)" />
          </template>
          <template #cell-finished_at="{ row }">
            {{ row.finished_at ? formatDateTime(row.finished_at) : '—' }}
          </template>
          <template #cell-error="{ row }">
            <span
              v-if="row.error"
              class="run-error"
            >{{ row.error }}</span>
            <span
              v-else
              class="text-secondary"
            >—</span>
          </template>
          <template #empty>
            还没有检测运行记录
          </template>
        </DataTable>
      </section>
    </template>
  </section>
</template>

<style scoped>
.detections-page .card {
  margin-top: 0;
}

.detections-page > .card,
.detections-page > .detections-row {
  margin-top: var(--spacing-md);
}

.detections-page > .card:first-of-type {
  margin-top: 0;
}

.loading-block {
  display: flex;
  justify-content: center;
  padding: 72px 0;
}

.detection-head {
  align-items: flex-start;
  margin-bottom: var(--spacing-md);
}

.detection-head-copy {
  min-width: 0;
}

.detection-hint {
  margin: 4px 0 0;
  color: var(--color-text-secondary);
  font-size: var(--font-size-sm);
}

.detection-actions {
  display: flex;
  flex: none;
  align-items: center;
  flex-wrap: wrap;
  justify-content: flex-end;
  gap: var(--spacing-sm);
}

.source-select {
  width: 220px;
}

.detection-notice {
  display: flex;
  align-items: center;
  gap: var(--spacing-sm);
  margin: 0 0 var(--spacing-md);
  padding: var(--spacing-sm) var(--spacing-md);
  border: 1px solid var(--color-primary-border);
  border-radius: var(--radius-md);
  background: var(--color-primary-soft);
  color: var(--color-primary);
  font-size: var(--font-size-sm);
}

.detection-notice.muted {
  border-color: var(--color-border);
  background: var(--color-surface-muted);
  color: var(--color-text-secondary);
}

.detection-footnote {
  margin: var(--spacing-sm) 0 0;
  color: var(--color-text-secondary);
  font-size: var(--font-size-sm);
}

.detection-footnote strong {
  color: var(--color-text);
  font-weight: 650;
}

.detections-row {
  display: grid;
  gap: var(--spacing-md);
  grid-template-columns: repeat(auto-fit, minmax(260px, 1fr));
}

.detections-row .card + .card {
  margin-top: 0;
}

.placeholder-card {
  display: flex;
  flex-direction: column;
}

.placeholder-body {
  display: flex;
  flex: 1;
  align-items: center;
  justify-content: space-between;
  flex-wrap: wrap;
  gap: var(--spacing-sm);
  padding: var(--spacing-md);
  border: 1px dashed var(--color-border);
  border-radius: var(--radius-md);
  background: var(--color-surface-muted);
}

.placeholder-text {
  margin: 0;
  color: var(--color-text-secondary);
  font-size: var(--font-size-sm);
}

.run-active-hint {
  flex: none;
  padding: 2px 10px;
  border: 1px solid var(--color-warning-border);
  border-radius: var(--radius-full);
  background: var(--color-warning-soft);
  color: var(--color-warning);
  font-size: var(--font-size-xs);
  font-weight: 650;
}

.run-error {
  color: var(--color-danger);
  overflow-wrap: anywhere;
}

.mono {
  font-variant-numeric: tabular-nums;
  white-space: nowrap;
}

@media (max-width: 700px) {
  .detection-head,
  .detection-actions {
    align-items: stretch;
    flex-direction: column;
  }

  .source-select {
    width: 100%;
  }

  .placeholder-body {
    align-items: stretch;
    flex-direction: column;
  }
}
</style>
