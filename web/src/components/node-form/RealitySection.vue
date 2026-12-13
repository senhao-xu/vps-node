<script setup lang="ts">
import { computed, onMounted, onUnmounted, ref, watch } from 'vue'
import { generateRealityKeypair } from '@/api/nodes'
import { getServerDetections, runServerDetection } from '@/api/detections'
import { ApiError, errorMessage } from '@/api/http'
import type { SNIDetectionResult } from '@/api/types'
import { sniCDNLabel } from '@/utils/labels'
import CopyText from '@/components/CopyText.vue'
import ToggleSwitch from '@/components/ui/ToggleSwitch.vue'

const props = defineProps<{
  isEdit: boolean
  /** 对话框提交中时禁用“一键生成”按钮（与原实现一致）。 */
  submitting: boolean
  /** 节点所属服务器；缺省（创建时未选定服务器）则禁用推荐。 */
  serverId?: number
}>()

const emit = defineEmits<{
  // 生成开始时先发空串清掉对话框级错误横幅，失败时发错误文案。
  (e: 'error', message: string): void
}>()

const privateKey = defineModel<string>('privateKey', { required: true })
const publicKey = defineModel<string>('publicKey', { required: true })
const shortId = defineModel<string>('shortId', { required: true })
const serverName = defineModel<string>('serverName', { required: true })
const serverPort = defineModel<string | number | null>('serverPort', { required: true })
const allowInsecure = defineModel<boolean>('allowInsecure', { required: true })

const generating = ref(false)

async function generate() {
  generating.value = true
  emit('error', '')
  try {
    const generated = await generateRealityKeypair()
    privateKey.value = generated.private_key
    publicKey.value = generated.public_key
    shortId.value = generated.short_id
  } catch (err) {
    emit('error', errorMessage(err))
  } finally {
    generating.value = false
  }
}

const SNI_POLL_INTERVAL_MS = 3000
const SNI_POLL_TIMEOUT_MS = 90000

const candidates = ref<SNIDetectionResult[]>([])
const recommending = ref(false)
const showCandidates = ref(false)
const recommendError = ref('')
/** serverName 由推荐自动填入时标记，切换服务器后随之清空。 */
const autoFilled = ref(false)

const okCandidates = computed(() => candidates.value.filter((c) => c.status === 'ok').slice(0, 8))

let pollTimer: ReturnType<typeof setTimeout> | null = null
let pollWake: (() => void) | null = null
let pollDeadline = 0
let generation = 0

function cancelPollTimer(): void {
  if (pollTimer !== null) {
    clearTimeout(pollTimer)
    pollTimer = null
  }
  if (pollWake !== null) {
    const wake = pollWake
    pollWake = null
    wake()
  }
}

onUnmounted(() => {
  generation += 1
  cancelPollTimer()
})

watch(
  () => props.serverId,
  (id, old) => {
    if (id === old) return
    generation += 1
    cancelPollTimer()
    recommending.value = false
    candidates.value = []
    showCandidates.value = false
    recommendError.value = ''
    if (autoFilled.value && serverName.value) {
      serverName.value = ''
      autoFilled.value = false
    }
  },
)

function sleep(ms: number): Promise<void> {
  cancelPollTimer()
  return new Promise((resolve) => {
    pollWake = resolve
    pollTimer = setTimeout(() => {
      pollTimer = null
      pollWake = null
      resolve()
    }, ms)
  })
}

function applyBest(): void {
  if (!serverName.value && okCandidates.value.length > 0) {
    serverName.value = okCandidates.value[0]!.host
    autoFilled.value = true
  }
}

/** 挂载时（创建模式）拉取已有探测结果静默预填；编辑模式不打扰。 */
onMounted(async () => {
  const targetServerId = props.serverId
  if (props.isEdit || !targetServerId) return
  const seq = generation
  try {
    const overview = await getServerDetections(targetServerId)
    if (seq !== generation) return
    candidates.value = overview.sni ?? []
    applyBest()
  } catch {
    // 推荐是可选增强，失败静默。
  }
})

