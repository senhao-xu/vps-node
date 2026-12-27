<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { RouterLink } from 'vue-router'
import { toDataURL } from 'qrcode'
import {
  Activity,
  AlertTriangle,
  ArrowDown,
  ArrowRight,
  ArrowUp,
  Box,
  Check,
  Copy,
  Gauge,
  Link2,
  Monitor,
  Moon,
  QrCode,
  RefreshCw,
  Rocket,
  RotateCcw,
  Send,
  Sun,
  type LucideIcon,
} from 'lucide-vue-next'
import { errorMessage } from '@/api/http'
import { getPublicUsage, getPublicUsageTraffic, type PublicUsage } from '@/api/public'
import type { TrafficQueryParams } from '@/api/types'
import ErrorBanner from '@/components/ErrorBanner.vue'
import ModalDialog from '@/components/ModalDialog.vue'
import StatusBadge from '@/components/StatusBadge.vue'
import TrafficTrendCard from '@/components/TrafficTrendCard.vue'
import LoadingSpinner from '@/components/ui/LoadingSpinner.vue'
import { useThemeStore, type ThemeMode } from '@/stores/theme'
import { useCopyFeedback } from '@/utils/clipboard'
import { formatBytes, formatDateTime, formatPercent, formatRemaining } from '@/utils/format'
import { displayUserStatus, trafficResetModeLabel, type StatusInfo } from '@/utils/labels'
import {
  buildClientImportLinks,
  buildUsagePageUrl,
  extractSubscriptionToken,
} from '@/utils/subscriptionToken'

const theme = useThemeStore()

const tokenInput = ref('')
const activeToken = ref('')
const usage = ref<PublicUsage | null>(null)
const loading = ref(false)
const error = ref('')

const trendCard = ref<InstanceType<typeof TrafficTrendCard> | null>(null)
const showQrDialog = ref(false)
const qrDataUrl = ref('')
const qrError = ref('')

const { copied: subCopied, copy: copySub } = useCopyFeedback()
const { copied: linkCopied, copy: copyLink } = useCopyFeedback()
const { copied: pageCopied, copy: copyPage } = useCopyFeedback()

const themeOptions: Array<{ mode: ThemeMode; label: string; icon: LucideIcon }> = [
  { mode: 'light', label: '浅色', icon: Sun },
  { mode: 'dark', label: '深色', icon: Moon },
  { mode: 'system', label: '跟随系统', icon: Monitor },
]

const RADIUS = 50
const CIRCUMFERENCE = 2 * Math.PI * RADIUS

let loadSeq = 0
let qrSeq = 0

const pageTitle = computed(() => usage.value?.service_name || '流量查询')
const unlimited = computed(() => (usage.value?.transfer_enable ?? 0) <= 0)
const usedRatio = computed(() => {
  if (!usage.value || unlimited.value) return 0
  return Math.min(1, Math.max(0, usage.value.used_percent / 100))
})
const ringStroke = computed(() => {
  if (!usage.value || unlimited.value) return 'var(--color-border-strong)'
  if (usage.value.used_percent >= 90) return 'var(--color-danger)'
  if (usage.value.used_percent >= 75) return 'var(--color-warning)'
  return 'var(--color-primary)'
})

const statusBadge = computed<StatusInfo | null>(() => {
  const current = usage.value
  if (!current) return null
  switch (current.availability) {
    case 'exhausted':
      return { label: '流量已用尽', tone: 'danger' }
    case 'not_started':
      return { label: '尚未生效', tone: 'warning' }
    default:
      return displayUserStatus(current)
  }
})

