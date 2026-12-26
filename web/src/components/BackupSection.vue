<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { Download, FileArchive, FileSearch, RefreshCw, RotateCcw, ShieldAlert, Trash2, Upload, X } from 'lucide-vue-next'
import {
  cancelBackupPreview,
  deleteSafetyBackup,
  downloadSafetyBackup,
  exportBackup,
  listSafetyBackups,
  previewBackup,
  restoreBackup,
} from '@/api/backups'
import { ApiError, errorMessage, type UploadOptions } from '@/api/http'
import type { BackupPreview, SafetyBackupItem } from '@/api/types'
import ConfirmDialog from '@/components/ConfirmDialog.vue'
import ErrorBanner from '@/components/ErrorBanner.vue'
import LoadingSpinner from '@/components/ui/LoadingSpinner.vue'
import SegmentedControl from '@/components/ui/SegmentedControl.vue'
import ToggleSwitch from '@/components/ui/ToggleSwitch.vue'
import { useToastStore } from '@/stores/toast'
import { formatBytes, formatDateTime } from '@/utils/format'

type ProgressKind = 'export' | 'preview' | 'restore'
type ProgressPhase = 'idle' | 'uploading' | 'processing' | 'exporting' | 'downloading'

defineProps<{ safetyBackup: string }>()
const emit = defineEmits<{
  busy: [value: boolean]
  restored: [path: string]
  safetyDeleted: [name: string]
}>()
const toast = useToastStore()
const modes = [
  { value: 'export', label: '完整导出' },
  { value: 'restore', label: '从备份恢复' },
]
const categories = [
  ['users', '用户'], ['permission_groups', '权限组'], ['servers', '服务器'],
  ['nodes', '节点'], ['custom_nodes', '自定义节点'], ['user_subscriptions', '订阅'],
  ['routing_rulesets', '分流规则集'], ['warp_accounts', 'WARP 账户'],
  ['traffic_records', '流量记录'], ['visit_records', '访问记录'], ['detection_runs', '检测记录'],
]
const mode = ref('export')
const busy = ref(false)
const error = ref('')
const password = ref('')
const repeatedPassword = ref('')
const adminPassword = ref('')
const includeHistory = ref(true)
const file = ref<File | null>(null)
const fileInput = ref<HTMLInputElement | null>(null)
const dragging = ref(false)
let dragDepth = 0
const preview = ref<BackupPreview | null>(null)
const confirming = ref(false)

const safetyItems = ref<SafetyBackupItem[]>([])
const loadingSafety = ref(false)
const safetyError = ref('')
const downloadingSafety = ref('')
const deletingSafety = ref(false)
const deleteTarget = ref<SafetyBackupItem | null>(null)
let unmounted = false
let safetyLoadSeq = 0

const operation = ref<ProgressKind | null>(null)
const phase = ref<ProgressPhase>('idle')
const uploadLoaded = ref(0)
const uploadTotal = ref(0)
const uploadPercent = ref(0)
const uploadSpeedBps = ref(0)
const elapsedSeconds = ref(0)
let activeController: AbortController | null = null
let elapsedTimer: ReturnType<typeof setInterval> | null = null
let startedAt = 0
let lastSampleAt = 0
let lastSampleBytes = 0

const canCancel = computed(() => {
  if (!busy.value || !operation.value) return false
  if (operation.value === 'restore') return false
  return phase.value !== 'idle'
})

const formattedPercent = computed(() => {
  const value = Math.max(0, Math.min(100, uploadPercent.value))
  return `${Math.round(value)}%`
})

const elapsedLabel = computed(() => {
  const total = elapsedSeconds.value
  if (total < 60) return `${total} 秒`
  const minutes = Math.floor(total / 60)
  const seconds = total % 60
  return `${minutes} 分 ${seconds} 秒`
})

const isDeterminate = computed(
  () => phase.value === 'uploading' || (phase.value === 'downloading' && uploadTotal.value > 0),
)

const progressTitle = computed(() => {
  if (phase.value === 'downloading') return '正在下载加密备份'
  if (operation.value === 'export') return '正在打包并加密备份文件'
  if (phase.value === 'uploading') return '正在上传备份文件'
  if (operation.value === 'restore') return '正在生成安全备份并恢复数据'
  return '正在服务端解密并校验备份'
})

const progressDetail = computed(() => {
  if (phase.value === 'downloading') {
    return '步骤 2 / 2 · 备份文件已生成，正在传输到本地'
  }
  if (operation.value === 'export') {
    return '步骤 1 / 2 · 正在服务端打包并压缩加密，完成后将自动开始下载'
  }
  if (operation.value === 'restore') {
    return '已复用预览时上传的文件，服务端正在生成安全备份并覆盖业务数据，请勿关闭或刷新页面'
  }
  if (phase.value === 'uploading') {
    return '步骤 1 / 2 · 上传完成后将自动开始解密与校验，恢复时无需再次上传'
  }
  return '步骤 2 / 2 · 文件已上传完成，正在解密并统计数据条目，大文件可能需要数十秒'
})

