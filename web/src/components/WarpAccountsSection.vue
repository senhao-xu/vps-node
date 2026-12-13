<script setup lang="ts">
import { onMounted, ref } from 'vue'
import { Plus, RefreshCw } from 'lucide-vue-next'
import {
  createWarpAccount,
  deleteWarpAccount,
  getWarpSettings,
  listWarpAccounts,
  putWarpSettings,
  registerWarpAccount,
  updateWarpAccount,
  type WarpSettings,
} from '@/api/warp'
import { errorMessage } from '@/api/http'
import type { WarpAccount, WarpAccountStatus } from '@/api/types'
import ConfirmDialog from '@/components/ConfirmDialog.vue'
import CopyText from '@/components/CopyText.vue'
import ErrorBanner from '@/components/ErrorBanner.vue'
import StatusBadge from '@/components/StatusBadge.vue'
import { useToastStore } from '@/stores/toast'
import { formatDateTime } from '@/utils/format'

const toast = useToastStore()

const accounts = ref<WarpAccount[]>([])
const loading = ref(false)
const creating = ref(false)
const showForm = ref(false)
const error = ref('')

const form = ref({
  name: '',
  profile: '',
  license_key: '',
})
const registering = ref(false)
const confirmDelete = ref<WarpAccount | null>(null)

const warpSettings = ref<WarpSettings | null>(null)
const showAdvanced = ref(false)
const savingParams = ref(false)
const paramsForm = ref({ api_version: '', user_agent: '', cf_client_version: '' })

async function loadSettings(): Promise<void> {
  try {
    const settings = await getWarpSettings()
    warpSettings.value = settings
    paramsForm.value = {
      api_version: settings.customised ? settings.params.api_version : '',
      user_agent: settings.customised ? settings.params.user_agent : '',
      cf_client_version: settings.customised ? settings.params.cf_client_version : '',
    }
  } catch {
    warpSettings.value = null
  }
}

async function saveParams(): Promise<void> {
  if (savingParams.value) return
  savingParams.value = true
  error.value = ''
  try {
    await putWarpSettings({
      api_version: paramsForm.value.api_version.trim(),
      user_agent: paramsForm.value.user_agent.trim(),
      cf_client_version: paramsForm.value.cf_client_version.trim(),
    })
    toast.show('注册参数已保存', 'success')
    await loadSettings()
  } catch (err) {
    error.value = errorMessage(err)
  } finally {
    savingParams.value = false
  }
}


async function register(): Promise<void> {
  if (registering.value) return
  registering.value = true
  error.value = ''
  try {
    const input: { name: string; license_key?: string } = { name: form.value.name.trim() }
    if (form.value.license_key.trim() !== '') input.license_key = form.value.license_key.trim()
    const account = await registerWarpAccount(input)
    showForm.value = false
    form.value = { name: '', profile: '', license_key: '' }
    await refresh()
    if (account.license_error) {
      toast.show(`账户已注册（免费档）：License Key 被拒绝 —— ${account.license_error}`, 'danger')
    } else {
      toast.show('WARP 账户已注册', 'success')
    }
  } catch (err) {
    error.value = errorMessage(err)
  } finally {
    registering.value = false
  }
}

async function refresh(): Promise<void> {
  loading.value = true
  error.value = ''
  try {
    accounts.value = await listWarpAccounts()
  } catch (err) {
    error.value = errorMessage(err)
  } finally {
    loading.value = false
  }
}

async function submit(): Promise<void> {
  if (creating.value) return
  creating.value = true
  error.value = ''
  try {
    const input: Parameters<typeof createWarpAccount>[0] = { name: form.value.name.trim() }
    if (form.value.profile.trim() !== '') input.profile = form.value.profile
    if (form.value.license_key.trim() !== '') input.license_key = form.value.license_key.trim()
    await createWarpAccount(input)
    toast.show('WARP 账户已创建', 'success')
    showForm.value = false
    form.value = { name: '', profile: '', license_key: '' }
    await refresh()
  } catch (err) {
    error.value = errorMessage(err)
  } finally {
    creating.value = false
  }
}

