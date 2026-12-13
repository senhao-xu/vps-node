<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { createNode, getNode, listNodes, updateNode } from '@/api/nodes'
import { listWarpAccounts, registerWarpAccount } from '@/api/warp'
import { errorMessage } from '@/api/http'
import { useToastStore } from '@/stores/toast'
import { getCustomNodeEntries, listCustomNodes } from '@/api/customNodes'
import { fetchAllPages } from '@/api/pagination'
import { listServers } from '@/api/servers'
import type {
  CustomNode,
  CustomNodeEntries,
  Hysteria2BandwidthInput,
  Hysteria2ObfsInput,
  NodeBrief,
  WarpAccount,
  EgressPolicy,
  NodeSettings,
  NodeSettingsInput,
  Protocol,
  RealitySettingsInput,
  Server,
  ServerRef,
  SnellMode,
  TLSSettingsInput,
} from '@/api/types'
import ErrorBanner from '@/components/ErrorBanner.vue'
import ModalDialog from '@/components/ModalDialog.vue'
import LoadingSpinner from '@/components/ui/LoadingSpinner.vue'
import AnytlsSection from '@/components/node-form/AnytlsSection.vue'
import Hysteria2Section from '@/components/node-form/Hysteria2Section.vue'
import HttpSection from '@/components/node-form/HttpSection.vue'
import NodeBasicFields from '@/components/node-form/NodeBasicFields.vue'
import NodeChainExitFields from '@/components/node-form/NodeChainExitFields.vue'
import RealitySection from '@/components/node-form/RealitySection.vue'
import ShadowsocksSection from '@/components/node-form/ShadowsocksSection.vue'
import SnellSection from '@/components/node-form/SnellSection.vue'
import SocksSection from '@/components/node-form/SocksSection.vue'
import {
  normaliseOptionalNonNegativeInt,
  normaliseServerPort,
  validateNodeForm,
} from '@/components/node-form/validation'
import type { ChainMode, ChainPayload } from '@/components/node-form/types'
import { SHADOWSOCKS_METHODS, protocolLabel } from '@/utils/labels'

/**
 * Node create/edit dialog (public contract: `open` / `serverId` / `node`
 * props, `close` / `saved` emits — keep byte-compatible; NodesPage and
 * ServerDetailPage consume it).
 *
 * The form state, settings payload builder and loaders deliberately stay in
 * this file: protocol sections and the basic/chain field groups in
 * `components/node-form/` are pure UI bound via v-model. The regression
 * sandbox (tests/regressions.test.mjs) executes this script body directly
 * with imports stripped: any import an evaluated code path touches must be
 * supplied per test through the harness env — API calls as stubs, and the
 * validation helpers as the real module via
 * `loadModule('components/node-form/validation')`. `.vue` components only
 * appear in the template, which the sandbox never evaluates.
 */

const props = withDefaults(
  defineProps<{
    open: boolean
    serverId?: number
    node?: NodeBrief | null
  }>(),
  { node: null, serverId: undefined },
)

const emit = defineEmits<{
  (e: 'close'): void
  (e: 'saved'): void
}>()

const name = ref('')
const address = ref('')
const ipv6Enabled = ref(false)
const ipv6Address = ref('')
const port = ref<number | null>(null)
const protocol = ref<Protocol>('shadowsocks')
const status = ref<'active' | 'disabled'>('active')
const rate = ref<number | null>(1)
const tags = ref('')
const advancedOpen = ref(false)

const ssCipher = ref<string>(SHADOWSOCKS_METHODS[0])

const vlessPrivateKey = ref('')
const vlessPublicKey = ref('')
const vlessShortId = ref('')
const vlessServerName = ref('')
const vlessServerPort = ref<string | number | null>(443)
const vlessAllowInsecure = ref(false)

const hy2Up = ref<number | null>(null)
const hy2Down = ref<number | null>(null)
const hy2ObfsOpen = ref(false)
const hy2ObfsPassword = ref('')
const hy2HopInterval = ref('')
const hy2AllowInsecure = ref(false)

const anytlsPaddingScheme = ref('')
const anytlsAllowInsecure = ref(false)

const snellPSK = ref('')
const snellMode = ref<SnellMode>('default')

const tlsServerName = ref('')
const tlsCertificate = ref('')
const tlsPrivateKey = ref('')
const httpAllowInsecure = ref(false)

