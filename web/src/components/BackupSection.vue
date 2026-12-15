<script setup lang="ts">
import { ref, watch } from 'vue'
import { Download, FileSearch, RotateCcw, ShieldAlert } from 'lucide-vue-next'
import { exportBackup, previewBackup, restoreBackup } from '@/api/backups'
import { ApiError, errorMessage } from '@/api/http'
import type { BackupPreview } from '@/api/types'
import ConfirmDialog from '@/components/ConfirmDialog.vue'
import ErrorBanner from '@/components/ErrorBanner.vue'
import LoadingSpinner from '@/components/ui/LoadingSpinner.vue'
import SegmentedControl from '@/components/ui/SegmentedControl.vue'
import { useToastStore } from '@/stores/toast'
import { formatDateTime } from '@/utils/format'

defineProps<{ safetyBackup: string }>()
const emit = defineEmits<{ busy: [value: boolean]; restored: [path: string] }>()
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
const file = ref<File | null>(null)
const preview = ref<BackupPreview | null>(null)
const confirming = ref(false)

function clearPreview() {
  preview.value = null
  confirming.value = false
  adminPassword.value = ''
}

watch(mode, () => {
  file.value = null
  password.value = ''
  repeatedPassword.value = ''
  clearPreview()
  error.value = ''
}, { flush: 'sync' })

watch([file, password], () => {
  if (mode.value === 'restore') clearPreview()
  error.value = ''
}, { flush: 'sync' })

function selectFile(event: Event) {
  if (!(event.target instanceof HTMLInputElement)) return
  file.value = event.target.files?.[0] ?? null
  if (file.value && (!file.value.size || file.value.size > 1024 ** 3)) {
    file.value = null
    event.target.value = ''
    error.value = '备份文件不能为空，且不能超过 1 GiB。'
  }
}

async function run(action: () => Promise<void>) {
  if (busy.value) return
  busy.value = true
  emit('busy', true)
  error.value = ''
  try {
    await action()
  } catch (cause) {
    error.value = errorMessage(cause)
  } finally {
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
  const blob = await exportBackup(password.value, adminPassword.value)
  const link = document.createElement('a')
  link.href = window.URL.createObjectURL(blob)
  link.download = `vps-node-${new Date().toISOString().replace(/[:.]/g, '-')}.vnbak`
  link.click()
  window.setTimeout(() => window.URL.revokeObjectURL(link.href), 60_000)
  password.value = ''
  repeatedPassword.value = ''
  toast.show('已开始下载加密备份', 'success')
}

async function inspect() {
  const selected = file.value
  const secret = password.value
  if (!selected || !secret) return
  const result = await previewBackup(selected, secret)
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
  const selected = file.value
  const confirmation = preview.value.confirmation
  let safetyPath = ''
  await run(async () => {
    try {
      const result = await restoreBackup(selected, password.value, adminPassword.value, confirmation)
      password.value = ''
      safetyPath = result.safety_backup
    } catch (cause) {
      if (cause instanceof ApiError && (cause.status === 0 || cause.code === 'bad_response')) {
        throw new Error('未收到完整的恢复结果。请先刷新并核对面板数据，避免重复恢复。')
      }
      throw cause
    } finally {
      clearPreview()
    }
  })
  if (safetyPath) emit('restored', safetyPath)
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
          type="file"
          accept=".vnbak"
          :disabled="busy"
          required
          @change="selectFile"
        >
        <p class="form-help">
          仅支持当前格式的 .vnbak 文件，最大 1 GiB。预览不会修改数据。
        </p>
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
          @click="clearPreview"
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
          {{ mode === 'export' ? '下载加密备份' : preview ? '恢复全部数据' : '验证并预览' }}
        </button>
      </div>
    </form>
    <ConfirmDialog
      :open="confirming"
      title="确认覆盖全部业务数据？"
      :message="`将恢复 ${formatDateTime(preview?.created_at)} 导出的完整备份，替换本面板全部业务数据和业务设置。当前管理员和本机部署配置不变。\n覆盖前会用本次备份密码保存回退文件。恢复过程中请勿关闭页面。`"
      confirm-text="确认覆盖并恢复"
      danger
      :loading="busy"
      @confirm="restore"
      @cancel="!busy && clearPreview()"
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
  max-width: 420px;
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
</style>