async function toggleStatus(account: WarpAccount): Promise<void> {
  const next: WarpAccountStatus = account.status === 'active' ? 'paused' : 'active'
  try {
    await updateWarpAccount(account.id, { status: next })
    toast.show(next === 'paused' ? 'WARP 账户已暂停' : 'WARP 账户已恢复', 'success')
    await refresh()
  } catch (err) {
    toast.show(errorMessage(err), 'danger')
  }
}

async function remove(): Promise<void> {
  const target = confirmDelete.value
  if (target === null) return
  try {
    await deleteWarpAccount(target.id)
    toast.show('WARP 账户已删除', 'success')
    await refresh()
  } catch (err) {
    toast.show(errorMessage(err), 'danger')
  } finally {
    confirmDelete.value = null
  }
}

function statusInfo(status: WarpAccountStatus): { label: string; tone: 'success' | 'warning' | 'muted' } {
  switch (status) {
    case 'active':
      return { label: '可用', tone: 'success' }
    case 'paused':
      return { label: '已暂停', tone: 'warning' }
    default:
      return { label: '已注销', tone: 'muted' }
  }
}

onMounted(() => {
  void refresh()
  void loadSettings()
})
</script>

<template>
  <div class="sec-body">
    <div class="warp-head">
      <div>
        <h2 class="sec-title">
          WARP 账户
        </h2>
        <p class="sec-desc">
          Cloudflare WARP 隧道账户池：节点可将出口切换到这里的账户。一个账户只能绑定一个节点；粘贴 wgcf profile（wgcf-profile.conf 或 wgcf-identity.json）创建。
        </p>
      </div>
      <div class="warp-acts">
        <button
          type="button"
          class="btn secondary small"
          :disabled="loading"
          @click="refresh"
        >
          <RefreshCw
            :size="13"
            :class="{ spin: loading }"
          />
          <span>刷新</span>
        </button>
        <button
          type="button"
          class="btn small"
          @click="showForm = !showForm"
        >
          <Plus :size="13" />
          <span>新建账户</span>
        </button>
      </div>
    </div>

    <ErrorBanner
      v-if="error"
      :message="error"
      @dismiss="error = ''"
    />

    <form
      v-if="showForm"
      class="warp-form"
      @submit.prevent="submit"
    >
      <div class="field">
        <label for="warp-name">名称</label>
        <input
          id="warp-name"
          v-model="form.name"
          type="text"
          placeholder="例如 warp-exit-1"
          required
        >
      </div>
      <div class="field">
        <label for="warp-profile">wgcf profile（wgcf-profile.conf 或 wgcf-identity.json 内容）</label>
        <textarea
          id="warp-profile"
          v-model="form.profile"
          rows="6"
          class="mono"
          placeholder="[Interface]&#10;PrivateKey = …&#10;Address = 172.16.0.2/32&#10;…"
        />
        <p class="field-hint">
          通过 `wgcf register` 生成，或粘贴 wgcf-identity.json（含 client_id，推荐）。也可直接使用下方「在线注册」。
        </p>
      </div>
      <div class="field">
        <label for="warp-license">WARP+ License Key（可选）</label>
        <input
          id="warp-license"
          v-model="form.license_key"
          type="text"
          autocomplete="off"
          placeholder="购买或共享的 WARP+ 密钥"
        >
      </div>
      <div class="warp-form-acts">
        <button
          type="button"
          class="btn small"
          :disabled="registering || creating || form.name.trim() === ''"
          @click="register"
        >
          {{ registering ? '注册中…' : '在线注册（推荐）' }}
        </button>
        <button
          type="submit"
          class="btn secondary small"
          :disabled="creating || registering || form.name.trim() === '' || form.profile.trim() === ''"
        >
          {{ creating ? '创建中…' : '从 profile 导入' }}
        </button>
        <button
          type="button"
          class="btn secondary small"
          @click="showForm = false"
        >
          取消
        </button>
      </div>
      <p class="field-hint">
        点击「在线注册」即视为接受
        <a
          :href="warpSettings?.tos_url ?? 'https://www.cloudflare.com/application/terms/'"
          target="_blank"
          rel="noreferrer"
        >Cloudflare WARP 服务条款</a>。
      </p>
    </form>

    <div
      v-if="loading && accounts.length === 0"
      class="warp-empty"
    >
      加载中…
    </div>
    <div
      v-else-if="accounts.length === 0"
      class="warp-empty"
    >
      暂无 WARP 账户。点击「新建账户」粘贴 wgcf profile 创建。
    </div>
    <table
      v-else
      class="warp-table"
    >
      <thead>
        <tr>
          <th>名称</th>
          <th>状态</th>
          <th>隧道参数</th>
          <th>绑定节点</th>
          <th>更新时间</th>
          <th />
        </tr>
      </thead>
      <tbody>
        <tr
          v-for="account in accounts"
          :key="account.id"
        >
          <td>
            <span class="mono">{{ account.name }}</span>
            <span
              v-if="account.has_license"
              class="chip"
              title="已绑定 WARP+ License Key"
            >WARP+</span>
          </td>
          <td>
            <StatusBadge
              variant="tag"
              v-bind="statusInfo(account.status)"
            />
          </td>
          <td>
            <span class="mono text-secondary">{{ account.endpoint }}:{{ account.endpoint_port }}</span>
            <span
              class="mono text-secondary address"
              :title="`${account.address_v4} ${account.address_v6}`"
            >{{ account.address_v4 || account.address_v6 || '—' }}</span>
            <span
              class="mono text-secondary"
              :title="`reserved: ${account.reserved || '（未设置）'}`"
            >reserved: {{ account.reserved || '未设置' }}</span>
          </td>
          <td>
            <CopyText
              v-if="account.bound_node_id"
              class="mono"
              :text="String(account.bound_node_id)"
              :display="`节点 #${account.bound_node_id}`"
            />
            <span
              v-else
              class="text-faint"
            >空闲</span>
          </td>
          <td class="text-secondary">
            {{ formatDateTime(account.updated_at) }}
          </td>
          <td class="warp-row-acts">
            <button
              type="button"
              class="btn secondary small"
              :disabled="account.status === 'revoked'"
              @click="toggleStatus(account)"
            >
              {{ account.status === 'active' ? '暂停' : '恢复' }}
            </button>
            <button
              type="button"
              class="btn secondary small danger"
              :disabled="account.bound_node_id !== null"
              :title="account.bound_node_id !== null ? '请先在对应节点解绑该 WARP 账户后再删除' : ''"
              @click="confirmDelete = account"
            >
              删除
            </button>
          </td>
        </tr>
      </tbody>
    </table>

    <ConfirmDialog
      :open="confirmDelete !== null"
      :title="`删除 WARP 账户 ${confirmDelete?.name ?? ''}`"
      :message="'确认删除该 WARP 账户？已绑定节点的账户需先在节点上解绑。'"
      confirm-text="删除"
      danger
      @confirm="remove"
      @close="confirmDelete = null"
    />

    <div class="warp-advanced">
      <button
        type="button"
        class="advanced-toggle"
        @click="showAdvanced = !showAdvanced"
      >
        {{ showAdvanced ? '▾' : '▸' }} 注册参数（高级）
        <span
          v-if="warpSettings?.customised"
          class="chip"
        >已覆盖</span>
      </button>
      <div
        v-if="showAdvanced"
        class="advanced-body"
      >
        <p class="field-hint">
          Cloudflare 会随 App 版本轮换注册请求常量。默认跟随 wgcf v2.3.0（2026-09）；注册持续失败时可在
          <a
            :href="warpSettings?.api_url ?? 'https://api.cloudflareclient.com'"
            target="_blank"
            rel="noreferrer"
          >API</a>
          文档或 wgcf 发版说明中找到新值填入。三项全部留空 = 恢复默认。
        </p>
        <div class="row-3">
          <div class="field">
            <label for="warp-api-version">API 版本（路径段）</label>
            <input
              id="warp-api-version"
              v-model="paramsForm.api_version"
              type="text"
              class="mono"
              :placeholder="warpSettings?.defaults.api_version ?? 'v0a5641'"
            >
          </div>
          <div class="field">
            <label for="warp-user-agent">User-Agent</label>
            <input
              id="warp-user-agent"
              v-model="paramsForm.user_agent"
              type="text"
              :placeholder="warpSettings?.defaults.user_agent ?? ''"
            >
          </div>
          <div class="field">
            <label for="warp-cf-version">CF-Client-Version</label>
            <input
              id="warp-cf-version"
              v-model="paramsForm.cf_client_version"
              type="text"
              class="mono"
              :placeholder="warpSettings?.defaults.cf_client_version ?? ''"
            >
          </div>
        </div>
        <div class="warp-form-acts">
          <button
            type="button"
            class="btn small"
            :disabled="savingParams"
            @click="saveParams"
          >
            {{ savingParams ? '保存中…' : '保存参数' }}
          </button>
        </div>
        <p
          v-if="warpSettings?.rate_limit_note"
          class="field-hint"
        >
          {{ warpSettings.rate_limit_note }}
        </p>
      </div>
    </div>
  </div>
