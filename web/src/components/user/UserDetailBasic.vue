<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { toDataURL } from 'qrcode'
import { Box, Check, Copy, ExternalLink, Gauge, Pencil, QrCode, RefreshCw, Rocket, Send } from 'lucide-vue-next'
import { createUserSubscription, getUserSubscription, resetUserToken, rotateUserSubscription, updateUser } from '@/api/users'
import { errorMessage } from '@/api/http'
import type { UserDetail, UserStatus, Subscription } from '@/api/types'
import ConfirmDialog from '@/components/ConfirmDialog.vue'
import CopyText from '@/components/CopyText.vue'
import ErrorBanner from '@/components/ErrorBanner.vue'
import ModalDialog from '@/components/ModalDialog.vue'
import OneTimeSecret from '@/components/OneTimeSecret.vue'
import StatusBadge from '@/components/StatusBadge.vue'
import LoadingSpinner from '@/components/ui/LoadingSpinner.vue'
import ToggleSwitch from '@/components/ui/ToggleSwitch.vue'
import { useCopyFeedback } from '@/utils/clipboard'
import { formatDateTime } from '@/utils/format'
import { displayUserStatus } from '@/utils/labels'
import { buildUsagePageUrl } from '@/utils/subscriptionToken'

const props = defineProps<{
  user: UserDetail
}>()

const emit = defineEmits<{
  (e: 'updated', user: UserDetail): void
}>()

const tokenRevealed = ref<string | null>(null)
const statusDraft = ref<UserStatus>('active')
const savingStatus = ref(false)
const usernameDraft = ref('')
const editingUsername = ref(false)
const savingUsername = ref(false)
const error = ref('')
const subscription = ref<Subscription>({ configured: false, url: null })
const loadingSubscription = ref(false)
const rotatingSubscription = ref(false)

const showResetTokenConfirm = ref(false)
const resettingToken = ref(false)
const showRotateConfirm = ref(false)
const showQrDialog = ref(false)
const qrDataUrl = ref('')
const qrError = ref('')
const { copied: subCopied, copy: copySub } = useCopyFeedback()
const { copied: linkCopied, copy: copyLink } = useCopyFeedback()
const { copied: usageCopied, copy: copyUsage } = useCopyFeedback()

const usernamePattern = /^[A-Za-z0-9_.-]{1,64}$/

let subscriptionSeq = 0
let rotateSeq = 0
let qrSeq = 0

watch(
  () => props.user.id,
  async (userId) => {
    const seq = ++subscriptionSeq
    rotateSeq += 1
    tokenRevealed.value = null
    // Only `active` counts as "on": an expired user must show the switch off
    // so toggling it on sends an explicit active (re-enable) request.
    statusDraft.value = props.user.status === 'active' ? 'active' : 'disabled'
    usernameDraft.value = props.user.username
    editingUsername.value = false
    savingUsername.value = false
    savingStatus.value = false
    resettingToken.value = false
    rotatingSubscription.value = false
    // Switching users must not leak the previous user's error banner or any
    // dialog that was left open.
    error.value = ''
    showResetTokenConfirm.value = false
    showRotateConfirm.value = false
    showQrDialog.value = false
    subscription.value = { configured: false, url: null }
    loadingSubscription.value = true
    try {
      const next = await getUserSubscription(userId)
      if (seq !== subscriptionSeq || userId !== props.user.id) return
      subscription.value = next
    } catch (err) {
      if (seq !== subscriptionSeq || userId !== props.user.id) return
      error.value = errorMessage(err)
    } finally {
      if (seq === subscriptionSeq && userId === props.user.id) loadingSubscription.value = false
    }
  },
  { immediate: true },
)

// The page header can enable/disable the user independently of this card;
// keep the draft switch in sync with whatever the parent now reports.
watch(
  () => props.user.status,
  (status) => {
    statusDraft.value = status === 'active' ? 'active' : 'disabled'
  },
)

