<script setup lang="ts">
import { computed, onMounted, onUnmounted, reactive, ref, watch } from 'vue'
import { Play, RefreshCw } from 'lucide-vue-next'
import { getServerDetections, runServerDetection } from '@/api/detections'
import { ApiError, errorMessage } from '@/api/http'
import type {
  BackRouteDetectionResult,
  DetectionRun,
  DetectionType,
  DetectionsOverview,
  IPDetectionResult,
  RunDetectionInput,
  SNIDetectionResult,
  UnlockDetectionResult,
} from '@/api/types'
import DataTable, { type Column } from '@/components/DataTable.vue'
import ErrorBanner from '@/components/ErrorBanner.vue'
import StatusBadge from '@/components/StatusBadge.vue'
import AppSelect from '@/components/ui/AppSelect.vue'
import LoadingSpinner from '@/components/ui/LoadingSpinner.vue'
import { useToastStore } from '@/stores/toast'
import { formatDateTime, formatRelative } from '@/utils/format'
import {
  backRouteLineInfo,
  cityLabel,
  detectionRunStateInfo,
  detectionTypeLabel,
  ipDetectionTypeLabel,
  ipNativeInfo,
  sniCDNLabel,
  sniStatusInfo,
  unlockPlatformLabel,
  unlockStatusInfo,
} from '@/utils/labels'

const props = defineProps<{
  serverId: number
}>()

const emit = defineEmits<{
  (e: 'loaded', overview: DetectionsOverview): void
}>()

const toast = useToastStore()

const POLL_INTERVAL_MS = 5000
const POLL_TIMEOUT_MS = 120000

const SOURCE_OPTIONS = [
  { value: 'ip.net.coffee', label: 'ip.net.coffee（默认）' },
  { value: 'ip-api.com', label: 'ip-api.com' },
  { value: 'ippure.com', label: 'ippure.com' },
  { value: 'ip2location.io', label: 'ip2location.io' },
]

type PollableType = Extract<DetectionType, 'ip' | 'unlock' | 'back_route' | 'sni'>

interface PollState {
  timer: ReturnType<typeof setTimeout> | null
  deadline: number
  watchedRunId: number | null
  detecting: boolean
  starting: boolean
  notice: string
  error: string
}

const UNLOCK_PLATFORMS: Array<{ key: string; monogram: string; toneClass: string }> = [
  { key: 'netflix', monogram: 'N', toneClass: 'brand-danger' },
  { key: 'disney', monogram: 'D', toneClass: 'brand-info' },
  { key: 'youtube_premium', monogram: 'Y', toneClass: 'brand-danger' },
  { key: 'chatgpt', monogram: 'G', toneClass: 'brand-success' },
  { key: 'claude', monogram: 'C', toneClass: 'brand-accent' },
  { key: 'gemini', monogram: 'G', toneClass: 'brand-purple' },
]

const BACK_ROUTE_CITIES = ['shanghai', 'beijing', 'guangzhou'] as const
const BACK_ROUTE_CARRIERS = [
  { key: 'telecom', label: '电信' },
  { key: 'unicom', label: '联通' },
  { key: 'mobile', label: '移动' },
] as const

const overview = ref<DetectionsOverview | null>(null)
const loading = ref(false)
const error = ref('')
const selectedSource = ref<string>(SOURCE_OPTIONS[0]?.value ?? 'ip.net.coffee')

/**
 * Staleness guard: bump `generation` whenever the server changes or the panel
 * unmounts, and drop every in-flight result that belongs to an older
 * generation. Without it, switching tabs (unmount) or servers mid-poll leaves
 * zombie timers refreshing the old server and toasts firing for a dead panel.
 */
let generation = 0
let unmounted = false

function isStale(seq: number): boolean {
  return seq !== generation || unmounted
}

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
  sni: createPollState(),
})

const ipSnapshots = computed<IPDetectionResult[]>(() => overview.value?.ip ?? [])
const unlockSnapshots = computed<UnlockDetectionResult[]>(() => overview.value?.unlock ?? [])
const backRouteSnapshots = computed<BackRouteDetectionResult[]>(() => overview.value?.back_route ?? [])
const sniSnapshots = computed<SNIDetectionResult[]>(() => overview.value?.sni ?? [])
const runs = computed<DetectionRun[]>(() => overview.value?.runs ?? [])

