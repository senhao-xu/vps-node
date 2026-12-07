<script setup lang="ts">
import { computed, onMounted, onUnmounted, reactive, ref, watch } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { Activity, Radar, RefreshCw, Server as ServerIcon } from 'lucide-vue-next'
import { getServerDetections, runServerDetection } from '@/api/detections'
import { getServer } from '@/api/servers'
import { ApiError, errorMessage } from '@/api/http'
import type {
  BackRouteDetectionResult,
  DetectionRun,
  DetectionType,
  DetectionsOverview,
  IPDetectionResult,
  RunDetectionInput,
  ServerDetail,
  UnlockDetectionResult,
} from '@/api/types'
import DataTable, { type Column } from '@/components/DataTable.vue'
import ErrorBanner from '@/components/ErrorBanner.vue'
import StatusBadge from '@/components/StatusBadge.vue'
import AppSelect from '@/components/ui/AppSelect.vue'
import LoadingSpinner from '@/components/ui/LoadingSpinner.vue'
import ResourceHeader from '@/components/ui/ResourceHeader.vue'
import { formatDateTime, formatRelative } from '@/utils/format'
import {
  backRouteLineInfo,
  cityLabel,
  detectionRunStateInfo,
  detectionTypeLabel,
  ipDetectionTypeLabel,
  ipNativeInfo,
  unlockPlatformLabel,
  unlockStatusInfo,
} from '@/utils/labels'

const POLL_INTERVAL_MS = 5000
const POLL_TIMEOUT_MS = 120000

const SOURCE_OPTIONS = [
  { value: 'ip.net.coffee', label: 'ip.net.coffee（默认）' },
  { value: 'ip-api.com', label: 'ip-api.com' },
  { value: 'ippure.com', label: 'ippure.com' },
  { value: 'ip2location.io', label: 'ip2location.io' },
]

type PollableType = Extract<DetectionType, 'ip' | 'unlock' | 'back_route'>

interface PollState {
  timer: ReturnType<typeof setTimeout> | null
  deadline: number
  watchedRunId: number | null
  detecting: boolean
  starting: boolean
  notice: string
  error: string
}

const UNLOCK_GROUPS: { title: string; platforms: string[] }[] = [
  { title: '流媒体', platforms: ['netflix', 'disney', 'youtube_premium'] },
  { title: 'AI 服务', platforms: ['chatgpt', 'claude', 'gemini'] },
]

const BACK_ROUTE_CITIES = ['shanghai', 'beijing', 'guangzhou'] as const

const BACK_ROUTE_CARRIERS = [
  { key: 'telecom', label: '电信' },
  { key: 'unicom', label: '联通' },
  { key: 'mobile', label: '移动' },
] as const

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

function createPollState(): PollState {
  return {
    timer: null,
    deadline: 0,
    watchedRunId: null,
    detecting: false,
    starting: false,
    notice: '',
    error: '',
  }
}

const pollStates = reactive<Record<PollableType, PollState>>({
  ip: createPollState(),
  unlock: createPollState(),
  back_route: createPollState(),
})

const backPath = computed(() => (serverId.value !== null ? `/servers/${serverId.value}` : '/servers'))

const ipSnapshots = computed<IPDetectionResult[]>(() => overview.value?.ip ?? [])
const unlockSnapshots = computed<UnlockDetectionResult[]>(() => overview.value?.unlock ?? [])
const runs = computed<DetectionRun[]>(() => overview.value?.runs ?? [])

const lastDetectedLabel = computed(() => {
  let latest = ''
  for (const snapshot of ipSnapshots.value) {
    if (snapshot.detected_at > latest) latest = snapshot.detected_at
  }
  return latest
})

const unlockLastDetectedLabel = computed(() => {
  let latest = ''
  for (const snapshot of unlockSnapshots.value) {
    if (snapshot.detected_at > latest) latest = snapshot.detected_at
  }
  return latest
})