const uploadStats = computed(() => {
  const parts: string[] = []
  if (uploadTotal.value > 0) {
    parts.push(`${formatBytes(uploadLoaded.value)} / ${formatBytes(uploadTotal.value)}`)
  } else if (uploadLoaded.value > 0) {
    parts.push(formatBytes(uploadLoaded.value))
  }
  if (uploadSpeedBps.value > 0) {
    parts.push(`${formatBytes(uploadSpeedBps.value)}/s`)
  }
  return parts.join(' · ')
})

const submitLabel = computed(() => {
  if (!busy.value) {
    return mode.value === 'export' ? '下载加密备份' : preview.value ? '恢复全部数据' : '验证并预览'
  }
  if (phase.value === 'downloading') return '正在下载…'
  if (operation.value === 'export') return '正在生成备份…'
  if (phase.value === 'uploading') return '正在上传…'
  return operation.value === 'restore' ? '正在恢复…' : '正在校验…'
})

function startTracking(kind: ProgressKind, initialPhase: ProgressPhase, fileSize = 0) {
  stopTracking()
  operation.value = kind
  phase.value = initialPhase
  uploadLoaded.value = 0
  uploadTotal.value = fileSize
  uploadPercent.value = 0
  uploadSpeedBps.value = 0
  elapsedSeconds.value = 0
  startedAt = Date.now()
  lastSampleAt = startedAt
  lastSampleBytes = 0
  activeController = typeof AbortController !== 'undefined' ? new AbortController() : null
  elapsedTimer = setInterval(() => {
    elapsedSeconds.value = Math.max(0, Math.floor((Date.now() - startedAt) / 1000))
  }, 500)
}

function stopTracking() {
  if (elapsedTimer !== null) {
    clearInterval(elapsedTimer)
    elapsedTimer = null
  }
  activeController = null
  operation.value = null
  phase.value = 'idle'
  uploadLoaded.value = 0
  uploadTotal.value = 0
  uploadPercent.value = 0
  uploadSpeedBps.value = 0
  elapsedSeconds.value = 0
}

function recordTransferProgress(loaded: number, total: number, percent: number, fallbackTotal = 0) {
  const effectiveTotal = total > 0 ? total : fallbackTotal
  uploadLoaded.value = effectiveTotal > 0 ? Math.min(loaded, effectiveTotal) : loaded
  uploadTotal.value = effectiveTotal
  uploadPercent.value =
    effectiveTotal > 0 ? Math.min(100, (loaded / effectiveTotal) * 100) : percent
  const now = Date.now()
  const dt = (now - lastSampleAt) / 1000
  if (dt >= 0.3 && loaded > lastSampleBytes) {
    const instant = (loaded - lastSampleBytes) / dt
    uploadSpeedBps.value =
      uploadSpeedBps.value > 0 ? uploadSpeedBps.value * 0.6 + instant * 0.4 : instant
    lastSampleAt = now
    lastSampleBytes = loaded
  } else if (uploadSpeedBps.value === 0 && now > startedAt && loaded > 0) {
    uploadSpeedBps.value = loaded / ((now - startedAt) / 1000)
  }
}

function buildUploadOptions(fileSize: number): UploadOptions {
  return {
    signal: activeController?.signal,
    onProgress({ loaded, total, percent }) {
      if (phase.value !== 'uploading') return
      recordTransferProgress(loaded, total, percent, fileSize)
    },
    onUploadComplete() {
      if (uploadTotal.value > 0) uploadLoaded.value = uploadTotal.value
      uploadPercent.value = 100
      uploadSpeedBps.value = 0
      phase.value = 'processing'
    },
  }
}

function cancelOperation() {
  if (!canCancel.value) return
  activeController?.abort()
}

const safetyTotalBytes = computed(() =>
  safetyItems.value.reduce((sum, item) => sum + item.size, 0),
)

function triggerBlobDownload(blob: Blob, filename: string) {
  const link = document.createElement('a')
  link.href = window.URL.createObjectURL(blob)
  link.download = filename
  link.click()
  window.setTimeout(() => window.URL.revokeObjectURL(link.href), 60_000)
}

async function loadSafetyBackups() {
  const seq = ++safetyLoadSeq
  loadingSafety.value = true
  safetyError.value = ''
  try {
    const result = await listSafetyBackups()
    if (unmounted || seq !== safetyLoadSeq) return
    safetyItems.value = result.items ?? []
  } catch (cause) {
    if (unmounted || seq !== safetyLoadSeq) return
    safetyError.value = errorMessage(cause)
  } finally {
    if (!unmounted && seq === safetyLoadSeq) {
      loadingSafety.value = false
    }
  }
}

