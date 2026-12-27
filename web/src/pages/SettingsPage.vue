<script setup lang="ts">
import { computed, onMounted, reactive, ref } from 'vue'
import { Database, DatabaseBackup, FileCode2, Globe, KeyRound, Radio, Send, Shield, ShieldCheck, type LucideIcon } from 'lucide-vue-next'
import { getSettings, testOfflineNotification, updateSettings } from '@/api/settings'
import { errorMessage } from '@/api/http'
import type { AlertRules, OfflineNotificationChannel, OfflineNotificationInput, Settings, SettingsUpdateInput } from '@/api/types'
import AdminPasswordSection from '@/components/AdminPasswordSection.vue'
import CertificatesSection from '@/components/CertificatesSection.vue'
import ErrorBanner from '@/components/ErrorBanner.vue'
import StatusBadge from '@/components/StatusBadge.vue'
import LoadingSpinner from '@/components/ui/LoadingSpinner.vue'
import PageHeader from '@/components/ui/PageHeader.vue'
import SegmentedControl from '@/components/ui/SegmentedControl.vue'
import ToggleSwitch from '@/components/ui/ToggleSwitch.vue'
import BackupSection from '@/components/BackupSection.vue'
import WarpAccountsSection from '@/components/WarpAccountsSection.vue'
import { useOverviewStore } from '@/stores/overview'
import { useToastStore } from '@/stores/toast'
import { DefaultClashMetaTemplate, DefaultSingBoxTemplate } from '@/utils/defaults'

type SectionKey = 'retention' | 'subscribe' | 'template' | 'freshness' | 'certs' | 'warp' | 'backup' | 'account'

const toast = useToastStore()
const overview = useOverviewStore()
const backupBusy = ref(false)
const safetyBackup = ref('')

const sections: Array<{ key: SectionKey; label: string; icon: LucideIcon }> = [
  { key: 'retention', label: '数据保留', icon: Database },
  { key: 'subscribe', label: '订阅分发', icon: Globe },
  { key: 'template', label: '订阅模板', icon: FileCode2 },
  { key: 'freshness', label: '状态页与告警通知', icon: Radio },
  { key: 'certs', label: 'TLS 证书', icon: ShieldCheck },
  { key: 'warp', label: 'WARP 账户', icon: Shield },
  { key: 'backup', label: '数据备份', icon: DatabaseBackup },
  { key: 'account', label: '账号安全', icon: KeyRound },
]

const activeSection = ref<SectionKey>('retention')

const defaultAlertRules = (): AlertRules => ({
  server_offline: true,
  server_traffic_threshold: 80,
  server_expiry_days: 7,
  cert_expiry_days: 14,
  subscription_burst: false,
  user_quota_exhausted: false,
})

const form = reactive<Settings>({
  retention_aggregate_days: 90,
  retention_visit_days: 30,
  retention_visit_aggregate_days: 90,
  collection_visits: true,
  public_status: false,
  server_offline_after_seconds: 60,
  offline_notification_channel: 'off',
  alert_rules: defaultAlertRules(),
  subscribe_urls: '',
  subscribe_path: 's',
  subscribe_name: '',
  clash_meta_template: DefaultClashMetaTemplate,
  sing_box_template: DefaultSingBoxTemplate,
})

const alertRules = reactive<AlertRules>(defaultAlertRules())

type TemplateTab = 'clash-meta' | 'sing-box'
const templateTabs: Array<{ value: TemplateTab; label: string }> = [
  { value: 'clash-meta', label: 'Clash Meta (YAML)' },
  { value: 'sing-box', label: 'Sing-box (JSON)' },
]
const activeTemplateTab = ref<TemplateTab>('clash-meta')

const notifyChannelOptions: Array<{ value: OfflineNotificationChannel; label: string }> = [
  { value: 'off', label: '关闭' },
  { value: 'telegram', label: 'Telegram' },
  { value: 'webhook', label: 'Webhook' },
]

const notifyChannel = ref<OfflineNotificationChannel>('off')
const notifyWebhookUrl = ref('')
const notifyBotToken = ref('')
const notifyChatId = ref('')
const testingNotify = ref(false)

const snapshot = ref<Settings | null>(null)
const loading = ref(false)
const loaded = ref(false)
const saving = ref(false)
const error = ref('')
const defaultClashTemplate = DefaultClashMetaTemplate
const defaultSingBoxTemplate = DefaultSingBoxTemplate

