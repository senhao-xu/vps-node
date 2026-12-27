<script setup lang="ts">
import { computed, onMounted, onUnmounted, ref } from 'vue'
import { Activity, Plus, RefreshCw } from 'lucide-vue-next'
import {
  createWarpAccount,
  deleteWarpAccount,
  getWarpSettings,
  listWarpAccounts,
  probeWarpAccount,
  putWarpSettings,
  registerWarpAccount,
  updateWarpAccount,
  type WarpSettings,
} from '@/api/warp'
import { fetchAllPages } from '@/api/pagination'
import { listServers } from '@/api/servers'
import { errorMessage } from '@/api/http'
import type { Server, WarpAccount, WarpAccountStatus } from '@/api/types'
import ConfirmDialog from '@/components/ConfirmDialog.vue'
import ErrorBanner from '@/components/ErrorBanner.vue'
import StatusBadge from '@/components/StatusBadge.vue'
import AppSelect from '@/components/ui/AppSelect.vue'
import { useToastStore } from '@/stores/toast'
import { formatDateTime } from '@/utils/format'
import { serverStatusInfo } from '@/utils/labels'

const PROBE_POLL_INTERVAL_MS = 3000
const PROBE_POLL_TIMEOUT_MS = 90000

const toast = useToastStore()

const accounts = ref<WarpAccount[]>([])
const loading = ref(false)
const creating = ref(false)
const showForm = ref(false)
const error = ref('')

const servers = ref<Server[]>([])
const probeServerId = ref<number>(0)
const probingIds = ref<Set<number>>(new Set())
/** 绑定请求进行中的账户 id：防止重复提交（同一账户并发 PUT 会互相覆盖）。 */
const bindingIds = ref<Set<number>>(new Set())
const startingProbeIds = new Map<number, { prevCheckedAt: string | null; inFlight: boolean }>()
let pollTimer: ReturnType<typeof setTimeout> | null = null
let pollDeadline = 0
let listSeq = 0
let unmounted = false

const onlineServers = computed(() => servers.value.filter((s) => s.status === 'active'))

/** 探测节点下拉选项：自动选择 + 全部在线服务器。 */
const probeServerOptions = computed(() => [
  { value: 0, label: '自动选择' },
  ...onlineServers.value.map((srv) => ({ value: srv.id, label: srv.name })),
])

/** 绑定服务器下拉选项：占位项 + 全部服务器（带在线状态圆点，离线/禁用在文案中标注）。 */
const serverOptions = computed(() => [
  { value: 0, label: '请选择服务器', disabled: true },
  ...servers.value.map((srv) => {
    const info = serverStatusInfo(srv.status)
    return {
      value: srv.id,
      label: srv.status === 'active' ? srv.name : `${srv.name}（${info.label}）`,
      dot: info.tone,
    }
  }),
])

/** 空闲账户的绑定下拉：占位项 + 全部服务器；已被其他账户占用的机器置灰（后端会返回 409）。 */
const bindServerOptions = computed<
  Array<{ value: number; label: string; dot?: string; disabled?: boolean }>
>(() => {
  const occupied = new Set<number>()
  for (const account of accounts.value) {
    if (account.server_id !== null) occupied.add(account.server_id)
  }
  return [
    { value: 0, label: '绑定到服务器…', disabled: true },
    ...servers.value.map((srv) => {
      const info = serverStatusInfo(srv.status)
      const taken = occupied.has(srv.id)
      let label = srv.name
      if (taken) label += '（已绑定其他账户）'
      else if (srv.status !== 'active') label += `（${info.label}）`
      return { value: srv.id, label, dot: info.tone, disabled: taken }
    }),
  ]
})

const form = ref({
  server_id: 0 as number,
  name: '',
  profile: '',
  license_key: '',
})
const registering = ref(false)
const confirmDelete = ref<WarpAccount | null>(null)
const deleting = ref(false)

const warpSettings = ref<WarpSettings | null>(null)
const showAdvanced = ref(false)
const savingParams = ref(false)
const paramsForm = ref({ api_version: '', user_agent: '', cf_client_version: '' })