const submitting = ref(false)
const error = ref('')
const isEdit = ref(false)
const loadingDetail = ref(false)
const detailLoaded = ref(false)
const originalSettings = ref<NodeSettings | null>(null)

const servers = ref<Server[]>([])
const serverChoice = ref<number | null>(null)
const loadingServers = ref(false)

const selectedServer = computed<Server | null>(() => {
  const id = props.serverId ?? serverChoice.value
  if (id === null || id === undefined) return null
  return servers.value.find((server) => server.id === id) ?? null
})
const serverV4 = computed(() => (selectedServer.value ? selectedServer.value.ip || selectedServer.value.observed_ip : ''))

/**
 * The server owning the node being edited: seeded from the list row, then
 * refreshed by the detail response.
 */
const nodeServer = ref<ServerRef | null>(null)

// IPv6 prefill source: the picked (or preset) server while creating, the
// node's own server while editing.
const serverV6 = computed(() => {
  const source = isEdit.value ? nodeServer.value : selectedServer.value
  return source ? source.ipv6 || source.observed_ipv6 : ''
})

watch(serverV4, (v4) => {
  if (!isEdit.value && address.value.trim() === '') address.value = v4
})
// Enabling the IPv6 entry offers the server's v6 in both modes; a stored or
// typed address is never replaced because the field must still be empty.
watch([ipv6Enabled, serverV6], ([enabled, v6]) => {
  if (enabled && v6 && ipv6Address.value.trim() === '') ipv6Address.value = v6
})

const chainNodeId = ref<number | null>(null)
const chainCandidates = ref<NodeBrief[]>([])
const loadingChainCandidates = ref(false)

const chainMode = ref<ChainMode>('direct')
const chainCustomNodeId = ref<number | null>(null)
const chainCustomEntryKey = ref('')
const chainWarpAccountId = ref<number | null>(null)
const egressPolicy = ref<EgressPolicy>({ default_exit: 'direct', rules: [] })
const toast = useToastStore()
const warpAccounts = ref<WarpAccount[]>([])
const loadingWarpAccounts = ref(false)
let sessionSeq = 0
let detailSeq = 0
let entriesSeq = 0

async function loadWarpAccounts(): Promise<void> {
  const session = sessionSeq
  loadingWarpAccounts.value = true
  try {
    const items = await listWarpAccounts()
    if (session !== sessionSeq || !props.open) return
    warpAccounts.value = items
  } catch {
    if (session !== sessionSeq || !props.open) return
    warpAccounts.value = []
  } finally {
    if (session === sessionSeq) loadingWarpAccounts.value = false
  }
}

const registeringWarpAccount = ref(false)

async function onRegisterWarpAccount(): Promise<void> {
  if (registeringWarpAccount.value) return
  const session = sessionSeq
  registeringWarpAccount.value = true
  error.value = ''
  try {
    const account = await registerWarpAccount({ name: `warp-${formatStamp()}` })
    if (session !== sessionSeq || !props.open) return
    await loadWarpAccounts()
    if (session !== sessionSeq || !props.open) return
    chainMode.value = 'warp'
    chainWarpAccountId.value = account.id
    toast.show('WARP 账户已注册并选中', 'success')
  } catch (err) {
    if (session !== sessionSeq || !props.open) return
    error.value = errorMessage(err)
  } finally {
    if (session === sessionSeq) registeringWarpAccount.value = false
  }
}

function formatStamp(): string {
  const now = new Date()
  const pad = (n: number) => String(n).padStart(2, '0')
  return `${now.getFullYear()}${pad(now.getMonth() + 1)}${pad(now.getDate())}-${pad(now.getHours())}${pad(now.getMinutes())}${pad(now.getSeconds())}`
}

const customSources = ref<CustomNode[]>([])
const loadingCustomSources = ref(false)
const customSourcesLoaded = ref(false)

const customEntriesResult = ref<CustomNodeEntries | null>(null)
const loadingCustomEntries = ref(false)

// Picking 自定义线路 as the exit needs its source list; switching to WARP on
// a node without prior egress rules defaults to full-tunnel WARP so an admin
// binding an account doesn't accidentally keep an all-direct default.
watch(chainMode, (mode) => {
  if (mode === 'custom') void ensureCustomSources()
  if (mode === 'warp' && egressPolicy.value.rules.length === 0 && !originalSettings.value?.egress) {
    egressPolicy.value.default_exit = 'warp'
  }
})

