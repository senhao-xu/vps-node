<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { createNode, getNode, updateNode } from '@/api/nodes'
import { errorMessage } from '@/api/http'
import { fetchAllPages } from '@/api/pagination'
import { listServers } from '@/api/servers'
import type {
  Hy2HopMode,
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
import LoadingSpinner from '@/components/ui/LoadingSpinner.vue'
import AnytlsSection from '@/components/node-form/AnytlsSection.vue'
import CertificatePicker from '@/components/node-form/CertificatePicker.vue'
import Hysteria2Section from '@/components/node-form/Hysteria2Section.vue'
import HttpSection from '@/components/node-form/HttpSection.vue'
import NodeBasicFields from '@/components/node-form/NodeBasicFields.vue'
import StreamSection from '@/components/node-form/StreamSection.vue'
import RealitySection from '@/components/node-form/RealitySection.vue'
import ShadowsocksSection from '@/components/node-form/ShadowsocksSection.vue'
import SnellSection from '@/components/node-form/SnellSection.vue'
import SocksSection from '@/components/node-form/SocksSection.vue'
import {
  normaliseOptionalNonNegativeInt,
  normaliseServerPort,
  validateNodeForm,
} from '@/components/node-form/validation'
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
    presetServer?: Server
    node?: NodeBrief | null
  }>(),
  { node: null, serverId: undefined, presetServer: undefined },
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

const network = ref('tcp')
const networkPath = ref('/')
const networkHost = ref('')
const serviceName = ref('')
const vlessMode = ref(2)
const tlsVision = ref(false)
const vmessTLS = ref(true)
const streamAllowInsecure = ref(false)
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
const hy2HopOpen = ref(false)
const hy2HopMode = ref<Hy2HopMode>('auto')
const hy2HopInterval = ref('')
const hy2AllowInsecure = ref(false)

const anytlsPaddingScheme = ref('')
const anytlsAllowInsecure = ref(false)

const snellPSK = ref('')
const snellMode = ref<SnellMode>('default')

const tlsServerName = ref('')
const tlsCertificate = ref('')
const tlsPrivateKey = ref('')
const selectedCertificateId = ref<number | null>(null)
const boundCertId = ref<number | null>(null)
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
  if (props.presetServer?.id === id) return props.presetServer
  return servers.value.find((server) => server.id === id) ?? null
})
const serverV4 = computed(() => (selectedServer.value ? selectedServer.value.ip || selectedServer.value.observed_ip : ''))

/**
 * The server owning the node being edited: seeded from the list row, then
 * refreshed by the detail response.
 */
const nodeServer = ref<ServerRef | null>(null)

// 节点所在服务器的 HY2 端口转发管理方式；创建时取表单所选服务器。
const activeServer = computed<ServerRef | null>(() => (
  isEdit.value ? nodeServer.value : selectedServer.value
))
const serverHy2Backend = computed(() => activeServer.value?.hy2_backend)

watch(serverHy2Backend, (next, prev) => {
  // 创建节点时从 manual 服务器切到自动/指定后端服务器，若已手填范围则转为 custom，避免被锁为“已分配范围”。
  if (!isEdit.value && prev === 'manual' && next !== 'manual' && hy2HopMode.value === 'auto' && hy2HopInterval.value) {
    hy2HopMode.value = 'custom'
  }
})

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

let sessionSeq = 0
let detailSeq = 0