</template>

<style scoped>
.warp-head {
  display: flex;
  align-items: flex-start;
  justify-content: space-between;
  gap: var(--spacing-md);
}

.warp-acts {
  display: flex;
  gap: var(--spacing-sm);
}

.warp-form {
  display: flex;
  flex-direction: column;
  gap: var(--spacing-md);
  margin-top: var(--spacing-md);
  padding: var(--spacing-md);
  border: 1px solid var(--color-border);
  border-radius: var(--radius-md);
  background: var(--color-surface);
}

.warp-form-acts {
  display: flex;
  gap: var(--spacing-sm);
}

.warp-empty {
  margin-top: var(--spacing-md);
  padding: var(--spacing-lg);
  border: 1px dashed var(--color-border);
  border-radius: var(--radius-md);
  color: var(--color-text-secondary);
  text-align: center;
  font-size: 12px;
}

.warp-table {
  width: 100%;
  margin-top: var(--spacing-md);
  border-collapse: collapse;
  font-size: 12px;
}

.warp-table th {
  padding: 8px 10px;
  text-align: left;
  color: var(--color-text-secondary);
  font-weight: 600;
  border-bottom: 1px solid var(--color-border);
}

.warp-table td {
  padding: 8px 10px;
  border-bottom: 1px solid var(--color-border);
  vertical-align: top;
}