const customSourceMissing = computed(
  () => customSourcesLoaded.value && !customSources.value.some((source) => source.id === chainCustomNodeId.value),
)

const storedEntryUnsupported = computed(() => {
  const entries = customEntriesResult.value?.entries ?? []
  const matched = entries.find((entry) => entry.key === chainCustomEntryKey.value)
  return matched !== undefined && !matched.chain_supported
})

watch(
  () => props.open,
  (open) => {
    sessionSeq += 1
    detailSeq += 1
    entriesSeq += 1
    loadingDetail.value = false
    loadingCustomEntries.value = false
    registeringWarpAccount.value = false
    if (!open) return
    error.value = ''
    isEdit.value = props.node !== null
    nodeServer.value = props.node?.server ?? null
    name.value = props.node?.name ?? ''
    address.value = props.node?.address ?? ''
    ipv6Enabled.value = props.node?.ipv6_enabled ?? false
    ipv6Address.value = props.node?.ipv6_address ?? ''
    port.value = props.node?.port ?? null
    protocol.value = props.node?.protocol ?? 'shadowsocks'
    status.value = props.node?.status === 'disabled' ? 'disabled' : 'active'
    rate.value = props.node?.rate ?? 1
    tags.value = props.node?.tags.join(', ') ?? ''
    advancedOpen.value = isEdit.value
    resetProtocolFields(isEdit.value ? null : 443)
    serverChoice.value = null
    chainNodeId.value = props.node?.chain_node_id ?? null
    chainCustomNodeId.value = props.node?.chain_custom_node_id ?? null
    chainCustomEntryKey.value = props.node?.chain_custom_entry_key ?? ''
    chainWarpAccountId.value = props.node?.chain_warp_account_id ?? null
    egressPolicy.value = {
      default_exit: chainWarpAccountId.value !== null ? 'warp' : 'direct',
      rules: [],
    }
    if (chainCustomNodeId.value !== null) chainMode.value = 'custom'
    else if (chainWarpAccountId.value !== null) chainMode.value = 'warp'
    else if (chainNodeId.value !== null) chainMode.value = 'managed'
    else chainMode.value = 'direct'
    customSources.value = []
    customSourcesLoaded.value = false
    customEntriesResult.value = null
    detailLoaded.value = false
    originalSettings.value = null
    void loadChainCandidates()
    void loadWarpAccounts()
    if (chainMode.value === 'custom') {
      void ensureCustomSources()
      if (chainCustomNodeId.value !== null) void loadCustomEntries(chainCustomNodeId.value)
    }
    if (isEdit.value && props.node) {
      void loadNodeDetail(props.node.id)
    } else if (!isEdit.value) {
      void loadServers()
    }
  },
)

/**
 * Reset every protocol-scoped field to its blank/default value. Shared by the
 * open watcher (stored edits keep blank secrets: `serverPort` null) and the
 * protocol switch (defaults apply again: `serverPort` 443).
 */
function resetProtocolFields(serverPort: string | number | null) {
  ssCipher.value = SHADOWSOCKS_METHODS[0]
  vlessPrivateKey.value = ''
  vlessPublicKey.value = ''
  vlessShortId.value = ''
  vlessServerName.value = ''
  vlessServerPort.value = serverPort
  vlessAllowInsecure.value = false
  hy2Up.value = null
  hy2Down.value = null
  hy2ObfsOpen.value = false
  hy2ObfsPassword.value = ''
  hy2HopInterval.value = ''
  hy2AllowInsecure.value = false
  anytlsPaddingScheme.value = ''
  anytlsAllowInsecure.value = false
  snellPSK.value = ''
  snellMode.value = 'default'
  tlsServerName.value = ''
  tlsCertificate.value = ''
  tlsPrivateKey.value = ''
  httpAllowInsecure.value = false
  // SOCKS5 无协议设置状态，无需额外重置。
}

async function loadChainCandidates() {
  const session = sessionSeq
  loadingChainCandidates.value = true
  try {
    // Page through the whole active list: the backend caps page_size at 100,
    // so a single oversized request would silently drop later nodes from the
    // chain selector.
    const result = await fetchAllPages((page) => listNodes({ status: 'active', page, pageSize: 100 }))
    if (session !== sessionSeq || !props.open) return
    chainCandidates.value = result.items
  } catch (err) {
    if (session !== sessionSeq || !props.open) return
    error.value = errorMessage(err)
  } finally {
    if (session === sessionSeq) loadingChainCandidates.value = false
  }
}