const availabilityNotice = computed<{ tone: 'danger' | 'warning'; title: string; detail: string } | null>(() => {
  const current = usage.value
  if (!current || current.availability === 'active') return null
  switch (current.availability) {
    case 'exhausted':
      return {
        tone: 'danger',
        title: '流量额度已用完',
        detail: current.next_reset_at
          ? `当前订阅已暂停使用，预计将于 ${formatDateTime(current.next_reset_at)} 自动重置。`
          : '当前订阅已暂停使用，请联系管理员增加或重置流量额度。',
      }
    case 'expired':
      return {
        tone: 'warning',
        title: '账户已过期',
        detail: current.expires_at
          ? `有效期已于 ${formatDateTime(current.expires_at)} 结束，请联系管理员续期。`
          : '当前订阅已过期，请联系管理员续期。',
      }
    case 'disabled':
      return {
        tone: 'danger',
        title: '账户已禁用',
        detail: '当前订阅已被管理员暂停，如有疑问请联系管理员。',
      }
    case 'not_started':
      return {
        tone: 'warning',
        title: '账户尚未生效',
        detail: current.started_at
          ? `订阅将于 ${formatDateTime(current.started_at)} 起自动生效。`
          : '当前订阅尚未生效，请稍后再试。',
      }
    default:
      return null
  }
})