const savedNotifyBadge = computed(() => {
  switch (form.offline_notification_channel) {
    case 'telegram':
      return { label: '已配置 Telegram', tone: 'success' as const }
    case 'webhook':
      return { label: '已配置 Webhook', tone: 'success' as const }
    default:
      return { label: '未开启', tone: 'muted' as const }
  }
})

const hasNotificationDraft = computed(() => {
  if (notifyChannel.value === 'webhook') return notifyWebhookUrl.value.trim() !== ''
  if (notifyChannel.value === 'telegram') {
    return notifyBotToken.value.trim() !== '' || notifyChatId.value.trim() !== ''
  }
  return false
})

const notificationDirty = computed(
  () => notifyChannel.value !== form.offline_notification_channel || hasNotificationDraft.value,
)

const canTestNotification = computed(
  () =>
    loaded.value &&
    form.offline_notification_channel !== 'off' &&
    !notificationDirty.value &&
    !saving.value &&
    !testingNotify.value,
)

function resetNotificationDraft(channel: OfflineNotificationChannel) {
  notifyChannel.value = channel
  notifyWebhookUrl.value = ''
  notifyBotToken.value = ''
  notifyChatId.value = ''
}

const subscribePreviewUrl = computed(() => {
  const firstOrigin =
    form.subscribe_urls
      .split(',')
      .map((s) => s.trim())
      .find(Boolean) || window.location.origin
  const cleanOrigin = firstOrigin.replace(/\/+$/, '')
  const cleanPath = (form.subscribe_path || 's').replace(/^\/+|\/+$/g, '')
  return `${cleanOrigin}/${cleanPath}/`
})

async function load() {
  loading.value = true
  error.value = ''
  try {
    const data = await getSettings()
    Object.assign(form, data)
    Object.assign(alertRules, defaultAlertRules(), data.alert_rules ?? {})
    snapshot.value = { ...data, alert_rules: { ...alertRules } }
    resetNotificationDraft(data.offline_notification_channel)
    loaded.value = true
  } catch (err) {
    error.value = errorMessage(err)
  } finally {
    loading.value = false
  }
}

function restoreSnapshot() {
  if (!snapshot.value) return
  Object.assign(form, snapshot.value)
  Object.assign(alertRules, defaultAlertRules(), snapshot.value.alert_rules ?? {})
  resetNotificationDraft(snapshot.value.offline_notification_channel)
  error.value = ''
  toast.show('已还原未保存的更改')
}

async function sendTestNotification() {
  if (!canTestNotification.value) return
  testingNotify.value = true
  error.value = ''
  try {
    await testOfflineNotification()
    toast.show('测试通知已发送', 'success')
  } catch (err) {
    error.value = errorMessage(err)
  } finally {
    testingNotify.value = false
  }
}

function onSafetyDeleted(name: string) {
  if (safetyBackup.value.split(/[/\\]/).pop() === name) safetyBackup.value = ''
}

function onRestored(path: string) {
  safetyBackup.value = path
  snapshot.value = null
  loaded.value = false
  void load()
  overview.reconnectEvents()
  void overview.refresh().catch(() => undefined)
}

function buildNotificationPayload(): { input?: OfflineNotificationInput; error?: string } {
  if (!notificationDirty.value) return {}
  if (notifyChannel.value === 'off') {
    return { input: { channel: 'off' } }
  }
  if (notifyChannel.value === 'webhook') {
    const url = notifyWebhookUrl.value.trim()
    if (!url) return { error: '请填写有效的公网 HTTPS Webhook 地址' }
    return { input: { channel: 'webhook', webhook_url: url } }
  }
  const botToken = notifyBotToken.value.trim()
  const chatId = notifyChatId.value.trim()
  if (!botToken || !chatId) {
    return { error: '请同时填写 Telegram Bot Token 和 Chat ID' }
  }
  return { input: { channel: 'telegram', bot_token: botToken, chat_id: chatId } }
}