/** Load the active custom node sources available as external chain exits. */
async function ensureCustomSources() {
  if (customSourcesLoaded.value || loadingCustomSources.value) return
  const session = sessionSeq
  loadingCustomSources.value = true
  try {
    const result = await listCustomNodes()
    if (session !== sessionSeq || !props.open) return
    customSources.value = result.items.filter((source) => source.status === 'active')
    customSourcesLoaded.value = true
  } catch (err) {
    if (session !== sessionSeq || !props.open) return
    error.value = errorMessage(err)
  } finally {
    if (session === sessionSeq) loadingCustomSources.value = false
  }
}

/** Load a source's stored lines without any network IO (reads the local cache). */
async function loadCustomEntries(customNodeId: number) {
  const seq = ++entriesSeq
  const session = sessionSeq
  loadingCustomEntries.value = true
  customEntriesResult.value = null
  try {
    const result = await getCustomNodeEntries(customNodeId)
    if (seq !== entriesSeq || session !== sessionSeq || !props.open) return
    customEntriesResult.value = result
  } catch (err) {
    if (seq !== entriesSeq || session !== sessionSeq || !props.open) return
    error.value = errorMessage(err)
  } finally {
    if (seq === entriesSeq && session === sessionSeq) {
      loadingCustomEntries.value = false
    }
  }
}

/** Mirrors the old `customSourceSelectValue` setter (0 = 未选择). */
function onCustomSourceSelect(value: number) {
  const next = value === 0 ? null : value
  chainCustomNodeId.value = next
  chainCustomEntryKey.value = ''
  customEntriesResult.value = null
  if (next !== null) {
    void loadCustomEntries(next)
  } else {
    entriesSeq += 1
    loadingCustomEntries.value = false
  }
}

function applyEgressSettings(settings: NodeSettings) {
  const egress = settings.egress as unknown as EgressPolicy | undefined
  if (egress && typeof egress === 'object') {
    egressPolicy.value = {
      default_exit: egress.default_exit === 'warp' ? 'warp' : 'direct',
      rules: Array.isArray(egress.rules)
        ? egress.rules.map((rule) => ({
            exit: rule.exit === 'direct' ? 'direct' : 'warp',
            domains_suffix: [...(rule.domains_suffix ?? [])],
            rule_sets: [...(rule.rule_sets ?? [])],
            geoip: [...(rule.geoip ?? [])],
            ip_cidr: [...(rule.ip_cidr ?? [])],
            ip_is_private: rule.ip_is_private ?? false,
          }))
        : [],
    }
  }
}

function applyNodeSettings(settings: NodeSettings) {
  if (protocol.value === 'shadowsocks') {
    if (settings.cipher) ssCipher.value = settings.cipher
  } else if (protocol.value === 'vless') {
    const reality = settings.reality_settings
    if (reality) {
      vlessServerName.value = reality.server_name ?? ''
      vlessServerPort.value = reality.server_port ?? null
      vlessShortId.value = reality.short_id ?? ''
      vlessAllowInsecure.value = reality.allow_insecure ?? false
      vlessPublicKey.value = reality.public_key ?? ''
    }
  } else if (protocol.value === 'hysteria2') {
    const tls = typeof settings.tls === 'object' ? settings.tls : undefined
    tlsServerName.value = tls?.server_name ?? ''
    hy2AllowInsecure.value = tls?.allow_insecure ?? false
    hy2Up.value = settings.bandwidth?.up ?? null
    hy2Down.value = settings.bandwidth?.down ?? null
    const obfs = typeof settings.obfs === 'object' ? settings.obfs : undefined
    hy2ObfsOpen.value = obfs?.open ?? false
    hy2ObfsPassword.value = obfs?.password ?? ''
    hy2HopInterval.value = settings.hop_interval ?? ''
  } else if (protocol.value === 'anytls') {
    const tls = typeof settings.tls === 'object' ? settings.tls : undefined
    tlsServerName.value = tls?.server_name ?? ''
    anytlsAllowInsecure.value = tls?.allow_insecure ?? false
    const scheme = settings.padding_scheme
    anytlsPaddingScheme.value = Array.isArray(scheme) ? scheme.join('\n') : (scheme ?? '')
  } else if (protocol.value === 'snell') {
    snellMode.value = settings.mode ?? 'default'
  } else if (protocol.value === 'http') {
    const tls = typeof settings.tls === 'object' ? settings.tls : undefined
    tlsServerName.value = tls?.server_name ?? ''
    httpAllowInsecure.value = tls?.allow_insecure ?? false
  } else if (protocol.value === 'socks') {
    // SOCKS5 无协议设置，服务端返回的 settings 恒为 {}，无需读取。
  }
}