const subscriptionUrl = computed(() => usage.value?.subscription_url ?? '')
const usageShareUrl = computed(() =>
  activeToken.value ? buildUsagePageUrl(activeToken.value, window.location.origin) : '',
)
const clientLinks = computed(() =>
  buildClientImportLinks(subscriptionUrl.value, usage.value?.service_name || usage.value?.username || 'VPS Node'),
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

function replaceUrlHash(token: string) {
  const target = token ? `/usage#${encodeURIComponent(token)}` : '/usage'
  if (window.location.pathname + window.location.search + window.location.hash !== target) {
    window.history.replaceState(window.history.state, '', target)
  }
}

async function lookupToken(raw: string, options: { syncHash?: boolean } = {}) {
  const token = extractSubscriptionToken(raw)
  if (!token) {
    error.value = '请输入有效的订阅链接或订阅令牌'
    return
  }
  const seq = ++loadSeq
  loading.value = true
  error.value = ''
  try {
    const result = await getPublicUsage(token)
    if (seq !== loadSeq) return
    activeToken.value = token
    usage.value = result
    if (options.syncHash !== false) {
      replaceUrlHash(token)
    }
  } catch (err) {
    if (seq !== loadSeq) return
    error.value = errorMessage(err)
  } finally {
    if (seq === loadSeq) loading.value = false
  }
}

function submitQuery() {
  void lookupToken(tokenInput.value)
}

async function refreshAll() {
  if (!activeToken.value || loading.value) return
  await lookupToken(activeToken.value, { syncHash: false })
  trendCard.value?.refresh()
}

function switchToken() {
  loadSeq += 1
  loading.value = false
  activeToken.value = ''
  usage.value = null
  error.value = ''
  showQrDialog.value = false
  tokenInput.value = ''
  replaceUrlHash('')
}

function loadTrafficSeries(params: TrafficQueryParams) {
  if (!activeToken.value) return Promise.reject(new Error('请先输入订阅令牌'))
  return getPublicUsageTraffic(activeToken.value, params)
}

function openDeepLink(link: string) {
  window.location.href = link
}

function readTokenFromLocation(): string {
  const fromHash = extractSubscriptionToken(window.location.hash)
  if (fromHash) return fromHash
  const queryToken = new window.URLSearchParams(window.location.search).get('token') ?? ''
  return extractSubscriptionToken(queryToken)
}

function onHashChange() {
  const next = readTokenFromLocation()
  if (!next) {
    if (activeToken.value || loading.value) switchToken()
    return
  }
  if (next !== activeToken.value) {
    tokenInput.value = next
    void lookupToken(next, { syncHash: true })
  }
}

onMounted(() => {
  const initial = readTokenFromLocation()
  if (initial) {
    // Scrub ?token=... from the address bar immediately so failed lookups
    // never leave a secret subscription token in the query string/history.
    if (window.location.search) replaceUrlHash(initial)
    tokenInput.value = initial
    void lookupToken(initial, { syncHash: true })
  }
  window.addEventListener('hashchange', onHashChange)
})

onBeforeUnmount(() => {
  window.removeEventListener('hashchange', onHashChange)
})
</script>

<template>
  <main class="usage-shell">
    <header class="usage-header">
      <div class="usage-brand">
        <span class="usage-icon">
          <Gauge :size="20" />
        </span>
        <div>
          <h1>{{ pageTitle }}</h1>
          <p class="usage-subtitle">
            订阅流量与有效期自助查询
          </p>
        </div>
      </div>

      <div class="usage-toolbar">
        <RouterLink
          v-if="usage?.public_status"
          to="/status"
          class="btn ghost small"
        >
          <Activity :size="13" />
          服务状态
        </RouterLink>
        <button
          v-if="usage"
          type="button"
          class="btn secondary small"
          :disabled="loading"
          @click="refreshAll"
        >
          <RefreshCw
            :size="13"
            :class="{ spin: loading }"
          />
          刷新
        </button>
        <button
          v-if="usage"
          type="button"
          class="btn ghost small"
          @click="switchToken"
        >
          <RotateCcw :size="13" />
          切换订阅
        </button>
        <div
          class="theme-switch"
          role="group"
          aria-label="主题"
        >
          <button
            v-for="option in themeOptions"
            :key="option.mode"
            type="button"
            class="theme-option"
            :class="{ active: theme.mode === option.mode }"
            :title="option.label"
            :aria-label="option.label"
            :aria-pressed="theme.mode === option.mode"
            @click="theme.setMode(option.mode)"
          >
            <component
              :is="option.icon"
              :size="14"
            />
          </button>
        </div>
      </div>
    </header>

    <section
      v-if="!usage && loading"
      class="card loading-card"
    >
      <LoadingSpinner label="正在查询订阅流量信息…" />
    </section>

    <section
      v-else-if="!usage"
      class="card query-card"
    >
      <h2 class="query-title">
        查询您的订阅流量
      </h2>
      <p class="query-desc">
        粘贴您的完整订阅链接（或订阅令牌），即可查看已用流量、剩余额度、到期时间与近期流量趋势。
      </p>

      <ErrorBanner
        :message="error"
        @dismiss="error = ''"
      />

      <form
        class="query-form"
        @submit.prevent="submitQuery"
      >
        <div class="field">
          <label for="usage-token-input">订阅链接或令牌</label>
          <input
            id="usage-token-input"
            v-model="tokenInput"
            type="text"
            class="mono"
            autocomplete="off"
            spellcheck="false"
            placeholder="https://example.com/s/xxxxxxxxxxxx 或直接输入令牌"
          >
        </div>
        <button
          type="submit"
          class="btn query-submit"
          :disabled="loading"
        >
          <LoadingSpinner
            v-if="loading"
            size="sm"
          />
          <span>{{ loading ? '查询中…' : '查询流量' }}</span>
          <ArrowRight
            v-if="!loading"
            :size="15"
          />
        </button>
      </form>

      <p class="query-footnote">
        查询链接使用浏览器锚点（<code>#</code>）保存令牌，不会把订阅令牌暴露在查询参数或外部引用记录中。
      </p>
    </section>

    <template v-else>
      <ErrorBanner
        :message="error"
        @dismiss="error = ''"
      />

      <div
        v-if="availabilityNotice"
        class="notice-banner"
        :class="availabilityNotice.tone"
        role="status"
      >
        <AlertTriangle
          :size="16"
          class="notice-icon"
        />
        <div>
          <strong>{{ availabilityNotice.title }}</strong>
          <p>{{ availabilityNotice.detail }}</p>
        </div>
      </div>

      <section class="card overview-card">
        <div class="card-head overview-head">
          <div class="user-heading">
            <h2 class="user-name">
              {{ usage.username }}
            </h2>
            <StatusBadge
              v-if="statusBadge"
              v-bind="statusBadge"
            />
          </div>
          <span class="updated-at text-secondary">
            更新于 {{ formatDateTime(new Date(usage.at * 1000).toISOString()) }}
          </span>
        </div>

        <div class="ring-wrap">
          <div class="ring">
            <svg
              width="124"
              height="124"
              viewBox="0 0 118 118"
              aria-hidden="true"
            >
              <circle
                cx="59"
                cy="59"
                :r="RADIUS"
                fill="none"
                stroke="var(--color-sunken)"
                stroke-width="10"
              />
              <circle
                cx="59"
                cy="59"
                :r="RADIUS"
                fill="none"
                :stroke="ringStroke"
                stroke-width="10"
                stroke-linecap="round"
                :stroke-dasharray="CIRCUMFERENCE"
                :stroke-dashoffset="CIRCUMFERENCE * (1 - usedRatio)"
                transform="rotate(-90 59 59)"
                class="ring-arc"
              />
            </svg>
            <div class="ring-center">
              <strong class="ring-pct num">
                {{ unlimited ? '不限' : formatPercent(usage.used_percent) }}
              </strong>
              <span class="ring-sub">
                {{ unlimited ? '流量配额' : '已使用' }}
              </span>
            </div>
          </div>

          <div class="quota-stats">
            <div class="quota-main">
              <div class="quota-block">
                <span class="stat-label">已用流量</span>
                <strong class="stat-value-lg num">{{ formatBytes(usage.used_bytes) }}</strong>
              </div>
              <div class="quota-block">
                <span class="stat-label">{{ unlimited ? '总配额' : '剩余流量' }}</span>
                <strong class="stat-value-lg num">
                  {{ unlimited ? '不限流量' : formatBytes(usage.remaining_bytes) }}
                </strong>
                <span
                  v-if="!unlimited"
                  class="stat-sub num"
                >总量 {{ formatBytes(usage.transfer_enable) }}</span>
              </div>
            </div>

            <div class="ud-strip">
              <span class="ud-item">
                <ArrowDown
                  :size="13"
                  class="ud-down"
                />
                下载 <strong class="num">{{ formatBytes(usage.d) }}</strong>
              </span>
              <span class="ud-item">
                <ArrowUp
                  :size="13"
                  class="ud-up"
                />
                上传 <strong class="num">{{ formatBytes(usage.u) }}</strong>
              </span>
            </div>
          </div>
        </div>

        <div class="meta-grid">
          <div class="meta-cell">
            <span class="meta-label">到期时间</span>
            <strong class="meta-value num">
              {{ usage.expires_at ? formatDateTime(usage.expires_at).slice(0, 16) : '永不过期' }}
            </strong>
            <span class="meta-sub">
              {{ formatRemaining(usage.expires_at) }}
            </span>
          </div>
          <div class="meta-cell">
            <span class="meta-label">流量重置</span>
            <strong class="meta-value">
              {{ trafficResetModeLabel(usage.traffic_reset_mode) }}
            </strong>
            <span class="meta-sub num">
              {{
                usage.next_reset_at
                  ? `下次 ${formatDateTime(usage.next_reset_at).slice(0, 16)}`
                  : usage.last_reset_at
                    ? `上次 ${formatDateTime(usage.last_reset_at).slice(0, 16)}`
                    : '—'
              }}
            </span>
          </div>
          <div class="meta-cell">
            <span class="meta-label">速率与设备</span>
            <strong class="meta-value num">
              {{ usage.speed_limit > 0 ? `${usage.speed_limit} Mbps` : '不限速' }}
            </strong>
            <span class="meta-sub num">
              在线 {{ usage.online_count }} 台{{ usage.device_limit > 0 ? ` / 上限 ${usage.device_limit} 台` : ' · 不限设备' }}
            </span>
          </div>
          <div class="meta-cell">
            <span class="meta-label">最近在线</span>
            <strong class="meta-value num">
              {{ usage.last_online_at ? formatDateTime(usage.last_online_at).slice(0, 16) : '暂无记录' }}
            </strong>
            <span class="meta-sub">
              {{ usage.started_at ? `生效于 ${formatDateTime(usage.started_at).slice(0, 16)}` : '实时累计' }}
            </span>
          </div>
        </div>
      </section>

      <TrafficTrendCard
        :key="activeToken"
        ref="trendCard"
        title="流量趋势"
        subtitle="当前订阅的上传与下载用量变化"
        :load="loadTrafficSeries"
      />

      <section
        v-if="subscriptionUrl"
        class="card sub-card"
      >
        <div class="card-head">
          <div class="card-title-group">
            <h2 class="card-title">
              订阅链接与快捷导入
            </h2>
            <span class="card-sub">请妥善保管订阅地址，切勿公开分享</span>
          </div>
          <button
            type="button"
            class="btn secondary small"
            @click="copyPage(usageShareUrl)"
          >
            <Check
              v-if="pageCopied"
              :size="13"
            />
            <Link2
              v-else
              :size="13"
            />
            {{ pageCopied ? '已复制查询页链接' : '复制查询页链接' }}
          </button>
        </div>

        <div class="subscription-row">
          <span
            class="sub-url-bar mono"
            :title="subscriptionUrl"
          >{{ subscriptionUrl }}</span>
          <div class="sub-actions">
            <button
              type="button"
              class="btn small"
              @click="copySub(subscriptionUrl)"
            >
              <Check
                v-if="subCopied"
                :size="13"
              />
              <Copy
                v-else
                :size="13"
              />
              {{ subCopied ? '已复制' : '复制订阅' }}
            </button>
            <button
              type="button"
              class="btn secondary small"
              @click="showQrDialog = true"
            >
              <QrCode :size="13" />
              扫码
            </button>
          </div>
        </div>

        <div class="client-grid">
          <div class="client-card">
            <span class="client-icon accent-info">
              <Send :size="15" />
            </span>
            <div class="client-info">
              <span class="client-name">Clash / Verge</span>
              <span class="client-desc">一键导入配置</span>
            </div>
            <button
              type="button"
              class="btn secondary small"
              @click="openDeepLink(clientLinks.clash)"
            >
              导入
            </button>
          </div>
          <div class="client-card">
            <span class="client-icon accent-purple">
              <Rocket :size="15" />
            </span>
            <div class="client-info">
              <span class="client-name">Shadowrocket</span>
              <span class="client-desc">iOS 小火箭导入</span>
            </div>
            <button
              type="button"
              class="btn secondary small"
              @click="openDeepLink(clientLinks.shadowrocket)"
            >
              导入
            </button>
          </div>
          <div class="client-card">
            <span class="client-icon accent-warning">
              <Box :size="15" />
            </span>
            <div class="client-info">
              <span class="client-name">Sing-box</span>
              <span class="client-desc">原生 JSON 导入</span>
            </div>
            <button
              type="button"
              class="btn secondary small"
              @click="openDeepLink(clientLinks.singBox)"
            >
              导入
            </button>
          </div>
          <div class="client-card">
            <span class="client-icon accent-success">
              <Copy :size="15" />
            </span>
            <div class="client-info">
              <span class="client-name">v2rayN / Nekobox</span>
              <span class="client-desc">复制订阅地址</span>
            </div>
            <button
              type="button"
              class="btn secondary small"
              @click="copyLink(subscriptionUrl)"
            >
              {{ linkCopied ? '已复制' : '复制' }}
            </button>
          </div>
        </div>
      </section>
    </template>

    <ModalDialog
      :open="showQrDialog"
      title="订阅二维码"
      subtitle="使用代理客户端扫描下方二维码导入订阅"
      @close="showQrDialog = false"
    >
      <div class="qr-body">
        <img
          v-if="qrDataUrl"
          :src="qrDataUrl"
          alt="订阅二维码"
          class="qr-img"
        >
        <p
          v-else
          class="text-secondary"
        >
          {{ qrError || '正在生成二维码…' }}
        </p>
      </div>
    </ModalDialog>
  </main>
</template>

<style scoped>
.usage-shell {
  width: min(920px, 100% - 32px);
  margin: 0 auto;
  padding: clamp(24px, 6vh, 64px) 0 56px;
  font-variant-numeric: tabular-nums;
}

.usage-header {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 16px;
  flex-wrap: wrap;
  margin-bottom: 22px;
}

.usage-brand {
  display: flex;
  align-items: center;
  gap: 12px;
  min-width: 0;
}

.usage-icon {
  display: grid;
  place-items: center;
  width: 38px;
  height: 38px;
  border-radius: var(--radius-md);
  background: var(--color-accent-soft, var(--color-sunken));
  color: var(--color-accent);
  flex-shrink: 0;
}

.usage-brand h1 {
  margin: 0;
  font-size: 20px;
  font-weight: 660;
  letter-spacing: -0.02em;
  line-height: 1.25;
}

.usage-subtitle {
  margin: 2px 0 0;
  font-size: 12.5px;
  color: var(--color-text-secondary);
}

.usage-toolbar {
  display: flex;
  align-items: center;
  gap: 8px;
  flex-wrap: wrap;
}

.loading-card {
  display: grid;
  place-items: center;
  min-height: 220px;
}

.query-card {
  max-width: 560px;
  margin: clamp(20px, 8vh, 72px) auto 0;
  padding: 28px;
}

.query-title {
  margin: 0;
  font-size: 19px;
  font-weight: 650;
  letter-spacing: -0.015em;
}

.query-desc {
  margin: 8px 0 18px;
  font-size: 13.5px;
  color: var(--color-text-secondary);
  line-height: 1.6;
}

.query-form {
  display: flex;
  flex-direction: column;
  gap: 14px;
}

.query-submit {
  width: 100%;
  min-height: 38px;
}

.query-footnote {
  margin: 16px 0 0;
  font-size: 12px;
  color: var(--color-text-secondary);
  line-height: 1.5;
}

.notice-banner {
  display: flex;
  align-items: flex-start;
  gap: 10px;
  padding: 12px 16px;
  margin-bottom: var(--spacing-md);
  border-radius: var(--radius-md);
  border: 1px solid var(--color-border);
  font-size: 13px;
}

.notice-banner.danger {
  background: color-mix(in srgb, var(--color-danger) 10%, var(--color-surface));
  border-color: color-mix(in srgb, var(--color-danger) 35%, var(--color-border));
}

.notice-banner.warning {
  background: color-mix(in srgb, var(--color-warning) 10%, var(--color-surface));
  border-color: color-mix(in srgb, var(--color-warning) 35%, var(--color-border));
}

.notice-icon {
  margin-top: 2px;
  flex-shrink: 0;
}

.notice-banner.danger .notice-icon {
  color: var(--color-danger);
}

.notice-banner.warning .notice-icon {
  color: var(--color-warning);
}

.notice-banner strong {
  display: block;
  font-weight: 600;
}

.notice-banner p {
  margin: 2px 0 0;
  color: var(--color-text-secondary);
}

.overview-head {
  flex-wrap: wrap;
  margin-bottom: 18px;
}

.user-heading {
  display: flex;
  align-items: center;
  gap: 10px;
  min-width: 0;
  flex-wrap: wrap;
}

.user-name {
  margin: 0;
  font-size: 17px;
  font-weight: 650;
  overflow-wrap: anywhere;
}

.updated-at {
  font-size: 12px;
}

.ring-wrap {
  display: flex;
  align-items: center;
  gap: 28px;
  flex-wrap: wrap;
}

.ring {
  position: relative;
  width: 124px;
  height: 124px;
  flex-shrink: 0;
}

.ring-arc {
  transition: stroke-dashoffset 0.35s ease, stroke 0.2s ease;
}

.ring-center {
  position: absolute;
  inset: 0;
  display: flex;
  flex-direction: column;
  align-items: center;
  justify-content: center;
  text-align: center;
}

.ring-pct {
  font-size: 20px;
  font-weight: 700;
  line-height: 1.1;
}

.ring-sub {
  margin-top: 3px;
  font-size: 11px;
  color: var(--color-text-secondary);
}

.quota-stats {
  flex: 1 1 260px;
  min-width: 0;
}

.quota-main {
  display: grid;
  grid-template-columns: repeat(2, minmax(0, 1fr));
  gap: 16px;
}

.quota-block {
  display: flex;
  flex-direction: column;
  gap: 2px;
}

.stat-label {
  font-size: 12px;
  color: var(--color-text-secondary);
}

.stat-value-lg {
  font-size: 24px;
  font-weight: 680;
  letter-spacing: -0.02em;
  line-height: 1.2;
}

.stat-sub {
  font-size: 12px;
  color: var(--color-text-secondary);
}

.ud-strip {
  display: flex;
  align-items: center;
  gap: 20px;
  flex-wrap: wrap;
  margin-top: 14px;
  padding-top: 12px;
  border-top: 1px solid var(--color-border);
  font-size: 13px;
  color: var(--color-text-secondary);
}

.ud-item {
  display: inline-flex;
  align-items: center;
  gap: 5px;
}

.ud-item strong {
  color: var(--color-text);
  font-weight: 600;
}

.ud-down {
  color: var(--color-chart-down);
}

.ud-up {
  color: var(--color-chart-up);
}

.meta-grid {
  display: grid;
  grid-template-columns: repeat(4, minmax(0, 1fr));
  gap: 14px;
  margin-top: 20px;
  padding-top: 18px;
  border-top: 1px solid var(--color-border);
}

.meta-cell {
  display: flex;
  flex-direction: column;
  gap: 3px;
  min-width: 0;
}

.meta-label {
  font-size: 12px;
  color: var(--color-text-secondary);
}

.meta-value {
  font-size: 14px;
  font-weight: 600;
  color: var(--color-text);
  overflow-wrap: anywhere;
}

.meta-sub {
  font-size: 12px;
  color: var(--color-text-secondary);
}

.sub-card {
  display: flex;
  flex-direction: column;
  gap: 14px;
}

.subscription-row {
  display: flex;
  align-items: center;
  gap: 10px;
  flex-wrap: wrap;
}

.sub-url-bar {
  flex: 1 1 260px;
  min-width: 0;
  padding: 8px 11px;
  border-radius: var(--radius-md);
  border: 1px solid var(--color-border);
  background: var(--color-sunken);
  font-size: 12px;
  color: var(--color-text-secondary);
  white-space: nowrap;
  overflow: hidden;
  text-overflow: ellipsis;
}

.sub-actions {
  display: inline-flex;
  align-items: center;
  gap: 6px;
}

.client-grid {
  display: grid;
  grid-template-columns: repeat(2, minmax(0, 1fr));
  gap: 10px;
}

.client-card {
  display: flex;
  align-items: center;
  gap: 10px;
  padding: 10px 12px;
  border-radius: var(--radius-md);
  border: 1px solid var(--color-border);
  background: var(--color-surface);
}

.client-icon {
  display: grid;
  place-items: center;
  width: 30px;
  height: 30px;
  border-radius: var(--radius-sm);
  background: var(--color-sunken);
  flex-shrink: 0;
}

.client-icon.accent-info { color: var(--color-primary); }
.client-icon.accent-purple { color: var(--color-purple, #8b5cf6); }
.client-icon.accent-warning { color: var(--color-warning); }
.client-icon.accent-success { color: var(--color-success); }

.client-info {
  display: flex;
  flex-direction: column;
  min-width: 0;
  margin-right: auto;
}

.client-name {
  font-size: 13px;
  font-weight: 600;
}

.client-desc {
  font-size: 11.5px;
  color: var(--color-text-secondary);
}

.qr-body {
  display: grid;
  place-items: center;
  padding: 12px 0 4px;
}

.qr-img {
  width: 240px;
  height: 240px;
  border-radius: var(--radius-md);
  border: 1px solid var(--color-border);
  background: #fff;
  padding: 8px;
}

.spin {
  animation: usage-spin 0.8s linear infinite;
}

@keyframes usage-spin {
  to {
    transform: rotate(360deg);
  }
}

@media (max-width: 720px) {
  .meta-grid {
    grid-template-columns: repeat(2, minmax(0, 1fr));
  }

  .client-grid {
    grid-template-columns: 1fr;
  }
}

@media (max-width: 480px) {
  .quota-main {
    grid-template-columns: 1fr;
  }

  .ring-wrap {
    justify-content: center;
  }
}
</style>