watch(
  () => props.open,
  (open) => {
    sessionSeq += 1
    detailSeq += 1
    loadingDetail.value = false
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
    detailLoaded.value = false
    originalSettings.value = null
    if (isEdit.value && props.node) {
      void loadNodeDetail(props.node.id)
    } else if (props.presetServer && props.presetServer.id === props.serverId) {
      address.value = serverV4.value
    } else {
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
  network.value = 'tcp'
  networkPath.value = '/'
  networkHost.value = ''
  serviceName.value = ''
  vlessMode.value = 2
  tlsVision.value = false
  vmessTLS.value = true
  streamAllowInsecure.value = false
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
  hy2HopOpen.value = false
  hy2HopMode.value = 'auto'
  hy2HopInterval.value = ''
  hy2AllowInsecure.value = false
  anytlsPaddingScheme.value = ''
  anytlsAllowInsecure.value = false
  snellPSK.value = ''
  snellMode.value = 'default'
  tlsServerName.value = ''
  tlsCertificate.value = ''
  tlsPrivateKey.value = ''
  selectedCertificateId.value = null
  boundCertId.value = null
  httpAllowInsecure.value = false
  // SOCKS5 无协议设置状态，无需额外重置。
}

/**
 * Every protocol-scoped field value, in a fixed order. A detail response that
 * lands after the user edited any of these fields must leave those edits
 * alone, so `loadNodeDetail` compares this snapshot before applying settings.
 */
function protocolFieldValues(): unknown[] {
  return [
    ssCipher.value,
    network.value,
    networkPath.value,
    networkHost.value,
    serviceName.value,
    vlessMode.value,
    tlsVision.value,
    vmessTLS.value,
    streamAllowInsecure.value,
    vlessPrivateKey.value,
    vlessPublicKey.value,
    vlessShortId.value,
    vlessServerName.value,
    vlessServerPort.value,
    vlessAllowInsecure.value,
    hy2Up.value,
    hy2Down.value,
    hy2ObfsOpen.value,
    hy2ObfsPassword.value,
    hy2HopOpen.value,
    hy2HopMode.value,
    hy2HopInterval.value,
    hy2AllowInsecure.value,
    anytlsPaddingScheme.value,
    anytlsAllowInsecure.value,
    snellPSK.value,
    snellMode.value,
    tlsServerName.value,
    tlsCertificate.value,
    tlsPrivateKey.value,
    httpAllowInsecure.value,
  ]
}

function applyNodeSettings(settings: NodeSettings) {
  boundCertId.value = typeof settings.cert_id === 'number' && settings.cert_id > 0 ? settings.cert_id : null
  if (isStream.value) {
    network.value = settings.network || 'tcp'
    const options = settings.network_settings
    if (network.value === 'grpc') serviceName.value = String(options?.service_name ?? '')
    if (network.value === 'ws' || network.value === 'httpupgrade') {
      networkPath.value = String(options?.path || '/')
      networkHost.value = String(options?.host ?? '')
    }
    vlessMode.value = typeof settings.tls === 'number' ? settings.tls : 2
    tlsVision.value = vlessMode.value === 1 && settings.flow === 'xtls-rprx-vision'
    vmessTLS.value = typeof settings.tls === 'object'
    if (usesStreamTLS.value) {
      const tls = typeof settings.tls === 'object' ? settings.tls : settings.tls_settings
      tlsServerName.value = String(tls?.server_name ?? '')
      streamAllowInsecure.value = tls?.allow_insecure === true
    }
  }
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
    const storedHopInterval = settings.hop_interval ?? ''
    hy2HopMode.value = settings.hop_mode ?? 'auto'
    hy2HopInterval.value = storedHopInterval
    hy2HopOpen.value = storedHopInterval !== '' || settings.hop_mode === 'auto'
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
  const fieldsBeforeLoad = protocolFieldValues()
  loadingDetail.value = true
  try {
    const detail = await getNode(nodeId)
    if (seq !== detailSeq || session !== sessionSeq || !props.open || props.node?.id !== nodeId) return
    nodeServer.value = detail.server
    originalSettings.value = detail.settings ?? null
    const editedWhileLoading = protocolFieldValues().some((value, index) => value !== fieldsBeforeLoad[index])
    if (detail.settings && protocol.value === detail.protocol && !editedWhileLoading) {
      applyNodeSettings(detail.settings)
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
  servers.value = []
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

const isStream = computed(() => ['vless', 'trojan', 'vmess', 'naive'].includes(protocol.value))
const usesStreamTLS = computed(() => {
  if (protocol.value === 'vless') return vlessMode.value === 1
  if (protocol.value === 'vmess') return vmessTLS.value
  return protocol.value === 'trojan' || protocol.value === 'naive'
})
const needsStreamSettings = computed(() => {
  if (needsNewSettings.value) return true
  const storedTLS = originalSettings.value?.tls
  if (protocol.value === 'vless') return vlessMode.value !== (storedTLS ?? 2)
  return protocol.value === 'vmess' && vmessTLS.value && typeof storedTLS !== 'object'
})
const needsHttpTLS = computed(() => needsNewSettings.value || typeof originalSettings.value?.tls !== 'object')

function parseList(raw: string): string[] {
  return raw
    .split(/[,，\s]+/)
    .map((item) => item.trim())
    .filter((item) => item.length > 0)
}

const tagsPayload = computed(() => parseList(tags.value))

const submittedHopMode = computed<Hy2HopMode>(() => {
  if (!hy2HopOpen.value) return 'manual'
  if (serverHy2Backend.value !== 'manual') return hy2HopMode.value

  // 服务器临时改为手动管理时，保留已有节点的托管方式，直到用户修改范围或关闭跳跃。
  const saved = originalSettings.value
  const range = hy2HopInterval.value.trim()
  if (needsNewSettings.value || range !== (saved?.hop_interval ?? '')) return 'manual'
  if (!range && status.value !== 'disabled') return 'manual'
  return saved?.hop_mode ?? 'manual'
})

const settingsPayload = computed<NodeSettingsInput | undefined>(() => {
  if (isEdit.value && !detailLoaded.value) return undefined
  const payload: NodeSettingsInput = {}
  if (protocol.value === 'shadowsocks') {
    payload.cipher = ssCipher.value
  } else if (isStream.value) {
    payload.network = network.value
    if (network.value === 'ws' || network.value === 'httpupgrade') {
      payload.network_settings = { path: networkPath.value.trim() || '/', host: networkHost.value.trim() }
    } else if (network.value === 'grpc') {
      payload.network_settings = { service_name: serviceName.value.trim() }
    }
    if (protocol.value === 'vless') {
      payload.tls = vlessMode.value
      if (vlessMode.value === 1) {
        payload.flow = tlsVision.value && network.value === 'tcp' ? 'xtls-rprx-vision' : ''
      }
    }
    if (usesStreamTLS.value) {
      const tls: TLSSettingsInput = { server_name: tlsServerName.value.trim() }
      if (protocol.value !== 'naive') tls.allow_insecure = streamAllowInsecure.value
      if (protocol.value === 'vless') payload.tls_settings = tls
      else payload.tls = tls
      if (tlsCertificate.value) payload.certificate = tlsCertificate.value
      if (tlsPrivateKey.value) payload.private_key = tlsPrivateKey.value
    } else if (protocol.value === 'vmess') {
      payload.tls = { server_name: '' }
    } else if (protocol.value === 'vless' && vlessMode.value === 2) {
      const reality: RealitySettingsInput = {}
      if (vlessServerName.value.trim()) reality.server_name = vlessServerName.value.trim()
      const serverPort = normaliseServerPort(vlessServerPort.value)
      if (serverPort.value !== null) reality.server_port = serverPort.value
      reality.short_id = vlessShortId.value.trim()
      if (vlessPublicKey.value && !vlessPrivateKey.value) reality.public_key = vlessPublicKey.value
      reality.allow_insecure = vlessAllowInsecure.value
      if (Object.keys(reality).length > 0) payload.reality_settings = reality
      if (vlessPrivateKey.value) payload.private_key = vlessPrivateKey.value
    }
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

    // 关闭跳跃显式提交 manual + 空范围，确保后端清理已保存的转发配置。
    payload.hop_mode = submittedHopMode.value
    payload.hop_interval = hy2HopOpen.value ? hy2HopInterval.value.trim() : ''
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
    // Optional TLS. When TLS fields are cleared on an existing HTTP+TLS node,
    // explicitly submit an empty server_name so the backend clears stored TLS
    // config and certificate material.
    if (tlsServerName.value.trim() || tlsCertificate.value || tlsPrivateKey.value || hasSelectedCert.value) {
      const tls: TLSSettingsInput = {}
      if (tlsServerName.value.trim()) tls.server_name = tlsServerName.value.trim()
      tls.allow_insecure = httpAllowInsecure.value
      payload.tls = tls
      if (tlsCertificate.value) payload.certificate = tlsCertificate.value
      if (tlsPrivateKey.value) payload.private_key = tlsPrivateKey.value
    } else if (isEdit.value && originalSettings.value?.tls) {
      payload.tls = { server_name: '' }
    }
  } else if (protocol.value === 'socks') {
    // SOCKS5 has no protocol-specific fields.
  }
  if (Object.keys(payload).length === 0) {
    return protocol.value === 'http' || protocol.value === 'socks' ? {} : undefined
  }
  return payload
})

const supportsTLSCert = computed(
  () =>
    protocol.value === 'hysteria2' ||
    protocol.value === 'anytls' ||
    protocol.value === 'http' ||
    (isStream.value && usesStreamTLS.value),
)
const hasSelectedCert = computed(
  () => supportsTLSCert.value && selectedCertificateId.value !== null && selectedCertificateId.value > 0,
)

watch(supportsTLSCert, (supported) => {
  if (!supported) selectedCertificateId.value = null
})

function onCertificateSelected(payload: { id: number | null; domains: string[] }) {
  selectedCertificateId.value = payload.id
  if (payload.id) {
    tlsCertificate.value = ''
    tlsPrivateKey.value = ''
    if (tlsServerName.value.trim() === '') {
      const exactDomain = payload.domains.find((d) => d && !d.startsWith('*.'))
      if (exactDomain) tlsServerName.value = exactDomain
    }
  }
}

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
    serverHy2Backend: serverHy2Backend.value,
    ssCipher: ssCipher.value,
    needsNewSettings: isStream.value
      ? needsStreamSettings.value
      : protocol.value === 'http'
        ? needsHttpTLS.value
        : needsNewSettings.value,
    network: network.value,
    networkHost: networkHost.value,
    networkPath: networkPath.value,
    serviceName: serviceName.value,
    vlessMode: vlessMode.value,
    usesStreamTLS: usesStreamTLS.value,
    vlessPrivateKey: vlessPrivateKey.value,
    vlessServerName: vlessServerName.value,
    vlessServerPort: vlessServerPort.value,
    vlessShortId: vlessShortId.value,
    hy2Up: hy2Up.value,
    hy2Down: hy2Down.value,
    hy2ObfsPassword: hy2ObfsPassword.value,
    hy2HopOpen: hy2HopOpen.value,
    hy2HopMode: submittedHopMode.value,
    hy2HopInterval: hy2HopInterval.value,
    tlsServerName: tlsServerName.value,
    tlsCertificate: hasSelectedCert.value ? 'CERT_VAULT' : tlsCertificate.value,
    tlsPrivateKey: hasSelectedCert.value ? 'CERT_VAULT' : tlsPrivateKey.value,
    snellPSK: snellPSK.value,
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

async function submit() {
  if (loadingDetail.value || submitting.value) return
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
        ...(hasSelectedCert.value ? { certificate_id: selectedCertificateId.value! } : {}),
        status: status.value,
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
        ...(hasSelectedCert.value ? { certificate_id: selectedCertificateId.value! } : {}),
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
    @close="!submitting && emit('close')"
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
        />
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

        <fieldset
          class="protocol-fields"
          :disabled="loadingDetail || submitting"
        >
          <legend class="visually-hidden">
            协议配置
          </legend>

          <div
            v-if="loadingDetail"
            class="detail-loading"
          >
            <LoadingSpinner size="sm" />
            <span>正在加载节点配置…</span>
          </div>

          <CertificatePicker
            v-if="supportsTLSCert"
            :model-value="selectedCertificateId"
            :bound-cert-id="boundCertId"
            @select="onCertificateSelected"
          />

          <ShadowsocksSection
            v-if="protocol === 'shadowsocks'"
            v-model:cipher="ssCipher"
          />

          <StreamSection
            v-else-if="isStream"
            v-model:allow-insecure="streamAllowInsecure"
            v-model:certificate="tlsCertificate"
            v-model:host="networkHost"
            v-model:network="network"
            v-model:path="networkPath"
            v-model:private-key="tlsPrivateKey"
            v-model:server-name="tlsServerName"
            v-model:service-name="serviceName"
            v-model:vision="tlsVision"
            v-model:vless-mode="vlessMode"
            v-model:vmess-tls="vmessTLS"
            :is-edit="!needsStreamSettings"
            :protocol="protocol"
            :uses-tls="usesStreamTLS"
          />

          <RealitySection
            v-if="protocol === 'vless' && vlessMode === 2"
            v-model:allow-insecure="vlessAllowInsecure"
            v-model:private-key="vlessPrivateKey"
            v-model:public-key="vlessPublicKey"
            v-model:server-name="vlessServerName"
            v-model:server-port="vlessServerPort"
            v-model:short-id="vlessShortId"
            :is-edit="!needsStreamSettings"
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
            v-model:hop-mode="hy2HopMode"
            v-model:hop-open="hy2HopOpen"
            v-model:obfs-open="hy2ObfsOpen"
            v-model:obfs-password="hy2ObfsPassword"
            v-model:private-key="tlsPrivateKey"
            v-model:server-name="tlsServerName"
            v-model:up="hy2Up"
            :is-edit="!needsNewSettings"
            :node-id="props.node?.id"
            :port="port"
            :server-hy2-backend="serverHy2Backend"
            :hy2-status="activeServer?.hy2_status"
          />

          <AnytlsSection
            v-else-if="protocol === 'anytls'"
            v-model:allow-insecure="anytlsAllowInsecure"
            v-model:certificate="tlsCertificate"
            v-model:padding-scheme="anytlsPaddingScheme"
            v-model:private-key="tlsPrivateKey"
            v-model:server-name="tlsServerName"
            :is-edit="!needsNewSettings"
          />

          <SnellSection
            v-else-if="protocol === 'snell'"
            v-model:mode="snellMode"
            v-model:psk="snellPSK"
            :is-edit="!needsNewSettings"
          />

          <HttpSection
            v-else-if="protocol === 'http'"
            v-model:allow-insecure="httpAllowInsecure"
            v-model:certificate="tlsCertificate"
            v-model:private-key="tlsPrivateKey"
            v-model:server-name="tlsServerName"
            :is-edit="!needsHttpTLS"
          />

          <SocksSection
            v-else-if="protocol === 'socks'"
          />
        </fieldset>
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

.protocol-fields {
  display: flex;
  flex-direction: column;
  gap: 12px;
  min-width: 0;
  margin: 0;
  padding: 0;
  border: 0;
}

.visually-hidden {
  position: absolute;
  width: 1px;
  height: 1px;
  padding: 0;
  margin: -1px;
  overflow: hidden;
  clip: rect(0 0 0 0);
  white-space: nowrap;
  border: 0;
}

@media (max-width: 560px) {
  .settings-box {
    padding: 12px;
  }
}
</style>