function latestTimestamp(items: Array<{ detected_at: string | null }>): string {
  let latest = ''
  for (const item of items) {
    if (item.detected_at !== null && item.detected_at > latest) latest = item.detected_at
  }
  return latest
}

const ipLastAt = computed(() => latestTimestamp(ipSnapshots.value))
const unlockLastAt = computed(() => latestTimestamp(unlockSnapshots.value))
const backRouteLastAt = computed(() => latestTimestamp(backRouteSnapshots.value))
const sniLastAt = computed(() => latestTimestamp(sniSnapshots.value))

const sniColumns: Column[] = [
  { key: 'host', label: '目标域名' },
  { key: 'status', label: '状态', width: '90px' },
  { key: 'tls', label: 'TLS / ALPN', width: '150px' },
  { key: 'cdn', label: 'CDN', width: '150px' },
  { key: 'rtt_ms', label: '握手延迟', width: '100px' },
  { key: 'notes', label: '备注' },
]

const unlockTiles = computed(() => {
  const byPlatform = new Map(unlockSnapshots.value.map((s) => [s.platform, s]))
  return UNLOCK_PLATFORMS.map((p) => ({
    ...p,
    label: unlockPlatformLabel(p.key),
    snapshot: byPlatform.get(p.key) ?? null,
  }))
})

const backRouteRows = computed(() => {
  const byCity = new Map(backRouteSnapshots.value.map((s) => [s.city, s]))
  return BACK_ROUTE_CITIES.map((city) => {
    const snap = byCity.get(city) ?? null
    return {
      city,
      label: cityLabel(city),
      snapshot: snap,
      carriers: BACK_ROUTE_CARRIERS.map((carrier) => ({
        key: carrier.key,
        label: carrier.label,
        raw: snap ? snap[carrier.key] : '',
        info: backRouteLineInfo(snap ? snap[carrier.key] : ''),
      })),
    }
  })
})

const anyActiveRun = computed(
  () => runs.value.find((run) => run.state === 'pending' || run.state === 'running') ?? null,
)

const ipColumns: Column[] = [
  { key: 'source', label: '数据源', width: '130px' },
  { key: 'ip', label: '出口 IP', width: '130px' },
  { key: 'region', label: '国家 / 城市', width: '135px' },
  { key: 'asn', label: 'ASN', width: '90px' },
  { key: 'ip_type', label: '类型', width: '80px' },
  { key: 'native', label: '属性', width: '80px' },
]

const runColumns: Column[] = [
  { key: 'requested_at', label: '发起时间', width: '165px' },
  { key: 'type', label: '检测项', width: '210px' },
  { key: 'state', label: '状态', width: '95px' },
  { key: 'finished_at', label: '完成时间', width: '165px' },
  { key: 'error', label: '备注 / 错误' },
]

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
  pollStates[type].notice = '检测完成，结果已更新'
  toast.show(`${detectionTypeLabel(type)}完成`, 'success')
}

