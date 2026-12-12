<script setup lang="ts">
import { ref } from 'vue'
import { generateRealityKeypair } from '@/api/nodes'
import { errorMessage } from '@/api/http'
import CopyText from '@/components/CopyText.vue'
import ToggleSwitch from '@/components/ui/ToggleSwitch.vue'

const props = defineProps<{
  isEdit: boolean
  /** 对话框提交中时禁用“一键生成”按钮（与原实现一致）。 */
  submitting: boolean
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
      <div class="field">
        <label for="vless-server-name">Server Name</label>
        <input
          id="vless-server-name"
          v-model="serverName"
          type="text"
          placeholder="例如 www.example.com"
        >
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