async function loadSettings(): Promise<void> {
  try {
    const settings = await getWarpSettings()
    if (unmounted) return
    warpSettings.value = settings
    paramsForm.value = {
      api_version: settings.customised ? settings.params.api_version : '',
      user_agent: settings.customised ? settings.params.user_agent : '',
      cf_client_version: settings.customised ? settings.params.cf_client_version : '',
    }
  } catch {
    if (!unmounted) warpSettings.value = null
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
    if (unmounted) return
    toast.show('注册参数已保存', 'success')
    await loadSettings()
  } catch (err) {
    if (!unmounted) error.value = errorMessage(err)
  } finally {
    if (!unmounted) savingParams.value = false
  }
}


async function register(): Promise<void> {
  if (registering.value) return
  registering.value = true
  error.value = ''
  try {
    if (form.value.server_id < 1) {
      error.value = '请选择绑定的服务器：一台服务器至多一个 WARP 隧道'
      registering.value = false
      return
    }
    const input: { name: string; license_key?: string; server_id: number } = {
      name: form.value.name.trim(),
      server_id: form.value.server_id,
    }
    if (form.value.license_key.trim() !== '') input.license_key = form.value.license_key.trim()
    const account = await registerWarpAccount(input)
    if (unmounted) return
    showForm.value = false
    form.value = { server_id: 0, name: '', profile: '', license_key: '' }
    await refresh()
    if (unmounted) return
    if (account.license_error) {
      toast.show(`账户已注册（免费档）：License Key 被拒绝 —— ${account.license_error}`, 'danger')
    } else {
      toast.show('WARP 账户已注册', 'success')
    }
  } catch (err) {
    if (!unmounted) error.value = errorMessage(err)
  } finally {
    if (!unmounted) registering.value = false
  }
}

async function loadServers(): Promise<void> {
  try {
    const result = await fetchAllPages((page) => listServers({ page, pageSize: 100 }))
    if (!unmounted) servers.value = result.items
  } catch {
    if (!unmounted) servers.value = []
  }
}

function clearPollTimer(): void {
  if (pollTimer !== null) {
    clearTimeout(pollTimer)
    pollTimer = null
  }
}

function scheduleProbePoll(): void {
  clearPollTimer()
  if (unmounted) return
  const hasActive = accounts.value.some((a) => a.probe_run !== null) || startingProbeIds.size > 0
  if (!hasActive) {
    probingIds.value = new Set()
    return
  }
  if (Date.now() > pollDeadline) {
    const inFlightOnly = new Set<number>()
    for (const [id, state] of startingProbeIds) {
      if (state.inFlight) inFlightOnly.add(id)
      else startingProbeIds.delete(id)
    }
    probingIds.value = inFlightOnly
    return
  }
  pollTimer = setTimeout(() => {
    void pollProbes()
  }, PROBE_POLL_INTERVAL_MS)
}

function reconcilePolledAccounts(prevById: Map<number, WarpAccount>, next: WarpAccount[], notifyFinished: boolean): void {
  const stillProbing = new Set(probingIds.value)
  for (const acc of next) {
    const starting = startingProbeIds.get(acc.id)
    if (starting) {
      if (acc.probe_run !== null) {
        startingProbeIds.delete(acc.id)
        stillProbing.add(acc.id)
        continue
      }
      const checkedAt = acc.probe?.checked_at ?? null
      const completedNewProbe = !starting.inFlight && checkedAt !== starting.prevCheckedAt
      if (!completedNewProbe) {
        stillProbing.add(acc.id)
        continue
      }
      startingProbeIds.delete(acc.id)
      stillProbing.delete(acc.id)
      if (notifyFinished) toastProbeOutcome(acc)
      continue
    }
    const prev = prevById.get(acc.id)
    const finished = (prev?.probe_run !== null || stillProbing.has(acc.id)) && acc.probe_run === null
    if (finished) {
      stillProbing.delete(acc.id)
      if (notifyFinished) toastProbeOutcome(acc)
    }
  }
  probingIds.value = stillProbing
}

function toastProbeOutcome(acc: WarpAccount): void {
  if (acc.probe?.status === 'ok') {
    const modeLabel = acc.probe.warp_mode === 'plus' ? 'WARP+' : 'WARP'
    const place = [acc.probe.loc, acc.probe.colo].filter(Boolean).join('/')
    toast.show(
      `${acc.name} 可用（${modeLabel} · ${acc.probe.exit_ip}${place ? ` · ${place}` : ''} · ${acc.probe.rtt_ms} ms）`,
      'success',
    )
  } else if (acc.probe?.status === 'fail') {
    toast.show(`${acc.name} 不可用：${acc.probe.error || '探测失败'}`, 'danger')
  }
}