async function pollUntilTerminal(targetServerId: number, seq: number): Promise<void> {
  pollDeadline = Date.now() + SNI_POLL_TIMEOUT_MS
  while (Date.now() < pollDeadline && seq === generation) {
    await sleep(SNI_POLL_INTERVAL_MS)
    if (seq !== generation) return
    const overview = await getServerDetections(targetServerId)
    if (seq !== generation) return
    candidates.value = overview.sni ?? []
    const run = overview.runs.find((r) => r.type === 'sni')
    if (run && (run.state === 'completed' || run.state === 'failed')) {
      if (run.state === 'failed') {
        recommendError.value = run.error ? `探测失败：${run.error}` : '探测失败'
      }
      applyBest()
      return
    }
  }
}

async function recommend() {
  const targetServerId = props.serverId
  if (!targetServerId || recommending.value || props.submitting) return
  const seq = ++generation
  recommending.value = true
  recommendError.value = ''
  try {
    const overview = await getServerDetections(targetServerId)
    if (seq !== generation) return
    candidates.value = overview.sni ?? []
    if (okCandidates.value.length > 0) {
      showCandidates.value = true
      applyBest()
      return
    }
    // 无结果则现场发起探测；409 表示已有任务在跑，直接等它。
    try {
      await runServerDetection(targetServerId, 'sni')
    } catch (err) {
      if (seq !== generation) return
      if (!(err instanceof ApiError && err.status === 409)) throw err
    }
    if (seq !== generation) return
    showCandidates.value = true
    await pollUntilTerminal(targetServerId, seq)
  } catch (err) {
    if (seq === generation) recommendError.value = errorMessage(err)
  } finally {
    if (seq === generation) recommending.value = false
  }
}

function pick(candidate: SNIDetectionResult) {
  serverName.value = candidate.host
  showCandidates.value = false
}
</script>

<template>
  <div class="settings-box">
    <div class="section-label">
      Reality
    </div>
    <div class="reality-actions">
      <div>
        <strong>Reality 密钥</strong>
        <p>生成匹配的 X25519 密钥对和 Short ID。</p>
      </div>
      <button
        type="button"
        class="btn secondary small"
        :disabled="generating || props.submitting"
        @click="generate"
      >
        {{ generating ? '生成中…' : publicKey ? '重新生成' : '一键生成' }}
      </button>
    </div>
    <div
      v-if="publicKey"
      class="public-key"
    >
      <span>公钥</span>
      <CopyText
        class="mono"
        :text="publicKey"
        :display="publicKey"
      />
    </div>
    <div class="field secret-field">
      <label for="vless-key">Reality 私钥{{ isEdit ? '（留空保持不变）' : '' }}</label>
      <input
        id="vless-key"
        v-model="privateKey"
        type="password"
        autocomplete="new-password"
        :placeholder="isEdit ? '留空保持不变' : '点击一键生成或手工填写'"
      >
    </div>
    <div class="form-row">
      <div class="field sni-field">
        <div class="sni-head">
          <label for="vless-server-name">Server Name</label>
          <button
            type="button"
            class="btn secondary small"
            :disabled="recommending || props.submitting || !props.serverId"
            :title="props.serverId ? '按服务器地区实测并推荐伪装目标' : '先选择服务器后可用'"
            @click="recommend"
          >
            {{ recommending ? '探测中…' : '推荐' }}
          </button>
        </div>
        <input
          id="vless-server-name"
          v-model="serverName"
          type="text"
          placeholder="例如 www.example.com"
        >
        <p
          v-if="recommendError"
          class="sni-error"
        >
          {{ recommendError }}
        </p>
        <div
          v-if="showCandidates && okCandidates.length > 0"
          class="sni-list"
        >
          <button
            v-for="candidate in okCandidates"
            :key="candidate.host"
            type="button"
            class="sni-item"
            @click="pick(candidate)"
          >
            <span class="mono">{{ candidate.host }}</span>
            <span class="sni-meta">
              {{ Math.round(candidate.rtt_ms) }}ms · {{ sniCDNLabel(candidate.cdn) }}
            </span>
          </button>
          <p class="sni-hint">
            按实测握手延迟排序，点击填入；完整结果见服务器的「REALITY SNI 优选」检测面板。
          </p>
        </div>
      </div>
      <div class="field port-field">
        <label for="vless-server-port">握手端口</label>
        <input
          id="vless-server-port"
          v-model.number="serverPort"
          type="number"
          min="1"
          max="65535"
          placeholder="443"
        >
      </div>
    </div>
    <div class="field">
      <label for="vless-short-id">Short ID</label>
      <input
        id="vless-short-id"
        v-model="shortId"
        type="text"
        placeholder="例如 0123456789abcdef（≤16 位偶数长度十六进制）"
      >
    </div>
    <div class="toggle-row">
      <div class="toggle-row-text">
        <span class="toggle-row-label">允许不安全（allow_insecure）</span>
        <span class="toggle-row-desc">仅测试环境使用，生产环境请保持关闭</span>
      </div>
      <ToggleSwitch
        v-model="allowInsecure"
        label="允许不安全"
      />
    </div>
    <p class="field-hint">
      Server Name 为 Reality 伪装目标；公钥由私钥自动派生，无需填写。
    </p>
  </div>