async function provisionSubscription() {
  const targetId = props.user.id
  const seq = ++subscriptionSeq
  loadingSubscription.value = true
  try {
    const next = await createUserSubscription(targetId)
    if (seq !== subscriptionSeq || targetId !== props.user.id) return
    subscription.value = next
  } catch (err) {
    if (seq !== subscriptionSeq || targetId !== props.user.id) return
    error.value = errorMessage(err)
  } finally {
    if (seq === subscriptionSeq && targetId === props.user.id) loadingSubscription.value = false
  }
}

async function rotateSubscription() {
  const targetId = props.user.id
  const seq = ++rotateSeq
  const subSeq = ++subscriptionSeq
  rotatingSubscription.value = true
  try {
    const next = await rotateUserSubscription(targetId)
    if (seq !== rotateSeq || targetId !== props.user.id) return
    if (subSeq === subscriptionSeq) subscription.value = next
    showRotateConfirm.value = false
  } catch (err) {
    if (seq !== rotateSeq || targetId !== props.user.id) return
    error.value = errorMessage(err)
  } finally {
    if (seq === rotateSeq && targetId === props.user.id) rotatingSubscription.value = false
  }
}

const subscriptionUrl = computed(() => subscription.value.url ?? '')
const usagePageUrl = computed(() =>
  subscriptionUrl.value ? buildUsagePageUrl(subscriptionUrl.value, window.location.origin) : '',
)

watch(
  subscriptionUrl,
  async (url) => {
    const seq = ++qrSeq
    qrError.value = ''
    if (!url) {
      qrDataUrl.value = ''
      return
    }
    try {
      const dataUrl = await toDataURL(url, { margin: 1, width: 264 })
      if (seq !== qrSeq) return
      qrDataUrl.value = dataUrl
    } catch {
      if (seq !== qrSeq) return
      qrDataUrl.value = ''
      qrError.value = '二维码生成失败，请复制链接手动导入'
    }
  },
  { immediate: true },
)

function toBase64(text: string): string {
  const bytes = new TextEncoder().encode(text)
  let binary = ''
  for (const byte of bytes) binary += String.fromCharCode(byte)
  return btoa(binary)
}

function appendQueryParam(rawUrl: string, key: string, value: string): string {
  if (!rawUrl) return ''
  const hashIndex = rawUrl.indexOf('#')
  const base = hashIndex >= 0 ? rawUrl.slice(0, hashIndex) : rawUrl
  const hash = hashIndex >= 0 ? rawUrl.slice(hashIndex) : ''
  const sep = base.includes('?') ? '&' : '?'
  return `${base}${sep}${encodeURIComponent(key)}=${encodeURIComponent(value)}${hash}`
}

const clashLink = computed(() => `clash://install-config?url=${encodeURIComponent(subscriptionUrl.value)}`)
const shadowrocketLink = computed(() => `shadowrocket://add/sub://${toBase64(subscriptionUrl.value)}`)
const singBoxSubscriptionUrl = computed(() => appendQueryParam(subscriptionUrl.value, 'flag', 'sing-box'))
const singBoxLink = computed(
  () =>
    `sing-box://import-remote-profile?url=${encodeURIComponent(singBoxSubscriptionUrl.value)}#${encodeURIComponent(props.user.username)}`,
)

function openDeepLink(link: string) {
  window.location.href = link
}

async function copySubscriptionLink() {
  await copyLink(subscriptionUrl.value)
}

watch(
  () => props.user.username,
  (username) => {
    if (!editingUsername.value) usernameDraft.value = username
  },
)

const status = computed(() => displayUserStatus(props.user))

function cancelUsernameEdit() {
  editingUsername.value = false
  usernameDraft.value = props.user.username
}

async function saveUsername() {
  const targetId = props.user.id
  const next = usernameDraft.value.trim()
  if (next === props.user.username) {
    editingUsername.value = false
    return
  }
  if (!usernamePattern.test(next)) {
    error.value = '用户名需为 1-64 个字符，仅限字母、数字、下划线、中划线或点'
    return
  }
  savingUsername.value = true
  error.value = ''
  try {
    const updated = await updateUser(targetId, { username: next })
    if (targetId !== props.user.id) return
    editingUsername.value = false
    emit('updated', updated)
  } catch (err) {
    if (targetId !== props.user.id) return
    error.value = errorMessage(err)
  } finally {
    if (targetId === props.user.id) savingUsername.value = false
  }
}