async function pollProbes(): Promise<void> {
  if (unmounted) return
  const seq = ++listSeq
  try {
    const prevById = new Map(accounts.value.map((a) => [a.id, a]))
    const next = await listWarpAccounts()
    if (unmounted || seq !== listSeq) return
    accounts.value = next
    reconcilePolledAccounts(prevById, next, true)
  } catch {
    if (unmounted) return
    // Keep polling until deadline on transient network errors.
  }
  scheduleProbePoll()
}

async function probeAccount(account: WarpAccount): Promise<void> {
  if (probingIds.value.has(account.id) || account.probe_run !== null) return
  const prevCheckedAt = account.probe?.checked_at ?? null
  startingProbeIds.set(account.id, { prevCheckedAt, inFlight: true })
  const nextSet = new Set(probingIds.value)
  nextSet.add(account.id)
  probingIds.value = nextSet
  pollDeadline = Date.now() + PROBE_POLL_TIMEOUT_MS
  error.value = ''
  try {
    const chosenServer = probeServerId.value > 0 ? probeServerId.value : undefined
    await probeWarpAccount(account.id, chosenServer)
    if (unmounted) return
    const state = startingProbeIds.get(account.id)
    if (state) state.inFlight = false
    pollDeadline = Date.now() + PROBE_POLL_TIMEOUT_MS
    await pollProbes()
  } catch (err) {
    startingProbeIds.delete(account.id)
    if (unmounted) return
    const cleaned = new Set(probingIds.value)
    cleaned.delete(account.id)
    probingIds.value = cleaned
    toast.show(errorMessage(err), 'danger')
  }
}

async function refresh(silent = false): Promise<void> {
  if (unmounted) return
  const seq = ++listSeq
  if (!silent) loading.value = true
  error.value = ''
  try {
    const prevById = new Map(accounts.value.map((a) => [a.id, a]))
    const next = await listWarpAccounts()
    if (unmounted || seq !== listSeq) return
    accounts.value = next
    reconcilePolledAccounts(prevById, next, false)
    if (accounts.value.some((a) => a.probe_run !== null) || startingProbeIds.size > 0) {
      if (pollDeadline < Date.now()) pollDeadline = Date.now() + PROBE_POLL_TIMEOUT_MS
      scheduleProbePoll()
    }
  } catch (err) {
    if (!unmounted && seq === listSeq) error.value = errorMessage(err)
  } finally {
    if (!silent && !unmounted && seq === listSeq) loading.value = false
  }
}

function serverName(id: number): string {
  return servers.value.find((s) => s.id === id)?.name ?? `服务器 #${id}`
}

async function releaseAccount(account: WarpAccount): Promise<void> {
  if (bindingIds.value.has(account.id)) return
  const pending = new Set(bindingIds.value)
  pending.add(account.id)
  bindingIds.value = pending
  error.value = ''
  try {
    await updateWarpAccount(account.id, { server_id: null })
    if (unmounted) return
    toast.show('已释放回账户池', 'success')
    await refresh(true)
  } catch (err) {
    if (!unmounted) error.value = errorMessage(err)
  } finally {
    if (!unmounted) {
      const settled = new Set(bindingIds.value)
      settled.delete(account.id)
      bindingIds.value = settled
    }
  }
}

/**
 * 把空闲账户绑定到机器（PUT server_id 的三态之一）。下拉只作触发器使用：
 * modelValue 恒为占位项，选中即提交，失败后无需复位即可重试。
 */
async function bindAccount(account: WarpAccount, serverId: number): Promise<void> {
  if (serverId < 1 || bindingIds.value.has(account.id)) return
  const pending = new Set(bindingIds.value)
  pending.add(account.id)
  bindingIds.value = pending
  error.value = ''
  try {
    await updateWarpAccount(account.id, { server_id: serverId })
    if (unmounted) return
    toast.show(`已绑定到 ${serverName(serverId)}`, 'success')
    await refresh(true)
  } catch (err) {
    if (!unmounted) error.value = errorMessage(err)
  } finally {
    if (!unmounted) {
      const settled = new Set(bindingIds.value)
      settled.delete(account.id)
      bindingIds.value = settled
    }
  }
}

