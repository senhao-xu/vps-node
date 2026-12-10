<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { ChevronDown, SlidersHorizontal } from 'lucide-vue-next'
import { createNode, generateRealityKeypair, getNode, listNodes, updateNode } from '@/api/nodes'
import { getCustomNodeEntries, listCustomNodes } from '@/api/customNodes'
import { fetchAllPages } from '@/api/pagination'
import { listServers } from '@/api/servers'
import { errorMessage } from '@/api/http'
import type {
  CustomNode,
  CustomNodeEntries,
  CustomNodeEntry,
  Hysteria2BandwidthInput,
  Hysteria2ObfsInput,
  NodeBrief,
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
import CopyText from '@/components/CopyText.vue'
import AppSelect from '@/components/ui/AppSelect.vue'
import EmptyState from '@/components/ui/EmptyState.vue'
import LoadingSpinner from '@/components/ui/LoadingSpinner.vue'
import SegmentedControl from '@/components/ui/SegmentedControl.vue'
import ToggleSwitch from '@/components/ui/ToggleSwitch.vue'
import { SHADOWSOCKS_METHODS, SNELL_MODES, protocolLabel } from '@/utils/labels'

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
const generatingReality = ref(false)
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

type ChainMode = 'direct' | 'managed' | 'custom'

const chainMode = ref<ChainMode>('direct')
const chainModeItems: Array<{ value: ChainMode; label: string }> = [
  { value: 'direct', label: '直连' },
  { value: 'managed', label: '托管节点' },
  { value: 'custom', label: '自定义线路' },
]

const chainCustomNodeId = ref<number | null>(null)
const chainCustomEntryKey = ref('')

const customSources = ref<CustomNode[]>([])
const loadingCustomSources = ref(false)
const customSourcesLoaded = ref(false)

const customEntriesResult = ref<CustomNodeEntries | null>(null)
const loadingCustomEntries = ref(false)

watch(
  () => props.open,
  (open) => {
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
    ssCipher.value = SHADOWSOCKS_METHODS[0]
    vlessPrivateKey.value = ''
    vlessPublicKey.value = ''
    vlessShortId.value = ''
    vlessServerName.value = ''
    vlessServerPort.value = isEdit.value ? null : 443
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
    serverChoice.value = null
    chainNodeId.value = props.node?.chain_node_id ?? null
    chainCustomNodeId.value = props.node?.chain_custom_node_id ?? null
    chainCustomEntryKey.value = props.node?.chain_custom_entry_key ?? ''
    if (chainCustomNodeId.value !== null) chainMode.value = 'custom'
    else if (chainNodeId.value !== null) chainMode.value = 'managed'
    else chainMode.value = 'direct'
    customSources.value = []
    customSourcesLoaded.value = false
    customEntriesResult.value = null
    detailLoaded.value = false
    originalSettings.value = null
    void loadChainCandidates()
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

async function loadChainCandidates() {
  loadingChainCandidates.value = true
  try {
    // Page through the whole active list: the backend caps page_size at 100,
    // so a single oversized request would silently drop later nodes from the
    // chain selector.
    const result = await fetchAllPages((page) => listNodes({ status: 'active', page, pageSize: 100 }))
    chainCandidates.value = result.items
  } catch (err) {
    error.value = errorMessage(err)
  } finally {
    loadingChainCandidates.value = false
  }
}

/** Load the active custom node sources available as external chain exits. */
async function ensureCustomSources() {
  if (customSourcesLoaded.value || loadingCustomSources.value) return
  loadingCustomSources.value = true
  try {
    const result = await listCustomNodes()
    customSources.value = result.items.filter((source) => source.status === 'active')
    customSourcesLoaded.value = true
  } catch (err) {
    error.value = errorMessage(err)
  } finally {
    loadingCustomSources.value = false
  }
}

/** Load a source's stored lines without any network IO (reads the local cache). */
async function loadCustomEntries(customNodeId: number) {
  loadingCustomEntries.value = true
  customEntriesResult.value = null
  try {
    customEntriesResult.value = await getCustomNodeEntries(customNodeId)
  } catch (err) {
    error.value = errorMessage(err)
  } finally {
    loadingCustomEntries.value = false
  }
}

function onChainModeChange(mode: ChainMode) {
  chainMode.value = mode
  if (mode === 'custom') void ensureCustomSources()
}

const customSourceSelectValue = computed<number>({
  get: () => chainCustomNodeId.value ?? 0,
  set: (value) => {
    const next = value === 0 ? null : value
    chainCustomNodeId.value = next
    chainCustomEntryKey.value = ''
    customEntriesResult.value = null
    if (next !== null) void loadCustomEntries(next)
  },
})

const customSourceOptions = computed<Array<{ value: number; label: string }>>(() => [
  {
    value: 0,
    label: loadingCustomSources.value ? '加载来源列表…' : '请选择自定义来源',
  },
  ...customSources.value.map((source) => ({ value: source.id, label: source.name })),
])

const customEntries = computed<CustomNodeEntry[]>(
  () => customEntriesResult.value?.entries ?? [],
)

function customEntryOption(entry: CustomNodeEntry): {
  value: string
  label: string
  disabled?: boolean
} {
  const base = `${entry.name} · ${entry.type} :${entry.port}`
  if (!entry.chain_supported) {
    return { value: entry.key, label: `${base}（${entry.type} 不支持作为出口）`, disabled: true }
  }
  return { value: entry.key, label: base }
}

const customEntryOptions = computed<Array<{ value: string; label: string; disabled?: boolean }>>(
  () => {
    const options = customEntries.value.map(customEntryOption)
    // Keep echoing a stored key that no longer resolves so the admin can see
    // which line used to be selected (the renderer falls back to direct).
    const stored = chainCustomEntryKey.value
    if (stored && !customEntries.value.some((entry) => entry.key === stored)) {
      return [{ value: stored, label: '已保存的线路（当前不可用，将回退直连）' }, ...options]
    }
    return options
  },
)

const customEntrySelectValue = computed<string>({
  get: () => chainCustomEntryKey.value,
  set: (value) => {
    chainCustomEntryKey.value = value
  },
})

const storedEntryMissing = computed(
  () =>
    chainCustomEntryKey.value !== '' &&
    customEntriesResult.value !== null &&
    !customEntries.value.some((entry) => entry.key === chainCustomEntryKey.value),
)

const storedEntryUnsupported = computed(() => {
  const matched = customEntries.value.find((entry) => entry.key === chainCustomEntryKey.value)
  return matched !== undefined && !matched.chain_supported
})

const customEntriesEmptyTitle = computed(() => {
  const result = customEntriesResult.value
  if (result?.source_type === 'subscription' && !result.has_cache) {
    return '未拉取，请先更新订阅'
  }
  return '该来源暂无可选线路'
})

const customEntriesEmptyHint = computed(() => {
  const result = customEntriesResult.value
  if (result?.source_type === 'subscription' && !result.has_cache) {
    return '查看节点不会触发上游请求；请前往自定义节点页点击“更新订阅”生成缓存后再作为出口。'
  }
  return '该来源未解析出任何线路。'
})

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
  loadingDetail.value = true
  try {
    const detail = await getNode(nodeId)
    if (!props.open || props.node?.id !== nodeId) return
    nodeServer.value = detail.server
    originalSettings.value = detail.settings ?? null
    if (detail.settings && protocol.value === detail.protocol) {
      applyNodeSettings(detail.settings)
    }
    detailLoaded.value = true
  } catch (err) {
    error.value = errorMessage(err)
  } finally {
    loadingDetail.value = false
  }
}

async function loadServers() {
  loadingServers.value = true
  try {
    const result = await fetchAllPages((page) => listServers({ page, pageSize: 100 }))
    servers.value = result.items
  } catch (err) {
    error.value = errorMessage(err)
  } finally {
    loadingServers.value = false
  }
}

const title = computed(() => (isEdit.value ? '编辑节点' : '添加节点'))
const needsNewSettings = computed(() => !isEdit.value || protocol.value !== props.node?.protocol)

const protocolOptions: Array<{ value: Protocol; label: string; dot: string }> = [
  { value: 'shadowsocks', label: protocolLabel('shadowsocks'), dot: 'success' },
  { value: 'vless', label: protocolLabel('vless'), dot: 'primary' },
  { value: 'hysteria2', label: protocolLabel('hysteria2'), dot: 'warning' },
  { value: 'anytls', label: protocolLabel('anytls'), dot: 'danger' },
  { value: 'socks', label: protocolLabel('socks'), dot: 'purple' },
  { value: 'http', label: protocolLabel('http'), dot: 'info' },
  { value: 'snell', label: protocolLabel('snell'), dot: 'purple' },
]

const snellModeOptions: Array<{ value: SnellMode; label: string }> = SNELL_MODES.map(
  (mode) => ({ value: mode, label: mode }),
)

const serverSelectValue = computed<number>({
  get: () => serverChoice.value ?? 0,
  set: (value) => {
    serverChoice.value = value === 0 ? null : value
  },
})

const serverOptions = computed<Array<{ value: number; label: string }>>(() => [
  {
    value: 0,
    label: loadingServers.value ? '加载服务器列表…' : '请选择服务器',
  },
  ...servers.value.map((server) => ({ value: server.id, label: server.name })),
])

const chainSelectValue = computed<number>({
  get: () => chainNodeId.value ?? 0,
  set: (value) => {
    chainNodeId.value = value === 0 ? null : value
  },
})

/**
 * Chain exit candidates: active managed nodes, excluding the node itself and
 * any node whose own chain would loop back to it. Grouped by server in the
 * label; the backend re-validates the cycle check authoritatively.
 */
const chainOptions = computed<Array<{ value: number; label: string }>>(() => {
  const selfId = props.node?.id ?? null
  const linkById = new Map<number, number | null>()
  for (const node of chainCandidates.value) linkById.set(node.id, node.chain_node_id)
  const formsCycle = (candidateId: number): boolean => {
    if (selfId === null) return false
    let current: number | null = candidateId
    let steps = 0
    while (current !== null && steps <= linkById.size) {
      if (current === selfId) return true
      current = linkById.get(current) ?? null
      steps++
    }
    return false
  }
  const options: Array<{ value: number; label: string }> = [
    { value: 0, label: loadingChainCandidates.value ? '加载节点列表…' : '直连（不使用出站节点）' },
  ]
  for (const node of chainCandidates.value) {
    if (node.id === selfId || formsCycle(node.id)) continue
    options.push({
      value: node.id,
      label: `${node.server.name} / ${node.name} · ${protocolLabel(node.protocol)} :${node.port}`,
    })
  }
  return options
})

const cipherOptions: Array<{ value: string; label: string }> = SHADOWSOCKS_METHODS.map(
  (method) => ({ value: method, label: method }),
)

function parseList(raw: string): string[] {
  return raw
    .split(/[,，\s]+/)
    .map((item) => item.trim())
    .filter((item) => item.length > 0)
}

/**
 * Reality handshake port. `present: false` means the field was left blank, so an
 * edit keeps the stored value and a create falls back to the panel default.
 * `value: null` with `present: true` is malformed input.
 */
function normaliseServerPort(raw: string | number | null): { present: boolean; value: number | null } {
  if (raw === null || raw === '') return { present: false, value: null }
  const value = typeof raw === 'number' ? raw : Number(raw)
  return { present: true, value: Number.isInteger(value) ? value : null }
}

function normaliseOptionalNonNegativeInt(raw: number | string | null): {
  present: boolean
  value: number | null
} {
  if (raw === null || raw === '') return { present: false, value: null }
  if (typeof raw === 'string' && raw.trim() === '') return { present: false, value: null }
  const value = typeof raw === 'number' ? raw : Number(raw)
  return { present: true, value: Number.isInteger(value) && value >= 0 ? value : null }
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
    // proxy and still submits an explicit `{}` (settings are supported but
    // optional, unlike socks).
    if (!tlsServerName.value.trim() && !tlsCertificate.value && !tlsPrivateKey.value) {
      return {}
    }
    const tls: TLSSettingsInput = {}
    if (tlsServerName.value.trim()) tls.server_name = tlsServerName.value.trim()
    tls.allow_insecure = httpAllowInsecure.value
    payload.tls = tls
    if (tlsCertificate.value) payload.certificate = tlsCertificate.value
    if (tlsPrivateKey.value) payload.private_key = tlsPrivateKey.value
  } else if (protocol.value === 'socks') {
    return {}
  }
  if (Object.keys(payload).length === 0) return undefined
  return payload
})