async function save() {
  if (!loaded.value) return
  error.value = ''
  type NumericKey =
    | 'retention_aggregate_days'
    | 'retention_visit_days'
    | 'retention_visit_aggregate_days'
    | 'server_offline_after_seconds'
  const numbers: [NumericKey, number, number, string][] = [
    ['retention_aggregate_days', 1, 3650, '流量记录保留天数'],
    ['retention_visit_days', 1, 3650, '访问记录保留天数'],
    ['retention_visit_aggregate_days', 1, 3650, '访问站点聚合保留天数'],
    ['server_offline_after_seconds', 10, 86400, '离线判定时间（秒）'],
  ]
  for (const [key, min, max, label] of numbers) {
    const value = form[key]
    if (!Number.isInteger(value) || value < min || value > max) {
      error.value = `${label}必须是 ${min}-${max} 之间的整数`
      return
    }
  }
  if (
    !Number.isInteger(alertRules.server_traffic_threshold) ||
    (alertRules.server_traffic_threshold !== 0 &&
      (alertRules.server_traffic_threshold < 50 || alertRules.server_traffic_threshold > 100))
  ) {
    error.value = '服务器月流量告警阈值必须是 0（关闭）或 50-100 之间的整数'
    return
  }
  if (!Number.isInteger(alertRules.server_expiry_days) || alertRules.server_expiry_days < 0 || alertRules.server_expiry_days > 90) {
    error.value = '服务器续费提醒天数必须是 0-90 之间的整数'
    return
  }
  if (!Number.isInteger(alertRules.cert_expiry_days) || alertRules.cert_expiry_days < 0 || alertRules.cert_expiry_days > 90) {
    error.value = 'TLS 证书到期提醒天数必须是 0-90 之间的整数'
    return
  }
  const notifyPayload = buildNotificationPayload()
  if (notifyPayload.error) {
    error.value = notifyPayload.error
    return
  }
  saving.value = true
  try {
    const payload: SettingsUpdateInput = {
      retention_aggregate_days: form.retention_aggregate_days,
      retention_visit_days: form.retention_visit_days,
      retention_visit_aggregate_days: form.retention_visit_aggregate_days,
      collection_visits: form.collection_visits,
      public_status: form.public_status,
      server_offline_after_seconds: form.server_offline_after_seconds,
      alert_rules: { ...alertRules },
      subscribe_urls: form.subscribe_urls,
      subscribe_path: form.subscribe_path,
      subscribe_name: form.subscribe_name,
      clash_meta_template: form.clash_meta_template,
      sing_box_template: form.sing_box_template,
    }
    if (notifyPayload.input) {
      payload.offline_notification = notifyPayload.input
    }
    const data = await updateSettings(payload)
    Object.assign(form, data)
    Object.assign(alertRules, defaultAlertRules(), data.alert_rules ?? {})
    snapshot.value = { ...data, alert_rules: { ...alertRules } }
    resetNotificationDraft(data.offline_notification_channel)
    toast.show('设置已保存', 'success')
  } catch (err) {
    error.value = errorMessage(err)
  } finally {
    saving.value = false
  }
}

onMounted(() => {
  void load()
})
</script>

