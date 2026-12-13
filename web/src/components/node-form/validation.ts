import { SHADOWSOCKS_METHODS } from '@/utils/labels'
import type { EgressPolicy, Protocol } from '@/api/types'
import type { ChainMode } from './types'

/**
 * Plain-value snapshot of the node form, assembled by NodeFormDialog.vue
 * inside its `validationMessage` computed at the exact moment the dialog
 * validates (dialog submit). Field order here mirrors the dialog's state
 * declarations so the mapping is easy to audit.
 */
export type NodeFormValidationSnapshot = {
  isEdit: boolean
  detailLoaded: boolean
  serverId: number | undefined
  serverChoice: number | null
  name: string
  address: string
  ipv6Enabled: boolean
  ipv6Address: string
  port: number | null
  rate: number | null
  tags: string[]
  protocol: Protocol
  ssCipher: string
  needsNewSettings: boolean
  vlessPrivateKey: string
  vlessServerName: string
  vlessServerPort: string | number | null
  vlessShortId: string
  hy2Up: number | null
  hy2Down: number | null
  hy2ObfsPassword: string
  hy2HopInterval: string
  tlsServerName: string
  tlsCertificate: string
  tlsPrivateKey: string
  snellPSK: string
  chainMode: ChainMode
  chainNodeId: number | null
  chainCustomNodeId: number | null
  chainCustomEntryKey: string
  chainWarpAccountId?: number | null
  egressPolicy?: EgressPolicy
  /** `customSourcesLoaded && !customSources.some(...)` — precomputed by the dialog. */
  customSourceMissing: boolean
  storedEntryUnsupported: boolean
}

/**
 * Reality handshake port. `present: false` means the field was left blank, so an
 * edit keeps the stored value and a create falls back to the panel default.
 * `value: null` with `present: true` is malformed input.
 */
export function normaliseServerPort(raw: string | number | null): { present: boolean; value: number | null } {
  if (raw === null || raw === '') return { present: false, value: null }
  const value = typeof raw === 'number' ? raw : Number(raw)
  return { present: true, value: Number.isInteger(value) ? value : null }
}

export function normaliseOptionalNonNegativeInt(raw: number | string | null): {
  present: boolean
  value: number | null
} {
  if (raw === null || raw === '') return { present: false, value: null }
  if (typeof raw === 'string' && raw.trim() === '') return { present: false, value: null }
  const value = typeof raw === 'number' ? raw : Number(raw)
  return { present: true, value: Number.isInteger(value) && value >= 0 ? value : null }
}

/**
 * Returns the first validation problem in the dialog's fixed check order,
 * or '' when the form is submittable. Kept byte-for-byte equivalent to the
 * dialog's original inline rule set (same texts, same ordering).
 */