const validationMessage = computed(() => {
  if (isEdit.value && !detailLoaded.value) return '节点详情尚未加载完成，请稍后重试'
  if (!isEdit.value && props.serverId === undefined && serverChoice.value === null) {
    return '请选择服务器'
  }
  if (!name.value.trim()) return '请填写节点名称'
  if (!address.value.trim()) return '请填写节点地址'
  if (address.value.trim().length > 255) return '节点地址最长 255 个字符'
  const ipv6 = ipv6Address.value.trim()
  if (ipv6Enabled.value && !ipv6) return '启用 IPv6 入口后请填写 IPv6 地址'
  if (ipv6.length > 255) return 'IPv6 地址最长 255 个字符'
  const portValue = port.value
  if (portValue === null || !Number.isInteger(portValue) || portValue < 1 || portValue > 65535) {
    return '端口必须是 1-65535 的整数'
  }
  const rateValue = rate.value
  if (rateValue === null || Number.isNaN(rateValue) || rateValue <= 0) {
    return '流量倍率必须是大于 0 的数字'
  }
  const tagList = tagsPayload.value
  if (tagList.length > 20) return '标签最多 20 个'
  if (tagList.some((tag) => tag.length > 32)) return '每个标签最长 32 个字符'

  if (protocol.value === 'shadowsocks') {
    if (!SHADOWSOCKS_METHODS.some((method) => method === ssCipher.value)) {
      return '请选择受支持的加密方式'
    }
  } else if (protocol.value === 'vless') {
    if (needsNewSettings.value && !vlessPrivateKey.value) return '请生成或填写 Reality 私钥'
    if (needsNewSettings.value && !vlessServerName.value.trim()) return '请填写 Reality Server Name'
    if (vlessPrivateKey.value && !/^[A-Za-z0-9_-]{43}$/.test(vlessPrivateKey.value)) {
      return 'Reality 私钥格式不正确'
    }
    const serverPort = normaliseServerPort(vlessServerPort.value)
    if (
      serverPort.present &&
      (serverPort.value === null || serverPort.value < 1 || serverPort.value > 65535)
    ) {
      return 'Reality 端口必须是 1-65535 的整数'
    }
    if (vlessShortId.value && !/^(?:[0-9a-fA-F]{2}){0,8}$/.test(vlessShortId.value)) {
      return 'Short ID 必须是偶数长度且不超过 16 位的十六进制字符'
    }
  } else if (protocol.value === 'hysteria2') {
    for (const raw of [hy2Up.value, hy2Down.value]) {
      const parsed = normaliseOptionalNonNegativeInt(raw)
      if (parsed.present && parsed.value === null) {
        return '带宽必须是非负整数'
      }
    }
    if (hy2ObfsPassword.value.length > 64) return 'obfs 混淆密码最长 64 个字符'
    const hop = hy2HopInterval.value.trim()
    if (hop) {
      const match = /^(\d+)-(\d+)$/.exec(hop)
      if (!match) return '端口跳跃格式应为 start-end，例如 30000-40000'
      const start = Number(match[1])
      const end = Number(match[2])
      if (start < 1 || end > 65535 || start > end) {
        return '端口跳跃范围必须在 1-65535 之间且起始端口不大于结束端口'
      }
    }
    if (needsNewSettings.value && !tlsServerName.value.trim()) return '请填写 Hysteria2 Server Name'
    if (needsNewSettings.value && (!tlsCertificate.value || !tlsPrivateKey.value)) {
      return '请填写 Hysteria2 PEM 证书链和私钥'
    }
    if ((tlsCertificate.value && !tlsPrivateKey.value) || (!tlsCertificate.value && tlsPrivateKey.value)) {
      return '证书链和私钥必须成对提交'
    }
    if (tlsServerName.value.trim() && !/^[A-Za-z0-9.-]+$/.test(tlsServerName.value.trim())) {
      return 'Server Name 格式不正确'
    }
  } else if (protocol.value === 'anytls') {
    if (needsNewSettings.value && !tlsServerName.value.trim()) return '请填写 AnyTLS Server Name'
    if (needsNewSettings.value && (!tlsCertificate.value || !tlsPrivateKey.value)) {
      return '请填写 AnyTLS PEM 证书链和私钥'
    }
    if ((tlsCertificate.value && !tlsPrivateKey.value) || (!tlsCertificate.value && tlsPrivateKey.value)) {
      return '证书链和私钥必须成对提交'
    }
    if (tlsServerName.value.trim() && !/^[A-Za-z0-9.-]+$/.test(tlsServerName.value.trim())) {
      return 'Server Name 格式不正确'
    }
  } else if (protocol.value === 'snell') {
    if (needsNewSettings.value && !snellPSK.value) return '请填写 Snell PSK'
    if (snellPSK.value && (snellPSK.value.length < 12 || snellPSK.value.length > 255)) {
      return 'PSK 长度必须为 12-255 个字符'
    }
  } else if (protocol.value === 'http') {
    // Optional TLS: all fields empty means a plaintext HTTP proxy; otherwise
    // the server name must be well-formed and certificate/private key paired.
    if (needsNewSettings.value && tlsServerName.value.trim() && (!tlsCertificate.value || !tlsPrivateKey.value)) {
      return '请填写 HTTP PEM 证书链和私钥'
    }
    if (
      needsNewSettings.value &&
      !tlsServerName.value.trim() &&
      (tlsCertificate.value || tlsPrivateKey.value)
    ) {
      return '请填写 HTTP TLS Server Name'
    }
    if (
      (tlsCertificate.value && !tlsPrivateKey.value) ||
      (!tlsCertificate.value && tlsPrivateKey.value)
    ) {
      return '证书链和私钥必须成对提交'
    }
    if (tlsServerName.value.trim() && !/^[A-Za-z0-9.-]+$/.test(tlsServerName.value.trim())) {
      return 'Server Name 格式不正确'
    }
  } else if (protocol.value === 'socks') {
    // SOCKS5 无协议设置，端口/地址等通用校验已在上方处理。
  }

  if (chainMode.value === 'managed') {
    if (chainNodeId.value === null) return '请选择出站节点'
  } else if (chainMode.value === 'custom') {
    if (chainCustomNodeId.value === null) return '请选择自定义线路来源'
    if (
      customSourcesLoaded.value &&
      !customSources.value.some((source) => source.id === chainCustomNodeId.value)
    ) {
      return '所选自定义来源不可用，请重新选择'
    }
    if (!chainCustomEntryKey.value) return '请选择自定义线路'
    if (storedEntryUnsupported.value) return '该线路类型不支持作为出口，请重新选择'
  }
  return ''
})