<template>
  <section class="page">
    <PageHeader
      title="设置"
      subtitle="数据保留、订阅分发、离线通知、WARP 账户、数据备份与账号安全"
    />

    <ErrorBanner
      :message="error"
      @dismiss="error = ''"
    />

    <div
      v-if="loading"
      class="loading-block"
    >
      <LoadingSpinner size="lg" />
    </div>

    <div
      v-else
      class="settings-layout"
    >
      <nav
        class="settings-nav"
        aria-label="设置分组"
      >
        <button
          v-for="section in sections"
          :key="section.key"
          type="button"
          class="settings-nav-item"
          :class="{ active: activeSection === section.key }"
          :disabled="backupBusy || saving"
          @click="activeSection = section.key"
        >
          <component
            :is="section.icon"
            :size="15"
          />
          <span>{{ section.label }}</span>
        </button>
      </nav>

      <div class="card settings-card">
        <div
          v-if="activeSection === 'retention'"
          class="sec-body"
        >
          <h2 class="sec-title">
            数据保留
          </h2>
          <p class="sec-desc">
            超出保留期的数据会被每日清理任务自动删除，服务器监控保留 7 天
          </p>

          <div class="row-3">
            <div class="field">
              <label for="retention-aggregate">流量记录</label>
              <div class="input-group">
                <input
                  id="retention-aggregate"
                  v-model.number="form.retention_aggregate_days"
                  class="num"
                  type="number"
                  min="1"
                  max="3650"
                >
                <span class="input-suffix">天</span>
              </div>
              <p class="form-help">
                范围 1–3650 天
              </p>
            </div>

            <div class="field">
              <label for="retention-visit">访问明细</label>
              <div class="input-group">
                <input
                  id="retention-visit"
                  v-model.number="form.retention_visit_days"
                  class="num"
                  type="number"
                  min="1"
                  max="3650"
                >
                <span class="input-suffix">天</span>
              </div>
              <p class="form-help">
                含站点访问明细与脱敏订阅记录
              </p>
            </div>

            <div class="field">
              <label for="retention-visit-aggregate">站点聚合</label>
              <div class="input-group">
                <input
                  id="retention-visit-aggregate"
                  v-model.number="form.retention_visit_aggregate_days"
                  class="num"
                  type="number"
                  min="1"
                  max="3650"
                >
                <span class="input-suffix">天</span>
              </div>
              <p class="form-help">
                每日热门站点统计
              </p>
            </div>
          </div>

          <div class="toggle-row">
            <div class="toggle-row-text">
              <span class="toggle-row-label">采集访问站点</span>
              <span class="toggle-row-desc">
                关闭后 Agent 上报将被拒绝，不再写入新的访问记录
              </span>
            </div>
            <ToggleSwitch
              v-model="form.collection_visits"
              label="采集访问站点"
            />
          </div>
        </div>

        <div
          v-else-if="activeSection === 'subscribe'"
          class="sec-body"
        >
          <h2 class="sec-title">
            订阅分发
          </h2>
          <p class="sec-desc">
            配置面向客户端的订阅基地址、路径段与默认订阅名
          </p>

          <div class="field">
            <label for="subscribe-urls">订阅基地址</label>
            <input
              id="subscribe-urls"
              v-model="form.subscribe_urls"
              class="mono"
              type="text"
              placeholder="https://panel.example.com,https://backup.example.com"
            >
            <p class="form-help">
              多个地址用英文逗号分隔；必须是无路径、无凭据的 HTTP(S) Origin。
            </p>
          </div>

          <div class="row-2">
            <div class="field">
              <label for="subscribe-path">订阅路径</label>
              <input
                id="subscribe-path"
                v-model="form.subscribe_path"
                class="mono"
                type="text"
                maxlength="32"
              >
              <p class="form-help">
                单路径段，例如 s 或 subscribe
              </p>
            </div>

            <div class="field">
              <label for="subscribe-name">订阅名称</label>
              <input
                id="subscribe-name"
                v-model="form.subscribe_name"
                type="text"
                maxlength="64"
                placeholder="例如：VPS Node"
              >
              <p class="form-help">
                展示在客户端订阅列表中的名称
              </p>
            </div>
          </div>

          <div class="field">
            <label>链接格式预览</label>
            <div class="preview-code mono">
              {{ subscribePreviewUrl }}<span class="preview-token">{user_sub_token}</span>
            </div>
          </div>
        </div>

        <div
          v-else-if="activeSection === 'template'"
          class="sec-body"
        >
          <div class="sec-head-row">
            <div>
              <h2 class="sec-title">
                订阅模板
              </h2>
              <p class="sec-desc">
                {{
                  activeTemplateTab === 'clash-meta'
                    ? '受限 Clash Meta YAML，代理组通过占位符注入动态节点'
                    : '受限 Sing-box JSON（兼容 1.12+），策略组通过占位符注入动态出站'
                }}
              </p>
            </div>
            <button
              type="button"
              class="btn secondary small"
              @click="
                activeTemplateTab === 'clash-meta'
                  ? (form.clash_meta_template = defaultClashTemplate)
                  : (form.sing_box_template = defaultSingBoxTemplate)
              "
            >
              恢复默认模板
            </button>
          </div>

          <div>
            <SegmentedControl
              v-model="activeTemplateTab"
              :items="templateTabs"
              aria-label="订阅模板类型"
              :disabled="saving"
            />
          </div>

          <div
            v-if="activeTemplateTab === 'clash-meta'"
            class="field"
          >
            <label for="clash-template">Clash Meta YAML 配置</label>
            <textarea
              id="clash-template"
              v-model="form.clash_meta_template"
              class="mono yaml-area"
              rows="16"
              spellcheck="false"
            />
            <p class="form-help">
              支持占位符：__ALL_PROXIES__、__SHADOWSOCKS_PROXIES__、__VLESS_PROXIES__、__TROJAN_PROXIES__、__VMESS_PROXIES__、__HYSTERIA2_PROXIES__、__ANYTLS_PROXIES__、__SOCKS_PROXIES__、__HTTP_PROXIES__、__SNELL_PROXIES__。不得添加 proxies、proxy-providers、监听器或控制接口。
            </p>
          </div>

          <div
            v-else
            class="field"
          >
            <label for="singbox-template">Sing-box JSON 配置</label>
            <textarea
              id="singbox-template"
              v-model="form.sing_box_template"
              class="mono yaml-area"
              rows="16"
              spellcheck="false"
            />
            <p class="form-help">
              支持占位符：__ALL_PROXIES__、__SHADOWSOCKS_PROXIES__、__VLESS_PROXIES__、__TROJAN_PROXIES__、__VMESS_PROXIES__、__NAIVE_PROXIES__、__HYSTERIA2_PROXIES__、__ANYTLS_PROXIES__、__SOCKS_PROXIES__、__HTTP_PROXIES__、__SNELL_PROXIES__。包含 NaiveProxy 节点；不得在 experimental 中开启 clash_api / v2ray_api。
            </p>
          </div>
        </div>

        <div
          v-else-if="activeSection === 'freshness'"
          class="sec-body"
        >
          <div>
            <h2 class="sec-title">
              离线判定
            </h2>
            <p class="sec-desc">
              超过该阈值未收到 Agent 心跳时，服务器将被标记为离线
            </p>
          </div>
          <div class="field narrow-field">
            <label for="offline-after">离线判定阈值</label>
            <div class="input-group">
              <input
                id="offline-after"
                v-model.number="form.server_offline_after_seconds"
                class="num"
                type="number"
                min="10"
                max="86400"
              >
              <span class="input-suffix">秒</span>
            </div>
            <p class="form-help">
              范围 10–86400 秒；建议设为 Agent 心跳间隔的 3–6 倍
            </p>
          </div>

          <div class="toggle-row">
            <div>
              <span class="toggle-row-label">公开状态页</span>
              <p class="form-help">
                开启后，任何人均可查看已勾选「公开显示」的服务器名称、地区、在线状态、运行时间、在线率和最近测速延迟。服务器默认勾选，请先核对名称和公开范围。
                <RouterLink
                  v-if="snapshot?.public_status"
                  to="/status"
                  target="_blank"
                >
                  查看状态页 ↗
                </RouterLink>
              </p>
            </div>
            <ToggleSwitch
              v-model="form.public_status"
              label="公开状态页"
            />
          </div>

          <div class="sec-divider" />

          <div class="sec-head-row">
            <div>
              <div class="notify-title-row">
                <h2 class="sec-title">
                  告警通知渠道与规则
                </h2>
                <StatusBadge v-bind="savedNotifyBadge" />
              </div>
              <p class="sec-desc">
                配置 Telegram 或 Webhook 通道，并按需开启离线、月流量、到期与配额告警
              </p>
            </div>
            <button
              type="button"
              class="btn secondary small"
              :disabled="!canTestNotification"
              :title="notificationDirty ? '请先保存通知配置后再测试' : undefined"
              @click="sendTestNotification"
            >
              <LoadingSpinner
                v-if="testingNotify"
                size="sm"
              />
              <Send
                v-else
                :size="13"
              />
              {{ testingNotify ? '发送中…' : '发送测试通知' }}
            </button>
          </div>

          <div class="field">
            <label>推送渠道</label>
            <div>
              <SegmentedControl
                v-model="notifyChannel"
                :items="notifyChannelOptions"
                aria-label="离线通知渠道"
                :disabled="saving"
              />
            </div>
          </div>

          <div
            v-if="notifyChannel === 'webhook'"
            class="field"
          >
            <label for="notify-webhook-url">Webhook 地址</label>
            <input
              id="notify-webhook-url"
              v-model="notifyWebhookUrl"
              class="mono"
              type="url"
              autocomplete="off"
              :placeholder="form.offline_notification_channel === 'webhook' ? '已保存，留空保持不变；输入新地址可替换' : 'https://hooks.example.com/vps-node'"
            >
            <p class="form-help">
              仅支持公网 HTTPS 地址，事件以 JSON POST 推送（不跟随重定向）。
            </p>
          </div>

          <div
            v-else-if="notifyChannel === 'telegram'"
            class="row-2"
          >
            <div class="field">
              <label for="notify-bot-token">Bot Token</label>
              <input
                id="notify-bot-token"
                v-model="notifyBotToken"
                class="mono"
                type="password"
                autocomplete="off"
                :placeholder="form.offline_notification_channel === 'telegram' ? '已保存，留空保持不变' : '123456789:AAH...'"
              >
              <p class="form-help">
                从 @BotFather 获取的令牌
              </p>
            </div>

            <div class="field">
              <label for="notify-chat-id">Chat ID</label>
              <input
                id="notify-chat-id"
                v-model="notifyChatId"
                class="mono"
                type="text"
                autocomplete="off"
                :placeholder="form.offline_notification_channel === 'telegram' ? '已保存，留空保持不变' : '例如 -1001234567890'"
              >
              <p class="form-help">
                接收告警的个人或群组 Chat ID
              </p>
            </div>
          </div>

          <p class="form-help">
            凭据仅在本机加密保存、不会在界面回显，也不会随业务备份恢复覆盖；更换配置时需重新填写完整凭据并点击保存。
            <span v-if="notificationDirty && form.offline_notification_channel !== 'off'">
              当前通知配置有未保存更改，保存后可发送测试通知。
            </span>
          </p>

          <div class="sec-divider" />

          <div>
            <h3 class="sec-title">
              告警触发规则
            </h3>
            <p class="sec-desc">
              同一周期/同一到期日仅推送一次，避免重复刷屏；将数值设为 0 可关闭对应提醒
            </p>
          </div>

          <div class="toggle-row">
            <div class="toggle-row-text">
              <span class="toggle-row-label">服务器离线与恢复告警</span>
              <span class="toggle-row-desc">对已勾选「离线通知」的服务器在离线及恢复在线时推送</span>
            </div>
            <ToggleSwitch
              v-model="alertRules.server_offline"
              label="服务器离线与恢复告警"
            />
          </div>

          <div class="toggle-row">
            <div class="toggle-row-text">
              <span class="toggle-row-label">用户流量耗尽提醒</span>
              <span class="toggle-row-desc">当有限额用户的流量达到 100% 时推送提醒（重置流量或提高额度后重新触发）</span>
            </div>
            <ToggleSwitch
              v-model="alertRules.user_quota_exhausted"
              label="用户流量耗尽提醒"
            />
          </div>

          <div class="toggle-row">
            <div class="toggle-row-text">
              <span class="toggle-row-label">订阅请求频繁提醒</span>
              <span class="toggle-row-desc">单个用户最近 60 秒内请求订阅达到 30 次时通知，持续超限期间仅推送一次</span>
            </div>
            <ToggleSwitch
              v-model="alertRules.subscription_burst"
              label="订阅请求频繁提醒"
            />
          </div>

          <div class="row-3">
            <div class="field">
              <label for="alert-traffic-pct">服务器月流量告警阈值</label>
              <div class="input-group">
                <input
                  id="alert-traffic-pct"
                  v-model.number="alertRules.server_traffic_threshold"
                  class="num"
                  type="number"
                  min="0"
                  max="100"
                >
                <span class="input-suffix">%</span>
              </div>
              <p class="form-help">
                0 关闭，或 50–100（同时在达到 100% 时告警）
              </p>
            </div>

            <div class="field">
              <label for="alert-server-expiry">服务器续费到期提前提醒</label>
              <div class="input-group">
                <input
                  id="alert-server-expiry"
                  v-model.number="alertRules.server_expiry_days"
                  class="num"
                  type="number"
                  min="0"
                  max="90"
                >
                <span class="input-suffix">天</span>
              </div>
              <p class="form-help">
                0 关闭，范围 1–90 天
              </p>
            </div>

            <div class="field">
              <label for="alert-cert-expiry">TLS 证书到期提前提醒</label>
              <div class="input-group">
                <input
                  id="alert-cert-expiry"
                  v-model.number="alertRules.cert_expiry_days"
                  class="num"
                  type="number"
                  min="0"
                  max="90"
                >
                <span class="input-suffix">天</span>
              </div>
              <p class="form-help">
                0 关闭，范围 1–90 天
              </p>
            </div>
          </div>
        </div>

        <CertificatesSection
          v-else-if="activeSection === 'certs'"
        />
        <WarpAccountsSection
          v-else-if="activeSection === 'warp'"
        />
        <BackupSection
          v-else-if="activeSection === 'backup'"
          :safety-backup="safetyBackup"
          @busy="backupBusy = $event"
          @restored="onRestored"
          @safety-deleted="onSafetyDeleted"
        />
        <AdminPasswordSection
          v-else-if="activeSection === 'account'"
        />

        <div
          v-if="activeSection !== 'certs' && activeSection !== 'warp' && activeSection !== 'backup' && activeSection !== 'account'"
          class="settings-foot"
        >
          <button
            type="button"
            class="btn secondary"
            :disabled="saving || !loaded"
            @click="restoreSnapshot"
          >
            还原
          </button>
          <button
            type="button"
            class="btn"
            :class="{ 'is-loading': saving }"
            :disabled="saving || loading || !loaded"
            @click="save"
          >
            <LoadingSpinner
              v-if="saving"
              size="sm"
            />
            {{ saving ? '保存中…' : '保存更改' }}
          </button>
        </div>
      </div>
    </div>
  </section>