async function downloadSafety(item: SafetyBackupItem) {
  if (downloadingSafety.value || deletingSafety.value) return
  downloadingSafety.value = item.name
  safetyError.value = ''
  try {
    const blob = await downloadSafetyBackup(item.name)
    triggerBlobDownload(blob, item.name)
    toast.show('已开始下载回退备份', 'success')
  } catch (cause) {
    const message = errorMessage(cause)
    if (unmounted) toast.show(`回退备份下载失败：${message}`, 'danger')
    else safetyError.value = message
  } finally {
    if (!unmounted && downloadingSafety.value === item.name) {
      downloadingSafety.value = ''
    }
  }
}

async function confirmDeleteSafety() {
  const target = deleteTarget.value
  if (!target || deletingSafety.value || busy.value) return
  deletingSafety.value = true
  safetyError.value = ''
  try {
    await deleteSafetyBackup(target.name)
    if (unmounted) return
    safetyItems.value = safetyItems.value.filter(item => item.name !== target.name)
    deleteTarget.value = null
    emit('safetyDeleted', target.name)
    if (loadingSafety.value) void loadSafetyBackups()
    toast.show('已删除服务器回退备份', 'success')
  } catch (cause) {
    if (!unmounted) {
      safetyError.value = errorMessage(cause)
      deleteTarget.value = null
    }
  } finally {
    if (!unmounted) deletingSafety.value = false
  }
}

onMounted(() => {
  void loadSafetyBackups()
})

onBeforeUnmount(() => {
  unmounted = true
  if (canCancel.value) activeController?.abort()
  if (preview.value && !busy.value) {
    void cancelBackupPreview(preview.value.confirmation).catch(() => {})
  }
  stopTracking()
})

function clearPreview(notifyServer = false) {
  const confirmation = preview.value?.confirmation ?? ''
  preview.value = null
  confirming.value = false
  adminPassword.value = ''
  if (notifyServer && confirmation) {
    void cancelBackupPreview(confirmation).catch(() => {})
  }
}

function resetFileInput() {
  if (fileInput.value) fileInput.value.value = ''
}

function applyFile(picked: File | null) {
  if (!picked) {
    file.value = null
    resetFileInput()
    return
  }
  if (!picked.size || picked.size > 1024 ** 3) {
    file.value = null
    resetFileInput()
    error.value = '备份文件不能为空，且不能超过 1 GiB。'
    return
  }
  file.value = picked
}

function clearFile() {
  if (busy.value) return
  file.value = null
  resetFileInput()
}

function openFilePicker() {
  if (busy.value) return
  fileInput.value?.click()
}

function onDragEnter() {
  if (busy.value) return
  dragDepth += 1
  dragging.value = true
}

function onDragLeave() {
  dragDepth = Math.max(0, dragDepth - 1)
  if (dragDepth === 0) dragging.value = false
}

function onDrop(event: DragEvent) {
  dragDepth = 0
  dragging.value = false
  if (busy.value) return
  const dropped = event.dataTransfer?.files?.[0] ?? null
  if (!dropped) return
  resetFileInput()
  applyFile(dropped)
}

watch(mode, () => {
  file.value = null
  dragDepth = 0
  dragging.value = false
  resetFileInput()
  password.value = ''
  repeatedPassword.value = ''
  clearPreview(true)
  error.value = ''
}, { flush: 'sync' })

watch([file, password], () => {
  if (mode.value === 'restore') clearPreview(true)
  error.value = ''
}, { flush: 'sync' })

function selectFile(event: Event) {
  if (!(event.target instanceof HTMLInputElement)) return
  applyFile(event.target.files?.[0] ?? null)
}

async function run(action: () => Promise<void>) {
  if (busy.value) return
  busy.value = true
  emit('busy', true)
  error.value = ''
  try {
    await action()
  } catch (cause) {
    if (cause instanceof ApiError && cause.code === 'aborted') {
      toast.show('已取消当前操作')
    } else {
      error.value = errorMessage(cause)
    }
  } finally {
    stopTracking()
    adminPassword.value = ''
    busy.value = false
    emit('busy', false)
  }
}