async function loadNodeDetail(nodeId: number) {
  const seq = ++detailSeq
  const session = sessionSeq
  loadingDetail.value = true
  try {
    const detail = await getNode(nodeId)
    if (seq !== detailSeq || session !== sessionSeq || !props.open || props.node?.id !== nodeId) return
    nodeServer.value = detail.server
    originalSettings.value = detail.settings ?? null
    if (detail.settings) {
      applyEgressSettings(detail.settings)
      if (protocol.value === detail.protocol) {
        applyNodeSettings(detail.settings)
      }
    }
    detailLoaded.value = true
  } catch (err) {
    if (seq !== detailSeq || session !== sessionSeq || !props.open || props.node?.id !== nodeId) return
    error.value = errorMessage(err)
  } finally {
    if (seq === detailSeq && session === sessionSeq) {
      loadingDetail.value = false
    }
  }
}

async function loadServers() {
  const session = sessionSeq
  loadingServers.value = true
  try {
    const result = await fetchAllPages((page) => listServers({ page, pageSize: 100 }))
    if (session !== sessionSeq || !props.open) return
    servers.value = result.items
  } catch (err) {
    if (session !== sessionSeq || !props.open) return
    error.value = errorMessage(err)
  } finally {
    if (session === sessionSeq) loadingServers.value = false
  }
}

const title = computed(() => (isEdit.value ? '编辑节点' : '添加节点'))
const needsNewSettings = computed(() => !isEdit.value || protocol.value !== props.node?.protocol)

function parseList(raw: string): string[] {
  return raw
    .split(/[,，\s]+/)
    .map((item) => item.trim())
    .filter((item) => item.length > 0)
}

const tagsPayload = computed(() => parseList(tags.value))

const settingsPayload = computed<NodeSettingsInput | undefined>(() => {
  if (isEdit.value && !detailLoaded.value) return undefined
  const payload: NodeSettingsInput = {}
  if (protocol.value === 'shadowsocks') {
    payload.cipher = ssCipher.value
  } else if (protocol.value === 'vless') {
    payload.tls = 2
    const reality: RealitySettingsInput = {}
    if (vlessServerName.value.trim()) reality.server_name = vlessServerName.value.trim()
    const serverPort = normaliseServerPort(vlessServerPort.value)
    if (serverPort.value !== null) reality.server_port = serverPort.value
    if (vlessShortId.value.trim()) reality.short_id = vlessShortId.value.trim()
    if (vlessPublicKey.value && !vlessPrivateKey.value) reality.public_key = vlessPublicKey.value
    reality.allow_insecure = vlessAllowInsecure.value
    if (Object.keys(reality).length > 0) payload.reality_settings = reality
    if (vlessPrivateKey.value) payload.private_key = vlessPrivateKey.value
  } else if (protocol.value === 'hysteria2') {
    payload.version = 2
    const tls: TLSSettingsInput = {}
    if (tlsServerName.value.trim()) tls.server_name = tlsServerName.value.trim()
    tls.allow_insecure = hy2AllowInsecure.value
    payload.tls = tls

    const bandwidth: Hysteria2BandwidthInput = {}
    const up = normaliseOptionalNonNegativeInt(hy2Up.value)
    const down = normaliseOptionalNonNegativeInt(hy2Down.value)
    if (up.value !== null) bandwidth.up = up.value
    if (down.value !== null) bandwidth.down = down.value
    if (Object.keys(bandwidth).length > 0) payload.bandwidth = bandwidth

    const obfs: Hysteria2ObfsInput = {}
    obfs.open = hy2ObfsOpen.value
    if (hy2ObfsOpen.value) obfs.type = 'salamander'
    if (hy2ObfsPassword.value) obfs.password = hy2ObfsPassword.value
    payload.obfs = obfs

    payload.hop_interval = hy2HopInterval.value.trim()
    if (tlsCertificate.value) payload.certificate = tlsCertificate.value
    if (tlsPrivateKey.value) payload.private_key = tlsPrivateKey.value
  } else if (protocol.value === 'anytls') {
    const tls: TLSSettingsInput = {}
    if (tlsServerName.value.trim()) tls.server_name = tlsServerName.value.trim()
    tls.allow_insecure = anytlsAllowInsecure.value
    payload.tls = tls

    const scheme = parseList(anytlsPaddingScheme.value)
    if (scheme.length > 0) payload.padding_scheme = scheme
    if (tlsCertificate.value) payload.certificate = tlsCertificate.value
    if (tlsPrivateKey.value) payload.private_key = tlsPrivateKey.value
  } else if (protocol.value === 'snell') {
    // The psk is a secret: blank keeps the stored value on edit, required on
    // create. Mode is always sent so switching back to default is reversible.
    if (snellPSK.value) payload.psk = snellPSK.value
    payload.mode = snellMode.value
  } else if (protocol.value === 'http') {
    // Optional TLS. With no TLS fields at all the node is a plaintext HTTP
    // proxy and still submits an explicit `{}` (or `{ egress }` when WARP is
    // configured).
    if (tlsServerName.value.trim() || tlsCertificate.value || tlsPrivateKey.value) {
      const tls: TLSSettingsInput = {}
      if (tlsServerName.value.trim()) tls.server_name = tlsServerName.value.trim()
      tls.allow_insecure = httpAllowInsecure.value
      payload.tls = tls
      if (tlsCertificate.value) payload.certificate = tlsCertificate.value
      if (tlsPrivateKey.value) payload.private_key = tlsPrivateKey.value
    }
  } else if (protocol.value === 'socks') {
    // SOCKS5 has no protocol-specific fields; egress still attaches below.
  }
  // Egress policy travels with settings for every protocol; switching away
  // from WARP resets a previously saved egress policy to all-direct so the
  // backend unbind validation passes cleanly.
  if (chainMode.value === 'warp') {
    payload.egress = egressPolicy.value
  } else if (isEdit.value && originalSettings.value?.egress) {
    payload.egress = { default_exit: 'direct', rules: [] }
  }
  if (Object.keys(payload).length === 0) {
    return protocol.value === 'http' || protocol.value === 'socks' ? {} : undefined
  }
  return payload
})