</template>

<style scoped>
.loading-block {
  display: flex;
  justify-content: center;
  padding: 56px 0;
}

.settings-layout {
  display: grid;
  grid-template-columns: 220px minmax(0, 1fr);
  gap: 24px;
  align-items: start;
}

.settings-nav {
  display: flex;
  flex-direction: column;
  gap: 3px;
  position: sticky;
  top: calc(var(--shell-toolbar-offset) + 16px);
}

.settings-nav-item {
  display: flex;
  align-items: center;
  gap: 10px;
  padding: 8px 10px;
  border: 0;
  border-radius: var(--radius-sm);
  background: transparent;
  color: var(--color-text-ink-2);
  font-size: 13.5px;
  font-weight: 500;
  cursor: pointer;
  text-align: left;
  transition: background-color 0.12s ease, color 0.12s ease;
}

.settings-nav-item:hover {
  background: var(--color-sunken);
  color: var(--color-text);
}

.settings-nav-item.active {
  background: var(--color-surface);
  color: var(--color-text);
  font-weight: 600;
  box-shadow: var(--shadow-sm), inset 0 0 0 1px var(--color-border);
}

.settings-card {
  padding: 24px;
}

.sec-body {
  display: flex;
  flex-direction: column;
  gap: 16px;
}

.sec-head-row {
  display: flex;
  align-items: flex-start;
  justify-content: space-between;
  gap: 12px;
  flex-wrap: wrap;
}