</template>

<style scoped>
.section-label {
  font-size: 11.5px;
  font-weight: 600;
  color: var(--color-text-secondary);
  text-transform: uppercase;
  letter-spacing: 0.04em;
}

.field-hint {
  margin: 0;
  color: var(--color-text-secondary);
  font-size: 11.5px;
  line-height: 1.5;
}

.reality-actions {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: var(--spacing-md);
  padding: 12px 14px;
  border: 1px solid var(--color-border);
  border-radius: var(--radius-md);
  background: var(--color-surface);
}

.reality-actions > div {
  display: flex;
  flex-direction: column;
  gap: 2px;
}

.reality-actions p {
  margin: 0;
  color: var(--color-text-secondary);
  font-size: 12px;
}

.public-key {
  display: flex;
  flex-direction: column;
  gap: var(--spacing-xs);
  padding: var(--spacing-sm);
  border: 1px solid var(--color-success-border);
  border-radius: var(--radius-md);
  background: var(--color-success-soft);
  min-width: 0;
}

.public-key > span {
  color: var(--color-text-secondary);
  font-size: 12px;
}

.public-key :deep(.copy-text) {
  justify-content: space-between;
}

.public-key :deep(.value) {
  font-size: var(--font-size-sm);
}

.port-field {
  flex: 0 1 110px !important;
}

.sni-field {
  min-width: 0;
}

.sni-head {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: var(--spacing-sm);
}

.sni-error {
  margin: 0;
  color: var(--color-danger, #c0392b);
  font-size: 11.5px;
}

.sni-list {
  display: flex;
  flex-direction: column;
  gap: 4px;
  margin-top: var(--spacing-sm);
  padding: var(--spacing-sm);
  border: 1px solid var(--color-border);
  border-radius: var(--radius-md);
  background: var(--color-surface);
}

.sni-item {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: var(--spacing-sm);
  padding: 6px 8px;
  border: 1px solid transparent;
  border-radius: var(--radius-sm, 6px);
  background: none;
  cursor: pointer;
  text-align: left;
  font-size: var(--font-size-sm);
  color: var(--color-text, inherit);
}

.sni-item:hover {
  border-color: var(--color-border);
  background: var(--color-surface-raised, rgba(0, 0, 0, 0.03));
}

.sni-item .sni-meta {
  color: var(--color-text-secondary);
  font-size: 11.5px;
  white-space: nowrap;
}

.sni-hint {
  margin: 0;
  color: var(--color-text-secondary);
  font-size: 11px;
  line-height: 1.4;
}

@media (max-width: 560px) {
  .form-row,
  .reality-actions {
    align-items: stretch;
    flex-direction: column;
  }

  .port-field {
    flex-basis: auto !important;
    max-width: none;
  }
}
</style>