async function saveStatus(enabled: boolean) {
  const targetId = props.user.id
  const next: UserStatus = enabled ? 'active' : 'disabled'
  if (next === props.user.status) return
  statusDraft.value = next
  savingStatus.value = true
  error.value = ''
  try {
    const updated = await updateUser(targetId, { status: next })
    if (targetId !== props.user.id) return
    if (updated.status === 'expired') {
      statusDraft.value = 'disabled'
      error.value = '用户已过期，请延长有效期'
    }
    emit('updated', updated)
  } catch (err) {
    if (targetId !== props.user.id) return
    statusDraft.value = props.user.status === 'active' ? 'active' : 'disabled'
    error.value = errorMessage(err)
  } finally {
    if (targetId === props.user.id) savingStatus.value = false
  }
}

async function resetToken() {
  const targetId = props.user.id
  resettingToken.value = true
  error.value = ''
  try {
    const result = await resetUserToken(targetId)
    if (targetId !== props.user.id) return
    tokenRevealed.value = result.token
    showResetTokenConfirm.value = false
  } catch (err) {
    if (targetId !== props.user.id) return
    error.value = errorMessage(err)
  } finally {
    if (targetId === props.user.id) resettingToken.value = false
  }
}
</script>

<template>
  <section class="card basic-card">
    <div class="card-head section-hd">
      <div class="title-inline">
        <h2 class="card-title">
          订阅与账户资料
        </h2>
        <span class="card-sub">客户端订阅链接与凭证</span>
      </div>
      <StatusBadge v-bind="status" />
    </div>

    <ErrorBanner
      :message="error"
      @dismiss="error = ''"
    />

    <div class="sub-panel">
      <div class="sub-panel-head">
        <span class="sub-panel-label">订阅链接</span>
        <span
          v-if="subscription.url"
          class="sub-panel-hint"
        >请妥善保管，泄露后可立即轮换</span>
      </div>

      <div
        v-if="loadingSubscription"
        class="sub-loading"
      >
        <LoadingSpinner size="sm" />
      </div>

      <template v-else-if="subscription.url">
        <div class="subscription-row">
          <span
            class="sub-url-bar mono"
            :title="subscription.url"
          >{{ subscription.url }}</span>
          <div class="sub-actions">
            <button
              type="button"
              class="btn small"
              @click="copySub(subscription.url ?? '')"
            >
              <Check
                v-if="subCopied"
                :size="13"
              />
              <Copy
                v-else
                :size="13"
              />
              {{ subCopied ? '已复制' : '复制' }}
            </button>
            <button
              type="button"
              class="btn secondary small"
              @click="showQrDialog = true"
            >
              <QrCode :size="13" />
              扫码
            </button>
            <button
              v-if="usagePageUrl"
              type="button"
              class="btn secondary small"
              @click="copyUsage(usagePageUrl)"
            >
              <Check
                v-if="usageCopied"
                :size="13"
              />
              <Gauge
                v-else
                :size="13"
              />
              {{ usageCopied ? '已复制查询页' : '流量查询页' }}
            </button>
            <a
              v-if="usagePageUrl"
              :href="usagePageUrl"
              target="_blank"
              rel="noopener noreferrer"
              class="btn secondary small"
              title="在新标签页打开用户流量查询页"
            >
              <ExternalLink :size="13" />
            </a>
            <button
              type="button"
              class="btn secondary small"
              :disabled="rotatingSubscription"
              @click="showRotateConfirm = true"
            >
              <RefreshCw :size="13" />
              {{ rotatingSubscription ? '轮换中…' : '轮换' }}
            </button>
          </div>
        </div>

        <div class="client-grid-head">
          <span>快捷导入客户端</span>
          <span class="client-grid-hint">点击直接唤起或复制链接</span>
        </div>

        <div class="client-grid">
          <div class="client-card accent-info">
            <span class="client-icon">
              <Send :size="15" />
            </span>
            <div class="client-info">
              <span class="client-name">Clash / Verge</span>
              <span class="client-desc">一键导入配置</span>
            </div>
            <button
              type="button"
              class="btn secondary small"
              @click="openDeepLink(clashLink)"
            >
              导入
            </button>
          </div>
          <div class="client-card accent-purple">
            <span class="client-icon">
              <Rocket :size="15" />
            </span>
            <div class="client-info">
              <span class="client-name">Shadowrocket</span>
              <span class="client-desc">iOS 小火箭导入</span>
            </div>
            <button
              type="button"
              class="btn secondary small"
              @click="openDeepLink(shadowrocketLink)"
            >
              导入
            </button>
          </div>
          <div class="client-card accent-warning">
            <span class="client-icon">
              <Box :size="15" />
            </span>
            <div class="client-info">
              <span class="client-name">Sing-box</span>
              <span class="client-desc">原生 JSON 配置导入</span>
            </div>
            <button
              type="button"
              class="btn secondary small"
              @click="openDeepLink(singBoxLink)"
            >
              导入
            </button>
          </div>
          <div class="client-card accent-success">
            <span class="client-icon">
              <Copy :size="15" />
            </span>
            <div class="client-info">
              <span class="client-name">v2rayN / Nekobox</span>
              <span class="client-desc">复制订阅地址</span>
            </div>
            <button
              type="button"
              class="btn secondary small"
              @click="copySubscriptionLink"
            >
              {{ linkCopied ? '已复制' : '复制' }}
            </button>
          </div>
        </div>
      </template>

      <div
        v-else
        class="sub-empty"
      >
        <span class="text-secondary">尚未为该用户生成订阅链接</span>
        <button
          type="button"
          class="btn small"
          @click="provisionSubscription"
        >
          生成订阅链接
        </button>
      </div>
    </div>

    <div class="account-section">
      <h3 class="account-heading">
        账户资料
      </h3>
      <dl class="account-kv-grid">
        <div class="kv-cell">
          <dt>用户 ID</dt>
          <dd class="mono">
            #{{ props.user.id }}
          </dd>
        </div>
        <div class="kv-cell">
          <dt>用户名</dt>
          <dd>
            <span
              v-if="!editingUsername"
              class="inline-val"
            >
              <span>{{ props.user.username }}</span>
              <button
                type="button"
                class="btn ghost small"
                @click="editingUsername = true"
              >
                <Pencil :size="12" />
                编辑
              </button>
            </span>
            <span
              v-else
              class="username-edit"
            >
              <input
                v-model="usernameDraft"
                type="text"
                maxlength="64"
                :disabled="savingUsername"
                @keyup.enter="saveUsername"
                @keyup.esc="cancelUsernameEdit"
              >
              <button
                type="button"
                class="btn small"
                :disabled="savingUsername"
                @click="saveUsername"
              >
                保存
              </button>
              <button
                type="button"
                class="btn secondary small"
                :disabled="savingUsername"
                @click="cancelUsernameEdit"
              >
                取消
              </button>
            </span>
          </dd>
        </div>
        <div class="kv-cell">
          <dt>UUID</dt>
          <dd>
            <CopyText
              class="mono uuid-value"
              :text="props.user.uuid"
            />
          </dd>
        </div>
        <div class="kv-cell">
          <dt>启用状态</dt>
          <dd>
            <ToggleSwitch
              :model-value="statusDraft === 'active'"
              :disabled="savingStatus"
              label="启用用户"
              @update:model-value="saveStatus"
            />
          </dd>
        </div>
        <div class="kv-cell">
          <dt>创建时间</dt>
          <dd class="mono text-secondary">
            {{ formatDateTime(props.user.created_at) }}
          </dd>
        </div>
        <div
          class="kv-cell"
          :class="{ 'span-all': Boolean(tokenRevealed), stack: Boolean(tokenRevealed) }"
        >
          <dt>Token</dt>
          <dd v-if="tokenRevealed">
            <div class="token-body">
              <OneTimeSecret
                label="新 Token（旧 Token 已失效）"
                :value="tokenRevealed"
              />
            </div>
          </dd>
          <dd v-else>
            <span class="masked mono">••••••••••••</span>
            <button
              type="button"
              class="btn ghost small"
              @click="showResetTokenConfirm = true"
            >
              <RefreshCw :size="12" />
              重置
            </button>
          </dd>
        </div>
      </dl>
    </div>

    <ConfirmDialog
      :open="showResetTokenConfirm"
      title="重置 Token"
      :message="`确定重置用户 #${props.user.id} 的 Token 吗？\n旧 Token 将立即失效。新 Token 仅显示一次。`"
      confirm-text="重置"
      :loading="resettingToken"
      @cancel="showResetTokenConfirm = false"
      @confirm="resetToken"
    />

    <ConfirmDialog
      :open="showRotateConfirm"
      title="轮换订阅链接"
      message="轮换后旧订阅链接将立即失效，确定继续吗？"
      confirm-text="轮换"
      :loading="rotatingSubscription"
      @cancel="showRotateConfirm = false"
      @confirm="rotateSubscription"
    />

    <ModalDialog
      :open="showQrDialog"
      title="扫码导入订阅"
      subtitle="使用客户端扫描下方二维码导入订阅链接"
      :width="360"
      @close="showQrDialog = false"
    >
      <div class="qr-body">
        <img
          v-if="qrDataUrl"
          class="qr-image"
          :src="qrDataUrl"
          alt="订阅链接二维码"
          width="264"
          height="264"
        >
        <ErrorBanner
          v-else-if="qrError"
          :message="qrError"
          @dismiss="qrError = ''"
        />
        <span v-else>
          <LoadingSpinner />
        </span>
        <span class="mono qr-url">{{ subscriptionUrl }}</span>
      </div>
      <template #footer>
        <button
          type="button"
          class="btn secondary"
          @click="showQrDialog = false"
        >
          关闭
        </button>
      </template>
    </ModalDialog>
  </section>