const validationMessage = computed(() =>
  validateNodeForm({
    isEdit: isEdit.value,
    detailLoaded: detailLoaded.value,
    serverId: props.serverId,
    serverChoice: serverChoice.value,
    name: name.value,
    address: address.value,
    ipv6Enabled: ipv6Enabled.value,
    ipv6Address: ipv6Address.value,
    port: port.value,
    rate: rate.value,
    tags: tagsPayload.value,
    protocol: protocol.value,
    ssCipher: ssCipher.value,
    needsNewSettings: needsNewSettings.value,
    vlessPrivateKey: vlessPrivateKey.value,
    vlessServerName: vlessServerName.value,
    vlessServerPort: vlessServerPort.value,
    vlessShortId: vlessShortId.value,
    hy2Up: hy2Up.value,
    hy2Down: hy2Down.value,
    hy2ObfsPassword: hy2ObfsPassword.value,
    hy2HopInterval: hy2HopInterval.value,
    tlsServerName: tlsServerName.value,
    tlsCertificate: tlsCertificate.value,
    tlsPrivateKey: tlsPrivateKey.value,
    snellPSK: snellPSK.value,
    chainMode: chainMode.value,
    chainNodeId: chainNodeId.value,
    chainCustomNodeId: chainCustomNodeId.value,
    chainCustomEntryKey: chainCustomEntryKey.value,
    chainWarpAccountId: chainWarpAccountId.value,
    egressPolicy: egressPolicy.value,
    customSourceMissing: customSourceMissing.value,
    storedEntryUnsupported: storedEntryUnsupported.value,
  }),
)

function changeProtocol(next: Protocol) {
  if (next === protocol.value) return
  protocol.value = next
  resetProtocolFields(443)
  if (protocol.value === props.node?.protocol && originalSettings.value) {
    applyNodeSettings(originalSettings.value)
  }
  error.value = ''
}

/**
 * Map the selected mode to the mutually-exclusive chain fields. Managed exits
 * send only `chain_node_id` (the backend clears any external target); custom
 * exits clear the managed target and pin the entry key; warp exits send only
 * `chain_warp_account_id`.
 */