async function download() {
  if (!password.value.trim()) {
    error.value = '请输入备份密码，不能全为空白。'
    return
  }
  if (password.value !== repeatedPassword.value) {
    error.value = '两次输入的备份密码不一致。'
    return
  }
  if (!adminPassword.value || password.value === adminPassword.value) {
    error.value = '请输入当前管理员密码，不能与备份密码相同。'
    return
  }
  startTracking('export', 'exporting')
  const blob = await exportBackup(password.value, adminPassword.value, {
    includeHistory: includeHistory.value,
    signal: activeController?.signal,
    onProgress({ loaded, total, percent }) {
      if (phase.value === 'exporting') {
        phase.value = 'downloading'
        startedAt = Date.now()
        lastSampleAt = startedAt
        lastSampleBytes = 0
        uploadSpeedBps.value = 0
      }
      if (phase.value !== 'downloading') return
      recordTransferProgress(loaded, total, percent, 0)
    },
  })
  triggerBlobDownload(blob, `vps-node-${new Date().toISOString().replace(/[:.]/g, '-')}.vnbak`)
  password.value = ''
  repeatedPassword.value = ''
  toast.show('已开始下载加密备份', 'success')
}

async function inspect() {
  const selected = file.value
  const secret = password.value
  if (!selected) {
    error.value = '请选择加密备份文件（.vnbak）。'
    return
  }
  if (!secret) return
  const fileSize = selected.size ?? 0
  startTracking('preview', 'uploading', fileSize)
  const result = await previewBackup(selected, secret, buildUploadOptions(fileSize))
  if (selected === file.value && secret === password.value) preview.value = result
}

function stillValid() {
  if (!preview.value || !adminPassword.value) return false
  if (Date.parse(preview.value.expires_at) > Date.now()) return true
  clearPreview()
  error.value = '预览已过期，请重新验证备份文件。'
  return false
}

function submit() {
  if (busy.value) return
  if (mode.value === 'export') return run(download)
  if (!preview.value) return run(inspect)
  if (stillValid()) confirming.value = true
}

async function restore() {
  if (!confirming.value || busy.value || !stillValid() || !file.value || !preview.value) return
  const confirmation = preview.value.confirmation
  confirming.value = false
  let safetyPath = ''
  await run(async () => {
    let keepPreview = false
    try {
      startTracking('restore', 'processing')
      const result = await restoreBackup(password.value, adminPassword.value, confirmation)
      clearPreview(false)
      password.value = ''
      safetyPath = result.safety_backup
    } catch (cause) {
      if (cause instanceof ApiError && (cause.status === 403 || cause.status === 429)) {
        keepPreview = true
        throw cause
      }
      if (
        cause instanceof ApiError &&
        cause.code !== 'aborted' &&
        (cause.status === 0 || cause.code === 'bad_response')
      ) {
        throw new Error('未收到完整的恢复结果。请先刷新并核对面板数据，避免重复恢复。')
      }
      throw cause
    } finally {
      if (!keepPreview) clearPreview(false)
    }
  })
  if (safetyPath) {
    emit('restored', safetyPath)
    void loadSafetyBackups()
  }
}
</script>