const backRouteSnapshots = computed<BackRouteDetectionResult[]>(() => overview.value?.back_route ?? [])

const backRouteLastDetectedLabel = computed(() => {
  let latest = ''
  for (const snapshot of backRouteSnapshots.value) {
    if (snapshot.detected_at > latest) latest = snapshot.detected_at
  }
  return latest
})

const backRouteGroups = computed(() => {
  const byCity = new Map(backRouteSnapshots.value.map((snapshot) => [snapshot.city, snapshot]))
  return BACK_ROUTE_CITIES.map((city) => {
    const snapshot = byCity.get(city) ?? null
    return {
      city,
      label: cityLabel(city),
      snapshot,
      rows: BACK_ROUTE_CARRIERS.map((carrier) => ({
        label: carrier.label,
        info: backRouteLineInfo(snapshot ? snapshot[carrier.key] : ''),
      })),
    }
  })
})

const unlockGroups = computed(() => {
  const byPlatform = new Map(unlockSnapshots.value.map((snapshot) => [snapshot.platform, snapshot]))
  return UNLOCK_GROUPS.map((group) => ({
    title: group.title,
    tiles: group.platforms.map((platform) => ({
      platform,
      label: unlockPlatformLabel(platform),
      snapshot: byPlatform.get(platform) ?? null,
    })),
  }))
})

const anyActiveRun = computed(
  () => runs.value.find((run) => run.state === 'pending' || run.state === 'running') ?? null,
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

function formatLocation(row: IPDetectionResult): string {
  if (row.latitude === 0 && row.longitude === 0) return '—'
  return `${row.latitude.toFixed(4)}, ${row.longitude.toFixed(4)}`
}

function runTypeLabel(run: DetectionRun): string {
  const label = detectionTypeLabel(run.type)
  const source = run.params?.source
  return source ? `${label}（${source}）` : label
}

function findWatchedRun(result: DetectionsOverview, type: PollableType): DetectionRun | null {
  const state = pollStates[type]
  if (state.watchedRunId !== null) {
    return result.runs.find((run) => run.id === state.watchedRunId) ?? null
  }
  return (
    result.runs.find((run) => run.type === type && (run.state === 'pending' || run.state === 'running')) ??
    null
  )
}

function stopPolling(type: PollableType): void {
  const state = pollStates[type]
  if (state.timer !== null) {
    clearTimeout(state.timer)
    state.timer = null
  }
  state.watchedRunId = null
  state.detecting = false
}

function schedulePoll(type: PollableType): void {
  pollStates[type].timer = setTimeout(() => {
    void pollOnce(type)
  }, POLL_INTERVAL_MS)
}

function beginPolling(type: PollableType, runId: number | null): void {
  stopPolling(type)
  const state = pollStates[type]
  state.watchedRunId = runId
  state.deadline = Date.now() + POLL_TIMEOUT_MS
  state.detecting = true
  schedulePoll(type)
}

function finishPolling(type: PollableType, terminalRun: DetectionRun | null): void {
  stopPolling(type)
  if (terminalRun && terminalRun.state === 'failed') {
    pollStates[type].error = terminalRun.error ? `检测失败：${terminalRun.error}` : '检测失败'
    pollStates[type].notice = ''
    return
  }
  pollStates[type].notice = '检测完成，结果已更新。'
}

async function pollOnce(type: PollableType): Promise<void> {
  pollStates[type].timer = null
  const id = serverId.value
  if (id === null) {
    stopPolling(type)
    return
  }
  try {
    const result = await getServerDetections(id)
    overview.value = result
    const run = findWatchedRun(result, type)
    if (run && (run.state === 'pending' || run.state === 'running')) {
      if (Date.now() >= pollStates[type].deadline) {
        stopPolling(type)
        pollStates[type].notice = '检测仍在进行中，已停止自动刷新；可稍后手动刷新页面查看结果。'
        return
      }
      schedulePoll(type)
      return
    }
    const fallback =
      run ??
      (pollStates[type].watchedRunId === null ? (result.runs.find((item) => item.type === type) ?? null) : null)
    finishPolling(type, fallback)
  } catch {
    if (Date.now() >= pollStates[type].deadline) {
      stopPolling(type)
      pollStates[type].notice = '检测仍在进行中，已停止自动刷新；可稍后手动刷新页面查看结果。'
      return
    }
    schedulePoll(type)
  }
}

async function startDetection(type: PollableType, input: RunDetectionInput = {}): Promise<void> {
  const id = serverId.value
  const state = pollStates[type]
  if (id === null || state.starting || state.detecting) return
  state.starting = true
  state.error = ''
  state.notice = ''
  try {
    const run = await runServerDetection(id, type, input)
    state.notice = '检测任务已下发，等待 Agent 执行…'
    beginPolling(type, run.id)
  } catch (err) {
    if (err instanceof ApiError && err.status === 409) {
      state.notice = `已有 ${detectionTypeLabel(type)}任务进行中，正在等待其完成…`
      beginPolling(type, null)
    } else {
      state.error = errorMessage(err)
    }
  } finally {
    state.starting = false
  }
}

function startIpDetection(): void {
  void startDetection('ip', { params: { source: selectedSource.value } })
}

function startUnlockDetection(): void {
  void startDetection('unlock')
}

function startBackRouteDetection(): void {
  void startDetection('back_route')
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
  stopPolling('ip')
  stopPolling('unlock')
  stopPolling('back_route')
  for (const state of [pollStates.ip, pollStates.unlock, pollStates.back_route]) {
    state.error = ''
    state.notice = ''
  }
  void load()
})