function chainPayload(): ChainPayload {
  if (chainMode.value === 'managed') {
    return { chain_node_id: chainNodeId.value }
  }
  if (chainMode.value === 'custom') {
    return {
      chain_node_id: null,
      chain_custom_node_id: chainCustomNodeId.value,
      chain_custom_entry_key: chainCustomEntryKey.value,
    }
  }
  if (chainMode.value === 'warp') {
    return {
      chain_node_id: null,
      chain_custom_node_id: null,
      chain_warp_account_id: chainWarpAccountId.value,
    }
  }
  return { chain_node_id: null, chain_custom_node_id: null, chain_warp_account_id: null }
}

async function submit() {
  if (loadingDetail.value) return
  const problem = validationMessage.value
  if (problem) {
    error.value = problem
    return
  }
  submitting.value = true
  error.value = ''
  try {
    if (isEdit.value && props.node) {
      await updateNode(props.node.id, {
        name: name.value.trim(),
        protocol: protocol.value,
        address: address.value.trim(),
        ipv6_enabled: ipv6Enabled.value,
        ipv6_address: ipv6Address.value.trim(),
        port: port.value ?? undefined,
        rate: rate.value ?? undefined,
        tags: tagsPayload.value,
        settings: settingsPayload.value,
        status: status.value,
        ...chainPayload(),
      })
    } else {
      await createNode({
        server_id: props.serverId ?? serverChoice.value ?? 0,
        address: address.value.trim(),
        ipv6_enabled: ipv6Enabled.value,
        ipv6_address: ipv6Address.value.trim(),
        name: name.value.trim(),
        protocol: protocol.value,
        port: port.value ?? 0,
        rate: rate.value ?? undefined,
        tags: tagsPayload.value,
        settings: settingsPayload.value,
        ...chainPayload(),
      })
    }
    emit('saved')
    emit('close')
  } catch (err) {
    error.value = errorMessage(err)
  } finally {
    submitting.value = false
  }
}
</script>