<template>
  <section class="backup">
    <div class="card-head">
      <h2 class="card-title">
        数据备份
      </h2>
      <SegmentedControl
        v-model="mode"
        :items="modes"
        :inert="busy"
        aria-label="备份操作"
      />
    </div>
    <p class="intro">
      包括全部用户、授权、服务器、节点、订阅、分流、WARP 账户、业务设置与留存的历史记录。不包含管理员、登录会话、部署配置、在线状态和缓存。
    </p>
    <div
      v-if="safetyBackup"
      class="notice success"
      role="status"
    >
      <strong>恢复成功。</strong> 恢复前的加密备份已保存在面板服务器，请使用此次上传文件的备份密码解锁：
      <div class="mono">
        {{ safetyBackup }}
      </div>
    </div>
    <div class="notice warning">
      <ShieldAlert :size="17" />
      加密文件包含凭据与密钥，可能包含源面板的应用密钥（PANEL_APP_KEY）。请分开保管文件和备份密码，密码丢失后无法解密。
    </div>
    <form
      class="backup-form"
      autocomplete="off"
      :aria-busy="busy"
      @submit.prevent="submit"
    >
      <div
        v-if="mode === 'restore'"
        class="field"
      >
        <label for="backup-file">加密备份文件</label>
        <input
          id="backup-file"
          ref="fileInput"
          type="file"
          accept=".vnbak"
          class="file-input-sr"
          :disabled="busy"
          @change="selectFile"
        >
        <div
          v-if="!file"
          class="upload-zone"
          :class="{ 'is-dragging': dragging, 'is-disabled': busy }"
          role="button"
          :tabindex="busy ? -1 : 0"
          :aria-disabled="busy"
          @click="openFilePicker"
          @keydown.enter.prevent="openFilePicker"
          @keydown.space.prevent="openFilePicker"
          @dragenter.prevent="onDragEnter"
          @dragover.prevent
          @dragleave.prevent="onDragLeave"
          @drop.prevent="onDrop"
        >
          <span
            class="upload-icon"
            aria-hidden="true"
          >
            <Upload :size="18" />
          </span>
          <div class="upload-copy">
            <span class="upload-title">
              {{ dragging ? '松开鼠标以导入备份文件' : '点击选择或拖拽 .vnbak 文件到此处' }}
            </span>
            <span class="upload-sub">仅支持当前格式的加密备份，最大 1 GiB · 预览不会修改数据</span>
          </div>
        </div>
        <div
          v-else
          class="file-card"
          :class="{ 'is-dragging': dragging, 'is-disabled': busy }"
          @dragenter.prevent="onDragEnter"
          @dragover.prevent
          @dragleave.prevent="onDragLeave"
          @drop.prevent="onDrop"
        >
          <span
            class="file-icon"
            aria-hidden="true"
          >
            <FileArchive :size="18" />
          </span>
          <div class="file-meta">
            <span
              class="file-name"
              :title="file.name"
            >{{ file.name }}</span>
            <span class="file-size num">
              {{ formatBytes(file.size) }} · 预览不会修改数据
            </span>
          </div>
          <div class="file-actions">
            <button
              type="button"
              class="btn secondary small"
              :disabled="busy"
              @click="openFilePicker"
            >
              更换
            </button>
            <button
              type="button"
              class="file-remove"
              title="移除文件"
              aria-label="移除文件"
              :disabled="busy"
              @click="clearFile"
            >
              <X :size="14" />
            </button>
          </div>
        </div>
      </div>
      <div class="field">
        <label for="backup-password">{{ mode === 'export' ? '设置备份密码' : '备份密码' }}</label>
        <input
          id="backup-password"
          v-model="password"
          type="password"
          autocomplete="off"
          :disabled="busy"
          required
        >
        <p
          v-if="mode === 'export'"
          class="form-help"
        >
          建议使用强密码，不得与管理员密码相同。
        </p>
      </div>
      <div
        v-if="mode === 'export'"
        class="field"
      >
        <label for="backup-repeat">确认备份密码</label>
        <input
          id="backup-repeat"
          v-model="repeatedPassword"
          type="password"
          autocomplete="off"
          :disabled="busy"
          required
        >
      </div>
      <div
        v-if="preview"
        class="preview"
        aria-live="polite"
      >
        <strong>备份预览 · {{ formatDateTime(preview.created_at) }}</strong>
        <p class="form-help">
          来源面板 {{ preview.panel_version }} · 文件格式 v{{ preview.format_version }} · 确认有效期至 {{ formatDateTime(preview.expires_at) }}
        </p>
        <dl class="counts">
          <div
            v-for="[key, label] in categories"
            :key="key"
            class="info-item"
          >
            <dt class="info-label">
              {{ label }}
            </dt>
            <dd class="num">
              {{ (preview.counts[key] ?? 0).toLocaleString() }}
            </dd>
          </div>
        </dl>
        <p class="form-help">
          将覆盖当前面板全部业务数据，不合并。恢复前会自动在服务器生成加密备份，密码与本次上传的备份相同。
        </p>
      </div>
      <div
        v-if="mode === 'export'"
        class="field"
      >
        <div class="history-toggle">
          <div class="history-copy">
            <span class="history-title">包含历史流量、访问与检测记录</span>
            <span class="history-sub">
              关闭后仅导出用户、节点、服务器、订阅、分流与 WARP 等核心配置，文件更小
            </span>
          </div>
          <ToggleSwitch
            v-model="includeHistory"
            :disabled="busy"
            label="包含历史流量、访问与检测记录"
          />
        </div>
      </div>
      <div
        v-if="mode === 'export' || preview"
        class="field"
      >
        <label for="backup-admin">当前面板管理员密码</label>
        <input
          id="backup-admin"
          v-model="adminPassword"
          type="password"
          autocomplete="current-password"
          :disabled="busy"
          required
        >
      </div>
      <div
        v-if="busy && phase !== 'idle'"
        class="progress-panel"
        :class="{ 'is-danger': operation === 'restore' && phase === 'processing' }"
        role="status"
        aria-live="polite"
      >
        <div class="progress-head">
          <div class="progress-title-row">
            <LoadingSpinner size="sm" />
            <span class="progress-title">{{ progressTitle }}</span>
          </div>
          <div class="progress-head-right">
            <span
              v-if="isDeterminate"
              class="progress-badge num"
            >{{ formattedPercent }}</span>
            <span
              v-else
              class="progress-badge num"
            >已耗时 {{ elapsedLabel }}</span>
            <button
              v-if="canCancel"
              type="button"
              class="btn secondary small"
              @click="cancelOperation"
            >
              取消
            </button>
          </div>
        </div>
        <div
          class="progress-track"
          role="progressbar"
          :aria-label="progressTitle"
          :aria-valuemin="0"
          :aria-valuemax="100"
          :aria-valuenow="isDeterminate ? Math.round(uploadPercent) : undefined"
        >
          <div
            class="progress-fill"
            :class="{
              'is-indeterminate': !isDeterminate,
              'is-danger': operation === 'restore' && phase === 'processing',
            }"
            :style="isDeterminate ? { width: `${uploadPercent}%` } : undefined"
          />
        </div>
        <div class="progress-meta">
          <span class="progress-detail">{{ progressDetail }}</span>
          <span
            v-if="(phase === 'uploading' || phase === 'downloading') && uploadStats"
            class="progress-stats num"
          >{{ uploadStats }}</span>
        </div>
      </div>
      <ErrorBanner
        :message="error"
        @dismiss="error = ''"
      />
      <div class="actions">
        <button
          v-if="preview"
          type="button"
          class="btn secondary"
          :disabled="busy"
          @click="clearPreview(true)"
        >
          取消预览
        </button>
        <button
          type="submit"
          class="btn"
          :class="{ 'is-loading': busy, danger: preview }"
          :disabled="busy"
        >
          <LoadingSpinner
            v-if="busy"
            size="sm"
          />
          <Download
            v-else-if="mode === 'export'"
            :size="15"
          />
          <RotateCcw
            v-else-if="preview"
            :size="15"
          />
          <FileSearch
            v-else
            :size="15"
          />
          {{ submitLabel }}
        </button>
      </div>
    </form>
    <div class="safety-section">
      <div class="safety-head">
        <div class="safety-head-copy">
          <h3 class="safety-title">
            服务器回退备份
          </h3>
          <span
            v-if="safetyItems.length"
            class="safety-summary num"
          >
            {{ safetyItems.length }} 份 · 共 {{ formatBytes(safetyTotalBytes) }}
          </span>
        </div>
        <button
          type="button"
          class="btn secondary small"
          :disabled="loadingSafety || busy"
          @click="loadSafetyBackups"
        >
          <RefreshCw
            :size="13"
            :class="{ 'is-spinning': loadingSafety }"
          />
          刷新
        </button>
      </div>
      <p class="safety-desc">
        每次执行覆盖恢复前，面板会自动把当前数据加密保存在服务器；请使用对应恢复时上传文件的备份密码解锁。
      </p>
      <ErrorBanner
        :message="safetyError"
        @dismiss="safetyError = ''"
      />
      <div
        v-if="loadingSafety && !safetyItems.length"
        class="safety-empty"
      >
        <LoadingSpinner size="sm" />
        <span>正在读取回退备份列表…</span>
      </div>
      <p
        v-else-if="!safetyItems.length"
        class="safety-empty"
      >
        暂无服务器回退备份。执行一次「从备份恢复」后会自动生成。
      </p>
      <ul
        v-else
        class="safety-list"
      >
        <li
          v-for="item in safetyItems"
          :key="item.name"
          class="safety-item"
        >
          <span
            class="file-icon"
            aria-hidden="true"
          >
            <FileArchive :size="16" />
          </span>
          <div class="safety-meta">
            <span
              class="safety-name mono"
              :title="item.name"
            >{{ item.name }}</span>
            <span class="safety-sub num">
              {{ formatBytes(item.size) }} · {{ formatDateTime(item.created_at) }}
            </span>
          </div>
          <div class="safety-actions">
            <button
              type="button"
              class="btn secondary small"
              :disabled="Boolean(downloadingSafety) || deletingSafety"
              @click="downloadSafety(item)"
            >
              <LoadingSpinner
                v-if="downloadingSafety === item.name"
                size="sm"
              />
              <Download
                v-else
                :size="13"
              />
              下载
            </button>
            <button
              type="button"
              class="file-remove"
              title="删除回退备份"
              aria-label="删除回退备份"
              :disabled="busy || deletingSafety || downloadingSafety === item.name"
              @click="deleteTarget = item"
            >
              <Trash2 :size="14" />
            </button>
          </div>
        </li>
      </ul>
    </div>
    <ConfirmDialog
      :open="confirming"
      title="确认覆盖全部业务数据？"
      :message="`将恢复 ${formatDateTime(preview?.created_at)} 导出的完整备份，替换本面板全部业务数据和业务设置。当前管理员和本机部署配置不变。\n覆盖前会用本次备份密码保存回退文件。恢复过程中请勿关闭页面。`"
      confirm-text="确认覆盖并恢复"
      danger
      :loading="busy"
      @confirm="restore"
      @cancel="!busy && (confirming = false)"
    />
    <ConfirmDialog
      :open="Boolean(deleteTarget)"
      title="确认删除服务器回退备份？"
      :message="`将永久删除服务器上的 ${deleteTarget?.name ?? ''}（${formatBytes(deleteTarget?.size ?? 0)}），删除后无法恢复。建议先下载留存。`"
      confirm-text="确认删除"
      danger
      :loading="deletingSafety"
      @confirm="confirmDeleteSafety"
      @cancel="!deletingSafety && (deleteTarget = null)"
    />
  </section>