function changeProtocol(next: Protocol) {
  if (next === protocol.value) return
  protocol.value = next
  ssCipher.value = SHADOWSOCKS_METHODS[0]
  vlessPrivateKey.value = ''
  vlessPublicKey.value = ''
  vlessShortId.value = ''
  vlessServerName.value = ''
  vlessServerPort.value = 443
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
  if (protocol.value === props.node?.protocol && originalSettings.value) {
    applyNodeSettings(originalSettings.value)
  }
  error.value = ''
}

async function generateReality() {
  generatingReality.value = true
  error.value = ''
  try {
    const generated = await generateRealityKeypair()
    vlessPrivateKey.value = generated.private_key
    vlessPublicKey.value = generated.public_key
    vlessShortId.value = generated.short_id
  } catch (err) {
    error.value = errorMessage(err)
  } finally {
    generatingReality.value = false
  }
}

type ChainPayload = {
  chain_node_id: number | null
  chain_custom_node_id?: number | null
  chain_custom_entry_key?: string
}

/**
 * Map the selected mode to the mutually-exclusive chain fields. Managed exits
 * send only `chain_node_id` (the backend clears any external target); custom
 * exits clear the managed target and pin the entry key.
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
  return { chain_node_id: null, chain_custom_node_id: null }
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
        <div
          v-if="!isEdit && props.serverId === undefined"
          class="form-row"
        >
          <div class="field">
            <label id="node-server-label">所属服务器</label>
            <AppSelect
              v-model="serverSelectValue"
              :options="serverOptions"
              :disabled="loadingServers"
              label="所属服务器"
            />
          </div>
          <div class="field">
            <label for="node-name">名称</label>
            <input
              id="node-name"
              v-model="name"
              type="text"
              placeholder="例如 HK-SS"
            >
          </div>
        </div>
        <div
          v-else
          class="field"
        >
          <label for="node-name">名称</label>
          <input
            id="node-name"
            v-model="name"
            type="text"
            placeholder="例如 HK-SS"
          >
        </div>
        <div class="form-row">
          <div class="field">
            <label for="node-address">地址</label>
            <input
              id="node-address"
              v-model="address"
              class="mono"
              type="text"
              placeholder="例如 hk01.example.com 或 1.2.3.4"
            >
          </div>
          <div class="field port-field">
            <label for="node-port">端口</label>
            <input
              id="node-port"
              v-model.number="port"
              class="num"
              type="number"
              min="1"
              max="65535"
            >
          </div>
          <div class="field rate-field">
            <label for="node-rate">流量倍率</label>
            <input
              id="node-rate"
              v-model.number="rate"
              class="num"
              type="number"
              min="0.01"
              step="0.1"
            >
          </div>
        </div>
        <p class="field-hint">
          用户连接使用的域名或 IP，订阅链接按该地址生成。
        </p>
        <div class="form-row">
          <div class="field protocol-field">
            <label id="node-protocol-label">协议</label>
            <AppSelect
              :model-value="protocol"
              :options="protocolOptions"
              :disabled="isEdit && !detailLoaded"
              label="协议"
              @update:model-value="changeProtocol"
            />
            <p
              v-if="isEdit && protocol !== props.node?.protocol"
              class="field-hint"
            >
              切换协议后请重新配置协议参数；保存时会清除旧协议的参数和密钥。
            </p>
          </div>
          <div
            v-if="isEdit"
            class="field status-field"
          >
            <label>状态</label>
            <div class="toggle-row status-toggle">
              <div class="toggle-row-text">
                <span class="toggle-row-label">启用节点</span>
              </div>
              <ToggleSwitch
                :model-value="status === 'active'"
                label="启用节点"
                @update:model-value="status = $event ? 'active' : 'disabled'"
              />
            </div>
          </div>
        </div>
        <button
          type="button"
          class="advanced-toggle"
          :aria-expanded="advancedOpen"
          aria-controls="node-advanced-fields"
          @click="advancedOpen = !advancedOpen"
        >
          <SlidersHorizontal
            :size="16"
            aria-hidden="true"
          />
          <span>更多设置</span>
          <span class="advanced-summary">IPv6、标签和出口线路</span>
          <ChevronDown
            :size="16"
            class="advanced-chevron"
            :class="{ open: advancedOpen }"
            aria-hidden="true"
          />
        </button>
        <div
          v-show="advancedOpen"
          id="node-advanced-fields"
          class="advanced-fields"
        >
          <div class="field">
            <div class="toggle-row">
              <div class="toggle-row-text">
                <span class="toggle-row-label">IPv6 入口</span>
              </div>
              <ToggleSwitch
                v-model="ipv6Enabled"
                label="启用 IPv6 入口"
              />
            </div>
            <input
              v-if="ipv6Enabled"
              id="node-ipv6-address"
              v-model="ipv6Address"
              type="text"
              placeholder="例如 2001:db8::1 或 v6.example.com"
            >
            <p class="field-hint">
              启用后订阅会额外生成一条使用该 IPv6 地址的节点条目，端口与协议参数不变。
            </p>
          </div>
          <div class="field">
            <label for="node-tags">标签（可选）</label>
            <input
              id="node-tags"
              v-model="tags"
              type="text"
              placeholder="逗号分隔，最多 20 个，例如 hk, premium"
            >
            <p class="field-hint">
              用于订阅分组与筛选；单个标签最长 32 个字符。
            </p>
          </div>
          <div class="field">
            <label id="node-chain-mode-label">出口模式</label>
            <SegmentedControl
              :model-value="chainMode"
              :items="chainModeItems"
              aria-label="出口模式"
              @update:model-value="onChainModeChange"
            />
            <p class="field-hint">
              选择本节点流量的出口：直连、经托管节点转发，或使用自定义来源中的单条线路。
            </p>
          </div>
          <div
            v-if="chainMode === 'managed'"
            class="field"
          >
            <label id="node-chain-label">出站节点</label>
            <AppSelect
              v-model="chainSelectValue"
              :options="chainOptions"
              :disabled="loadingChainCandidates"
              label="出站节点"
            />
            <p class="field-hint">
              选择后，连接本节点的流量会经该节点转发落地（链式代理）；订阅中仍只展示本节点。
            </p>
          </div>
          <div
            v-else-if="chainMode === 'custom'"
            class="field"
          >
            <label id="node-chain-source-label">自定义线路来源</label>
            <AppSelect
              v-model="customSourceSelectValue"
              :options="customSourceOptions"
              :disabled="loadingCustomSources"
              label="自定义线路来源"
            />
            <p class="field-hint">
              仅启用状态的自定义来源可选；订阅来源需先“更新订阅”产生缓存。
            </p>
            <div
              v-if="chainCustomNodeId !== null"
              class="field chain-entry-field"
            >
              <label id="node-chain-entry-label">线路</label>
              <div
                v-if="loadingCustomEntries"
                class="detail-loading"
              >
                <LoadingSpinner size="sm" />
                <span>正在加载线路…</span>
              </div>
              <AppSelect
                v-else-if="customEntryOptions.length > 0"
                v-model="customEntrySelectValue"
                :options="customEntryOptions"
                label="自定义线路"
              />
              <EmptyState
                v-else
                :title="customEntriesEmptyTitle"
                :hint="customEntriesEmptyHint"
              />
              <p
                v-if="storedEntryMissing"
                class="field-hint field-warning"
              >
                已保存的线路在当前来源中不存在（上游可能已更改），保存后将回退直连。
              </p>
              <p
                v-else-if="storedEntryUnsupported"
                class="field-hint field-warning"
              >
                已保存的线路类型不支持作为出口，请重新选择其他线路。
              </p>
              <p
                v-else
                class="field-hint"
              >
                入口 Agent 使用该线路自带的凭据直连外部服务器；不支持的类型置灰不可选。
              </p>
            </div>
          </div>
        </div>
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

        <div
          v-if="protocol === 'shadowsocks'"
          class="settings-box"
        >
          <div class="section-label">
            Shadowsocks
          </div>
          <div class="field method-field">
            <label id="ss-cipher-label">加密方式</label>
            <AppSelect
              v-model="ssCipher"
              :options="cipherOptions"
              label="Shadowsocks 加密方式"
            />
          </div>
          <p class="protocol-note">
            服务端与用户密钥由 Panel 安全派生，无需手工填写密码。
          </p>
        </div>

        <div
          v-else-if="protocol === 'vless'"
          class="settings-box"
        >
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
              :disabled="generatingReality || submitting"
              @click="generateReality"
            >
              {{ generatingReality ? '生成中…' : vlessPublicKey ? '重新生成' : '一键生成' }}
            </button>
          </div>
          <div
            v-if="vlessPublicKey"
            class="public-key"
          >
            <span>公钥</span>
            <CopyText
              class="mono"
              :text="vlessPublicKey"
              :display="vlessPublicKey"
            />
          </div>
          <div class="field secret-field">
            <label for="vless-key">Reality 私钥{{ isEdit ? '（留空保持不变）' : '' }}</label>
            <input
              id="vless-key"
              v-model="vlessPrivateKey"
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
                v-model="vlessServerName"
                type="text"
                placeholder="例如 www.example.com"
              >
            </div>
            <div class="field port-field">
              <label for="vless-server-port">握手端口</label>
              <input
                id="vless-server-port"
                v-model.number="vlessServerPort"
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
              v-model="vlessShortId"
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
              v-model="vlessAllowInsecure"
              label="允许不安全"
            />
          </div>
          <p class="field-hint">
            Server Name 为 Reality 伪装目标；公钥由私钥自动派生，无需填写。
          </p>
        </div>

        <div
          v-else-if="protocol === 'hysteria2'"
          class="settings-box"
        >
          <div class="section-label">
            Hysteria2 · TLS
          </div>
          <div class="form-row">
            <div class="field">
              <label for="hy2-server-name">TLS Server Name</label>
              <input
                id="hy2-server-name"
                v-model="tlsServerName"
                type="text"
                placeholder="例如 tls.example.com"
              >
            </div>
            <div class="field port-field">
              <label for="hy2-version">协议版本</label>
              <input
                id="hy2-version"
                :value="2"
                type="text"
                disabled
              >
            </div>
          </div>
          <div class="field">
            <label for="hy2-certificate">PEM 证书链{{ isEdit ? '（留空保持不变）' : '' }}</label>
            <textarea
              id="hy2-certificate"
              v-model="tlsCertificate"
              rows="5"
              :placeholder="isEdit ? '留空保持不变' : '-----BEGIN CERTIFICATE-----'"
            />
          </div>
          <div class="field">
            <label for="hy2-private-key">PEM 私钥{{ isEdit ? '（留空保持不变）' : '' }}</label>
            <textarea
              id="hy2-private-key"
              v-model="tlsPrivateKey"
              rows="5"
              :placeholder="isEdit ? '留空保持不变' : '-----BEGIN PRIVATE KEY-----'"
            />
          </div>
          <p class="field-hint">
            证书和私钥会加密保存，并由 Panel 以内联 TLS 配置下发 Agent；编辑时两个字段必须一起替换。
          </p>

          <div class="section-label">
            Hysteria2 · 带宽与混淆
          </div>
          <div class="form-row">
            <div class="field">
              <label for="hy2-up">上行带宽（Mbps）</label>
              <input
                id="hy2-up"
                v-model.number="hy2Up"
                type="number"
                min="0"
                placeholder="选填，留空表示不限制"
              >
            </div>
            <div class="field">
              <label for="hy2-down">下行带宽（Mbps）</label>
              <input
                id="hy2-down"
                v-model.number="hy2Down"
                type="number"
                min="0"
                placeholder="选填，留空表示不限制"
              >
            </div>
          </div>
          <div class="toggle-row">
            <div class="toggle-row-text">
              <span class="toggle-row-label">启用 Salamander 混淆</span>
              <span class="toggle-row-desc">客户端需同步填写相同的混淆密码</span>
            </div>
            <ToggleSwitch
              v-model="hy2ObfsOpen"
              label="启用混淆"
            />
          </div>
          <div class="form-row">
            <div class="field">
              <label for="hy2-obfs-type">混淆类型</label>
              <input
                id="hy2-obfs-type"
                :value="'salamander'"
                type="text"
                disabled
              >
            </div>
            <div class="field">
              <label for="hy2-obfs-password">obfs 混淆密码</label>
              <input
                id="hy2-obfs-password"
                v-model="hy2ObfsPassword"
                type="text"
                placeholder="选填，最长 64 字符"
              >
            </div>
          </div>
          <div class="field">
            <label for="hy2-hop-interval">端口跳跃 hop_interval</label>
            <input
              id="hy2-hop-interval"
              v-model="hy2HopInterval"
              type="text"
              placeholder="选填，如 30000-40000"
            >
          </div>
          <p class="field-hint hop-warning">
            端口跳跃仅影响订阅客户端，需在服务器上自行配置 NAT 端口转发，否则客户端无法连通。
          </p>
          <div class="toggle-row">
            <div class="toggle-row-text">
              <span class="toggle-row-label">允许不安全（allow_insecure）</span>
              <span class="toggle-row-desc">仅测试环境使用，生产环境请保持关闭</span>
            </div>
            <ToggleSwitch
              v-model="hy2AllowInsecure"
              label="允许不安全"
            />
          </div>
        </div>

        <div
          v-else-if="protocol === 'anytls'"
          class="settings-box"
        >
          <div class="section-label">
            AnyTLS · TLS
          </div>
          <div class="field">
            <label for="anytls-server-name">TLS Server Name</label>
            <input
              id="anytls-server-name"
              v-model="tlsServerName"
              type="text"
              placeholder="例如 tls.example.com"
            >
          </div>
          <div class="field">
            <label for="anytls-certificate">PEM 证书链{{ isEdit ? '（留空保持不变）' : '' }}</label>
            <textarea
              id="anytls-certificate"
              v-model="tlsCertificate"
              rows="5"
              :placeholder="isEdit ? '留空保持不变' : '-----BEGIN CERTIFICATE-----'"
            />
          </div>
          <div class="field">
            <label for="anytls-private-key">PEM 私钥{{ isEdit ? '（留空保持不变）' : '' }}</label>
            <textarea
              id="anytls-private-key"
              v-model="tlsPrivateKey"
              rows="5"
              :placeholder="isEdit ? '留空保持不变' : '-----BEGIN PRIVATE KEY-----'"
            />
          </div>
          <div class="toggle-row">
            <div class="toggle-row-text">
              <span class="toggle-row-label">允许不安全（allow_insecure）</span>
              <span class="toggle-row-desc">仅测试环境使用，生产环境请保持关闭</span>
            </div>
            <ToggleSwitch
              v-model="anytlsAllowInsecure"
              label="允许不安全"
            />
          </div>
          <div class="field">
            <label for="anytls-padding">padding_scheme（可选）</label>
            <textarea
              id="anytls-padding"
              v-model="anytlsPaddingScheme"
              rows="1"
              placeholder="每行或逗号分隔一个填充方案，留空使用默认"
            />
          </div>
          <p class="field-hint">
            用户 UUID 直接作为认证凭据；证书和私钥必须成对替换。
          </p>
        </div>

        <div
          v-else-if="protocol === 'snell'"
          class="settings-box"
        >
          <div class="section-label">
            Snell · v6 多用户
          </div>
          <div class="field">
            <label for="snell-psk">PSK{{ isEdit ? '（留空保持不变）' : '' }}</label>
            <input
              id="snell-psk"
              v-model="snellPSK"
              type="password"
              autocomplete="new-password"
              :placeholder="isEdit ? '留空保持不变' : '12-255 个字符的共享密钥'"
            >
          </div>
          <div class="field">
            <label id="snell-mode-label">mode（模式）</label>
            <AppSelect
              v-model="snellMode"
              :options="snellModeOptions"
              label="Snell 模式"
            />
          </div>
          <p class="protocol-note">
            Snell 仅支持 v6 多用户模式：每位授权用户持有独立的 userkey，流量按用户归属。订阅兼容性：mihomo 需较新内核（支持 v6 userkey）；Surge / Stash 不支持 userkey，无法使用本面板的 Snell 节点；sing-box 系客户端完全支持。
          </p>
        </div>

        <div
          v-else-if="protocol === 'http'"
          class="settings-box"
        >
          <div class="section-label">
            HTTP · 可选 TLS
          </div>
          <p class="protocol-note">
            明文 HTTP 代理无需任何设置；填写 TLS Server Name 与 PEM 证书/私钥后将以 HTTPS 代理运行。认证凭据由 Panel 为每个用户自动分配（u-&lt;id&gt; / UUID）。
          </p>
          <div class="field">
            <label for="http-server-name">TLS Server Name（可选）</label>
            <input
              id="http-server-name"
              v-model="tlsServerName"
              type="text"
              placeholder="留空则为明文 HTTP"
            >
          </div>
          <div class="field">
            <label for="http-certificate">PEM 证书链{{ isEdit ? '（留空保持不变）' : '' }}</label>
            <textarea
              id="http-certificate"
              v-model="tlsCertificate"
              rows="5"
              :placeholder="isEdit ? '留空保持不变' : '-----BEGIN CERTIFICATE-----'"
            />
          </div>
          <div class="field">
            <label for="http-private-key">PEM 私钥{{ isEdit ? '（留空保持不变）' : '' }}</label>
            <textarea
              id="http-private-key"
              v-model="tlsPrivateKey"
              rows="5"
              :placeholder="isEdit ? '留空保持不变' : '-----BEGIN PRIVATE KEY-----'"
            />
          </div>
          <div class="toggle-row">
            <div class="toggle-row-text">
              <span class="toggle-row-label">允许不安全（allow_insecure）</span>
              <span class="toggle-row-desc">仅测试环境使用，生产环境请保持关闭</span>
            </div>
            <ToggleSwitch
              v-model="httpAllowInsecure"
              label="允许不安全"
            />
          </div>
          <p class="field-hint">
            证书和私钥会加密保存并由 Panel 以内联 TLS 配置下发 Agent；启用 TLS 后经 UI 无法退回明文，编辑时两个字段必须一起替换。
          </p>
        </div>

        <div
          v-else-if="protocol === 'socks'"
          class="settings-box"
        >
          <div class="section-label">
            SOCKS5
          </div>
          <p class="protocol-note">
            SOCKS5 节点无需协议设置，Panel 会为每个用户自动分配独立的用户名和密码进行鉴权，并按用户归属流量与设备。
          </p>
        </div>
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

.advanced-toggle {
  display: flex;
  width: 100%;
  min-height: 38px;
  align-items: center;
  gap: var(--spacing-sm);
  padding: 0 12px;
  border: 1px solid var(--color-border);
  border-radius: var(--radius-md);
  background: var(--color-surface-muted);
  color: var(--color-text);
  font-size: 13px;
  font-weight: 580;
  text-align: left;
  cursor: pointer;
  transition: border-color 0.14s ease;
}

.advanced-toggle:hover {
  border-color: var(--color-border-strong);
}

.advanced-summary {
  margin-left: auto;
  color: var(--color-text-secondary);
  font-size: 12px;
  font-weight: 400;
}

.advanced-chevron {
  flex: none;
  color: var(--color-text-secondary);
  transition: transform 0.15s ease;
}

.advanced-chevron.open {
  transform: rotate(180deg);
}

.advanced-fields {
  display: flex;
  flex-direction: column;
  gap: 12px;
  padding: 14px;
  border: 1px solid var(--color-border);
  border-radius: var(--radius-md);
  background: var(--color-surface-muted);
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

.step-title span,
.protocol-note,
.reality-actions p,
.public-key > span {
  color: var(--color-text-secondary);
  font-size: 12px;
}

.section-label {
  font-size: 11.5px;
  font-weight: 600;
  color: var(--color-text-secondary);
  text-transform: uppercase;
  letter-spacing: 0.04em;
}

.protocol-note,
.reality-actions p {
  margin: 0;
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

.public-key :deep(.copy-text) {
  justify-content: space-between;
}

.settings-box {
  display: flex;
  flex-direction: column;
  gap: 12px;
  border: 1px solid var(--color-border);
  border-radius: var(--radius-md);
  padding: 14px 16px;
  background: var(--color-surface-muted);
}

.port-field {
  flex: 0 1 110px !important;
}

.rate-field {
  flex: 0 1 96px !important;
}

.status-field {
  flex: 0 1 150px !important;
}

.status-toggle {
  padding: 0 var(--spacing-sm);
  min-height: var(--control-height);
  border-top: 0;
  border-radius: var(--radius-sm);
}

.status-toggle .toggle-row-label {
  font-weight: 400;
  color: var(--color-text-secondary);
  font-size: var(--font-size-sm);
}

.method-field {
  max-width: 360px;
}

.field-hint {
  margin: 0;
  color: var(--color-text-secondary);
  font-size: 11.5px;
  line-height: 1.5;
}

.hop-warning,
.field-warning {
  padding: var(--spacing-sm);
  border: 1px solid var(--color-warning-border);
  border-radius: var(--radius-md);
  background: var(--color-warning-soft);
  color: var(--color-warning);
}

.chain-entry-field {
  margin-top: var(--spacing-sm);
  padding-top: var(--spacing-sm);
  border-top: 1px dashed var(--color-border);
}

.public-key :deep(.value) {
  font-size: var(--font-size-sm);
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
  .form-row,
  .reality-actions {
    align-items: stretch;
    flex-direction: column;
  }

  .port-field,
  .status-field,
  .rate-field,
  .method-field {
    flex-basis: auto !important;
    max-width: none;
  }

  .settings-box {
    padding: 12px;
  }

  .advanced-summary {
    display: none;
  }
}
</style>