async function submit(): Promise<void> {
  if (creating.value) return
  creating.value = true
  error.value = ''
  try {
    if (form.value.server_id < 1) {
      error.value = '请选择绑定的服务器：一台服务器至多一个 WARP 隧道'
      creating.value = false
      return
    }
    const input: Parameters<typeof createWarpAccount>[0] = {
      name: form.value.name.trim(),
      server_id: form.value.server_id,
    }
    if (form.value.profile.trim() !== '') input.profile = form.value.profile
    if (form.value.license_key.trim() !== '') input.license_key = form.value.license_key.trim()
    await createWarpAccount(input)
    if (unmounted) return
    toast.show('WARP 账户已创建', 'success')
    showForm.value = false
    form.value = { server_id: 0, name: '', profile: '', license_key: '' }
    await refresh()
  } catch (err) {
    if (!unmounted) error.value = errorMessage(err)
  } finally {
    if (!unmounted) creating.value = false
  }
}

async function toggleStatus(account: WarpAccount): Promise<void> {
  const next: WarpAccountStatus = account.status === 'active' ? 'paused' : 'active'
  try {
    await updateWarpAccount(account.id, { status: next })
    if (unmounted) return
    toast.show(next === 'paused' ? 'WARP 账户已暂停' : 'WARP 账户已恢复', 'success')
    await refresh()
  } catch (err) {
    if (!unmounted) toast.show(errorMessage(err), 'danger')
  }
}

async function remove(): Promise<void> {
  if (deleting.value) return
  const target = confirmDelete.value
  if (target === null) return
  deleting.value = true
  try {
    await deleteWarpAccount(target.id)
    if (unmounted) return
    toast.show('WARP 账户已删除', 'success')
    await refresh()
  } catch (err) {
    if (!unmounted) toast.show(errorMessage(err), 'danger')
  } finally {
    if (!unmounted) {
      deleting.value = false
      confirmDelete.value = null
    }
  }
}