export function validateNodeForm(form: NodeFormValidationSnapshot): string {
  if (form.isEdit && !form.detailLoaded) return '节点详情尚未加载完成，请稍后重试'
  if (!form.isEdit && form.serverId === undefined && form.serverChoice === null) {
    return '请选择服务器'
  }
  if (!form.name.trim()) return '请填写节点名称'
  if (!form.address.trim()) return '请填写节点地址'
  if (form.address.trim().length > 255) return '节点地址最长 255 个字符'
  const ipv6 = form.ipv6Address.trim()
  if (form.ipv6Enabled && !ipv6) return '启用 IPv6 入口后请填写 IPv6 地址'
  if (ipv6.length > 255) return 'IPv6 地址最长 255 个字符'
  const portValue = form.port
  if (portValue === null || !Number.isInteger(portValue) || portValue < 1 || portValue > 65535) {
    return '端口必须是 1-65535 的整数'
  }
  const rateValue = form.rate
  if (rateValue === null || Number.isNaN(rateValue) || rateValue <= 0) {
    return '流量倍率必须是大于 0 的数字'
  }
  if (form.tags.length > 20) return '标签最多 20 个'
  if (form.tags.some((tag) => tag.length > 32)) return '每个标签最长 32 个字符'

  if (form.protocol === 'shadowsocks') {
    if (!SHADOWSOCKS_METHODS.some((method) => method === form.ssCipher)) {
      return '请选择受支持的加密方式'
    }
  } else if (form.protocol === 'vless') {
    if (form.needsNewSettings && !form.vlessPrivateKey) return '请生成或填写 Reality 私钥'
    if (form.needsNewSettings && !form.vlessServerName.trim()) return '请填写 Reality Server Name'
    if (form.vlessPrivateKey && !/^[A-Za-z0-9_-]{43}$/.test(form.vlessPrivateKey)) {
      return 'Reality 私钥格式不正确'
    }
    const serverPort = normaliseServerPort(form.vlessServerPort)
    if (
      serverPort.present &&
      (serverPort.value === null || serverPort.value < 1 || serverPort.value > 65535)
    ) {
      return 'Reality 端口必须是 1-65535 的整数'
    }
    if (form.vlessShortId && !/^(?:[0-9a-fA-F]{2}){0,8}$/.test(form.vlessShortId)) {
      return 'Short ID 必须是偶数长度且不超过 16 位的十六进制字符'
    }
  } else if (form.protocol === 'hysteria2') {
    for (const raw of [form.hy2Up, form.hy2Down]) {
      const parsed = normaliseOptionalNonNegativeInt(raw)
      if (parsed.present && parsed.value === null) {
        return '带宽必须是非负整数'
      }
    }
    if (form.hy2ObfsPassword.length > 64) return 'obfs 混淆密码最长 64 个字符'
    const hop = form.hy2HopInterval.trim()
    if (hop) {
      const match = /^(\d+)-(\d+)$/.exec(hop)
      if (!match) return '端口跳跃格式应为 start-end，例如 30000-40000'
      const start = Number(match[1])
      const end = Number(match[2])
      if (start < 1 || end > 65535 || start > end) {
        return '端口跳跃范围必须在 1-65535 之间且起始端口不大于结束端口'
      }
    }
    if (form.needsNewSettings && !form.tlsServerName.trim()) return '请填写 Hysteria2 Server Name'
    if (form.needsNewSettings && (!form.tlsCertificate || !form.tlsPrivateKey)) {
      return '请填写 Hysteria2 PEM 证书链和私钥'
    }
    if ((form.tlsCertificate && !form.tlsPrivateKey) || (!form.tlsCertificate && form.tlsPrivateKey)) {
      return '证书链和私钥必须成对提交'
    }
    if (form.tlsServerName.trim() && !/^[A-Za-z0-9.-]+$/.test(form.tlsServerName.trim())) {
      return 'Server Name 格式不正确'
    }
  } else if (form.protocol === 'anytls') {
    if (form.needsNewSettings && !form.tlsServerName.trim()) return '请填写 AnyTLS Server Name'
    if (form.needsNewSettings && (!form.tlsCertificate || !form.tlsPrivateKey)) {
      return '请填写 AnyTLS PEM 证书链和私钥'
    }
    if ((form.tlsCertificate && !form.tlsPrivateKey) || (!form.tlsCertificate && form.tlsPrivateKey)) {
      return '证书链和私钥必须成对提交'
    }
    if (form.tlsServerName.trim() && !/^[A-Za-z0-9.-]+$/.test(form.tlsServerName.trim())) {
      return 'Server Name 格式不正确'
    }
  } else if (form.protocol === 'snell') {
    if (form.needsNewSettings && !form.snellPSK) return '请填写 Snell PSK'
    if (form.snellPSK && (form.snellPSK.length < 12 || form.snellPSK.length > 255)) {
      return 'PSK 长度必须为 12-255 个字符'
    }
  } else if (form.protocol === 'http') {
    // Optional TLS: all fields empty means a plaintext HTTP proxy; otherwise
    // the server name must be well-formed and certificate/private key paired.
    if (form.needsNewSettings && form.tlsServerName.trim() && (!form.tlsCertificate || !form.tlsPrivateKey)) {
      return '请填写 HTTP PEM 证书链和私钥'
    }
    if (
      form.needsNewSettings &&
      !form.tlsServerName.trim() &&
      (form.tlsCertificate || form.tlsPrivateKey)
    ) {
      return '请填写 HTTP TLS Server Name'
    }
    if (
      (form.tlsCertificate && !form.tlsPrivateKey) ||
      (!form.tlsCertificate && form.tlsPrivateKey)
    ) {
      return '证书链和私钥必须成对提交'
    }
    if (form.tlsServerName.trim() && !/^[A-Za-z0-9.-]+$/.test(form.tlsServerName.trim())) {
      return 'Server Name 格式不正确'
    }
  } else if (form.protocol === 'socks') {
    // SOCKS5 无协议设置，端口/地址等通用校验已在上方处理。
  }

  if (form.chainMode === 'managed') {
    if (form.chainNodeId === null) return '请选择出站节点'
  } else if (form.chainMode === 'custom') {
    if (form.chainCustomNodeId === null) return '请选择自定义线路来源'
    if (form.customSourceMissing) return '所选自定义来源不可用，请重新选择'
    if (!form.chainCustomEntryKey) return '请选择自定义线路'
    if (form.storedEntryUnsupported) return '该线路类型不支持作为出口，请重新选择'
  } else if (form.chainMode === 'warp') {
    if (form.chainWarpAccountId == null) return '请选择 WARP 账户'
    const rules = form.egressPolicy?.rules ?? []
    for (let i = 0; i < rules.length; i++) {
      const rule = rules[i]
      const hasMatcher =
        rule.domains_suffix.length > 0 ||
        rule.rule_sets.length > 0 ||
        rule.geoip.length > 0 ||
        rule.ip_cidr.length > 0 ||
        rule.ip_is_private
      if (!hasMatcher) return `第 ${i + 1} 条分流规则至少需要配置一项匹配条件`
    }
  }
  return ''
}