</template>

<style scoped>
.section-hd {
  margin-bottom: 14px;
}

.title-inline {
  display: flex;
  align-items: baseline;
  gap: 10px;
  min-width: 0;
  flex-wrap: wrap;
}

.sub-panel {
  display: flex;
  flex-direction: column;
  gap: 10px;
  margin-bottom: 18px;
  padding: 14px;
  border: 1px solid var(--color-border);
  border-radius: var(--radius-md);
  background: var(--color-surface-muted);
}

.sub-panel-head {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
  flex-wrap: wrap;
}

.sub-panel-label {
  font-size: 12px;
  font-weight: 600;
  color: var(--color-text);
}

.sub-panel-hint {
  font-size: 11.5px;
  color: var(--color-text-secondary);
}

.sub-loading {
  display: flex;
  padding: 6px 0;
}

.sub-empty {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 10px;
  flex-wrap: wrap;
  font-size: 12.5px;
}

.subscription-row {
  display: flex;
  align-items: center;
  gap: 8px;
  flex-wrap: wrap;
  min-width: 0;
}

.sub-url-bar {
  flex: 1;
  min-width: 180px;
  overflow: hidden;
  padding: 7px 10px;
  border: 1px solid var(--color-code-border);
  border-radius: var(--radius-sm);
  background: var(--color-surface);
  color: var(--color-text);
  font-size: 12px;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.sub-actions {
  display: inline-flex;
  align-items: center;
  gap: 6px;
  flex-wrap: wrap;
}

.client-grid-head {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: var(--spacing-sm);
  margin-top: 4px;
  padding-top: 10px;
  border-top: 1px solid var(--color-border);
  color: var(--color-text-secondary);
  font-size: 11.5px;
  font-weight: 600;
}

.client-grid-hint {
  font-size: 11.5px;
  font-weight: 400;
}

.client-grid {
  display: grid;
  grid-template-columns: repeat(2, minmax(0, 1fr));
  gap: 8px;
}

.client-card {
  display: flex;
  align-items: center;
  gap: 10px;
  min-width: 0;
  padding: 9px 10px;
  border: 1px solid var(--color-border);
  border-radius: var(--radius-md);
  background: var(--color-surface);
  transition: border-color 0.14s ease, box-shadow 0.14s ease;
}

.client-card:hover {
  border-color: var(--color-border-strong);
  box-shadow: var(--shadow-sm);
}

.client-icon {
  display: inline-flex;
  width: 30px;
  height: 30px;
  flex: none;
  align-items: center;
  justify-content: center;
  border-radius: var(--radius-sm);
  background: var(--color-sunken);
  color: var(--color-text-secondary);
}

.accent-info .client-icon {
  background: var(--color-info-soft);
  color: var(--color-info);
}

.accent-purple .client-icon {
  background: var(--color-badge-purple-soft);
  color: var(--color-badge-purple);
}

.accent-warning .client-icon {
  background: var(--color-warning-soft);
  color: var(--color-warning);
}

.accent-success .client-icon {
  background: var(--color-success-soft);
  color: var(--color-success);
}

.client-info {
  display: flex;
  min-width: 0;
  flex: 1;
  flex-direction: column;
  gap: 1px;
}

.client-name {
  font-size: 12.5px;
  font-weight: 600;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.client-desc {
  color: var(--color-text-secondary);
  font-size: 11px;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.account-section {
  display: flex;
  flex-direction: column;
  gap: 12px;
}

.account-heading {
  margin: 0;
  font-size: 12px;
  font-weight: 600;
  color: var(--color-text-secondary);
}

.account-kv-grid {
  display: grid;
  grid-template-columns: minmax(0, 1fr);
  gap: 11px 28px;
  margin: 0;
}

.kv-cell {
  display: grid;
  grid-template-columns: 76px minmax(0, 1fr);
  gap: 10px;
  align-items: center;
  min-width: 0;
  font-size: 13px;
}

.kv-cell dt {
  color: var(--color-text-secondary);
  font-size: 12.5px;
  white-space: nowrap;
}

.kv-cell dd {
  display: flex;
  align-items: center;
  gap: 6px;
  flex-wrap: wrap;
  min-width: 0;
  margin: 0;
  color: var(--color-text);
  font-weight: 520;
  overflow-wrap: anywhere;
}

.kv-cell.span-all {
  grid-column: 1 / -1;
}

.kv-cell.stack {
  grid-template-columns: minmax(0, 1fr);
  gap: 6px;
}

.inline-val {
  display: inline-flex;
  align-items: center;
  gap: 6px;
  min-width: 0;
}

.uuid-value {
  max-width: 100%;
}

.username-edit {
  display: inline-flex;
  align-items: center;
  gap: 6px;
  flex-wrap: wrap;
}

.username-edit input {
  width: 160px;
  min-height: 28px;
  padding: 4px 8px;
  font-size: 12.5px;
}

.token-body {
  width: 100%;
}

.masked {
  letter-spacing: 2px;
  color: var(--color-text-secondary);
}

.qr-body {
  display: flex;
  flex-direction: column;
  align-items: center;
  gap: var(--spacing-md);
}

.qr-image {
  display: block;
  border: 1px solid var(--color-border);
  border-radius: var(--radius-md);
}

.qr-url {
  max-width: 100%;
  overflow-wrap: anywhere;
  color: var(--color-text-secondary);
  font-size: var(--font-size-sm);
  text-align: center;
}

@media (min-width: 900px) {
  .account-kv-grid {
    grid-template-columns: repeat(2, minmax(0, 1fr));
  }
}

@media (min-width: 1360px) {
  .client-grid {
    grid-template-columns: repeat(4, minmax(0, 1fr));
  }
}

@media (max-width: 640px) {
  .client-grid {
    grid-template-columns: minmax(0, 1fr);
  }
}
</style>