.warp-table .address {
  display: block;
}

.warp-table .chip {
  margin-left: 6px;
  padding: 1px 6px;
  border-radius: 999px;
  background: var(--color-brand-soft, rgba(120, 120, 220, 0.15));
  font-size: 10.5px;
  font-weight: 600;
}

.warp-row-acts {
  display: flex;
  gap: 6px;
}

.warp-row-acts .danger {
  color: var(--color-danger, #c0392b);
}
</style>

<style scoped>
.warp-advanced {
  margin-top: var(--spacing-lg);
  padding-top: var(--spacing-md);
  border-top: 1px solid var(--color-border);
}

.advanced-toggle {
  display: inline-flex;
  align-items: center;
  gap: 6px;
  padding: 0;
  border: none;
  background: none;
  color: var(--color-text-secondary);
  font-size: 12px;
  font-weight: 600;
  cursor: pointer;
}

.advanced-toggle .chip {
  padding: 1px 6px;
  border-radius: 999px;
  background: var(--color-warning-soft, rgba(240, 180, 60, 0.18));
  font-size: 10.5px;
}

.advanced-body {
  display: flex;
  flex-direction: column;
  gap: var(--spacing-sm);
  margin-top: var(--spacing-sm);
}

.row-3 {
  display: grid;
  grid-template-columns: repeat(3, minmax(0, 1fr));
  gap: var(--spacing-sm);
}

@media (max-width: 720px) {
  .row-3 {
    grid-template-columns: minmax(0, 1fr);
  }
}
</style>