onMounted(() => {
  void load()
})

onUnmounted(() => {
  stopPolling('ip')
  stopPolling('unlock')
  stopPolling('back_route')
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
              :disabled="pollStates.ip.starting || pollStates.ip.detecting"
              label="数据源"
            />
            <button
              type="button"
              class="btn small"
              :disabled="pollStates.ip.starting || pollStates.ip.detecting"
              @click="startIpDetection"
            >
              <Radar :size="15" />
              {{ pollStates.ip.detecting ? '检测中…' : pollStates.ip.starting ? '提交中…' : '开始检测' }}
            </button>
          </div>
        </div>

        <p
          v-if="pollStates.ip.detecting || pollStates.ip.notice"
          class="detection-notice"
          :class="{ muted: !pollStates.ip.detecting }"
          role="status"
        >
          <LoadingSpinner
            v-if="pollStates.ip.detecting"
            size="sm"
          />
          <span>{{ pollStates.ip.detecting ? '检测任务执行中，每 5 秒自动刷新结果…' : pollStates.ip.notice }}</span>
        </p>
        <ErrorBanner
          :message="pollStates.ip.error"
          @dismiss="pollStates.ip.error = ''"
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
        <section class="card">
          <div class="card-head detection-head">
            <div class="detection-head-copy">
              <h2 class="card-title">
                流媒体解锁检测
              </h2>
              <p class="detection-hint">
                检测常用流媒体与 AI 服务在该服务器出口的可用性。
              </p>
            </div>
            <div class="detection-actions">
              <button
                type="button"
                class="btn small"
                :disabled="pollStates.unlock.starting || pollStates.unlock.detecting"
                @click="startUnlockDetection"
              >
                <Radar :size="15" />
                {{ pollStates.unlock.detecting ? '检测中…' : pollStates.unlock.starting ? '提交中…' : '开始检测' }}
              </button>
            </div>
          </div>

          <p
            v-if="pollStates.unlock.detecting || pollStates.unlock.notice"
            class="detection-notice"
            :class="{ muted: !pollStates.unlock.detecting }"
            role="status"
          >
            <LoadingSpinner
              v-if="pollStates.unlock.detecting"
              size="sm"
            />
            <span>{{ pollStates.unlock.detecting ? '检测任务执行中，每 5 秒自动刷新结果…' : pollStates.unlock.notice }}</span>
          </p>
          <ErrorBanner
            :message="pollStates.unlock.error"
            @dismiss="pollStates.unlock.error = ''"
          />

          <div
            v-for="group in unlockGroups"
            :key="group.title"
            class="unlock-group"
          >
            <h3 class="unlock-group-title">
              {{ group.title }}
            </h3>
            <div class="unlock-grid">
              <div
                v-for="tile in group.tiles"
                :key="tile.platform"
                class="unlock-tile"
              >
                <span
                  class="unlock-platform"
                  :title="tile.label"
                >{{ tile.label }}</span>
                <div
                  v-if="tile.snapshot"
                  class="unlock-status-row"
                >
                  <StatusBadge v-bind="unlockStatusInfo(tile.snapshot.status)" />
                  <span
                    v-if="tile.snapshot.region"
                    class="mono unlock-region"
                  >{{ tile.snapshot.region }}</span>
                </div>
                <span
                  v-else
                  class="unlock-unknown"
                >未检测</span>
              </div>
            </div>
          </div>

          <p class="detection-footnote">
            最后检测时间：
            <strong>{{ unlockLastDetectedLabel ? formatDateTime(unlockLastDetectedLabel) : '从未' }}</strong>
            <span
              v-if="unlockLastDetectedLabel"
              class="text-secondary"
            >
              （{{ formatRelative(unlockLastDetectedLabel) }}）
            </span>
          </p>
        </section>

        <section class="card">
          <div class="card-head detection-head">
            <div class="detection-head-copy">
              <h2 class="card-title">
                回程路由检测
              </h2>
              <p class="detection-hint">
                检测电信、联通、移动三网回程线路类型（CN2 GIA / 9929 / CMIN2 等）。
              </p>
            </div>
            <div class="detection-actions">
              <button
                type="button"
                class="btn small"
                :disabled="pollStates.back_route.starting || pollStates.back_route.detecting"
                @click="startBackRouteDetection"
              >
                <Radar :size="15" />
                {{ pollStates.back_route.detecting ? '检测中…' : pollStates.back_route.starting ? '提交中…' : '开始检测' }}
              </button>
            </div>
          </div>

          <p
            v-if="pollStates.back_route.detecting || pollStates.back_route.notice"
            class="detection-notice"
            :class="{ muted: !pollStates.back_route.detecting }"
            role="status"
          >
            <LoadingSpinner
              v-if="pollStates.back_route.detecting"
              size="sm"
            />
            <span>{{ pollStates.back_route.detecting ? '检测任务执行中，每 5 秒自动刷新结果…' : pollStates.back_route.notice }}</span>
          </p>
          <ErrorBanner
            :message="pollStates.back_route.error"
            @dismiss="pollStates.back_route.error = ''"
          />

          <div class="backroute-grid">
            <div
              v-for="group in backRouteGroups"
              :key="group.city"
              class="backroute-tile"
            >
              <h3 class="backroute-group-title">
                {{ group.label }}
              </h3>
              <table
                v-if="group.snapshot"
                class="backroute-table"
              >
                <tbody>
                  <tr
                    v-for="row in group.rows"
                    :key="row.label"
                  >
                    <th scope="row">
                      {{ row.label }}
                    </th>
                    <td>
                      <StatusBadge v-bind="row.info" />
                    </td>
                  </tr>
                </tbody>
              </table>
              <span
                v-else
                class="backroute-unknown"
              >未检测</span>
            </div>
          </div>

          <p class="detection-footnote">
            最后检测时间：
            <strong>{{ backRouteLastDetectedLabel ? formatDateTime(backRouteLastDetectedLabel) : '从未' }}</strong>
            <span
              v-if="backRouteLastDetectedLabel"
              class="text-secondary"
            >
              （{{ formatRelative(backRouteLastDetectedLabel) }}）
            </span>
          </p>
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
            v-if="anyActiveRun"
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
.detections-page {
  max-width: 1480px;
}

.detections-page .card {
  display: flex;
  flex-direction: column;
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
  padding-bottom: 14px;
  border-bottom: 1px solid var(--color-border);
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
  margin: auto 0 0;
  padding-top: 14px;
  border-top: 1px solid var(--color-border);
  color: var(--color-text-secondary);
  font-size: var(--font-size-xs);
}

.detection-footnote strong {
  color: var(--color-text);
  font-weight: 650;
  font-variant-numeric: tabular-nums;
}

.detections-row {
  display: grid;
  gap: var(--spacing-md);
  grid-template-columns: repeat(2, minmax(0, 1fr));
}

.detections-row .card + .card {
  margin-top: 0;
}

.unlock-group {
  margin-bottom: var(--spacing-md);
}

.unlock-group-title {
  margin: 0 0 8px;
  color: var(--color-text-secondary);
  font-size: var(--font-size-xs);
  font-weight: 700;
  letter-spacing: 0.04em;
  text-transform: uppercase;
}

.unlock-grid {
  display: grid;
  gap: 8px;
  grid-template-columns: repeat(auto-fill, minmax(150px, 1fr));
}

.unlock-tile {
  display: flex;
  flex-direction: column;
  gap: 8px;
  padding: 10px 12px;
  border: 1px solid var(--color-border);
  border-radius: var(--radius-md);
  background: var(--color-surface-muted);
  transition: border-color 0.15s ease;
}

.unlock-tile:hover,
.backroute-tile:hover {
  border-color: var(--color-border-strong);
}

.unlock-platform {
  overflow: hidden;
  font-size: var(--font-size-sm);
  font-weight: 650;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.unlock-status-row {
  display: flex;
  align-items: center;
  gap: var(--spacing-sm);
}

.unlock-region {
  color: var(--color-text-secondary);
  font-size: var(--font-size-xs);
}

.unlock-unknown {
  color: var(--color-text-secondary);
  font-size: var(--font-size-sm);
}

.backroute-grid {
  display: grid;
  grid-template-columns: repeat(3, minmax(0, 1fr));
  gap: 10px;
  margin-bottom: var(--spacing-md);
}

.backroute-tile {
  display: flex;
  min-width: 0;
  flex-direction: column;
  gap: 8px;
  padding: 12px 14px;
  border: 1px solid var(--color-border);
  border-radius: var(--radius-md);
  background: var(--color-surface-muted);
  transition: border-color 0.15s ease;
}

.backroute-group-title {
  margin: 0;
  padding-bottom: 6px;
  border-bottom: 1px solid var(--color-border);
  color: var(--color-text);
  font-size: var(--font-size-sm);
  font-weight: 700;
}

.backroute-table {
  width: 100%;
  border-collapse: collapse;
  font-size: var(--font-size-sm);
}

.backroute-table th,
.backroute-table td {
  padding: 5px 0;
  border-bottom: 1px solid var(--color-border);
  text-align: left;
}

.backroute-table td {
  text-align: right;
}

.backroute-table tr:last-child th,
.backroute-table tr:last-child td {
  border-bottom: none;
}

.backroute-table th {
  width: 48px;
  color: var(--color-text-secondary);
  font-weight: 500;
}

.backroute-unknown {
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

@media (max-width: 1120px) {
  .detections-row {
    grid-template-columns: minmax(0, 1fr);
  }
}

@media (max-width: 700px) {
  .backroute-grid {
    grid-template-columns: minmax(0, 1fr);
  }

  .detection-head,
  .detection-actions {
    align-items: stretch;
    flex-direction: column;
  }

  .source-select {
    width: 100%;
  }
}
</style>