</template>

<style scoped>
.backup,
.backup-form {
  display: grid;
  grid-template-columns: minmax(0, 1fr);
  gap: 16px;
  overflow-wrap: anywhere;
}

.intro,
.notice,
.preview {
  margin: 0;
  font-size: 13px;
  line-height: 1.65;
}

.intro {
  color: var(--color-text-secondary);
}

.notice,
.preview {
  padding: 12px 14px;
  border-radius: var(--radius-md);
}

.warning {
  background: var(--color-warning-soft);
  border: 1px solid var(--color-warning-border);
}

.warning svg {
  color: var(--color-warning);
  vertical-align: middle;
}

.success {
  background: var(--color-success-soft);
  border: 1px solid var(--color-success-border);
}

.backup-form .field {
  max-width: 460px;
}

.file-input-sr {
  position: absolute;
  width: 1px;
  height: 1px;
  padding: 0;
  margin: -1px;
  overflow: hidden;
  clip-path: inset(50%);
  white-space: nowrap;
  border: 0;
}

.upload-zone {
  display: flex;
  align-items: center;
  gap: 14px;
  padding: 16px;
  border: 1.5px dashed var(--color-border-strong);
  border-radius: var(--radius-lg);
  background: var(--color-surface-muted);
  cursor: pointer;
  user-select: none;
  transition: border-color 0.16s ease, background-color 0.16s ease, box-shadow 0.16s ease;
}