async function pollOnce(type: PollableType): Promise<void> {
  pollStates[type].timer = null
  const seq = generation
  try {
    const result = await getServerDetections(props.serverId)
    if (isStale(seq)) return
    overview.value = result
    emit('loaded', result)
    const run = findWatchedRun(result, type)
    if (run && (run.state === 'pending' || run.state === 'running')) {
      if (Date.now() >= pollStates[type].deadline) {
        stopPolling(type)
        pollStates[type].notice = '检测仍在进行中，已停止自动刷新；可稍后手动刷新查看。'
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
    if (isStale(seq)) return
    if (Date.now() >= pollStates[type].deadline) {
      stopPolling(type)
      pollStates[type].notice = '检测仍在进行中，已停止自动刷新。'
      return
    }
    schedulePoll(type)
  }
}

async function startDetection(type: PollableType, input: RunDetectionInput = {}): Promise<void> {
  const state = pollStates[type]
  if (state.starting || state.detecting) return
  state.starting = true
  state.error = ''
  state.notice = ''
  const seq = generation
  try {
    const run = await runServerDetection(props.serverId, type, input)
    if (isStale(seq)) return
    state.notice = '任务已下发，等待 Agent 执行…'
    beginPolling(type, run.id)
  } catch (err) {
    if (isStale(seq)) return
    if (err instanceof ApiError && err.status === 409) {
      state.notice = `已有 ${detectionTypeLabel(type)}任务进行中，正在等待完成…`
      beginPolling(type, null)
    } else {
      state.error = errorMessage(err)
    }
  } finally {
    if (seq === generation) state.starting = false
  }
}

async function load(): Promise<void> {
  const seq = generation
  loading.value = true
  error.value = ''
  try {
    const result = await getServerDetections(props.serverId)
    if (isStale(seq)) return
    overview.value = result
    emit('loaded', result)
  } catch (err) {
    if (isStale(seq)) return
    error.value = errorMessage(err)
  } finally {
    if (seq === generation) loading.value = false
  }
}

watch(
  () => props.serverId,
  () => {
    generation += 1
    stopPolling('ip')
    stopPolling('unlock')
    stopPolling('back_route')
    stopPolling('sni')
    for (const s of [pollStates.ip, pollStates.unlock, pollStates.back_route, pollStates.sni]) {
      s.starting = false
      s.error = ''
      s.notice = ''
    }
    void load()
  },
)

onMounted(() => {
  void load()
})

onUnmounted(() => {
  unmounted = true
  generation += 1
  stopPolling('ip')
  stopPolling('unlock')
  stopPolling('back_route')
  stopPolling('sni')
})
</script>

<template>
  <div class="detect-panel">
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
      <div class="detect-top-grid">
        <!-- IP Quality -->
        <section
          class="card detect-card flush-table"
          :class="{ running: pollStates.ip.detecting }"
        >
          <div class="detect-head">
            <div class="detect-title-inline">
              <h3 class="card-title">
                IP 质量
              </h3>
              <span class="detect-sub">
                {{ ipLastAt ? `上次检测 ${formatRelative(ipLastAt)}` : '4 个数据源交叉验证' }}
              </span>
            </div>
            <div class="detect-acts">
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
                @click="startDetection('ip', { params: { source: selectedSource } })"
              >
                <RefreshCw
                  v-if="pollStates.ip.detecting"
                  :size="13"
                  class="spin"
                />
                <Play
                  v-else
                  :size="12"
                />
                <span>{{ pollStates.ip.detecting ? '检测中…' : '检测' }}</span>
              </button>
            </div>
          </div>

          <p
            v-if="pollStates.ip.notice"
            class="detect-notice"
            role="status"
          >
            {{ pollStates.ip.notice }}
          </p>
          <ErrorBanner
            v-if="pollStates.ip.error"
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
            <template #cell-region="{ row }">
              <span>{{ [row.country, row.city].filter(Boolean).join(' · ') || '—' }}</span>
            </template>
            <template #cell-asn="{ row }">
              <!-- Backend stores the value with its "AS" prefix (e.g. "AS4837"); render it verbatim. -->
              <span
                class="mono text-secondary"
                :title="row.as_org"
              >{{ row.asn || '—' }}</span>
            </template>
            <template #cell-ip_type="{ row }">
              <span class="chip">{{ ipDetectionTypeLabel(row.ip_type) }}</span>
            </template>
            <template #cell-native="{ row }">
              <StatusBadge
                variant="tag"
                v-bind="ipNativeInfo(row.native)"
              />
            </template>
            <template #empty>
              还没有 IP 检测结果，点击右上角开始检测
            </template>
          </DataTable>
        </section>

        <!-- Service Unlock -->
        <section
          class="card detect-card"
          :class="{ running: pollStates.unlock.detecting }"
        >
          <div class="detect-head">
            <div class="detect-title-inline">
              <h3 class="card-title">
                服务解锁
              </h3>
              <span class="detect-sub">
                {{ unlockLastAt ? `上次检测 ${formatRelative(unlockLastAt)}` : '流媒体 & AI 服务' }}
              </span>
            </div>
            <button
              type="button"
              class="btn small"
              :disabled="pollStates.unlock.starting || pollStates.unlock.detecting"
              @click="startDetection('unlock')"
            >
              <RefreshCw
                v-if="pollStates.unlock.detecting"
                :size="13"
                class="spin"
              />
              <Play
                v-else
                :size="12"
              />
              <span>{{ pollStates.unlock.detecting ? '检测中…' : '检测' }}</span>
            </button>
          </div>

          <p
            v-if="pollStates.unlock.notice"
            class="detect-notice"
            role="status"
          >
            {{ pollStates.unlock.notice }}
          </p>
          <ErrorBanner
            v-if="pollStates.unlock.error"
            :message="pollStates.unlock.error"
            @dismiss="pollStates.unlock.error = ''"
          />

          <div class="unlock-grid">
            <div
              v-for="tile in unlockTiles"
              :key="tile.key"
              class="unlock-tile"
            >
              <div class="unlock-hd">
                <span
                  class="unlock-logo"
                  :class="tile.toneClass"
                >{{ tile.monogram }}</span>
                <span class="unlock-name">{{ tile.label }}</span>
              </div>
              <div class="unlock-meta">
                <StatusBadge
                  v-if="tile.snapshot"
                  v-bind="unlockStatusInfo(tile.snapshot.status)"
                />
                <span
                  v-else
                  class="text-faint"
                >未检测</span>
                <span class="mono text-secondary">{{ tile.snapshot?.region || '—' }}</span>
              </div>
            </div>
          </div>
        </section>
      </div>

      <!-- Back-route matrix -->
      <section
        class="card detect-card"
        :class="{ running: pollStates.back_route.detecting }"
      >
        <div class="detect-head">
          <div class="detect-title-inline">
            <h3 class="card-title">
              三网回程路由
            </h3>
            <span class="detect-sub">基于 mtr 按 AS 号识别 CN2 GIA / 9929 / 4837 / CMIN2 / CMI</span>
          </div>
          <div class="detect-acts">
            <span
              v-if="backRouteLastAt"
              class="detect-sub"
            >上次检测 {{ formatRelative(backRouteLastAt) }}</span>
            <button
              type="button"
              class="btn small"
              :disabled="pollStates.back_route.starting || pollStates.back_route.detecting"
              @click="startDetection('back_route')"
            >
              <RefreshCw
                v-if="pollStates.back_route.detecting"
                :size="13"
                class="spin"
              />
              <Play
                v-else
                :size="12"
              />
              <span>{{ pollStates.back_route.detecting ? '检测中…' : '检测' }}</span>
            </button>
          </div>
        </div>

        <p
          v-if="pollStates.back_route.notice"
          class="detect-notice"
          role="status"
        >
          {{ pollStates.back_route.notice }}
        </p>
        <ErrorBanner
          v-if="pollStates.back_route.error"
          :message="pollStates.back_route.error"
          @dismiss="pollStates.back_route.error = ''"
        />

        <div class="route-matrix">
          <div class="rm-cell rm-head">
            城市
          </div>
          <div class="rm-cell rm-head">
            电信
          </div>
          <div class="rm-cell rm-head">
            联通
          </div>
          <div class="rm-cell rm-head">
            移动
          </div>
          <template
            v-for="row in backRouteRows"
            :key="row.city"
          >
            <div class="rm-cell rm-city">
              {{ row.label }}
            </div>
            <div
              v-for="carrier in row.carriers"
              :key="carrier.key"
              class="rm-cell"
            >
              <StatusBadge
                v-if="row.snapshot && carrier.raw"
                variant="tag"
                v-bind="carrier.info"
              />
              <span
                v-else
                class="text-faint"
              >未检测</span>
            </div>
          </template>
        </div>
      </section>

      <!-- REALITY SNI candidates -->
      <section
        class="card detect-card flush-table"
        :class="{ running: pollStates.sni.detecting }"
      >
        <div class="detect-head">
          <div class="detect-title-inline">
            <h3 class="card-title">
              REALITY SNI 优选
            </h3>
            <span class="detect-sub">
              {{ sniLastAt ? `上次检测 ${formatRelative(sniLastAt)}` : '按服务器地区探测可用的 Reality 伪装目标' }}
            </span>
          </div>
          <button
            type="button"
            class="btn small"
            :disabled="pollStates.sni.starting || pollStates.sni.detecting"
            @click="startDetection('sni')"
          >
            <RefreshCw
              v-if="pollStates.sni.detecting"
              :size="13"
              class="spin"
            />
            <Play
              v-else
              :size="12"
            />
            <span>{{ pollStates.sni.detecting ? '检测中…' : '检测' }}</span>
          </button>
        </div>

        <p
          v-if="pollStates.sni.notice"
          class="detect-notice"
          role="status"
        >
          {{ pollStates.sni.notice }}
        </p>
        <ErrorBanner
          v-if="pollStates.sni.error"
          :message="pollStates.sni.error"
          @dismiss="pollStates.sni.error = ''"
        />

        <DataTable
          :columns="sniColumns"
          :rows="sniSnapshots"
          :row-key="(row) => row.host"
          :loading="loading"
          :bordered="false"
          aria-label="REALITY SNI 候选探测结果"
        >
          <template #cell-host="{ row }">
            <span class="mono">{{ row.host }}</span>
          </template>
          <template #cell-status="{ row }">
            <StatusBadge
              variant="tag"
              v-bind="sniStatusInfo(row.status)"
            />
          </template>
          <template #cell-tls="{ row }">
            <span
              v-if="row.tls_version"
              class="mono text-secondary"
            >{{ row.tls_version }} / {{ row.alpn || '—' }}</span>
            <span
              v-else
              class="text-faint"
            >—</span>
          </template>
          <template #cell-cdn="{ row }">
            <span class="text-secondary">{{ sniCDNLabel(row.cdn) }}</span>
          </template>
          <template #cell-rtt_ms="{ row }">
            <span
              v-if="row.rtt_ms > 0"
              class="mono"
            >{{ Math.round(row.rtt_ms) }} ms</span>
            <span
              v-else
              class="text-faint"
            >—</span>
          </template>
          <template #cell-notes="{ row }">
            <span
              class="text-secondary"
              :title="row.redirect_host ? `跨域跳转 ${row.redirect_host}` : ''"
            >{{ row.notes || '—' }}</span>
          </template>
          <template #empty>
            暂无探测结果，点击「检测」从本服务器实测候选域名
          </template>
        </DataTable>
      </section>

      <!-- Recent runs -->
      <section class="card detect-card flush-table">
        <div class="detect-head">
          <div class="detect-title-inline">
            <h3 class="card-title">
              最近运行
            </h3>
            <span class="count-badge">{{ runs.length }}</span>
            <span class="detect-sub">Agent 侧检测任务状态与日志</span>
          </div>
          <span
            v-if="anyActiveRun"
            class="active-pill"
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
            <span class="mono text-secondary">{{ formatDateTime(row.requested_at) }}</span>
          </template>
          <template #cell-type="{ row }">
            {{ runTypeLabel(row) }}
          </template>
          <template #cell-state="{ row }">
            <StatusBadge v-bind="detectionRunStateInfo(row.state)" />
          </template>
          <template #cell-finished_at="{ row }">
            <span class="mono text-secondary">{{ row.finished_at ? formatDateTime(row.finished_at) : '—' }}</span>
          </template>
          <template #cell-error="{ row }">
            <span
              v-if="row.error"
              class="text-danger"
            >{{ row.error }}</span>
            <span
              v-else
              class="text-faint"
            >—</span>
          </template>
          <template #empty>
            暂无检测运行记录
          </template>
        </DataTable>
      </section>
    </template>
  </div>
</template>

<style scoped>
.detect-panel {
  display: flex;
  flex-direction: column;
  gap: 16px;
}

.detect-panel > .card + .card {
  margin-top: 0;
}

.loading-block {
  display: flex;
  justify-content: center;
  padding: 56px 0;
}

.detect-top-grid {
  display: grid;
  grid-template-columns: repeat(2, minmax(0, 1fr));
  gap: 16px;
}

.detect-top-grid > .card + .card {
  margin-top: 0;
}

.detect-card {
  position: relative;
  overflow: hidden;
}

.detect-card.flush-table {
  padding: 0;
}

.detect-card.flush-table :deep(.data-table) {
  min-width: 540px;
}

.detect-card.flush-table .detect-head {
  padding: 14px 16px;
  margin-bottom: 0;
  border-bottom: 1px solid var(--color-border);
}

.detect-card.flush-table .detect-notice,
.detect-card.flush-table :deep(.error-banner) {
  margin: 12px 16px;
}

.detect-head {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 12px;
  flex-wrap: wrap;
  margin-bottom: 14px;
}

.detect-title-inline {
  display: flex;
  align-items: baseline;
  gap: 8px;
  min-width: 0;
  flex-wrap: wrap;
}

.detect-head .card-title {
  margin: 0;
}

.detect-sub {
  font-size: 12px;
  color: var(--color-text-secondary);
}

.detect-acts {
  display: inline-flex;
  align-items: center;
  gap: 8px;
}

/* AppSelect 的触发按钮不带父组件 scope id，普通 scoped 选择器匹配不到，必须用 :deep()。 */
:deep(.source-select) {
  min-width: 158px;
}

.detect-notice {
  margin: 0 0 12px;
  padding: 8px 12px;
  border-radius: var(--radius-sm);
  background: var(--color-sunken);
  color: var(--color-text-secondary);
  font-size: 12px;
}

.running::after {
  content: '';
  position: absolute;
  inset: 0;
  pointer-events: none;
  background: linear-gradient(90deg, transparent, color-mix(in srgb, var(--color-accent) 10%, transparent), transparent);
  animation: shimmer 1.2s infinite;
}

@keyframes shimmer {
  from { transform: translateX(-100%); }
  to { transform: translateX(100%); }
}

.spin {
  animation: spin 0.9s linear infinite;
}

@keyframes spin {
  to { transform: rotate(360deg); }
}

.unlock-grid {
  display: grid;
  grid-template-columns: repeat(3, minmax(0, 1fr));
  gap: 10px;
}

.unlock-tile {
  display: flex;
  flex-direction: column;
  gap: 8px;
  padding: 12px;
  border: 1px solid var(--color-border);
  border-radius: 9px;
  background: var(--color-surface-muted);
}

.unlock-hd {
  display: flex;
  align-items: center;
  gap: 8px;
  font-weight: 600;
  font-size: 13px;
}

.unlock-name {
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.unlock-logo {
  display: grid;
  width: 24px;
  height: 24px;
  flex: none;
  place-items: center;
  border-radius: 6px;
  font-size: 11px;
  font-weight: 800;
  color: var(--color-on-accent);
  background: var(--color-primary);
}

.unlock-logo.brand-danger { background: var(--color-danger); }
.unlock-logo.brand-info { background: var(--color-info); }
.unlock-logo.brand-success { background: var(--color-success); }
.unlock-logo.brand-accent { background: var(--color-accent); }
.unlock-logo.brand-purple { background: var(--color-badge-purple); }

.unlock-meta {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 6px;
  font-size: 11.5px;
}

.route-matrix {
  display: grid;
  grid-template-columns: 82px repeat(3, minmax(0, 1fr));
  border: 1px solid var(--color-border);
  border-radius: 9px;
  overflow: hidden;
}

.rm-cell {
  padding: 11px 14px;
  border-right: 1px solid var(--color-border);
  border-bottom: 1px solid var(--color-border);
  font-size: 12.5px;
  display: flex;
  align-items: center;
}

.rm-cell:nth-child(4n) {
  border-right: 0;
}

.rm-cell:nth-last-child(-n + 4) {
  border-bottom: 0;
}

.rm-head {
  background: var(--color-surface-muted);
  color: var(--color-text-secondary);
  font-size: 11.5px;
  font-weight: 600;
}

.rm-city {
  background: var(--color-surface-muted);
  font-weight: 600;
}

.active-pill {
  padding: 2px 8px;
  border-radius: var(--radius-full);
  background: var(--color-accent-soft);
  color: var(--color-accent);
  font-size: 11.5px;
  font-weight: 600;
}

@media (max-width: 1100px) {
  .detect-top-grid {
    grid-template-columns: minmax(0, 1fr);
  }
}

@media (max-width: 640px) {
  .unlock-grid {
    grid-template-columns: repeat(2, minmax(0, 1fr));
  }
}
</style>
