<script setup lang="ts">
import { computed, onMounted, reactive, ref } from 'vue'
import { Database, DatabaseBackup, FileCode2, Globe, Radio, Shield, type LucideIcon } from 'lucide-vue-next'
import { getSettings, updateSettings } from '@/api/settings'
import { errorMessage } from '@/api/http'
import type { Settings } from '@/api/types'
import ErrorBanner from '@/components/ErrorBanner.vue'
import LoadingSpinner from '@/components/ui/LoadingSpinner.vue'
import PageHeader from '@/components/ui/PageHeader.vue'
import ToggleSwitch from '@/components/ui/ToggleSwitch.vue'
import BackupSection from '@/components/BackupSection.vue'
import WarpAccountsSection from '@/components/WarpAccountsSection.vue'
import { useOverviewStore } from '@/stores/overview'
import { useToastStore } from '@/stores/toast'
import { DefaultClashMetaTemplate } from '@/utils/defaults'

type SectionKey = 'retention' | 'subscribe' | 'template' | 'freshness' | 'warp' | 'backup'

const toast = useToastStore()
const overview = useOverviewStore()
const backupBusy = ref(false)
const safetyBackup = ref('')

const sections: Array<{ key: SectionKey; label: string; icon: LucideIcon }> = [
  { key: 'retention', label: '数据保留', icon: Database },
  { key: 'subscribe', label: '订阅分发', icon: Globe },
  { key: 'template', label: 'Clash Meta 模板', icon: FileCode2 },
  { key: 'freshness', label: '离线判定', icon: Radio },
  { key: 'warp', label: 'WARP 账户', icon: Shield },
  { key: 'backup', label: '数据备份', icon: DatabaseBackup },
]

const activeSection = ref<SectionKey>('retention')

const form = reactive<Settings>({
  retention_aggregate_days: 90,
  retention_visit_days: 30,
  retention_visit_aggregate_days: 90,
  collection_visits: true,
  server_offline_after_seconds: 60,
  subscribe_urls: '',
  subscribe_path: 's',
  subscribe_name: '',
  clash_meta_template: DefaultClashMetaTemplate,
})

const snapshot = ref<Settings | null>(null)
const loading = ref(false)
const loaded = ref(false)
const saving = ref(false)
const error = ref('')
const defaultClashTemplate = DefaultClashMetaTemplate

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
    snapshot.value = { ...data }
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
  error.value = ''
  toast.show('已还原未保存的更改')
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
  saving.value = true
  try {
    const data = await updateSettings({
      retention_aggregate_days: form.retention_aggregate_days,
      retention_visit_days: form.retention_visit_days,
      retention_visit_aggregate_days: form.retention_visit_aggregate_days,
      collection_visits: form.collection_visits,
      server_offline_after_seconds: form.server_offline_after_seconds,
      subscribe_urls: form.subscribe_urls,
      subscribe_path: form.subscribe_path,
      subscribe_name: form.subscribe_name,
      clash_meta_template: form.clash_meta_template,
    })
    Object.assign(form, data)
    snapshot.value = { ...data }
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
      subtitle="数据保留、订阅分发、离线判定、WARP 账户与数据备份"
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
            超出保留期的数据会被每日清理任务自动删除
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
                含来源 IP 与目标站点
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
                Clash Meta 模板
              </h2>
              <p class="sec-desc">
                受限 YAML，代理组通过占位符注入动态节点
              </p>
            </div>
            <button
              type="button"
              class="btn secondary small"
              @click="form.clash_meta_template = defaultClashTemplate"
            >
              恢复默认模板
            </button>
          </div>

          <div class="field">
            <label for="clash-template">YAML 配置</label>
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
        </div>

        <div
          v-else-if="activeSection === 'freshness'"
          class="sec-body"
        >
          <h2 class="sec-title">
            离线判定
          </h2>
          <p class="sec-desc">
            超过该阈值未收到 Agent 心跳时，服务器将被标记为离线
          </p>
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
        </div>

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

        <div
          v-if="activeSection !== 'warp' && activeSection !== 'backup'"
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