.upload-zone:hover:not(.is-disabled) {
  border-color: var(--color-text-ink-2);
  background: var(--color-surface);
}

.upload-zone:focus-visible {
  outline: none;
  border-color: var(--color-primary);
  box-shadow: 0 0 0 3px var(--color-focus-ring);
}

.upload-zone.is-dragging,
.file-card.is-dragging {
  border-style: dashed;
  border-color: var(--color-accent);
  background: var(--color-accent-soft);
}

.upload-zone.is-disabled,
.file-card.is-disabled {
  opacity: 0.6;
  cursor: not-allowed;
}

.upload-icon,
.file-icon {
  flex: none;
  display: inline-flex;
  align-items: center;
  justify-content: center;
  width: 38px;
  height: 38px;
  border-radius: var(--radius-md);
}

.upload-icon {
  background: var(--color-surface);
  border: 1px solid var(--color-border);
  color: var(--color-text-ink-2);
  transition: border-color 0.16s ease, color 0.16s ease, background-color 0.16s ease;
}

.upload-zone:hover:not(.is-disabled) .upload-icon {
  border-color: var(--color-border-strong);
  color: var(--color-text);
}

.upload-zone.is-dragging .upload-icon {
  border-color: var(--color-accent-border);
  background: var(--color-surface);
  color: var(--color-accent);
}

.upload-copy,
.file-meta {
  display: flex;
  flex-direction: column;
  gap: 2px;
  min-width: 0;
  flex: 1;
}

.upload-title,
.file-name {
  font-size: 13px;
  font-weight: 600;
  color: var(--color-text);
  line-height: 1.4;
}

.upload-sub,
.file-size {
  font-size: 12px;
  color: var(--color-text-secondary);
  line-height: 1.4;
}

.file-card {
  display: flex;
  align-items: center;
  gap: 12px;
  padding: 12px 14px;
  border: 1px solid var(--color-border-strong);
  border-radius: var(--radius-lg);
  background: var(--color-surface);
  transition: border-color 0.16s ease, background-color 0.16s ease;
}

.file-icon {
  background: var(--color-accent-soft);
  border: 1px solid var(--color-accent-border);
  color: var(--color-accent);
}