.sec-title {
  margin: 0 0 4px;
  font-size: 15px;
  font-weight: 650;
}

.sec-desc {
  margin: 0;
  font-size: 12.5px;
  color: var(--color-text-secondary);
}

.sec-divider {
  height: 1px;
  margin: 4px 0;
  background: var(--color-border);
}

.notify-title-row {
  display: flex;
  align-items: center;
  gap: 8px;
  margin-bottom: 4px;
}

.notify-title-row .sec-title {
  margin: 0;
}

.row-3 {
  display: grid;
  grid-template-columns: repeat(3, minmax(0, 1fr));
  gap: 14px;
}

.row-2 {
  display: grid;
  grid-template-columns: repeat(2, minmax(0, 1fr));
  gap: 14px;
}

.narrow-field {
  max-width: 280px;
}

.preview-code {
  padding: 11px 14px;
  border: 1px solid var(--color-code-border);
  border-radius: var(--radius-md);
  background: var(--color-code-bg);
  color: var(--color-text-ink-2);
  font-size: 12px;
  word-break: break-all;
}

.preview-token {
  color: var(--color-accent);
  font-weight: 600;
}

.yaml-area {
  font-size: 12px;
  line-height: 1.6;
  resize: vertical;
}

.settings-foot {
  display: flex;
  justify-content: flex-end;
  gap: 8px;
  margin-top: 20px;
  padding-top: 16px;
  border-top: 1px solid var(--color-border);
}

@media (max-width: 899px) {
  .settings-layout {
    grid-template-columns: minmax(0, 1fr);
    gap: 14px;
  }

  .settings-nav {
    position: static;
    flex-direction: row;
    overflow-x: auto;
    overflow-y: hidden;
    scrollbar-width: none;
  }

  .settings-nav::-webkit-scrollbar {
    display: none;
  }

  .settings-nav-item {
    flex: none;
    white-space: nowrap;
  }

  .row-3,
  .row-2 {
    grid-template-columns: minmax(0, 1fr);
  }
}
</style>