<template>
  <ModalDialog
    :open="props.open"
    :title="title"
    :subtitle="isEdit ? '修改节点配置及协议参数' : '创建入站节点并配置协议参数'"
    :width="640"
    @close="emit('close')"
  >
    <ErrorBanner
      :message="error"
      @dismiss="error = ''"
    />
    <div class="form">
      <section class="form-section">
        <div class="step-head">
          <div class="step-title">
            <strong>基础信息</strong>
            <span>节点名称、地址、端口与协议</span>
          </div>
        </div>
        <NodeBasicFields
          v-model:address="address"
          v-model:advanced-open="advancedOpen"
          v-model:ipv6-address="ipv6Address"
          v-model:ipv6-enabled="ipv6Enabled"
          v-model:name="name"
          v-model:port="port"
          v-model:rate="rate"
          v-model:server-choice="serverChoice"
          v-model:status="status"
          v-model:tags="tags"
          :detail-loaded="detailLoaded"
          :is-edit="isEdit"
          :loading-servers="loadingServers"
          :node-protocol="props.node?.protocol"
          :protocol="protocol"
          :server-id="props.serverId"
          :servers="servers"
          @protocol-change="changeProtocol"
        >
          <NodeChainExitFields
            v-model:chain-node-id="chainNodeId"
            v-model:entry-key="chainCustomEntryKey"
            v-model:mode="chainMode"
            v-model:chain-warp-account-id="chainWarpAccountId"
            v-model:policy="egressPolicy"
            v-model:registering-account="registeringWarpAccount"
            :candidates="chainCandidates"
            :chain-custom-node-id="chainCustomNodeId"
            :custom-sources="customSources"
            :entries-result="customEntriesResult"
            :loading-candidates="loadingChainCandidates"
            :loading-custom-entries="loadingCustomEntries"
            :loading-custom-sources="loadingCustomSources"
            :warp-accounts="warpAccounts"
            :loading-warp-accounts="loadingWarpAccounts"
            :self-id="props.node?.id ?? null"
            :stored-entry-unsupported="storedEntryUnsupported"
            @register-account="onRegisterWarpAccount"
            @select-source="onCustomSourceSelect"
          />
        </NodeBasicFields>
      </section>

      <section class="form-section">
        <div class="step-head">
          <div class="step-title">
            <strong>协议配置</strong>
            <span>{{ protocolLabel(protocol) }} 入站参数</span>
          </div>
          <span
            class="proto-badge"
            :class="`p-${protocol}`"
          >{{ protocolLabel(protocol) }}</span>
        </div>

        <div
          v-if="loadingDetail"
          class="detail-loading"
        >
          <LoadingSpinner size="sm" />
          <span>正在加载节点配置…</span>
        </div>

        <ShadowsocksSection
          v-if="protocol === 'shadowsocks'"
          v-model:cipher="ssCipher"
        />

        <RealitySection
          v-else-if="protocol === 'vless'"
          v-model:allow-insecure="vlessAllowInsecure"
          v-model:private-key="vlessPrivateKey"
          v-model:public-key="vlessPublicKey"
          v-model:server-name="vlessServerName"
          v-model:server-port="vlessServerPort"
          v-model:short-id="vlessShortId"
          :is-edit="isEdit"
          :server-id="props.node?.server_id ?? props.serverId ?? (serverChoice ?? undefined)"
          :submitting="submitting"
          @error="error = $event"
        />

        <Hysteria2Section
          v-else-if="protocol === 'hysteria2'"
          v-model:allow-insecure="hy2AllowInsecure"
          v-model:certificate="tlsCertificate"
          v-model:down="hy2Down"
          v-model:hop-interval="hy2HopInterval"
          v-model:obfs-open="hy2ObfsOpen"
          v-model:obfs-password="hy2ObfsPassword"
          v-model:private-key="tlsPrivateKey"
          v-model:server-name="tlsServerName"
          v-model:up="hy2Up"
          :is-edit="isEdit"
        />

        <AnytlsSection
          v-else-if="protocol === 'anytls'"
          v-model:allow-insecure="anytlsAllowInsecure"
          v-model:certificate="tlsCertificate"
          v-model:padding-scheme="anytlsPaddingScheme"
          v-model:private-key="tlsPrivateKey"
          v-model:server-name="tlsServerName"
          :is-edit="isEdit"
        />

        <SnellSection
          v-else-if="protocol === 'snell'"
          v-model:mode="snellMode"
          v-model:psk="snellPSK"
          :is-edit="isEdit"
        />

        <HttpSection
          v-else-if="protocol === 'http'"
          v-model:allow-insecure="httpAllowInsecure"
          v-model:certificate="tlsCertificate"
          v-model:private-key="tlsPrivateKey"
          v-model:server-name="tlsServerName"
          :is-edit="isEdit"
        />

        <SocksSection
          v-else-if="protocol === 'socks'"
        />
      </section>

      <p class="text-secondary tip">
        协议密钥由 Panel 加密保存且不会回显；协议不变时密钥类字段留空即保持不变，切换协议后需重新填写。
      </p>
    </div>
    <template #footer>
      <button
        type="button"
        class="btn secondary"
        :disabled="submitting"
        @click="emit('close')"
      >
        取消
      </button>
      <button
        type="button"
        class="btn"
        :class="{ 'is-loading': submitting }"
        :disabled="submitting || (isEdit && !detailLoaded)"
        @click="submit"
      >
        <LoadingSpinner
          v-if="submitting"
          size="sm"
        />
        {{ submitting ? '保存中…' : isEdit ? '保存' : '创建节点' }}
      </button>
    </template>
  </ModalDialog>
</template>

<style scoped>
.form {
  display: flex;
  flex-direction: column;
  gap: 18px;
}

.form-section {
  display: flex;
  flex-direction: column;
  gap: 12px;
  min-width: 0;
}

.step-head {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: var(--spacing-sm);
  padding-bottom: 8px;
  border-bottom: 1px solid var(--color-border);
}

.step-title {
  display: flex;
  align-items: baseline;
  gap: 8px;
  min-width: 0;
  flex-wrap: wrap;
}

.step-title strong {
  font-size: 13px;
  font-weight: 640;
  color: var(--color-text);
}

.step-title span {
  color: var(--color-text-secondary);
  font-size: 12px;
}

/* 协议子组件根节点带本组件 scope，这里的盒模型规则继续命中。 */
.settings-box {
  display: flex;
  flex-direction: column;
  gap: 12px;
  border: 1px solid var(--color-border);
  border-radius: var(--radius-md);
  padding: 14px 16px;
  background: var(--color-surface-muted);
}

.tip {
  margin: 0;
  font-size: 11.5px;
}

.detail-loading {
  display: flex;
  align-items: center;
  gap: var(--spacing-sm);
  color: var(--color-text-secondary);
  font-size: var(--font-size-sm);
}

@media (max-width: 560px) {
  .settings-box {
    padding: 12px;
  }
}
</style>