.file-name {
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.file-actions {
  display: flex;
  align-items: center;
  gap: 6px;
  flex: none;
}

.file-remove {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  width: 28px;
  height: 28px;
  padding: 0;
  border: 1px solid transparent;
  border-radius: var(--radius-sm);
  background: transparent;
  color: var(--color-text-secondary);
  cursor: pointer;
  transition: background-color 0.15s ease, color 0.15s ease, border-color 0.15s ease;
}

.file-remove:hover:not(:disabled) {
  background: var(--color-danger-soft);
  border-color: var(--color-danger-border);
  color: var(--color-danger);
}

.file-remove:disabled {
  cursor: not-allowed;
  opacity: 0.5;
}

.preview {
  background: var(--color-sunken);
}

.counts {
  display: grid;
  grid-template-columns: repeat(auto-fit, minmax(105px, 1fr));
  gap: 12px;
}

.counts dd {
  margin: 0;
  font-weight: 600;
}

.progress-panel {
  display: flex;
  flex-direction: column;
  gap: 10px;
  max-width: 460px;
  padding: 13px 14px;
  border: 1px solid var(--color-border-strong);
  border-radius: var(--radius-lg);
  background: var(--color-surface);
}

.progress-panel.is-danger {
  border-color: var(--color-warning-border);
  background: var(--color-warning-soft);
}

.progress-head {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 10px;
  flex-wrap: wrap;
}

.progress-title-row {
  display: inline-flex;
  align-items: center;
  gap: 8px;
  min-width: 0;
}

.progress-title {
  font-size: 13px;
  font-weight: 600;
  color: var(--color-text);
  line-height: 1.4;
}

.progress-head-right {
  display: inline-flex;
  align-items: center;
  gap: 8px;
  flex: none;
}

.progress-badge {
  font-size: 12px;
  font-weight: 600;
  color: var(--color-text-ink-2);
}

.progress-track {
  position: relative;
  width: 100%;
  height: 6px;
  border-radius: var(--radius-full);
  background: var(--color-sunken);
  overflow: hidden;
}

.progress-fill {
  height: 100%;
  border-radius: var(--radius-full);
  background: var(--color-accent);
  transition: width 0.18s ease;
}

.progress-fill.is-danger {
  background: var(--color-warning);
}

.progress-fill.is-indeterminate {
  width: 38%;
  transition: none;
  animation: backup-indeterminate 1.4s ease-in-out infinite;
}

.progress-meta {
  display: flex;
  align-items: baseline;
  justify-content: space-between;
  gap: 8px 12px;
  flex-wrap: wrap;
  font-size: 12px;
  line-height: 1.5;
}

.progress-detail {
  color: var(--color-text-secondary);
}

.progress-stats {
  color: var(--color-text-ink-2);
  margin-left: auto;
}

@keyframes backup-indeterminate {
  0% {
    transform: translateX(-110%);
  }
  50% {
    transform: translateX(135%);
  }
  100% {
    transform: translateX(280%);
  }
}

.history-toggle {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 14px;
  padding: 12px 14px;
  border: 1px solid var(--color-border);
  border-radius: var(--radius-lg);
  background: var(--color-surface-muted);
}

.history-copy {
  display: flex;
  flex-direction: column;
  gap: 2px;
  min-width: 0;
}

.history-title {
  font-size: 13px;
  font-weight: 600;
  color: var(--color-text);
  line-height: 1.4;
}

.history-sub {
  font-size: 12px;
  color: var(--color-text-secondary);
  line-height: 1.45;
}

.safety-section {
  display: flex;
  flex-direction: column;
  gap: 12px;
  margin-top: 8px;
  padding-top: 20px;
  border-top: 1px solid var(--color-border);
}

.safety-head {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 12px;
  flex-wrap: wrap;
}

.safety-head-copy {
  display: inline-flex;
  align-items: baseline;
  gap: 10px;
  flex-wrap: wrap;
}

.safety-title {
  margin: 0;
  font-size: 14px;
  font-weight: 600;
  color: var(--color-text);
}

.safety-summary {
  font-size: 12px;
  color: var(--color-text-secondary);
}

.safety-desc {
  margin: 0;
  font-size: 12.5px;
  line-height: 1.6;
  color: var(--color-text-secondary);
}

.safety-empty {
  display: inline-flex;
  align-items: center;
  gap: 8px;
  margin: 0;
  padding: 12px 14px;
  border: 1px dashed var(--color-border);
  border-radius: var(--radius-md);
  background: var(--color-surface-muted);
  font-size: 12.5px;
  color: var(--color-text-secondary);
}

.safety-list {
  display: flex;
  flex-direction: column;
  gap: 8px;
  margin: 0;
  padding: 0;
  list-style: none;
}

.safety-item {
  display: flex;
  align-items: center;
  gap: 12px;
  padding: 10px 12px;
  border: 1px solid var(--color-border);
  border-radius: var(--radius-lg);
  background: var(--color-surface);
}

.safety-meta {
  display: flex;
  flex-direction: column;
  gap: 2px;
  min-width: 0;
  flex: 1;
}

.safety-name {
  font-size: 12.5px;
  font-weight: 600;
  color: var(--color-text);
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.safety-sub {
  font-size: 12px;
  color: var(--color-text-secondary);
}

.safety-actions {
  display: flex;
  align-items: center;
  gap: 6px;
  flex: none;
}

.is-spinning {
  animation: backup-spin 0.9s linear infinite;
}

@keyframes backup-spin {
  to {
    transform: rotate(360deg);
  }
}

@media (prefers-reduced-motion: reduce) {
  .progress-fill.is-indeterminate {
    width: 100%;
    opacity: 0.65;
    animation: none;
  }

  .is-spinning {
    animation: none;
  }
}
</style>