/** 删除是级联的：绑定中的账户一并删掉，那台机器的隧道随之消失。 */
function deleteMessage(account: WarpAccount | null): string {
  if (account?.server_id) {
    return `确认删除该 WARP 账户？它当前绑定在 ${serverName(account.server_id)} 上，删除后该机器的 WARP 隧道会被移除，走 WARP 出口的分流规则将直接拒绝（不会回落直连）。`
  }
  return '确认删除该 WARP 账户？'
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

function probeModeLabel(mode: string): string {
  if (mode === 'plus') return 'WARP+'
  if (mode === 'on') return 'WARP'
  if (mode === 'off') return '直连'
  return ''
}

onMounted(() => {
  void refresh()
  void loadSettings()
  void loadServers()
})

onUnmounted(() => {
  unmounted = true
  clearPollTimer()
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
          Cloudflare WARP 隧道账户池，按服务器绑定（一机一账户一隧道，创建即指定机器）。分流规则的 WARP 出口解析到流量所在服务器绑定的账户。粘贴 wgcf profile（wgcf-profile.conf 或 wgcf-identity.json）创建。释放后的空闲账户可在列表里直接选机器重新绑定。
        </p>
      </div>
      <div class="warp-acts">
        <AppSelect
          v-if="onlineServers.length > 0"
          v-model="probeServerId"
          class="probe-server-select"
          :options="probeServerOptions"
          aria-label="探测服务器"
          title="选择执行 WARP 连通性检测的服务器（默认自动选择绑定服务器或在线服务器）"
        />
        <button
          type="button"
          class="btn secondary small"
          :disabled="loading"
          @click="refresh()"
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
        <label>绑定服务器（一台服务器至多一个 WARP 隧道）</label>
        <AppSelect
          v-model="form.server_id"
          :options="serverOptions"
          label="绑定服务器"
          :class="{ 'is-placeholder': form.server_id === 0 }"
        />
      </div>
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
    <div
      v-else
      class="warp-table-scroll"
      role="region"
      tabindex="0"
      aria-label="WARP 账户列表"
    >
      <table class="warp-table">
        <thead>
          <tr>
            <th>名称</th>
            <th>状态</th>
            <th>可用性检测</th>
            <th>隧道参数</th>
            <th>绑定服务器</th>
            <th>更新时间</th>
            <th />
          </tr>
        </thead>
        <tbody>
          <tr
            v-for="account in accounts"
            :key="account.id"
          >
            <td class="name-cell">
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
            <td class="probe-cell">
              <template v-if="probingIds.has(account.id) || account.probe_run !== null">
                <StatusBadge
                  variant="tag"
                  label="检测中…"
                  tone="warning"
                />
              </template>
              <template v-else-if="account.probe">
                <div class="probe-head">
                  <StatusBadge
                    variant="tag"
                    :label="account.probe.status === 'ok' ? '可用' : '不可用'"
                    :tone="account.probe.status === 'ok' ? 'success' : 'danger'"
                  />
                  <span
                    v-if="probeModeLabel(account.probe.warp_mode)"
                    class="chip"
                  >{{ probeModeLabel(account.probe.warp_mode) }}</span>
                  <span
                    v-if="account.probe.status === 'ok' && account.probe.rtt_ms > 0"
                    class="mono text-secondary"
                  >{{ account.probe.rtt_ms }} ms</span>
                </div>
                <div
                  v-if="account.probe.status === 'ok'"
                  class="probe-meta mono text-secondary"
                >
                  <span>{{ account.probe.exit_ip }}</span>
                  <span v-if="account.probe.loc || account.probe.colo">
                    · {{ [account.probe.loc, account.probe.colo].filter(Boolean).join('/') }}
                  </span>
                </div>
                <div
                  v-else
                  class="probe-err"
                  :title="account.probe.error"
                >
                  {{ account.probe.error || '连接失败' }}
                </div>
                <div class="probe-time text-faint">
                  {{ account.probe.server_name ? `${account.probe.server_name} · ` : '' }}{{ formatDateTime(account.probe.checked_at) }}
                </div>
              </template>
              <span
                v-else
                class="text-faint"
              >未检测</span>
            </td>
            <td class="tunnel-cell">
              <span
                class="mono text-secondary"
                :title="`${account.endpoint}:${account.endpoint_port}`"
              >{{ account.endpoint }}:{{ account.endpoint_port }}</span>
              <span
                class="mono text-secondary"
                :title="`${account.address_v4} ${account.address_v6}`"
              >{{ account.address_v4 || account.address_v6 || '—' }}</span>
              <span
                class="mono text-secondary"
                :title="`reserved: ${account.reserved || '（未设置）'}`"
              >reserved: {{ account.reserved || '未设置' }}</span>
            </td>
            <td>
              <div
                v-if="account.server_id"
                class="server-bind"
              >
                <span
                  class="mono"
                  :title="serverName(account.server_id)"
                >{{ serverName(account.server_id) }}</span>
                <button
                  type="button"
                  class="btn secondary tiny"
                  :disabled="bindingIds.has(account.id)"
                  title="释放回账户池（该服务器将不再有 WARP 隧道）"
                  @click="releaseAccount(account)"
                >
                  释放
                </button>
              </div>
              <div
                v-else-if="servers.length > 0"
                class="bind-select"
              >
                <AppSelect
                  :model-value="0"
                  class="is-placeholder"
                  :options="bindServerOptions"
                  :disabled="bindingIds.has(account.id)"
                  :label="`为 ${account.name} 选择要绑定的服务器`"
                  @update:model-value="(value) => bindAccount(account, value)"
                />
              </div>
              <span
                v-else
                class="text-faint"
              >空闲</span>
            </td>
            <td class="time-cell text-secondary">
              {{ formatDateTime(account.updated_at) }}
            </td>
            <td class="warp-row-acts">
              <div class="row-acts">
                <button
                  type="button"
                  class="btn secondary small"
                  :disabled="probingIds.has(account.id) || account.probe_run !== null || onlineServers.length === 0"
                  :title="onlineServers.length === 0 ? '暂无在线服务器可执行探测' : '通过 Agent 走 WARP 隧道探测 Cloudflare trace'"
                  @click="probeAccount(account)"
                >
                  <Activity :size="12" />
                  <span>{{ probingIds.has(account.id) || account.probe_run !== null ? '检测中' : '检测' }}</span>
                </button>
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
                  @click="confirmDelete = account"
                >
                  删除
                </button>
              </div>
            </td>
          </tr>
        </tbody>
      </table>
    </div>

    <ConfirmDialog
      :open="confirmDelete !== null"
      :title="`删除 WARP 账户 ${confirmDelete?.name ?? ''}`"
      :message="deleteMessage(confirmDelete)"
      confirm-text="删除"
      :loading="deleting"
      danger
      @confirm="remove"
      @cancel="confirmDelete = null"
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

/* AppSelect 的触发按钮位于双根节点片段下，父组件 scope id 不会落到它上面，
   普通 scoped 选择器匹配不到，必须用 :deep()。 */
.warp-form :deep(.is-placeholder .value) {
  color: var(--color-text-faint);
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

/* 无边框的横向溢出保护：正常宽度下表格自适应卡片宽度，不出现滚动条；
   极窄视口才兜底横向滚动，避免行高亮和最后一列按钮溢出卡片。 */
.warp-table-scroll {
  overflow-x: auto;
}

.warp-table {
  width: 100%;
  border-collapse: collapse;
  font-size: 12px;
}

.warp-table th {
  padding: 9px 12px;
  text-align: left;
  color: var(--color-text-secondary);
  font-weight: 600;
  border-bottom: 1px solid var(--color-border);
  white-space: nowrap;
}

.warp-table td {
  padding: 10px 12px;
  border-bottom: 1px solid var(--color-border);
  vertical-align: middle;
}

.warp-table tbody tr:last-child td {
  border-bottom: none;
}

.warp-table tbody tr:hover {
  background: var(--color-surface-muted);
}

.warp-table .name-cell {
  white-space: nowrap;
}

.warp-table .time-cell {
  white-space: nowrap;
  font-variant-numeric: tabular-nums;
}

.warp-table .tunnel-cell span {
  display: block;
  width: fit-content;
  max-width: 200px;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.warp-table .tunnel-cell span + span {
  margin-top: 4px;
}

.warp-table .chip {
  margin-left: 6px;
  padding: 1px 6px;
  border-radius: 999px;
  background: var(--color-brand-soft, rgba(120, 120, 220, 0.15));
  font-size: 10.5px;
  font-weight: 600;
}

.server-bind {
  display: flex;
  align-items: center;
  gap: 8px;
  min-width: 0;
}

.server-bind .mono {
  max-width: 140px;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

/* 行内绑定下拉：触发按钮不带父组件 scope id，普通 scoped 选择器匹配不到，
   所以由父级包裹容器用 :deep() 限定尺寸，与同列的「释放」按钮同高。 */
.bind-select {
  width: 152px;
}

.bind-select :deep(.app-select) {
  min-height: 28px;
  padding: 3px 9px;
  border-color: var(--color-border-strong);
  border-radius: var(--radius-sm);
  font-size: 12px;
}

/* 下拉只作触发器，modelValue 恒为占位项：文案按占位态（灰）渲染，别让它看着像已选值。 */
.bind-select :deep(.is-placeholder .value) {
  color: var(--color-text-faint);
}

.warp-row-acts {
  white-space: nowrap;
}

.row-acts {
  display: flex;
  align-items: center;
  gap: 6px;
}

.warp-row-acts .danger {
  color: var(--color-danger, #c0392b);
}

/* 工具栏里的探测节点下拉：覆盖 AppSelect 默认尺寸，与相邻 small 按钮同高。
   触发按钮不带父组件 scope id，所以用 :deep()（class 由 AppSelect 的 $attrs 转发）。 */
.warp-acts :deep(.probe-server-select) {
  flex: none;
  width: 176px;
  min-height: 28px;
  padding: 3px 9px;
  border-color: var(--color-border-strong);
  border-radius: var(--radius-sm);
  font-size: 12px;
}

.probe-head {
  display: flex;
  align-items: center;
  gap: 6px;
  flex-wrap: wrap;
}

.probe-meta {
  margin-top: 2px;
  font-size: 11px;
}

.probe-err {
  margin-top: 2px;
  max-width: 220px;
  color: var(--color-danger, #c0392b);
  font-size: 11px;
  white-space: nowrap;
  overflow: hidden;
  text-overflow: ellipsis;
}

.probe-time {
  margin-top: 2px;
  font-size: 10.5px;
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
