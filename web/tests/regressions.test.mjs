import assert from 'node:assert/strict'
import { Buffer } from 'node:buffer'
import { execFileSync } from 'node:child_process'
import { readFileSync, mkdtempSync, writeFileSync, rmSync, existsSync } from 'node:fs'
import { tmpdir } from 'node:os'
import { join } from 'node:path'
import { test } from 'node:test'
import { URL } from 'node:url'
import ts from 'typescript'
import { computed, effectScope, reactive, ref, shallowRef, toRaw, watch } from 'vue'

function component(t, name, input, mocks, expose) {
  const sourceFile = readFileSync(new URL(`../src/components/${name}.vue`, import.meta.url), 'utf8')
  let source = sourceFile.match(/<script setup lang="ts">([\s\S]*?)<\/script>/)[1]
  const ast = ts.createSourceFile(`${name}.ts`, source, ts.ScriptTarget.Latest, true, ts.ScriptKind.TS)
  for (const node of [...ast.statements].reverse()) {
    if (ts.isImportDeclaration(node)) source = source.slice(0, node.getFullStart()) + source.slice(node.end)
  }
  const props = reactive(input)
  const emitted = []
  const env = {
    computed, ref, watch,
    onBeforeUnmount: fn => t.after(fn),
    onUnmounted: fn => t.after(fn),
    defineProps: () => props,
    defineEmits: () => (...args) => emitted.push(args),
    withDefaults: (value, defaults) => {
      for (const [key, fallback] of Object.entries(defaults)) {
        if (value[key] === undefined) value[key] = fallback
      }
      return value
    },
    errorMessage: err => String(err),
    ...mocks,
  }
  const js = ts.transpileModule(`${source}\nreturn {${expose.join(',')}}`, {
    compilerOptions: { target: ts.ScriptTarget.ES2022, module: ts.ModuleKind.CommonJS },
  }).outputText
  const scope = effectScope()
  t.after(() => scope.stop())
  const api = scope.run(() => new Function(...Object.keys(env), js)(...Object.values(env)))
  return { ...api, props, emitted }
}

function deferred() {
  let resolve, reject
  const promise = new Promise((yes, no) => { resolve = yes; reject = no })
  return { promise, resolve, reject }
}

function shareDialog(t, qr = async link => `qr:${link}`) {
  const requests = []
  const api = component(t, 'NodeShareDialog', { open: true, node: { id: 17 } }, {
    getNodeShare(nodeId, userId) {
      const pending = deferred()
      requests.push({ nodeId, userId, ...pending })
      return pending.promise
    },
    toDataURL: qr,
    listUsers: async () => ({ items: [] }),
  }, ['selectUser', 'share', 'qrUrls', 'shareError', 'loadingShare', 'selectedUserId'])
  return { ...api, requests }
}

const alice = { id: 1, username: 'alice' }
const bob = { id: 2, username: 'bob' }
const result = (userId, nodeId = 17) => ({ node_id: nodeId, user_id: userId, authorized: true, links: [`credential-${userId}`] })

test('late share response cannot overwrite the selected user', async t => {
  const ui = shareDialog(t)
  const first = ui.selectUser(alice)
  const second = ui.selectUser(bob)
  ui.requests[1].resolve(result(2))
  await second
  ui.requests[0].resolve(result(1))
  await first
  assert.equal(ui.selectedUserId.value, 2)
  assert.equal(ui.share.value.user_id, 2)
  assert.deepEqual(ui.qrUrls.value, ['qr:credential-2'])
})

test('late QR generation cannot overwrite the selected user', async t => {
  const qr = deferred()
  const started = deferred()
  const ui = shareDialog(t, link => {
    if (link === 'credential-1') { started.resolve(); return qr.promise }
    return Promise.resolve(`qr:${link}`)
  })
  const first = ui.selectUser(alice)
  ui.requests[0].resolve(result(1))
  await started.promise
  const second = ui.selectUser(bob)
  ui.requests[1].resolve(result(2))
  await second
  qr.resolve('qr:credential-1')
  await first
  assert.equal(ui.share.value.user_id, 2)
  assert.deepEqual(ui.qrUrls.value, ['qr:credential-2'])
})

test('stale error and finally leave the newer request loading', async t => {
  const ui = shareDialog(t)
  const first = ui.selectUser(alice)
  const second = ui.selectUser(bob)
  ui.requests[0].reject(new Error('old request failed'))
  await first
  assert.equal(ui.shareError.value, '')
  assert.equal(ui.loadingShare.value, true)
  ui.requests[1].resolve(result(2))
  await second
  assert.equal(ui.loadingShare.value, false)
})

test('closing and reopening invalidates even a request for the same user', async t => {
  const ui = shareDialog(t)
  const first = ui.selectUser(alice)
  ui.props.open = false
  ui.props.open = true
  const second = ui.selectUser(alice)
  ui.requests[0].resolve(result(1))
  await first
  assert.equal(ui.share.value, null)
  assert.equal(ui.loadingShare.value, true)
  ui.requests[1].resolve(result(1))
  await second
  assert.equal(ui.share.value.user_id, 1)
})

test('changing the node invalidates pending credentials', async t => {
  const ui = shareDialog(t)
  const first = ui.selectUser(alice)
  ui.props.node = { id: 18 }
  ui.requests[0].resolve(result(1))
  await first
  assert.equal(ui.share.value, null)
  assert.equal(ui.selectedUserId.value, null)
  const second = ui.selectUser(alice)
  assert.equal(ui.requests[1].nodeId, 18)
  ui.requests[1].resolve(result(1, 18))
  await second
  assert.equal(ui.share.value.node_id, 18)
})

// NodeDetailPage polls the detail every 10s. Each poll replaces the node prop
// with a fresh object for the same id, which must not wipe the administrator's
// selection and QR codes; only a real node switch or a close/open may.
test('a polled node object with the same id does not reset the share dialog', async t => {
  const ui = shareDialog(t)
  ui.props.node = { id: 17, name: 'hk1' }
  const selecting = ui.selectUser(alice)
  ui.requests[0].resolve(result(1))
  await selecting
  assert.equal(ui.share.value.user_id, 1)
  assert.deepEqual(ui.qrUrls.value, ['qr:credential-1'])

  ui.props.node = { id: 17, name: 'hk1', status: 'active' }
  await tick()
  assert.equal(ui.selectedUserId.value, 1)
  assert.equal(ui.share.value?.user_id, 1)
  assert.deepEqual(ui.qrUrls.value, ['qr:credential-1'])

  ui.props.node = { id: 17, name: 'hk1', status: 'disabled' }
  await tick()
  assert.equal(ui.selectedUserId.value, 1)
  assert.equal(ui.share.value?.user_id, 1)

  // A genuine node switch still clears everything.
  ui.props.node = { id: 18 }
  await tick()
  assert.equal(ui.selectedUserId.value, null)
  assert.equal(ui.share.value, null)
  assert.deepEqual(ui.qrUrls.value, [])

  // So does closing and reopening on the same node.
  const reselecting = ui.selectUser(alice)
  ui.requests[1].resolve(result(1, 18))
  await reselecting
  assert.equal(ui.share.value?.node_id, 18)
  ui.props.open = false
  ui.props.open = true
  await tick()
  assert.equal(ui.selectedUserId.value, null)
  assert.equal(ui.share.value, null)
})

test('disabled authorization can be removed but cannot be added', t => {
  const node = { id: 7, status: 'disabled' }
  const ui = component(t, 'NodeChecklist', { nodes: [node], servers: [], modelValue: [7, 8] }, {}, ['toggle'])
  ui.toggle(node, false)
  assert.deepEqual(ui.emitted, [['update:modelValue', [8]]])
  ui.props.modelValue = [8]
  ui.toggle(node, true)
  assert.equal(ui.emitted.length, 1)
})

test('inherited nodes are locked while allowDisabled permits pre-provisioning', t => {
  const active = { id: 1, status: 'active' }
  const disabled = { id: 2, status: 'disabled' }
  const ui = component(
    t,
    'NodeChecklist',
    { nodes: [active, disabled], servers: [], modelValue: [], inheritedIds: [1], allowDisabled: true },
    {},
    ['toggle', 'isInherited', 'groupSelectedCount'],
  )
  assert.equal(ui.isInherited(active), true)
  assert.equal(ui.groupSelectedCount([active, disabled]), 1)
  ui.toggle(active, true)
  assert.equal(ui.emitted.length, 0)
  ui.toggle(disabled, true)
  assert.deepEqual(ui.emitted, [['update:modelValue', [2]]])
})

test('switching away from TLS drops the vault selection on create and edit', async t => {
  const requests = []
  const ui = component(t, 'NodeFormDialog', { open: true, serverId: 1, node: null }, {
    SHADOWSOCKS_METHODS: ['2022-blake3-aes-128-gcm'],
    ...loadModule('components/node-form/validation'),
    createNode: async payload => requests.push(payload),
    updateNode: async (_, payload) => requests.push(payload),
  }, [
    'isEdit', 'detailLoaded', 'name', 'address', 'port', 'changeProtocol', 'submit',
    'vlessMode', 'vlessPrivateKey', 'vlessServerName', 'vmessTLS', 'onCertificateSelected', 'selectedCertificateId',
  ])
  ui.name.value = 'node'
  ui.address.value = 'host.example'
  ui.port.value = 443
  ui.changeProtocol('vless')
  ui.vlessMode.value = 1
  const cert = { id: 7, domains: ['host.example'] }
  ui.onCertificateSelected(cert)
  await ui.submit()
  assert.equal(requests[0].certificate_id, 7)

  ui.vlessMode.value = 2
  ui.vlessPrivateKey.value = 'a'.repeat(43)
  ui.vlessServerName.value = 'host.example'
  await ui.submit()
  assert.equal(requests[1].settings.tls, 2)
  assert.equal(requests[1].certificate_id, undefined)
  assert.equal(ui.selectedCertificateId.value, null)

  ui.props.node = { id: 2, protocol: 'vmess' }
  ui.isEdit.value = ui.detailLoaded.value = true
  ui.changeProtocol('vmess')
  ui.onCertificateSelected(cert)
  await Promise.resolve()
  ui.vmessTLS.value = false
  await ui.submit()
  assert.equal(requests[2].settings.tls.server_name, '')
  assert.equal(requests[2].certificate_id, undefined)
  assert.equal(ui.selectedCertificateId.value, null)
})

test('stream edits preserve stored keys and only submit the selected security and transport fields', t => {
  const ui = component(t, 'NodeFormDialog', { open: true, node: { id: 1, protocol: 'vless' } }, {
    SHADOWSOCKS_METHODS: ['2022-blake3-aes-128-gcm'],
    ...loadModule('components/node-form/validation'),
  }, [
    'isEdit', 'detailLoaded', 'protocol', 'originalSettings', 'applyNodeSettings', 'changeProtocol',
    'network', 'networkPath', 'serviceName', 'vlessMode', 'vlessShortId', 'vmessTLS', 'settingsPayload',
    'tlsCertificate', 'tlsPrivateKey', 'tlsServerName', 'validationMessage', 'name', 'address', 'port',
  ])
  ui.isEdit.value = ui.detailLoaded.value = true
  ui.name.value = 'node'
  ui.address.value = 'host.example'
  ui.port.value = 443
  ui.protocol.value = 'vless'
  ui.originalSettings.value = { reality_settings: { server_name: 'host.example', short_id: 'abcd' } }
  ui.applyNodeSettings(ui.originalSettings.value)
  ui.vlessShortId.value = ''
  assert.equal(ui.settingsPayload.value.reality_settings.short_id, '')
  assert.equal(ui.settingsPayload.value.private_key, undefined)
  assert.equal(ui.validationMessage.value, '')

  ui.vlessMode.value = 1
  ui.network.value = 'httpupgrade'
  ui.networkPath.value = '/relay'
  ui.tlsServerName.value = 'host.example'
  assert.equal(ui.validationMessage.value, '请填写 PEM 证书链和私钥')
  ui.tlsCertificate.value = 'cert'
  ui.tlsPrivateKey.value = 'key'
  assert.equal(ui.validationMessage.value, '')
  assert.equal(ui.settingsPayload.value.network_settings.path, '/relay')
  assert.equal(ui.settingsPayload.value.tls_settings.server_name, 'host.example')
  assert.equal(ui.settingsPayload.value.reality_settings, undefined)
  ui.network.value = 'grpc'
  ui.serviceName.value = 'service'
  ui.vlessMode.value = 0
  assert.equal(ui.settingsPayload.value.private_key, undefined)
  assert.equal(ui.settingsPayload.value.network_settings.path, undefined)
  assert.equal(ui.settingsPayload.value.network_settings.service_name, 'service')

  ui.changeProtocol('vmess')
  ui.vmessTLS.value = false
  assert.equal(ui.settingsPayload.value.tls.server_name, '')
  assert.equal(ui.settingsPayload.value.network, 'tcp')
  ui.changeProtocol('trojan')
  assert.equal(ui.validationMessage.value, '请填写 TLS Server Name')
  ui.changeProtocol('naive')
  ui.network.value = 'udp'
  assert.equal(ui.settingsPayload.value.tls.allow_insecure, undefined)
  assert.equal(ui.settingsPayload.value.network, 'udp')
  ui.changeProtocol('vless')
  assert.equal(ui.settingsPayload.value.reality_settings.short_id, 'abcd')
})

function hy2Form(t, mocks = {}, expose = []) {
  const ui = component(t, 'NodeFormDialog', { open: true, node: { id: 1, protocol: 'hysteria2' } }, {
    SHADOWSOCKS_METHODS: ['2022-blake3-aes-128-gcm'],
    protocolLabel: value => value,
    useToastStore: () => ({ show: () => {} }),
    listWarpAccounts: async () => [],
    registerWarpAccount: async () => ({}),
    ...loadModule('components/node-form/validation'),
    ...mocks,
  }, [
    'isEdit', 'detailLoaded', 'protocol', 'nodeServer', 'applyNodeSettings', 'validationMessage',
    'name', 'address', 'port',
    'hy2HopOpen', 'hy2HopMode', 'hy2HopInterval', 'settingsPayload', ...expose,
  ])
  ui.isEdit.value = ui.detailLoaded.value = true
  ui.protocol.value = 'hysteria2'
  ui.name.value = 'hy2'
  ui.address.value = 'hk01.example.com'
  ui.port.value = 443
  ui.nodeServer.value = hy2Server
  return ui
}

const hy2Server = { id: 1, name: 'HK-1', ip: '', observed_ip: '', hy2_backend: 'auto' }

test('Hysteria2 hopping switches cleanly between manual, custom, and auto modes', t => {
  const ui = hy2Form(t)
  ui.applyNodeSettings({ tls: { server_name: 'example.com' }, hop_mode: 'manual', hop_interval: '30000-40000' })
  assert.equal(ui.hy2HopOpen.value, true)
  assert.equal(ui.hy2HopMode.value, 'manual')
  assert.equal(ui.settingsPayload.value.hop_mode, 'manual')
  assert.equal(ui.settingsPayload.value.hop_interval, '30000-40000')

  // manual 必须有范围，清空后不能提交
  ui.hy2HopInterval.value = ''
  assert.equal(ui.validationMessage.value, '手动端口跳跃需要填写端口范围')

  // 关闭跳跃显式发 manual + 空范围，让后端清理已保存的转发
  ui.hy2HopOpen.value = false
  assert.equal(ui.validationMessage.value, '')
  assert.deepEqual(
    { hop_mode: ui.settingsPayload.value.hop_mode, hop_interval: ui.settingsPayload.value.hop_interval },
    { hop_mode: 'manual', hop_interval: '' },
  )
})

test('a Hysteria2 node without hopping reopens hopping in auto mode', t => {
  const ui = hy2Form(t)
  ui.applyNodeSettings({ tls: { server_name: 'example.com' } })
  assert.equal(ui.hy2HopOpen.value, false)
  assert.equal(ui.hy2HopMode.value, 'auto')
  ui.hy2HopOpen.value = true
  assert.equal(ui.settingsPayload.value.hop_mode, 'auto')
  assert.equal(ui.settingsPayload.value.hop_interval, '')
  assert.equal(ui.validationMessage.value, '')
})

test('custom hopping validates the range and auto keeps an allocated range on edit', t => {
  const ui = hy2Form(t)
  ui.applyNodeSettings({ tls: { server_name: 'example.com' }, hop_mode: 'custom' })
  ui.hy2HopOpen.value = true
  assert.equal(ui.validationMessage.value, '自定义端口跳跃需要填写端口范围')
  ui.hy2HopInterval.value = '40000-30000'
  assert.equal(ui.validationMessage.value, '端口跳跃范围必须在 1-65535 之间且起始端口不大于结束端口')
  ui.hy2HopInterval.value = '30000-30999'
  assert.equal(ui.validationMessage.value, '')
  assert.equal(ui.settingsPayload.value.hop_mode, 'custom')
  assert.equal(ui.settingsPayload.value.hop_interval, '30000-30999')

  // auto 编辑已分配范围：范围保留，仍然校验格式
  ui.applyNodeSettings({ tls: { server_name: 'example.com' }, hop_mode: 'auto', hop_interval: '31000-31999' })
  assert.equal(ui.hy2HopMode.value, 'auto')
  assert.equal(ui.settingsPayload.value.hop_mode, 'auto')
  assert.equal(ui.settingsPayload.value.hop_interval, '31000-31999')
  ui.hy2HopInterval.value = 'bad'
  assert.equal(ui.validationMessage.value, '端口跳跃格式应为 start-end，例如 30000-40000')

  // 复制的禁用节点保留 hop_mode=auto 但清空范围：打开编辑时保持开启且等待分配
  ui.applyNodeSettings({ tls: { server_name: 'example.com' }, hop_mode: 'auto' })
  assert.equal(ui.hy2HopOpen.value, true)
  assert.equal(ui.hy2HopMode.value, 'auto')
  assert.equal(ui.hy2HopInterval.value, '')
  assert.equal(ui.validationMessage.value, '')
})

const manualServer = { ...hy2Server, hy2_backend: 'manual', ip: '192.0.2.2' }

test('editing only the name on a manual server preserves managed hopping until the range changes', async t => {
  for (const mode of ['auto', 'custom']) {
    const settings = { hop_mode: mode, hop_interval: '30000-30999' }
    const updates = []
    const ui = hy2Form(t, {
      getNode: async () => ({ protocol: 'hysteria2', server: manualServer, settings }),
      updateNode: async (_, data) => updates.push(data),
    }, ['loadNodeDetail', 'submit'])
    await ui.loadNodeDetail(1)
    ui.name.value = 'renamed'
    await ui.submit()
    assert.equal(updates[0].settings.hop_mode, mode)
    assert.equal(updates[0].settings.hop_interval, settings.hop_interval)

    ui.hy2HopInterval.value = '31000-31999'
    assert.equal(ui.settingsPayload.value.hop_mode, 'manual')
    ui.hy2HopInterval.value = ''
    assert.equal(ui.validationMessage.value, '手动端口跳跃需要填写端口范围')
    ui.hy2HopInterval.value = settings.hop_interval
    ui.hy2HopOpen.value = false
    assert.equal(ui.settingsPayload.value.hop_mode, 'manual')
    assert.equal(ui.settingsPayload.value.hop_interval, '')
  }
})

test('a disabled auto copy on a manual server needs a range only when enabled', async t => {
  const ui = hy2Form(t, {
    getNode: async () => ({ protocol: 'hysteria2', server: manualServer, settings: { hop_mode: 'auto' } }),
  }, ['loadNodeDetail', 'status'])
  ui.status.value = 'disabled'
  await ui.loadNodeDetail(1)
  assert.equal(ui.settingsPayload.value.hop_mode, 'auto')
  assert.equal(ui.validationMessage.value, '')
  ui.status.value = 'active'
  assert.equal(ui.validationMessage.value, '手动端口跳跃需要填写端口范围')
})

test('creating a hopping node uses the preset server and guards against missing backend data', async t => {
  const servers = deferred()
  const creates = []
  const ui = hy2Form(t, {
    fetchAllPages: () => servers.promise,
    createNode: async data => creates.push(data),
  }, ['submit', 'tlsServerName', 'tlsCertificate', 'tlsPrivateKey'])
  ui.props.node = null
  ui.props.serverId = manualServer.id
  async function reopen() {
    ui.props.open = false
    await tick()
    ui.props.open = true
    await tick()
    ui.protocol.value = 'hysteria2'
    ui.name.value = 'new'
    ui.port.value = 443
    ui.tlsServerName.value = 'example.com'
    ui.tlsCertificate.value = 'certificate'
    ui.tlsPrivateKey.value = 'key'
    ui.hy2HopOpen.value = true
  }

  await reopen()
  ui.address.value = 'example.com'
  await ui.submit()
  assert.equal(creates.length, 0)
  assert.match(ui.validationMessage.value, /HY2 转发信息/)
  servers.reject(new Error('list failed'))
  await tick()
  assert.match(ui.validationMessage.value, /HY2 转发信息/)
  ui.hy2HopOpen.value = false
  assert.equal(ui.validationMessage.value, '')

  ui.props.presetServer = manualServer
  await reopen()
  assert.equal(ui.address.value, manualServer.ip)
  assert.equal(ui.validationMessage.value, '手动端口跳跃需要填写端口范围')
  ui.hy2HopInterval.value = '30000-30999'
  await ui.submit()
  assert.equal(creates.length, 1)
  assert.equal(creates[0].server_id, manualServer.id)
  assert.equal(creates[0].settings.hop_mode, 'manual')
})

test('Hysteria2Section resets hopping only from the explicit toggle event', () => {
  // 异步回填详情会通过 v-model 改 hopOpen，不能用 watch 监听它来清掉手动配置。
  const source = readFileSync(new URL('../src/components/node-form/Hysteria2Section.vue', import.meta.url), 'utf8')
  const script = source.match(/<script setup lang="ts">([\s\S]*?)<\/script>/)[1]
  assert.doesNotMatch(script, /watch\(\s*hopOpen/, 'hopOpen must not be watched')
  assert.match(source, /:model-value="hopOpen"/)
  assert.match(source, /@update:model-value="onHopOpenUpdate"/)
  assert.match(script, /hopMode\.value = 'auto'/)
  assert.match(script, /hopInterval\.value = ''/)
})

function hy2Section(t, props = {}) {
  const values = {
    hopOpen: true, hopMode: 'auto', hopInterval: '30000-30999', serverName: 'example.com',
    certificate: '', privateKey: '', up: null, down: null, obfsOpen: false, obfsPassword: '', allowInsecure: false,
  }
  const models = Object.fromEntries(Object.entries(values).map(([key, value]) => [key, ref(value)]))
  const scriptProps = {
    isEdit: true, nodeId: 7, port: 443, serverHy2Backend: 'auto', ...props,
  }
  const ui = component(t, 'node-form/Hysteria2Section', scriptProps, {
    ...loadUtil('hy2'), defineModel: name => models[name],
  }, ['appliedRule', 'rangeMatches', 'portChanged', 'backendChanged'])
  return { ...ui, models }
}

test('Hysteria2Section confirms ranges and detects changed ports and backends', t => {
  const rule = { node_id: 7, start: 30000, end: 30999, port: 443 }
  const ui = hy2Section(t, { hy2Status: { backend: 'iptables-nft', ipv4: true, ipv6: false, rules: [rule] } })
  assert.equal(ui.rangeMatches.value, true)
  assert.equal(ui.appliedRule.value, true)
  ui.models.hopInterval.value = '30000-30998'
  assert.equal(ui.rangeMatches.value, false)
  ui.models.hopInterval.value = '30000-30999'
  ui.props.port = 8443
  assert.equal(ui.portChanged.value, true)
  assert.equal(ui.appliedRule.value, false)
  ui.props.port = 443
  ui.props.serverHy2Backend = 'nftables'
  assert.equal(ui.backendChanged.value, true)
  assert.equal(ui.appliedRule.value, false)
})

function hy2StatusCard(t, overrides = {}) {
  return component(t, 'server-detail/ServerHy2Status', {
    backend: 'auto',
    expectedRules: [],
    status: undefined,
    agentConnected: true,
    ...overrides,
  }, loadUtil('hy2'), [
    'pendingRules', 'staleRules', 'needsAgentUpdate', 'allReady', 'ruleApplied', 'backendLabel', 'errorBadgeLabel',
  ])
}

const expectedHopRule = { node_id: 7, start: 30000, end: 30999, port: 443 }

test('HY2 status compares expected and reported rules including the target port', t => {
  const ui = hy2StatusCard(t, {
    expectedRules: [expectedHopRule],
    status: { backend: 'iptables-nft', ipv4: true, ipv6: false, rules: [expectedHopRule] },
  })
  assert.equal(ui.ruleApplied(expectedHopRule), true)
  assert.equal(ui.allReady.value, true)
  assert.equal(ui.pendingRules.value.length, 0)
  assert.equal(ui.staleRules.value.length, 0)
  assert.equal(ui.backendLabel.value, 'iptables-nft')

  // 端口变化：Agent 仍按 8443 转发，规则不算生效，且旧规则被识别为待收敛
  ui.props.status = {
    backend: 'iptables-nft',
    ipv4: true,
    ipv6: false,
    rules: [{ node_id: 7, start: 30000, end: 30999, port: 8443 }],
  }
  assert.equal(ui.ruleApplied(expectedHopRule), false)
  assert.equal(ui.allReady.value, false)
  assert.equal(ui.pendingRules.value.length, 1)
  assert.equal(ui.staleRules.value.length, 1)

  // 范围变化同样不算生效
  ui.props.status = {
    backend: 'iptables-nft',
    ipv4: true,
    ipv6: false,
    rules: [{ node_id: 7, start: 31000, end: 31999, port: 443 }],
  }
  assert.equal(ui.ruleApplied(expectedHopRule), false)
  assert.equal(ui.pendingRules.value.length, 1)
})

test('HY2 status requires a matching backend and at least one active family', t => {
  const ui = hy2StatusCard(t, {
    backend: 'nftables',
    expectedRules: [expectedHopRule],
    status: { backend: 'iptables-legacy', ipv4: true, ipv6: false, rules: [expectedHopRule] },
  })
  assert.equal(ui.ruleApplied(expectedHopRule), false)
  assert.equal(ui.allReady.value, false)
  ui.props.backend = 'iptables'
  assert.equal(ui.allReady.value, true)
  ui.props.status.ipv4 = false
  assert.equal(ui.ruleApplied(expectedHopRule), false)
  assert.equal(ui.allReady.value, false)
})

test('HY2 status flags an old Agent and never reports manual servers as failing', t => {
  const ui = hy2StatusCard(t, { expectedRules: [expectedHopRule] })
  assert.equal(ui.needsAgentUpdate.value, true, 'managed rules with no Agent report need an update')
  ui.props.agentConnected = false
  assert.equal(ui.needsAgentUpdate.value, false, 'offline server is not an Agent version problem')
  ui.props.agentConnected = true
  ui.props.backend = 'manual'
  assert.equal(ui.needsAgentUpdate.value, false)
  assert.equal(ui.allReady.value, false)

  ui.props.backend = 'auto'
  ui.props.status = { backend: 'nftables', ipv4: true, ipv6: true, error: 'permission denied', rules: [] }
  assert.equal(ui.allReady.value, false, 'an Agent error must not show as ready')
  assert.equal(ui.errorBadgeLabel.value, '转发失败')

  // 上报的规则全是旧规则时不能误报为“部分生效”
  ui.props.status = {
    backend: 'nftables',
    ipv4: true,
    ipv6: true,
    error: 'port busy',
    rules: [{ node_id: 99, start: 28000, end: 28999, port: 8443 }],
  }
  assert.equal(ui.errorBadgeLabel.value, '转发失败')

  // 存在至少一条匹配预期规则且仍有错误时才显示“部分生效”
  ui.props.status = { backend: 'nftables', ipv4: true, ipv6: true, error: 'other node busy', rules: [expectedHopRule] }
  assert.equal(ui.errorBadgeLabel.value, '部分生效')

  // 无预期规则但清理失败时显示“转发清理异常”
  ui.props.expectedRules = []
  assert.equal(ui.errorBadgeLabel.value, '转发清理异常')
})

test('submit() validates through the real validateNodeForm and emits saved on success', async t => {
  const server = { id: 3, name: 'JP-1', ip: '', observed_ip: '' }
  const updates = []
  const ui = component(t, 'NodeFormDialog', { open: true, node: { id: 9 } }, {
    updateNode: async (id, payload) => {
      updates.push({ id, payload })
      return {}
    },
    generateRealityKeypair: async () => ({}),
    getNode: async () => ({ settings: { cipher: 'aes-128-gcm' }, server }),
    fetchAllPages: async () => ({ items: [server] }),
    listServers: async () => ({ items: [server] }),
    listNodes: async () => ({ items: [] }),
    listCustomNodes: async () => ({ items: [] }),
    getCustomNodeEntries: async () => ({ entries: [] }),
    SHADOWSOCKS_METHODS: loadModule('utils/labels').SHADOWSOCKS_METHODS,
    protocolLabel: label => label,
    useToastStore: () => ({ show: () => {} }),
    listWarpAccounts: async () => [],
    registerWarpAccount: async () => ({}),
    ...loadModule('components/node-form/validation'),
  }, ['detailLoaded', 'isEdit', 'name', 'address', 'port', 'protocol', 'validationMessage', 'submit'])
  ui.detailLoaded.value = true
  ui.isEdit.value = true
  assert.equal(ui.validationMessage.value, '请填写节点名称')
  ui.name.value = 'hk-edge'
  assert.equal(ui.validationMessage.value, '请填写节点地址')
  ui.address.value = 'hk01.example.com'
  assert.equal(ui.validationMessage.value, '端口必须是 1-65535 的整数')
  ui.port.value = 8388
  assert.equal(ui.validationMessage.value, '')
  await ui.submit()
  assert.equal(updates.length, 1)
  assert.equal(updates[0].id, 9)
  assert.equal(updates[0].payload.name, 'hk-edge')
  assert.equal(updates[0].payload.address, 'hk01.example.com')
  assert.equal(updates[0].payload.port, 8388)
  assert.deepEqual(ui.emitted, [['saved'], ['close']])
})

function loadModule(relPath, mocks = {}) {
  // Loads a real src module (e.g. 'utils/clipboard' or
  // 'components/node-form/validation') so tests can inject production logic
  // where a component's sandboxed body expects an import. The module's own
  // local `@/` imports are resolved recursively; packages and .vue files
  // cannot be loaded here and must be mocked by the test instead.
  const source = readFileSync(new URL(`../src/${relPath}.ts`, import.meta.url), 'utf8')
  const js = ts.transpileModule(source, {
    compilerOptions: { target: ts.ScriptTarget.ES2022, module: ts.ModuleKind.CommonJS },
  }).outputText
  const exports = {}
  const requireFromSrc = specifier => {
    if (Object.hasOwn(mocks, specifier)) return mocks[specifier]
    if (!specifier.startsWith('@/')) {
      throw new Error(`regression sandbox: cannot resolve import '${specifier}' in ${relPath}.ts — mock it instead`)
    }
    return loadModule(specifier.slice(2))
  }
  new Function('exports', 'require', js)(exports, requireFromSrc)
  return exports
}

function loadUtil(name) {
  return loadModule(`utils/${name}`)
}

function tick() {
  return new Promise(resolve => setTimeout(resolve, 0))
}

test('editing a subscription without touching its UA never re-submits it', async t => {
  const updates = []
  const ui = component(
    t,
    'CustomNodeFormDialog',
    {
      open: false,
      node: {
        id: 9,
        name: '机场',
        source_type: 'subscription',
        // Stored empty UA: the form echoes the default preset, but a plain
        // rename must not submit it (the backend clears the fetch cache
        // whenever a differing user_agent arrives).
        user_agent: '',
        insecure_skip_verify: false,
        auto_refresh_enabled: false,
        auto_refresh_interval_minutes: 360,
        status: 'active',
      },
    },
    {
      ...loadUtil('customNodeUserAgents'),
      ...loadUtil('customNodeAutoRefresh'),
      getCustomNodeContent: async () => ({ content: 'https://upstream.example/sub' }),
      updateCustomNode: async (id, payload) => {
        updates.push(payload)
        return { warnings: [] }
      },
      createCustomNode: async () => {
        throw new Error('create must not run in an edit test')
      },
    },
    ['name', 'userAgentChoice', 'insecureSkipVerify', 'submit'],
  )
  ui.props.open = true
  await tick()
  await tick()
  ui.name.value = '机场（改名）'
  await ui.submit()
  assert.equal(updates.length, 1)
  assert.equal(updates[0].name, '机场（改名）')
  assert.equal('user_agent' in updates[0], false)
  assert.equal('insecure_skip_verify' in updates[0], false)
  // Actually picking another preset and toggling the TLS skip must submit.
  ui.userAgentChoice.value = 'Mihomo/1.18.0'
  ui.insecureSkipVerify.value = true
  await ui.submit()
  assert.equal(updates.length, 2)
  assert.equal(updates[1].user_agent, 'Mihomo/1.18.0')
  assert.equal(updates[1].insecure_skip_verify, true)
})

let toasts = []

const detectionMocks = {
  onMounted: () => {},
  reactive: value => reactive(value),
  useToastStore: () => ({ show: msg => toasts.push(msg) }),
  runServerDetection: async () => {
    throw new Error('startDetection must not be reached in this test')
  },
  ApiError: class ApiError extends Error {},
  formatDateTime: () => '',
  formatRelative: () => '',
  backRouteLineInfo: () => ({ label: '', tone: 'muted' }),
  cityLabel: value => value,
  detectionRunStateInfo: () => ({}),
  detectionTypeLabel: value => value,
  ipDetectionTypeLabel: value => value,
  ipNativeInfo: () => ({ label: '', tone: 'muted' }),
  unlockPlatformLabel: value => value,
  unlockStatusInfo: () => ({}),
}

test('an overview response landing after unmount is dropped', async t => {
  toasts = []
  const pending = deferred()
  let unmount = () => {}
  const ui = component(t, 'ServerDetectionsPanel', { serverId: 1 }, {
    ...detectionMocks,
    onUnmounted: cb => {
      unmount = cb
    },
    getServerDetections: () => pending.promise,
  }, ['load', 'overview', 'pollOnce', 'pollStates'])
  const inflight = ui.load()
  unmount()
  pending.resolve({ ip: [], unlock: [], back_route: [], runs: [{ id: 1, type: 'ip' }] })
  await inflight
  assert.equal(ui.overview.value, null)
  assert.deepEqual(toasts, [])
})

test('a poll finishing after unmount neither toasts nor reschedules', async t => {
  toasts = []
  const pending = deferred()
  let unmount = () => {}
  const ui = component(t, 'ServerDetectionsPanel', { serverId: 1 }, {
    ...detectionMocks,
    onUnmounted: cb => {
      unmount = cb
    },
    getServerDetections: () => pending.promise,
  }, ['pollOnce', 'pollStates'])
  const inflight = ui.pollOnce('unlock')
  unmount()
  pending.resolve({ ip: [], unlock: [], back_route: [], runs: [] })
  await inflight
  assert.deepEqual(toasts, [])
  assert.equal(ui.pollStates.unlock.timer, null)
  assert.equal(ui.pollStates.unlock.detecting, false)
})

test('a detection resolved after unmount never begins polling', async t => {
  toasts = []
  const runPending = deferred()
  let unmount = () => {}
  const ui = component(t, 'ServerDetectionsPanel', { serverId: 1 }, {
    ...detectionMocks,
    onUnmounted: cb => {
      unmount = cb
    },
    getServerDetections: async () => ({ ip: [], unlock: [], back_route: [], runs: [] }),
    runServerDetection: () => runPending.promise,
  }, ['startDetection', 'pollStates'])
  const inflight = ui.startDetection('unlock')
  unmount()
  runPending.resolve({ id: 99 })
  await inflight
  assert.equal(ui.pollStates.unlock.watchedRunId, null)
  assert.equal(ui.pollStates.unlock.timer, null)
})

test('switching servers drops the previous overview response', async t => {
  toasts = []
  const responses = [deferred(), deferred()]
  let calls = 0
  const ui = component(t, 'ServerDetectionsPanel', { serverId: 1 }, {
    ...detectionMocks,
    onUnmounted: () => {},
    getServerDetections: () => {
      const pending = responses[Math.min(calls, responses.length - 1)]
      calls += 1
      return pending.promise
    },
  }, ['load', 'overview'])
  const inflight = ui.load()
  ui.props.serverId = 2
  await tick()
  responses[0].resolve({ ip: [], unlock: [], back_route: [], runs: [{ id: 1, type: 'ip' }] })
  await inflight
  assert.equal(ui.overview.value, null)
  responses[1].resolve({ ip: [], unlock: [], back_route: [], runs: [{ id: 2, type: 'ip' }] })
  await tick()
  assert.equal(ui.overview.value.runs[0].id, 2)
})

test('a single traffic bucket renders as visible point dots', t => {
  const chart = series => component(t, 'TrafficChart', {
    series,
    bucket: 'day',
    height: 196,
    hideLegend: false,
  }, {
    useId: () => 'chart-test',
    formatBytes: () => '',
    formatDateTimeShort: () => '',
    window: { innerWidth: 1024, innerHeight: 600 },
  }, ['singlePoint', 'downloadLine', 'uploadLine', 'tooltipPosition'])
  const single = chart([{ bucket_start: '2026-01-01T00:00:00Z', upload_bytes: 10, download_bytes: 100 }])
  assert.equal(single.singlePoint.value, true)
  // The degenerate path has no visible extent; the template additionally
  // draws circles at the same coordinates.
  assert.ok(single.downloadLine.value.startsWith('M400.0,'))
  assert.ok(single.uploadLine.value.startsWith('M400.0,'))
  const multi = chart([
    { bucket_start: '2026-01-01T00:00:00Z', upload_bytes: 1, download_bytes: 2 },
    { bucket_start: '2026-01-02T00:00:00Z', upload_bytes: 3, download_bytes: 4 },
  ])
  assert.equal(multi.singlePoint.value, false)
})

test('chart tooltip clamps against every viewport edge', t => {
  const ui = component(t, 'TrafficChart', {
    series: [],
    bucket: 'day',
    height: 196,
    hideLegend: false,
  }, {
    useId: () => 'chart-test',
    formatBytes: () => '',
    formatDateTimeShort: () => '',
    window: { innerWidth: 1024, innerHeight: 600 },
  }, ['tooltipPosition'])
  assert.equal(ui.tooltipPosition(500, 590).top, '490px')
  assert.equal(ui.tooltipPosition(500, 0).top, '12px')
  assert.equal(ui.tooltipPosition(1020, 100).left, '834px')
})

test('the status draft follows a header-driven disable and user switches reset state', async t => {
  const alice = {
    id: 1, username: 'alice', status: 'active', uuid: 'a', created_at: '2026-01-01T00:00:00Z',
    started_at: null, expires_at: null,
  }
  const bob = {
    id: 2, username: 'bob', status: 'active', uuid: 'b', created_at: '2026-01-02T00:00:00Z',
    started_at: null, expires_at: null,
  }
  const ui = component(t, 'user/UserDetailBasic', { user: alice }, {
    toDataURL: async () => 'data:image/png;base64,',
    getUserSubscription: async () => ({ configured: false, url: null }),
    createUserSubscription: async () => ({ configured: false, url: null }),
    rotateUserSubscription: async () => ({ configured: false, url: null }),
    updateUser: async () => {
      throw new Error('updateUser must not run in this test')
    },
    useCopyFeedback: () => ({ copied: ref(false), copy: async () => true }),
    formatDateTime: () => '',
    displayUserStatus: () => ({ label: '', tone: 'success' }),
  }, [
    'statusDraft', 'error', 'usernameDraft', 'editingUsername', 'cancelUsernameEdit',
    'showRotateConfirm', 'showQrDialog',
  ])
  assert.equal(ui.statusDraft.value, 'active')
  await tick()
  // The page header disabled the user; the parent replaced the user object.
  ui.props.user = { ...alice, status: 'disabled' }
  await tick()
  assert.equal(ui.statusDraft.value, 'disabled')
  ui.props.user = { ...alice, status: 'active' }
  await tick()
  assert.equal(ui.statusDraft.value, 'active')

  // Local mess left behind by user #1 must not leak into user #2.
  ui.error.value = 'stale failure'
  ui.showRotateConfirm.value = true
  ui.showQrDialog.value = true
  ui.props.user = bob
  await tick()
  assert.equal(ui.error.value, '')
  assert.equal(ui.showRotateConfirm.value, false)
  assert.equal(ui.showQrDialog.value, false)
  assert.equal(ui.editingUsername.value, false)
  assert.equal(ui.usernameDraft.value, 'bob')

  // Esc on the username input restores the draft instead of keeping drift.
  ui.editingUsername.value = true
  ui.usernameDraft.value = 'drifted-name'
  ui.cancelUsernameEdit()
  assert.equal(ui.editingUsername.value, false)
  assert.equal(ui.usernameDraft.value, 'bob')
})

test('closing the entries dialog invalidates in-flight loads and resets busy flags', async t => {
  const pending = deferred()
  const ui = component(t, 'CustomNodeNodesDialog', {
    open: true,
    node: { id: 5, name: '自定义', source_type: 'links' },
    refreshOnOpen: false,
  }, {
    getCustomNodeEntries: () => pending.promise,
    refreshCustomNode: async () => {
      throw new Error('refresh must not run in this test')
    },
    resetCustomNodeEntry: async () => {
      throw new Error('reset must not run in this test')
    },
    useToastStore: () => ({ show: () => {} }),
    formatBytes: () => '',
    formatDate: () => '',
    formatDateTime: () => '',
    formatRemaining: () => '',
  }, ['loadEntries', 'doRefresh', 'result', 'loading', 'refreshing', 'resettingKey'])
  const inflight = ui.loadEntries()
  assert.equal(ui.loading.value, true)
  ui.props.open = false
  await tick()
  assert.equal(ui.loading.value, false)
  pending.resolve({ entries: [{ key: 'k1', name: 'n' }], has_cache: true })
  await inflight
  assert.equal(ui.result.value, null)
})

function installCommands() {
  const source = readFileSync(new URL('../src/utils/installCommands.ts', import.meta.url), 'utf8')
  const js = ts.transpileModule(source, {
    compilerOptions: { target: ts.ScriptTarget.ES2022, module: ts.ModuleKind.CommonJS },
  }).outputText
  const exports = {}
  new Function('exports', js)(exports)
  return exports
}

test('binary installation passes literal credentials to the installer shell', t => {
  const dir = mkdtempSync(join(tmpdir(), 'vps-install-command-'))
  t.after(() => rmSync(dir, { recursive: true, force: true }))
  const script = '#!/bin/sh\nprintf "%s\\n" "$PANEL_URL" "$SERVER_ID" "$AGENT_KEY"\n'
  // 脚本由 curl 写到标准输出再交给 sh，与面板展示的一行命令一致
  writeFileSync(join(dir, 'curl'), `#!/bin/sh\n[ "$1" = -fsSL ] || exit 10\ncase "$2" in */install-agent.sh) ;; *) exit 11 ;; esac\nprintf '%s' '${script}'\n`, { mode: 0o700 })
  const origin = "https://panel.example/path with 'quote'"
  const key = "abc' $(exit 99) `exit 98` \"xyz\""
  const command = installCommands().binaryInstallCommand(origin, 23, key)
  assert.equal(command, `curl -fsSL 'https://panel.example/path with '\\''quote'\\''/install-agent.sh' | PANEL_URL='https://panel.example/path with '\\''quote'\\''' SERVER_ID='23' AGENT_KEY='abc'\\'' $(exit 99) \`exit 98\` "xyz"' sh`)
  assert.equal(command.split('\n').length, 1, '安装命令必须是单行')
  const output = execFileSync('/bin/sh', ['-c', command], { env: { PATH: `${dir}:/usr/bin:/bin` }, encoding: 'utf8' })
  assert.equal(output, `${origin}\n23\n${key}\n`)
})

test('a failed installer download never runs an installer command', t => {
  const dir = mkdtempSync(join(tmpdir(), 'vps-install-fail-'))
  t.after(() => rmSync(dir, { recursive: true, force: true }))
  // curl 失败时只输出错误；安装脚本会用到的命令全部记录调用，断言一个都没执行
  writeFileSync(join(dir, 'curl'), '#!/bin/sh\necho "curl: (22) The requested URL returned error: 404" >&2\nexit 42\n', { mode: 0o700 })
  for (const name of ['systemctl', 'useradd', 'install', 'tar', 'chown', 'userdel']) {
    writeFileSync(join(dir, name), `#!/bin/sh\necho ${name} >> '${dir}/calls.log'\nexit 1\n`, { mode: 0o700 })
  }
  const output = execFileSync('/bin/sh', ['-c', installCommands().binaryInstallCommand('https://panel.example', 1, 'key')], {
    env: { PATH: `${dir}:/usr/bin:/bin` }, encoding: 'utf8', stdio: ['ignore', 'pipe', 'pipe'],
  })
  assert.equal(output, '', 'nothing may be printed by an installer that never arrived')
  assert.equal(existsSync(join(dir, 'calls.log')), false, 'no installer command may run')
})

test('docker uninstall stops and removes the container then the image', () => {
  const cmds = installCommands()
  const install = cmds.dockerInstallCommand('https://panel.example', 1, 'key')
  const uninstall = cmds.dockerUninstallCommand()
  const container = uninstall.match(/docker stop (\S+)/)?.[1]
  assert.ok(container, 'uninstall must stop a named container')
  assert.ok(install.includes(`--name ${container}`), 'stopped container must match the installed one')
  const image = uninstall.match(/docker rmi (\S+)/)?.[1]
  assert.ok(image, 'uninstall must remove the image')
  assert.ok(install.includes(image), 'removed image must match the installed one')
  const rmIdx = uninstall.indexOf(`docker rm ${container}`)
  assert.ok(rmIdx > uninstall.indexOf('docker stop'), 'container removal must come after stop')
  assert.ok(uninstall.indexOf('docker rmi') > rmIdx, 'image removal must come after container removal')
  // 安装命令内置前置清理：更新时一键移除旧容器与镜像；全新安装时因 || true 自动跳过
  const runIdx = install.indexOf('docker run -d')
  assert.ok(runIdx > 0, 'install command must contain docker run')
  assert.match(install.slice(runIdx), /--init --restart unless-stopped/)
  assert.match(install.slice(runIdx), /-v panel-agent-data:\/data /)
  // host 网络直连节点端口；NET_RAW 供 mtr 回程探测，NET_ADMIN 供 HY2 端口跳跃管理防火墙规则
  assert.match(install.slice(runIdx), /--network host /)
  assert.match(install.slice(runIdx), /--cap-add NET_RAW --cap-add NET_ADMIN /)
  assert.doesNotMatch(install + uninstall, /docker\.sock|docker volume rm/)
  for (const line of uninstall.split('\n')) {
    const guarded = `${line} 2>/dev/null || true`
    assert.ok(install.includes(guarded), `install must pre-clean with a guarded step: ${line}`)
    assert.ok(install.indexOf(line) < runIdx, `cleanup must precede docker run: ${line}`)
  }
  // 独立卸载命令保持裸命令形态，便于单独执行卸载
  assert.ok(!uninstall.includes('|| true'), 'standalone uninstall lines must not be guarded')
})

test('binary uninstall removes the systemd unit, binary and config dir', () => {
  const cmds = installCommands()
  const uninstall = cmds.binaryUninstallCommand()
  execFileSync('/bin/sh', ['-n', '-c', uninstall], { encoding: 'utf8' })
  const uninstallFragments = [
    'systemctl stop panel-agent.service',
    'systemctl disable panel-agent.service',
    'rm -f /etc/systemd/system/panel-agent.service',
    'rm -f /usr/local/bin/panel-agent',
    'rm -rf /etc/panel-agent',
  ]
  for (const fragment of uninstallFragments) {
    assert.ok(uninstall.includes(fragment), `uninstall must contain ${fragment}`)
  }
  assert.ok(uninstall.indexOf('rm -f /etc/systemd/system/panel-agent.service') < uninstall.indexOf('systemctl daemon-reload'), 'unit file must be removed before daemon-reload')
  // 安装命令保持单行；卸载命令单独展示，不得混入安装命令
  const install = cmds.binaryInstallCommand('https://panel.example', 1, 'key')
  for (const line of uninstall.split('\n')) {
    assert.ok(!install.includes(line), `no uninstall step may leak into the one-line install command: ${line}`)
  }
  execFileSync('/bin/sh', ['-n', '-c', install], { encoding: 'utf8' })
})

// TopHostsRank 的 select 事件携带整行 TopHost，不再只是域名字符串。
const topRow = (overrides = {}) => ({
  dest_host: 'a.example', hits: 5, upload: 10, download: 90, total: 100, ...overrides,
})
// /api/visits/top 的合并服务行：dest_host 是占位键，不是主机名。
const serviceRow = (overrides = {}) => topRow({
  dest_host: 'service:telegram', service: 'Telegram', service_key: 'telegram',
  hosts: ['149.154.167.51', '149.154.167.91'], ...overrides,
})

test('UserVisits drills down from top host to filtered records and resets on user switch', async t => {
  const visitCalls = []
  const topCalls = []
  const ui = component(
    t,
    'user/UserVisits',
    { userId: 10 },
    {
      useId: () => 'uv-test',
      onMounted: () => {},
      onUnmounted: () => {},
      formatBytes: v => `${v} B`,
      formatDateTime: () => '',
      formatRelative: () => '',
      getTopHosts: params => {
        const pending = deferred()
        topCalls.push({ params, ...pending })
        return pending.promise
      },
      getUserVisits: (userId, params) => {
        const pending = deferred()
        visitCalls.push({ userId, params, ...pending })
        return pending.promise
      },
    },
    [
      'activeTab', 'topMetric', 'hostFilter', 'appliedHost', 'page', 'total',
      'overallTotal', 'headerCount', 'items', 'topHosts',
      'reload', 'selectHost', 'clearHostFilter', 'onTopRangeChange', 'topRange',
    ],
  )

  assert.equal(ui.activeTab.value, 'top')
  assert.equal(ui.topMetric.value, 'traffic')

  ui.reload()
  // The site ranking defaults to a 1-day (当天) window and always passes it explicitly.
  assert.equal(topCalls[0].params.days, 1)
  assert.equal(topCalls[0].params.metric, 'traffic')
  assert.equal(topCalls[0].params.userId, 10)
  visitCalls[0].resolve({ items: [{ id: 1, dest_host: 'a.example' }], total: 42 })
  topCalls[0].resolve({ items: [{ dest_host: 'a.example', hits: 5, upload: 10, download: 90, total: 100 }] })
  await tick()
  assert.equal(ui.overallTotal.value, 42)
  assert.equal(ui.headerCount.value, 42)

  // Selecting a ranked host jumps to the records tab with host filter applied,
  // while keeping the card header's overall user record total intact.
  ui.selectHost(topRow())
  assert.equal(ui.activeTab.value, 'records')
  assert.equal(ui.hostFilter.value, 'a.example')
  assert.equal(ui.appliedHost.value, 'a.example')
  assert.equal(visitCalls[1].params.host, 'a.example')
  visitCalls[1].resolve({ items: [{ id: 1, dest_host: 'a.example' }], total: 5 })
  await tick()
  assert.equal(ui.total.value, 5)
  assert.equal(ui.headerCount.value, 42)

  // Switching users resets tab/filter/page and drops stale responses.
  ui.clearHostFilter()
  const staleCall = visitCalls[2]
  ui.props.userId = 20
  await tick()
  assert.equal(ui.activeTab.value, 'top')
  assert.equal(ui.hostFilter.value, '')
  assert.equal(ui.appliedHost.value, '')
  assert.equal(ui.page.value, 1)
  staleCall.resolve({ items: [{ id: 99, dest_host: 'stale.example' }], total: 999 })
  await tick()
  assert.equal(ui.items.value.length, 0)
  visitCalls[3].resolve({ items: [{ id: 2, dest_host: 'b.example' }], total: 3 })
  topCalls[1].resolve({ items: [] })
  await tick()
  assert.equal(ui.items.value[0].dest_host, 'b.example')
  assert.equal(ui.headerCount.value, 3)

  // The other ranges stay selectable and are passed through unchanged.
  ui.onTopRangeChange('7')
  assert.equal(ui.topRange.value, '7')
  assert.equal(topCalls[2].params.days, 7)
  ui.onTopRangeChange('30')
  assert.equal(ui.topRange.value, '30')
  assert.equal(topCalls[3].params.days, 30)
})

// The fixture above only mounts components/, so the defaults living in pages
// are pinned from source. Both visit views open on the 1-day (当天) window by
// product decision, while the retention_visit_days default of GET /api/settings
// stays on 30 days.
test('Visit views default to the 1-day window; settings keep the 30-day retention default', () => {
  const visits = readFileSync(new URL('../src/pages/VisitsPage.vue', import.meta.url), 'utf8')
  assert.match(visits, /const topRange = ref<TopHostRange>\('1'\)/)
  const userVisits = readFileSync(
    new URL('../src/components/user/UserVisits.vue', import.meta.url),
    'utf8',
  )
  assert.match(userVisits, /const topRange = ref<TopHostRange>\('1'\)/)
  const settings = readFileSync(new URL('../src/pages/SettingsPage.vue', import.meta.url), 'utf8')
  assert.match(settings, /retention_visit_days: 30,/)
})

test('VisitsPage keeps ranking and records on the exact shared time range', async t => {
  const visitCalls = []
  const topCalls = []
  const format = loadUtil('format')
  const ui = component(t, '../pages/VisitsPage', {}, {
    useId: () => 'vp-shared-range',
    onMounted: () => {},
    ...format,
    listVisits: async params => {
      visitCalls.push(params)
      return { items: [], total: 0 }
    },
    getTopHosts: async params => {
      topCalls.push(params)
      return { items: [] }
    },
  }, [
    'fromInput', 'toInput', 'periodLabel', 'onPeriodChange', 'onTimeInputChange', 'hostFilter',
  ])

  function checkRange(index, from, to) {
    assert.equal(visitCalls[index].from, from)
    assert.equal(visitCalls[index].to, to)
    assert.equal(topCalls[index].from, from)
    assert.equal(topCalls[index].to, to)
    assert.equal(topCalls[index].days, undefined)
    assert.equal(topCalls[index].host, undefined)
    assert.equal(visitCalls[index].host, 'example.com')
  }

  ui.hostFilter.value = 'example.com'
  ui.onPeriodChange('7')
  assert.match(ui.fromInput.value, /T00:00$/)
  checkRange(0, format.localInputToIso(ui.fromInput.value), null)

  ui.fromInput.value = '2026-12-25T05:30'
  ui.toInput.value = '2026-12-25T13:15'
  ui.onTimeInputChange()
  assert.equal(ui.periodLabel.value, '自定义范围')
  const end = format.localInputToIso(ui.toInput.value)
  checkRange(1, format.localInputToIso(ui.fromInput.value), end)

  ui.fromInput.value = ''
  ui.onTimeInputChange()
  checkRange(2, null, end)
  ui.toInput.value = ''
  ui.onTimeInputChange()
  checkRange(3, '1970-01-01T00:00:00Z', null)
  assert.equal(ui.periodLabel.value, '全部时间')
  await tick()
})

test('TopHostsRank handles zero-byte historical hosts without NaN', t => {
  const zeroHost = { dest_host: 'legacy.example', hits: 12, upload: 0, download: 0, total: 0 }
  const ui = component(
    t,
    'TopHostsRank',
    { items: [zeroHost], metric: 'traffic', rangeLabel: '近 7 天', layout: 'grid' },
    { exports: {}, formatBytes: v => `${v} B` },
    ['totals', 'barPercent', 'uploadRatio', 'hostShare', 'gridRows'],
  )
  assert.equal(ui.totals.value.downPct, 0)
  assert.equal(ui.totals.value.upPct, 0)
  assert.equal(ui.barPercent(zeroHost), 0)
  assert.equal(ui.uploadRatio(zeroHost), 0)
  assert.equal(ui.hostShare(zeroHost), '')
  assert.equal(ui.gridRows.value, 1)

  ui.props.metric = 'hits'
  assert.equal(ui.barPercent(zeroHost), 100)
  assert.equal(ui.hostShare(zeroHost), '100%')
})

test('UserVisits drills down from a merged service row and restores the unfiltered list on clear', async t => {
  const visitCalls = []
  const ui = component(
    t,
    'user/UserVisits',
    { userId: 10 },
    {
      useId: () => 'uv-service',
      onMounted: () => {},
      onUnmounted: () => {},
      formatBytes: v => `${v} B`,
      formatDateTime: () => '',
      formatRelative: () => '',
      getTopHosts: async () => ({ items: [] }),
      getUserVisits: (userId, params) => {
        const pending = deferred()
        visitCalls.push({ userId, params, ...pending })
        return pending.promise
      },
    },
    [
      'activeTab', 'hostFilter', 'appliedHost', 'appliedService', 'activeKey', 'filterTitle',
      'emptyText', 'page', 'total', 'overallTotal', 'headerCount', 'items',
      'reload', 'selectHost', 'clearServiceFilter', 'onSearch',
    ],
  )

  ui.reload()
  visitCalls[0].resolve({ items: [], total: 42 })
  await tick()
  assert.equal(ui.overallTotal.value, 42)
  assert.equal(ui.activeKey.value, '')

  // A merged row filters by its service_key; the placeholder dest_host never
  // reaches the API and a service-scoped total is not the user's overall total.
  ui.selectHost(serviceRow())
  assert.equal(ui.activeTab.value, 'records')
  assert.deepEqual(ui.appliedService.value, { key: 'telegram', name: 'Telegram' })
  assert.equal(ui.appliedHost.value, '')
  assert.equal(ui.hostFilter.value, '')
  assert.equal(ui.activeKey.value, 'service:telegram')
  assert.equal(visitCalls[1].params.service, 'telegram')
  assert.equal(visitCalls[1].params.host, undefined)
  visitCalls[1].resolve({ items: [], total: 7 })
  await tick()
  assert.equal(ui.total.value, 7)
  assert.equal(ui.headerCount.value, 42)
  assert.match(ui.filterTitle.value, /已按服务 Telegram 筛选/)
  assert.match(ui.emptyText.value, /「Telegram」/)

  // Clearing through the chip restores the unfiltered list.
  ui.clearServiceFilter()
  assert.equal(ui.appliedService.value, null)
  assert.equal(ui.activeKey.value, '')
  assert.equal(ui.page.value, 1)
  assert.equal(visitCalls[2].params.service, undefined)
  assert.equal(visitCalls[2].params.host, undefined)
  visitCalls[2].resolve({ items: [], total: 42 })
  await tick()
  assert.equal(ui.headerCount.value, 42)

  // A merged row must never leak its placeholder into a host filter, and a
  // plain row selected afterwards replaces the service filter.
  ui.selectHost(serviceRow())
  visitCalls[3].resolve({ items: [], total: 7 })
  ui.selectHost(topRow())
  assert.equal(ui.appliedService.value, null)
  assert.equal(ui.appliedHost.value, 'a.example')
  assert.equal(ui.activeKey.value, 'a.example')
  assert.equal(visitCalls[4].params.service, undefined)
  assert.equal(visitCalls[4].params.host, 'a.example')
  visitCalls[4].resolve({ items: [], total: 5 })

  // A domain search replaces the service filter instead of AND-ing with it
  // (a record cannot be both a domain and a service IP).
  ui.selectHost(serviceRow())
  visitCalls[5].resolve({ items: [], total: 7 })
  ui.hostFilter.value = 'b.example'
  ui.onSearch()
  assert.equal(ui.appliedService.value, null)
  assert.equal(ui.activeKey.value, 'b.example')
  assert.equal(visitCalls[6].params.service, undefined)
  assert.equal(visitCalls[6].params.host, 'b.example')
  visitCalls[6].resolve({ items: [], total: 3 })

  // Switching users drops the service filter with the host filter and
  // discards the stale service-scoped response.
  ui.selectHost(serviceRow())
  const staleCall = visitCalls[7]
  ui.props.userId = 20
  await tick()
  assert.equal(ui.activeTab.value, 'top')
  assert.equal(ui.appliedService.value, null)
  assert.equal(ui.activeKey.value, '')
  staleCall.resolve({ items: [{ id: 99, dest_host: '149.154.167.51' }], total: 999 })
  await tick()
  assert.equal(ui.items.value.length, 0)
  assert.equal(visitCalls[8].userId, 20)
  assert.equal(visitCalls[8].params.service, undefined)
  visitCalls[8].resolve({ items: [{ id: 2, dest_host: 'b.example' }], total: 3 })
  await tick()
  assert.equal(ui.headerCount.value, 3)
})

test('VisitsPage drills down by service, toggles the active row off and resets with the other filters', async t => {
  const visitCalls = []
  // The helper resolves ../src/components/<name>.vue, so ../pages/<Name>
  // reaches a page the same way the LoginPage and ServersPage tests do.
  const ui = component(t, '../pages/VisitsPage', {}, {
    useId: () => 'vp-service',
    onMounted: () => {},
    onUnmounted: () => {},
    errorMessage: err => String(err),
    isoToLocalInput: () => '',
    localInputToIso: () => null,
    formatBytes: v => `${v} B`,
    formatDateTime: () => '',
    avatarColor: () => '',
    nameInitials: () => '',
    listVisits: params => {
      const pending = deferred()
      visitCalls.push({ params, ...pending })
      return pending.promise
    },
    getTopHosts: async () => ({ items: [] }),
    listUsers: async () => ({ items: [] }),
    listServers: async () => ({ items: [] }),
    listNodes: async () => ({ items: [] }),
    fetchAllPages: async () => ({ items: [] }),
  }, [
    'activeTab', 'hostFilter', 'appliedService', 'activeKey', 'hasFilters', 'filterTitle',
    'emptyText', 'page', 'pickHost', 'clearServiceFilter', 'clearHostFilter', 'onHostSearch',
    'resetFilters',
  ])

  // Selecting the merged row applies the service filter and drops the host filter.
  ui.hostFilter.value = 'a.example'
  ui.pickHost(serviceRow())
  assert.equal(ui.appliedService.value.key, 'telegram')
  assert.equal(ui.hostFilter.value, '')
  assert.equal(ui.activeKey.value, 'service:telegram')
  assert.equal(ui.hasFilters.value, true)
  assert.equal(ui.activeTab.value, 'records')
  assert.equal(visitCalls[0].params.service, 'telegram')
  assert.equal(visitCalls[0].params.host, undefined)
  visitCalls[0].resolve({ items: [], total: 0 })
  await tick()

  // This page toggles: clicking the applied row again clears the filter.
  ui.pickHost(serviceRow())
  assert.equal(ui.appliedService.value, null)
  assert.equal(ui.activeKey.value, '')
  assert.equal(visitCalls[1].params.service, undefined)
  visitCalls[1].resolve({ items: [], total: 0 })
  await tick()

  // A plain row switches back to the host filter, and toggles the same way.
  ui.pickHost(serviceRow())
  visitCalls[2].resolve({ items: [], total: 0 })
  ui.pickHost(topRow())
  assert.equal(ui.appliedService.value, null)
  assert.equal(ui.hostFilter.value, 'a.example')
  assert.equal(ui.activeKey.value, 'a.example')
  assert.equal(visitCalls[3].params.service, undefined)
  assert.equal(visitCalls[3].params.host, 'a.example')
  visitCalls[3].resolve({ items: [], total: 0 })
  ui.pickHost(topRow())
  assert.equal(ui.hostFilter.value, '')
  assert.equal(ui.activeKey.value, '')
  visitCalls[4].resolve({ items: [], total: 0 })

  // The service chip, a domain search and 重置 all drop the service filter.
  ui.pickHost(serviceRow())
  visitCalls[5].resolve({ items: [], total: 0 })
  ui.clearServiceFilter()
  assert.equal(ui.appliedService.value, null)
  assert.equal(ui.activeKey.value, '')
  visitCalls[6].resolve({ items: [], total: 0 })
  ui.pickHost(serviceRow())
  visitCalls[7].resolve({ items: [], total: 0 })
  ui.hostFilter.value = 'b.example'
  ui.onHostSearch()
  assert.equal(ui.appliedService.value, null)
  assert.equal(ui.activeKey.value, 'b.example')
  visitCalls[8].resolve({ items: [], total: 0 })
  ui.pickHost(serviceRow())
  visitCalls[9].resolve({ items: [], total: 0 })
  ui.resetFilters()
  assert.equal(ui.appliedService.value, null)
  assert.equal(ui.activeKey.value, '')
  assert.equal(ui.hasFilters.value, false)
  assert.equal(visitCalls[10].params.service, undefined)
  visitCalls[10].resolve({ items: [], total: 0 })
  await tick()
  assert.match(ui.emptyText.value, /^没有符合条件的访问记录$/)
})

test('TopHostsRank labels merged service rows and keeps the placeholder key for identity', t => {
  const merged = serviceRow({ hosts: Array.from({ length: 25 }, (_, i) => `149.154.167.${i + 1}`) })
  const plain = topRow()
  const ui = component(
    t,
    'TopHostsRank',
    { items: [merged, plain], metric: 'traffic', rangeLabel: '当天', layout: 'list' },
    { exports: {}, formatBytes: v => `${v} B` },
    ['displayName', 'memberCount', 'memberTitle', 'hostTooltip', 'isActive'],
  )

  assert.equal(ui.displayName(merged), 'Telegram')
  assert.equal(ui.displayName(plain), 'a.example')
  assert.equal(ui.memberCount(merged), 25)
  assert.equal(ui.memberCount(plain), 0)
  assert.equal(ui.memberCount(serviceRow({ hosts: undefined })), 0)

  // The title lists at most 20 member IPs and says how many were left out.
  const lines = ui.memberTitle(merged).split('\n')
  assert.equal(lines.length, 22)
  assert.equal(lines[0], '包含的 IP：')
  assert.equal(lines[1], '149.154.167.1')
  assert.equal(lines[20], '149.154.167.20')
  assert.match(lines[21], /其余 5 个/)
  const short = ui.memberTitle(serviceRow()).split('\n')
  assert.deepEqual(short, ['包含的 IP：', '149.154.167.51', '149.154.167.91'])

  // The placeholder key must never surface in the row tooltip.
  assert.doesNotMatch(ui.hostTooltip(merged), /service:/)
  assert.match(ui.hostTooltip(merged), /^Telegram · 5 次/)
  assert.match(ui.hostTooltip(plain), /^a\.example · 5 次/)

  // Highlight still compares against dest_host, so the placeholder key works.
  ui.props.activeKey = 'service:telegram'
  assert.equal(ui.isActive(merged), true)
  assert.equal(ui.isActive(plain), false)
  ui.props.activeKey = 'a.example'
  assert.equal(ui.isActive(merged), false)
  assert.equal(ui.isActive(plain), true)

  // The template has to consume these helpers rather than the raw dest_host.
  const source = readFileSync(new URL('../src/components/TopHostsRank.vue', import.meta.url), 'utf8')
  assert.match(source, /activeKey\?: string/)
  assert.doesNotMatch(source, /activeHost/)
  assert.match(source, /\(e: 'select', host: TopHost\): void/)
  assert.match(source, /:key="host\.dest_host"/)
  assert.match(source, /:aria-pressed="isActive\(host\)"/)
  assert.match(source, /@click="emit\('select', host\)"/)
  assert.match(source, /:title="hostTooltip\(host\)"/)
  assert.match(source, /class="host-name mono">\{\{ displayName\(host\) \}\}/)
  assert.match(source, /v-if="memberCount\(host\) > 0"\s+class="meta-members mono"\s+:title="memberTitle\(host\)"\s*>\{\{ memberCount\(host\) \}\} 个 IP</)
})

test('VisitTargetCell renders host:port and labels only rows that carry a service', t => {
  const cell = (host, port, service) =>
    component(t, 'VisitTargetCell', { host, port, service }, {}, ['address'])
  assert.equal(cell('149.154.167.51', 443).address.value, '149.154.167.51:443')
  assert.equal(cell('2001:b28:f23d::5', 443).address.value, '[2001:b28:f23d::5]:443')
  assert.equal(cell('a.example', 443).address.value, 'a.example:443')
  assert.equal(cell('a.example', 0).address.value, 'a.example')
  assert.equal(cell('2001:db8::1', -1).address.value, '2001:db8::1')

  const source = readFileSync(new URL('../src/components/VisitTargetCell.vue', import.meta.url), 'utf8')
  assert.match(source, /<span class="mono">\{\{ address \}\}<\/span>/)
  assert.match(source, /v-if="props\.service"\s+class="service-badge"\s*>\{\{ props\.service \}\}/)
  assert.doesNotMatch(source, /style="/)
  // The badge is the component's own scoped work and sticks to the four
  // semantic tokens it was given; no primitives, hex colours or new tokens.
  const style = source.match(/<style scoped>([\s\S]*?)<\/style>/)[1]
  assert.deepEqual(
    [...new Set([...style.matchAll(/var\((--[a-z0-9-]+)\)/g)].map(m => m[1]))].sort(),
    ['--color-accent', '--color-accent-border', '--color-accent-soft', '--radius-full'],
  )
  assert.doesNotMatch(style, /#[0-9a-fA-F]{3,8}\b|rgba?\(/)
})

test('visit views share VisitTargetCell and VisitsPage wires the service filter end to end', () => {
  for (const file of ['pages/VisitsPage.vue', 'components/user/UserVisits.vue', 'components/server-detail/ServerDetailActivity.vue']) {
    const source = readFileSync(new URL(`../src/${file}`, import.meta.url), 'utf8')
    assert.match(source, /import VisitTargetCell from '@\/components\/VisitTargetCell\.vue'/, file)
    assert.match(source, /<VisitTargetCell\s+:host="row\.dest_host"\s+:port="row\.dest_port"\s+:service="row\.service"\s*\/>/, file)
    assert.doesNotMatch(source, /formatTarget/, file)
  }

  const visits = readFileSync(new URL('../src/pages/VisitsPage.vue', import.meta.url), 'utf8')
  // Request parameters carry the applied service key.
  assert.match(visits, /host: hostFilter\.value\.trim\(\) \|\| undefined,\s+service: appliedService\.value\?\.key,/)
  assert.match(visits, /function pickHost\(host: TopHost\)/)
  assert.match(visits, /:active-key="activeKey"/)
  assert.match(visits, /@select="pickHost"/)
  // hasFilters / 重置 both account for the service filter (blocks are cut at
  // their column-0 closer so the assertion cannot be satisfied by later code).
  assert.match(visits.match(/const hasFilters = computed\([\s\S]*?\n\)\n/)[0], /appliedService\.value/)
  assert.match(visits.match(/function resetFilters\(\) \{[\s\S]*?\n\}/)[0], /appliedService\.value = null/)
  // The records toolbar shows a removable 服务 chip built like the 域名 chip.
  assert.match(visits, /title="清除域名筛选"\s+@click="clearHostFilter"[\s\S]*?<span class="chip-label">域名<\/span>/)
  assert.match(visits, /class="active-host-chip"\s+title="清除服务筛选"\s+@click="clearServiceFilter"[\s\S]*?<span class="chip-label">服务<\/span>\s+<span class="chip-val">\{\{ appliedService\.name \}\}<\/span>/)
  // While a service filter is applied, text typed into the search box (not
  // applied yet) must not surface as a second, unapplied 域名 chip.
  assert.match(visits, /v-if="hostFilter && !appliedService"\s+type="button"\s+class="active-host-chip"\s+title="清除域名筛选"/)

  const userVisits = readFileSync(new URL('../src/components/user/UserVisits.vue', import.meta.url), 'utf8')
  assert.match(userVisits, /const service = appliedService\.value\?\.key[\s\S]*?getUserVisits\(props\.userId, \{\s+host,\s+service,/)
  assert.match(userVisits, /function selectHost\(host: TopHost\)/)
  assert.match(userVisits, /:active-key="activeKey"/)
  assert.match(userVisits, /@select="selectHost"/)
  // Each view keeps its own chip title convention (UserVisits prefixes 点击).
  assert.match(userVisits, /title="点击清除服务筛选"\s+@click="clearServiceFilter"/)
  // The user switch resets the service filter together with the host filter.
  const userSwitch = userVisits.match(/\(\) => props\.userId,[\s\S]*?\n {2}\},\n\)\n/)[0]
  assert.match(userSwitch, /appliedHost\.value = ''\s+appliedService\.value = null\s+page\.value = 1/)
})

function nodeFormDialog(t, node, server, mocks = {}) {
  return component(
    t,
    'NodeFormDialog',
    { open: false, node },
    {
      createNode: async () => ({}),
      updateNode: async () => ({}),
      generateRealityKeypair: async () => ({}),
      getNode: async () => ({ settings: { cipher: 'aes-128-gcm' }, server }),
      fetchAllPages: async () => ({ items: [server] }),
      listServers: async () => ({ items: [server] }),
      listNodes: async () => ({ items: [] }),
      listCustomNodes: async () => ({ items: [] }),
      getCustomNodeEntries: async () => ({ entries: [] }),
      SHADOWSOCKS_METHODS: ['aes-128-gcm'],
      protocolLabel: label => label,
      useToastStore: () => ({ show: () => {} }),
      listWarpAccounts: async () => [],
      registerWarpAccount: async () => ({}),
      ...loadModule('components/node-form/validation'),
      ...mocks,
    },
    ['address', 'ipv6Enabled', 'ipv6Address', 'serverChoice', 'isEdit'],
  )
}

const v6Server = { id: 1, name: 'HK-1', ip: '', observed_ip: '203.0.113.8', ipv6: '', observed_ipv6: '2001:db8::1' }

function nodeWithoutV6Entry(overrides = {}) {
  return {
    id: 17,
    server_id: 1,
    name: 'HK-SS',
    address: 'hk01.example.com',
    protocol: 'shadowsocks',
    tags: [],
    ipv6_enabled: false,
    ipv6_address: '',
    server: v6Server,
    ...overrides,
  }
}

test('enabling the IPv6 entry prefills the server v6 when editing, as it does when creating', async t => {
  const create = nodeFormDialog(t, null, v6Server)
  create.props.open = true
  await tick()
  create.serverChoice.value = 1
  await tick()
  create.ipv6Enabled.value = true
  await tick()
  assert.equal(create.ipv6Address.value, '2001:db8::1')

  const edit = nodeFormDialog(t, nodeWithoutV6Entry(), v6Server)
  edit.props.open = true
  await tick()
  assert.equal(edit.isEdit.value, true)
  assert.equal(edit.ipv6Address.value, '')
  edit.ipv6Enabled.value = true
  await tick()
  assert.equal(edit.ipv6Address.value, '2001:db8::1')

  // A server without any v6 on record leaves the field for the admin to fill.
  const noV6 = { ...v6Server, observed_ipv6: '' }
  const manual = nodeFormDialog(t, nodeWithoutV6Entry({ server: noV6 }), noV6)
  manual.props.open = true
  await tick()
  manual.ipv6Enabled.value = true
  await tick()
  assert.equal(manual.ipv6Address.value, '')
})

test('a stored node IPv6 address is never replaced and the prefill follows the fresher detail', async t => {
  const stored = nodeFormDialog(t, nodeWithoutV6Entry({ ipv6_enabled: true, ipv6_address: '2606:db8::dead' }), v6Server)
  stored.props.open = true
  await tick()
  assert.equal(stored.ipv6Address.value, '2606:db8::dead')

  // Stale list row without v6: the detail response supplies it.
  const noV6 = { ...v6Server, observed_ipv6: '' }
  const stale = nodeFormDialog(t, nodeWithoutV6Entry({ server: noV6 }), v6Server)
  stale.props.open = true
  await tick()
  stale.ipv6Enabled.value = true
  await tick()
  assert.equal(stale.ipv6Address.value, '2001:db8::1')
})

class FakeApiError extends Error {
  constructor(status, message) {
    super(message)
    this.status = status
  }
}

function authPage(context, getSetupStatus, overrides = {}, name = 'login') {
  const route = { name, query: { redirect: '/users' }, meta: { public: true } }
  const visits = []
  const router = { replace(target) {
    visits.push(target)
    route.name = target.name
    route.query = target.query ?? {}
  } }
  const auth = { hydrate: async () => false, ...overrides }
  let mounted
  const ui = component(context, '../pages/LoginPage', {}, {
    useRoute: () => route,
    useRouter: () => router,
    useThemeStore: () => ({}),
    useAuthStore: () => auth,
    onMounted: callback => { mounted = callback },
    ApiError: FakeApiError,
    getSetupStatus,
    __APP_VERSION__: 'test',
    Monitor: {}, Moon: {}, Sun: {},
  }, ['username', 'password', 'confirmation', 'mode', 'submit', 'error', 'checkSetup'])
  ui.username.value = ' root '
  ui.password.value = ui.confirmation.value = ' example-pass '
  return { ...ui, visits, mounted }
}

test('setup needs a positive status, matching passwords and a single submit', async context => {
  const calls = []
  let unavailable = true
  const ui = authPage(context, async () => {
    if (unavailable) throw new Error('status unavailable')
    return { required: true }
  }, { initialize: async (...args) => calls.push(args) })
  await ui.mounted()
  assert.equal(ui.mode.value, 'failed')
  await ui.submit()
  unavailable = false
  await ui.checkSetup()
  assert.equal(ui.mode.value, 'setup')
  ui.confirmation.value = 'different'
  await ui.submit()
  assert.match(ui.error.value, /不一致/)
  assert.equal(calls.length, 0)
  ui.confirmation.value = ui.password.value
  await Promise.all([ui.submit(), ui.submit()])
  assert.deepEqual(calls, [['root', ' example-pass ']])
  assert.deepEqual(ui.visits, [{ name: 'setup' }, '/'])
})

test('closed setup or a lost response rechecks status without replaying credentials', async context => {
  for (const status of [409, 0]) {
    let submissions = 0
    const ui = authPage(context, async () => ({ required: submissions === 0 }), {
      async initialize() {
        submissions++
        throw new FakeApiError(status, 'try again')
      },
      hydrate: async () => status === 0,
    }, 'setup')
    await ui.mounted()
    await ui.submit()
    assert.equal(submissions, 1)
    assert.equal(ui.password.value, '')
    assert.equal(ui.confirmation.value, '')
    assert.deepEqual(ui.visits, [status === 0 ? '/' : { name: 'login' }])
  }
})

test('normal login preserves the deep link and accepts existing short passwords', async context => {
  const calls = []
  const ui = authPage(context, async () => ({ required: false }), {
    login: async (...args) => calls.push(args),
  })
  await ui.mounted()
  ui.password.value = 'short'
  await ui.submit()
  assert.deepEqual(calls, [['root', 'short']])
  assert.deepEqual(ui.visits, ['/users'])
})

// Manual clock for the public IP refresh wait: the component reads its
// deadline through Date.now() and schedules polls with setTimeout.
function fakeClock() {
  let now = 1000000
  let nextId = 1
  const timers = new Map()
  return {
    globals: {
      Date: { now: () => now },
      setTimeout: (fn, delay) => {
        const id = nextId++
        timers.set(id, { fn, at: now + delay })
        return id
      },
      clearTimeout: id => {
        timers.delete(id)
      },
    },
    async advance(ms) {
      now += ms
      for (const [id, timer] of [...timers]) {
        if (timer.at <= now) {
          timers.delete(id)
          timer.fn()
        }
      }
      await tick()
    },
    pending: () => timers.size,
  }
}

function updatePage(context, mocks = {}) {
  const clock = fakeClock()
  const document = { hidden: false, addEventListener() {}, removeEventListener() {} }
  let unmount
  const ui = component(context, '../pages/ServersPage', {}, {
    ...clock.globals,
    onMounted() {},
    onBeforeUnmount(callback) { unmount = callback },
    document,
    useToastStore: () => ({ show() {} }),
    useOverviewStore: () => ({}),
    useRouter: () => ({}),
    fetchAllPages: async () => ({ items: [] }),
    ...mocks,
  }, ['items', 'selected', 'query', 'updateCandidates', 'requestUpdate', 'updateTarget', 'confirmUpdate',
    'updateError', 'updatingCount', 'load', 'onVisibilityChange'])
  return { ...ui, clock, document, unmount }
}

test('Server selection survives eligibility changes without targeting unselected Agents', async context => {
  const ui = updatePage(context)
  const server = { id: 1, name: 'HK', panel_version: 'v2', agent_update: { eligible: true } }
  ui.items.value = [server, { ...server, id: 2, name: 'JP' }]
  ui.selected.value = [1]
  await tick()
  assert.deepEqual(ui.updateCandidates.value.map(row => row.id), [1])

  ui.items.value[0].agent_update = { eligible: false, reason: '版本已一致' }
  await tick()
  assert.deepEqual(ui.selected.value, [1])
  assert.deepEqual(ui.updateCandidates.value, [])
  ui.requestUpdate(ui.updateCandidates.value)
  assert.equal(ui.updateTarget.value, null)
  ui.selected.value = []
  assert.deepEqual(ui.updateCandidates.value.map(row => row.id), [2])

  const source = readFileSync(new URL('../src/pages/ServersPage.vue', import.meta.url), 'utf8')
  assert.match(source, /v-model:selected="selected"\s+selectable/)
  assert.match(source, /v-model="selected"\s+type="checkbox"/)
  assert.doesNotMatch(source, /:can-select=|:disabled="!canUpdate\(srv\)"/)
  assert.match(source, /:disabled="!updateCandidates.length \|\| submittingUpdate"/)
  assert.match(source, /@click="requestUpdate\(updateCandidates\)"/)
})

test('Agent updates only send confirmed eligible IDs and the original target, even if the list changes', async context => {
  const requests = []
  const posted = deferred()
  const ui = updatePage(context, { queueAgentUpdates(request) { requests.push(request); return posted.promise } })
  const server = { id: 1, name: 'HK', panel_version: 'abcdef1', agent_update: { eligible: true } }
  ui.items.value = [server, { ...server, id: 2, name: 'JP' }, { ...server, id: 3, agent_update: undefined },
    { ...server, id: 4, agent_update: { eligible: false, reason: '离线' } }]
  assert.deepEqual(ui.updateCandidates.value.map(row => row.id), [1, 2])
  ui.selected.value = [1, 2, 3, 4]
  ui.query.value = 'HK'
  await tick()
  assert.deepEqual(ui.selected.value, [1, 3, 4])
  assert.deepEqual(ui.updateCandidates.value.map(row => row.id), [1])
  ui.requestUpdate(ui.updateCandidates.value)
  assert.match(ui.updateTarget.value.message, /HK.*abcdef1/)
  assert.match(ui.updateTarget.value.message, /中断/)
  assert.equal(requests.length, 0)
  ui.items.value = [{ ...server, id: 99, panel_version: 'new' }]
  const active = ui.confirmUpdate()
  await ui.confirmUpdate()
  assert.deepEqual(requests, [{ ids: [1], target_version: 'abcdef1' }])
  posted.resolve({ queued: 1, skipped: 0 })
  await active
  assert.equal(ui.updateTarget.value, null)
  const source = readFileSync(new URL('../src/pages/ServersPage.vue', import.meta.url), 'utf8')
  assert.match(source, /@confirm="confirmUpdate"/)
  for (const row of ['row', 'srv']) assert.ok(source.includes(`@update="requestUpdate([${row}])"`))
})

test('Agent update batches reject mixed versions and oversized submissions; conflicts never trigger automatic retries', async context => {
  const posts = []
  const ui = updatePage(context, { queueAgentUpdates(input) { posts.push(input); throw new Error('目标版本已变化') } })
  const server = { id: 1, panel_version: 'v1.0.0', agent_update: { eligible: true } }
  ui.requestUpdate([server, { ...server, id: 2, panel_version: 'v1.0.1' }])
  assert.equal(ui.updateTarget.value, null)
  ui.requestUpdate(Array.from({ length: 501 }, (_, index) => ({ ...server, id: index + 1 })))
  assert.match(ui.updateError.value, /500/)
  assert.equal(ui.updateTarget.value, null)
  ui.requestUpdate([server, { ...server, id: 2 }])
  assert.match(ui.updateTarget.value.message, /2 台/)
  await ui.confirmUpdate()
  await ui.confirmUpdate()
  assert.deepEqual(posts, [{ ids: [1, 2], target_version: 'v1.0.0' }])
  assert.match(ui.updateError.value, /目标版本已变化/)
})

test('Agent progress polling runs only when visible, pending and mounted', async context => {
  let state = 'queued'
  const ui = updatePage(context, { fetchAllPages: async () => ({ items: [{ id: 2, agent_update: { eligible: false, state } }] }) })
  await ui.load()
  assert.equal(ui.updatingCount.value, 1)
  assert.equal(ui.clock.pending(), 1)
  ui.document.hidden = true
  ui.onVisibilityChange()
  assert.equal(ui.clock.pending(), 0)
  ui.document.hidden = false
  state = 'downloading'
  ui.onVisibilityChange()
  await tick()
  assert.equal(ui.clock.pending(), 1)
  state = 'restarting'
  await ui.clock.advance(5000)
  assert.equal(ui.updatingCount.value, 1)
  state = 'rolled_back'
  await ui.clock.advance(5000)
  assert.equal(ui.updatingCount.value, 0)
  assert.equal(ui.clock.pending(), 0)
  state = 'queued'
  await ui.load()
  ui.unmount()
  assert.equal(ui.clock.pending(), 0)
})

const SYNCED_MESSAGE = '公网 IPv4 / IPv6 已同步'
const NO_RESPONSE_MESSAGE = 'Agent 未响应公网 IP 同步，请确认 Agent 在线且为最新版本'
// 60s deadline polled every 2.5s.
const WAIT_POLLS = 24

function refreshButton(t, mocks = {}) {
  const clock = fakeClock()
  let unmount = () => {}
  const ui = component(
    t,
    'ServerPublicIPRefreshButton',
    { serverId: 7, syncedAt: null },
    {
      ...clock.globals,
      onUnmounted: cb => {
        unmount = cb
      },
      useToastStore: () => ({ show: (message, tone) => toasts.push({ message, tone }) }),
      ApiError: FakeApiError,
      errorMessage: err => err.message,
      refreshServerPublicIp: async () => ({ queued: true }),
      getServer: async () => {
        throw new Error('getServer must be mocked')
      },
      ...mocks,
    },
    ['refresh', 'refreshing', 'pollTimer'],
  )
  return { ...ui, unmount: () => unmount(), clock }
}

test('ServerPublicIPRefreshButton polls until the agent reports and emits every poll', async t => {
  toasts = []
  const posts = []
  const polls = []
  const ui = refreshButton(t, {
    refreshServerPublicIp: async serverId => {
      posts.push(serverId)
      return { queued: true }
    },
    getServer: serverId => {
      const pending = deferred()
      polls.push({ serverId, ...pending })
      return pending.promise
    },
  })

  const waiting = ui.refresh()
  assert.equal(ui.refreshing.value, true)
  // A second click while waiting is ignored.
  await ui.refresh()
  await waiting
  assert.deepEqual(posts, [7])
  assert.notEqual(ui.pollTimer.value, null)
  assert.equal(polls.length, 0)

  await ui.clock.advance(2500)
  assert.equal(polls.length, 1)
  assert.equal(polls[0].serverId, 7)
  const pendingReport = { id: 7, observed_ip: '203.0.113.7', public_ip_refreshed_at: null }
  polls[0].resolve(pendingReport)
  await tick()
  // Every poll refreshes the card, even before the agent has reported.
  assert.deepEqual(ui.emitted, [['updated', pendingReport]])
  assert.equal(ui.refreshing.value, true)
  assert.deepEqual(toasts, [])

  // The page adopted the polled detail; the baseline is the click-time value.
  ui.props.syncedAt = pendingReport.public_ip_refreshed_at
  await ui.clock.advance(2500)
  assert.equal(polls.length, 2)
  const synced = { id: 7, observed_ip: '198.51.100.4', public_ip_refreshed_at: '2026-12-10T10:00:00.123456789Z' }
  polls[1].resolve(synced)
  await tick()
  assert.equal(ui.refreshing.value, false)
  assert.equal(ui.pollTimer.value, null)
  assert.equal(ui.clock.pending(), 0)
  assert.deepEqual(toasts, [{ message: SYNCED_MESSAGE, tone: 'success' }])
  assert.deepEqual(ui.emitted, [
    ['updated', pendingReport],
    ['updated', synced],
  ])

  // A finished wait leaves nothing running behind.
  await ui.clock.advance(60000)
  assert.equal(polls.length, 2)
})

test('ServerPublicIPRefreshButton waits for the report time to move off the click-time value', async t => {
  toasts = []
  const polls = []
  const ui = refreshButton(t, {
    getServer: () => {
      const pending = deferred()
      polls.push(pending)
      return pending.promise
    },
  })
  const earlier = '2026-12-10T09:00:00.000000000Z'
  ui.props.syncedAt = earlier

  await ui.refresh()
  // An unchanged report time (an earlier refresh of this process) is not
  // the answer to this request.
  await ui.clock.advance(2500)
  polls[0].resolve({ id: 7, observed_ip: '198.51.100.4', public_ip_refreshed_at: earlier })
  await tick()
  assert.equal(ui.refreshing.value, true)
  assert.deepEqual(toasts, [])

  await ui.clock.advance(2500)
  polls[1].resolve({ id: 7, observed_ip: '198.51.100.4', public_ip_refreshed_at: '2026-12-10T09:00:01.000000000Z' })
  await tick()
  assert.equal(ui.refreshing.value, false)
  assert.deepEqual(toasts, [{ message: SYNCED_MESSAGE, tone: 'success' }])
})

test('ServerPublicIPRefreshButton gives up with a hint when the agent never reports', async t => {
  toasts = []
  let polls = 0
  const ui = refreshButton(t, {
    getServer: async () => {
      polls += 1
      return { id: 7, public_ip_refreshed_at: null }
    },
  })
  await ui.refresh()
  for (let i = 0; i < WAIT_POLLS; i += 1) await ui.clock.advance(2500)

  assert.equal(polls, WAIT_POLLS)
  assert.equal(ui.refreshing.value, false)
  assert.equal(ui.pollTimer.value, null)
  assert.equal(ui.clock.pending(), 0)
  assert.deepEqual(toasts, [{ message: NO_RESPONSE_MESSAGE, tone: undefined }])
  await ui.clock.advance(60000)
  assert.equal(polls, WAIT_POLLS)
})

test('ServerPublicIPRefreshButton polls through transient failures until the deadline', async t => {
  toasts = []
  let polls = 0
  const ui = refreshButton(t, {
    getServer: async () => {
      polls += 1
      throw new Error('network blip')
    },
  })
  await ui.refresh()
  await ui.clock.advance(2500)
  // A failed poll neither emits nor ends the wait.
  assert.equal(polls, 1)
  assert.deepEqual(ui.emitted, [])
  assert.equal(ui.refreshing.value, true)
  assert.deepEqual(toasts, [])

  for (let i = 1; i < WAIT_POLLS; i += 1) await ui.clock.advance(2500)
  assert.equal(polls, WAIT_POLLS)
  assert.equal(ui.refreshing.value, false)
  assert.deepEqual(toasts, [{ message: NO_RESPONSE_MESSAGE, tone: undefined }])
})

test('ServerPublicIPRefreshButton drops a refresh response that lands after unmount', async t => {
  toasts = []
  const queued = deferred()
  let polls = 0
  const ui = refreshButton(t, {
    refreshServerPublicIp: () => queued.promise,
    getServer: async () => {
      polls += 1
      return { id: 7, public_ip_refreshed_at: '2026-12-10T10:00:00Z' }
    },
  })

  const inflight = ui.refresh()
  ui.unmount()
  assert.equal(ui.refreshing.value, false)
  queued.resolve({ queued: true })
  await inflight
  // Leaving the page must not start polling for the server left behind.
  assert.equal(ui.pollTimer.value, null)
  assert.equal(ui.clock.pending(), 0)
  assert.deepEqual(ui.emitted, [])
  assert.deepEqual(toasts, [])
  await ui.clock.advance(60000)
  assert.equal(polls, 0)
})

test('ServerPublicIPRefreshButton drops a poll that lands after unmount', async t => {
  toasts = []
  const detail = deferred()
  let polls = 0
  const ui = refreshButton(t, {
    getServer: () => {
      polls += 1
      return detail.promise
    },
  })
  await ui.refresh()
  await ui.clock.advance(2500)
  assert.equal(polls, 1)

  ui.unmount()
  detail.resolve({ id: 7, observed_ip: '198.51.100.4', public_ip_refreshed_at: '2026-12-10T10:00:00Z' })
  await tick()
  assert.deepEqual(ui.emitted, [])
  assert.deepEqual(toasts, [])
  assert.equal(ui.pollTimer.value, null)
  assert.equal(ui.clock.pending(), 0)
  await ui.clock.advance(60000)
  assert.equal(polls, 1)
})

test('ServerPublicIPRefreshButton joins the waiting refresh on 409', async t => {
  toasts = []
  let polls = 0
  const ui = refreshButton(t, {
    refreshServerPublicIp: async () => {
      throw new FakeApiError(409, 'a public IP refresh is already waiting for the agent')
    },
    getServer: async () => {
      polls += 1
      return { id: 7, public_ip_refreshed_at: null }
    },
  })
  await ui.refresh()
  assert.deepEqual(toasts, [])
  assert.equal(ui.refreshing.value, true)
  await ui.clock.advance(2500)
  assert.equal(polls, 1)
})

test('ServerPublicIPRefreshButton reports other failures without polling, then accepts a retry', async t => {
  toasts = []
  let posts = 0
  let polls = 0
  const ui = refreshButton(t, {
    refreshServerPublicIp: async () => {
      posts += 1
      if (posts === 1) throw new FakeApiError(500, 'internal error')
      return { queued: true }
    },
    getServer: async () => {
      polls += 1
      return { id: 7, public_ip_refreshed_at: null }
    },
  })

  await ui.refresh()
  assert.deepEqual(toasts, [{ message: 'internal error', tone: 'danger' }])
  assert.equal(ui.refreshing.value, false)
  assert.equal(ui.pollTimer.value, null)
  await ui.clock.advance(60000)
  assert.equal(polls, 0)

  // The button is usable again right away.
  await ui.refresh()
  assert.equal(ui.refreshing.value, true)
  await ui.clock.advance(2500)
  assert.equal(polls, 1)
  assert.equal(toasts.length, 1)
})

function fakeTimers() {
  const pending = new Map()
  let nextId = 1
  return {
    globals: {
      setTimeout: (fn, delay) => {
        const id = nextId++
        pending.set(id, { fn, delay })
        return id
      },
      clearTimeout: id => pending.delete(id),
    },
    withDelay: delay => [...pending.values()].filter(timer => timer.delay === delay).length,
    fire: delay => {
      for (const [id, timer] of [...pending]) {
        if (timer.delay === delay) {
          pending.delete(id)
          timer.fn()
        }
      }
    },
    count: () => pending.size,
  }
}

function loadOverviewStore(t, mocks = {}) {
  let source = readFileSync(new URL('../src/stores/overview.ts', import.meta.url), 'utf8')
  const ast = ts.createSourceFile('overview.ts', source, ts.ScriptTarget.Latest, true, ts.ScriptKind.TS)
  for (const node of [...ast.statements].reverse()) {
    if (ts.isImportDeclaration(node)) source = source.slice(0, node.getFullStart()) + source.slice(node.end)
  }
  const js = ts.transpileModule(`${source}\nreturn { useOverviewStore }`, {
    compilerOptions: { target: ts.ScriptTarget.ES2022, module: ts.ModuleKind.CommonJS },
  }).outputText
  const env = {
    exports: {},
    computed,
    ref,
    defineStore: (_name, setup) => setup,
    document: { hidden: false, addEventListener() {}, removeEventListener() {} },
    getDashboard: async () => {
      throw new Error('getDashboard must be mocked')
    },
    errorMessage: err => String(err),
    openDashboardEvents: () => null,
    ...mocks,
  }
  const scope = effectScope()
  t.after(() => scope.stop())
  return scope.run(() => {
    const factory = new Function(...Object.keys(env), js)(...Object.values(env))
    return factory.useOverviewStore()
  })
}

function mockEventsStream() {
  const streams = []
  return {
    streams,
    open: handlers => {
      const handle = {
        handlers,
        closed: false,
        close() {
          this.closed = true
        },
      }
      streams.push(handle)
      return handle
    },
  }
}

const zeroDashboard = {
  users_total: 0, users_online: 0, servers_total: 0, servers_online: 0,
  nodes_total: 0, groups_total: 0,
  traffic_today_bytes: 0, devices_current: 0,
}

test('overview store applies SSE snapshots and keeps polling paused while the stream is healthy', async t => {
  const timers = fakeTimers()
  const events = mockEventsStream()
  let polls = 0
  const store = loadOverviewStore(t, {
    ...timers.globals,
    document: { hidden: true, addEventListener() {}, removeEventListener() {} },
    getDashboard: async () => {
      polls += 1
      throw new Error('polling must stay paused while SSE feeds snapshots')
    },
    openDashboardEvents: events.open,
  })

  store.startPolling()
  assert.equal(events.streams.length, 1)
  assert.equal(polls, 0)
  assert.equal(store.stats.value, null)

  events.streams[0].handlers.snapshot({
    users_total: 12, users_online: 3, servers_total: 2, servers_online: 2,
    nodes_total: 5, groups_total: 1,
    traffic_today_bytes: 456, devices_current: 7,
  })
  assert.equal(store.stats.value.users_total, 12)
  assert.equal(store.stats.value.servers_online, 2)
  assert.equal(store.error.value, '')
  assert.ok(store.lastUpdatedAt.value instanceof Date)
  assert.equal(timers.count(), 0)

  store.stopPolling()
  assert.equal(events.streams[0].closed, true)
  assert.equal(timers.count(), 0)
})

test('overview store falls back to polling when SSE fails and abandons it after one retry', async t => {
  const timers = fakeTimers()
  const events = mockEventsStream()
  const polls = []
  const store = loadOverviewStore(t, {
    ...timers.globals,
    getDashboard: () => {
      const pending = deferred()
      polls.push(pending)
      return pending.promise
    },
    openDashboardEvents: events.open,
  })

  store.startPolling()
  assert.equal(events.streams.length, 1)
  assert.equal(polls.length, 1)
  polls[0].resolve(zeroDashboard)
  await tick()
  assert.equal(timers.withDelay(30000), 1)

  events.streams[0].handlers.error()
  assert.equal(events.streams[0].closed, true)
  assert.equal(polls.length, 2)
  assert.equal(timers.withDelay(60000), 1)

  polls[1].resolve({ ...zeroDashboard, users_total: 1 })
  await tick()
  assert.equal(timers.withDelay(30000), 1)
  assert.equal(store.stats.value.users_total, 1)
  assert.equal(store.error.value, '')

  timers.fire(60000)
  assert.equal(events.streams.length, 2)

  events.streams[1].handlers.error()
  assert.equal(events.streams[1].closed, true)
  assert.equal(timers.withDelay(60000), 0)
  assert.equal(events.streams.length, 2)
  assert.equal(polls.length, 3)

  polls[2].resolve(zeroDashboard)
  await tick()
  assert.equal(timers.withDelay(30000), 1)

  timers.fire(30000)
  await tick()
  assert.equal(polls.length, 4)
  polls[3].resolve({ ...zeroDashboard, users_total: 2 })
  await tick()
  assert.equal(store.stats.value.users_total, 2)
  assert.equal(timers.withDelay(30000), 1)

  store.stopPolling()
  assert.equal(timers.count(), 0)
})

test('RuleEditor preserves trailing commas/newlines while committing parsed entries immediately', t => {
  const policyModel = ref({
    default_exit: { type: 'direct' },
    rules: [{ exit: { type: 'warp' }, domains_suffix: ['openai.com'], rule_sets: [], geoip: [], ip_cidr: [], ip_is_private: false }],
  })
  const ui = component(
    t,
    'routing/RuleEditor',
    { nodeOptions: [], customSources: [], entriesBySource: {}, loadingEntriesFor: null },
    {
      toRaw,
      defineModel: () => policyModel,
      ...loadModule('utils/routing'),
    },
    ['csv', 'writeCsv', 'syncCsvDraft'],
  )

  const rule = policyModel.value.rules[0]
  ui.writeCsv(rule, 'domains_suffix', 'openai.com,')
  assert.equal(ui.csv(rule, 'domains_suffix'), 'openai.com,')
  assert.deepEqual(rule.domains_suffix, ['openai.com'])

  ui.writeCsv(rule, 'domains_suffix', 'openai.com\n')
  assert.equal(ui.csv(rule, 'domains_suffix'), 'openai.com\n')
  assert.deepEqual(rule.domains_suffix, ['openai.com'])

  ui.writeCsv(rule, 'domains_suffix', 'openai.com, claude.ai')
  assert.equal(ui.csv(rule, 'domains_suffix'), 'openai.com, claude.ai')
  assert.deepEqual(rule.domains_suffix, ['openai.com', 'claude.ai'])

  ui.syncCsvDraft(rule, 'domains_suffix')
  assert.equal(ui.csv(rule, 'domains_suffix'), 'openai.com, claude.ai')
})

test('RuleEditor offers 拦截 for rule exits only and switches a rule to it', t => {
  const policyModel = ref({
    default_exit: { type: 'direct' },
    rules: [{ exit: { type: 'direct' }, domains_suffix: ['ads.example.com'], rule_sets: [], geoip: [], ip_cidr: [], ip_is_private: false }],
  })
  const ui = component(
    t,
    'routing/RuleEditor',
    { nodeOptions: [], customSources: [], entriesBySource: {}, loadingEntriesFor: null },
    {
      toRaw,
      defineModel: () => policyModel,
      ...loadModule('utils/routing'),
    },
    ['exitKind', 'setExitKind', 'setDefaultExitKind', 'exitKindItems', 'defaultExitKindItems', 'exitLabel'],
  )

  // 规则出口可选「拦截」；默认出口不接受（后端保存返回 422）。
  assert.ok(ui.exitKindItems.some((item) => item.value === 'reject' && item.label === '拦截'))
  assert.ok(!ui.defaultExitKindItems.some((item) => item.value === 'reject'))
  assert.deepEqual(ui.defaultExitKindItems.map((item) => item.value), ['direct', 'warp', 'managed', 'custom'])

  const rule = policyModel.value.rules[0]
  ui.setExitKind(rule, 'reject')
  assert.deepEqual(rule.exit, { type: 'reject' })
  assert.equal(ui.exitKind(rule.exit), 'reject')
  assert.equal(ui.exitLabel(rule), '拦截')

  // 切换回其他类型不会残留任何目标字段。
  ui.setExitKind(rule, 'direct')
  assert.deepEqual(rule.exit, { type: 'direct' })
  ui.setExitKind(rule, 'managed')
  assert.deepEqual(rule.exit, { type: 'managed', node_id: 0 })

  // 默认出口保持四种类型。
  ui.setDefaultExitKind('warp')
  assert.deepEqual(policyModel.value.default_exit, { type: 'warp' })

  // 模板必须真的把两份候选接到对应的选择器上（否则默认出口会漏出「拦截」）。
  const template = readFileSync(new URL('../src/components/routing/RuleEditor.vue', import.meta.url), 'utf8')
  assert.match(template, /:items="defaultExitKindItems"/)
  assert.match(template, /:items="exitKindItems"/)
  assert.match(template, /v-if="exitKind\(rule\.exit\) === 'reject'"/)
  assert.match(template, /需排在会命中同一流量的规则之前才会生效/)
})

test('normalizeRoutingRules fills omitted legacy matcher fields', () => {
  const { normalizeDefaultExit, normalizeRoutingExit, normalizeRoutingRules } = loadModule('utils/routing')
  assert.deepEqual(normalizeRoutingExit(null), { type: 'direct' })
  assert.deepEqual(normalizeRoutingExit(undefined), { type: 'direct' })
  assert.deepEqual(normalizeRoutingExit({ type: 'unknown' }), { type: 'direct' })
  assert.deepEqual(normalizeRoutingExit({ type: 'managed' }), { type: 'managed', node_id: 0 })
  assert.deepEqual(normalizeRoutingExit({ type: 'managed', node_id: 5 }), { type: 'managed', node_id: 5 })
  assert.deepEqual(normalizeRoutingExit({ type: 'custom', custom_node_id: 7 }), { type: 'custom', custom_node_id: 7, entry_key: '' })
  assert.deepEqual(normalizeRoutingExit({ type: 'reject' }), { type: 'reject' })
  assert.deepEqual(normalizeDefaultExit({ type: 'reject' }), { type: 'direct' })
  assert.deepEqual(normalizeRoutingRules(null), [])
  assert.deepEqual(normalizeRoutingRules([{ exit: { type: 'warp' }, rule_sets: ['openai'] }]), [{
    exit: { type: 'warp' },
    domains_suffix: [],
    rule_sets: ['openai'],
    geoip: [],
    ip_cidr: [],
    ip_is_private: false,
  }])
  assert.deepEqual(normalizeRoutingRules([{ exit: null, domains_suffix: ['example.com'] }]), [{
    exit: { type: 'direct' },
    domains_suffix: ['example.com'],
    rule_sets: [],
    geoip: [],
    ip_cidr: [],
    ip_is_private: false,
  }])
})

test('RuleEditor tolerates legacy rules with omitted matcher arrays', t => {
  const policyModel = ref({
    default_exit: { type: 'direct' },
    rules: [{ exit: { type: 'warp' }, rule_sets: ['openai'] }],
  })
  const ui = component(
    t,
    'routing/RuleEditor',
    { nodeOptions: [], customSources: [], entriesBySource: {}, loadingEntriesFor: null },
    {
      toRaw,
      defineModel: () => policyModel,
      ...loadModule('utils/routing'),
    },
    ['summary', 'csv', 'writeCsv', 'togglePreset', 'toggleGeoIP', 'hasRuleSet', 'hasGeoIP'],
  )

  const rule = policyModel.value.rules[0]
  assert.equal(ui.summary(rule), '分类×1')
  assert.equal(ui.csv(rule, 'domains_suffix'), '')
  assert.equal(ui.csv(rule, 'ip_cidr'), '')
  assert.equal(ui.hasRuleSet(rule, 'openai'), true)
  assert.equal(ui.hasGeoIP(rule, 'cn'), false)

  ui.togglePreset(rule, 'cn')
  assert.deepEqual(rule.rule_sets, ['openai', 'cn'])
  ui.toggleGeoIP(rule, 'us')
  assert.deepEqual(rule.geoip, ['us'])

  ui.writeCsv(rule, 'ip_cidr', '10.0.0.0/8')
  assert.equal(ui.csv(rule, 'ip_cidr'), '10.0.0.0/8')
  assert.equal(ui.summary(rule), '分类×2 + 地区×1 + IP×1')
})

test('RuleEditor repairs null default_exit and malformed rules during setup', t => {
  const policyModel = ref({
    default_exit: null,
    rules: [null, { exit: null, rule_sets: ['openai'] }],
  })
  const ui = component(
    t,
    'routing/RuleEditor',
    { nodeOptions: [], customSources: [], entriesBySource: {}, loadingEntriesFor: null },
    {
      toRaw,
      defineModel: () => policyModel,
      ...loadModule('utils/routing'),
    },
    ['summary', 'exitKind', 'defaultNodeID', 'defaultSourceID'],
  )

  assert.deepEqual(policyModel.value.default_exit, { type: 'direct' })
  assert.equal(policyModel.value.rules.length, 2)
  assert.deepEqual(policyModel.value.rules[0], {
    exit: { type: 'direct' },
    domains_suffix: [],
    rule_sets: [],
    geoip: [],
    ip_cidr: [],
    ip_is_private: false,
  })
  assert.deepEqual(policyModel.value.rules[1].exit, { type: 'direct' })
  assert.deepEqual(policyModel.value.rules[1].rule_sets, ['openai'])
  assert.equal(ui.defaultNodeID(), 0)
  assert.equal(ui.defaultSourceID(), 0)
})

test('RuleEditor tolerates malformed custom entry caches', t => {
  const policyModel = ref({
    default_exit: { type: 'custom', custom_node_id: 1, entry_key: '' },
    rules: [],
  })
  const ui = component(
    t,
    'routing/RuleEditor',
    { nodeOptions: [], customSources: [], entriesBySource: { 1: { entries: null } }, loadingEntriesFor: null },
    {
      toRaw,
      defineModel: () => policyModel,
      ...loadModule('utils/routing'),
    },
    ['entryOptionsFor'],
  )

  assert.deepEqual(ui.entryOptionsFor(1), [])
})

test('RuleEditor disables unsupported entries and never preselects them', t => {
  const currentKey = 'a'.repeat(64)
  const unsupportedKey = 'c'.repeat(64)
  const policyModel = ref({
    default_exit: { type: 'custom', custom_node_id: 7, entry_key: currentKey },
    rules: [{
      exit: { type: 'custom', custom_node_id: 7, entry_key: currentKey },
      rule_sets: ['cn'],
    }],
  })
  const entriesBySource = {
    7: { entries: [{ key: currentKey, chain_supported: true }] },
    8: { entries: [{ key: unsupportedKey, chain_supported: false }] },
  }
  const ui = component(
    t,
    'routing/RuleEditor',
    { nodeOptions: [], customSources: [{ id: 8 }], entriesBySource, loadingEntriesFor: null },
    { toRaw, defineModel: () => policyModel, ...loadModule('utils/routing') },
    ['firstEntryKey', 'defaultEntryKey', 'customEntryKey', 'entryOptionsFor'],
  )

  assert.equal(ui.firstEntryKey(), '')
  assert.equal(ui.defaultEntryKey(), currentKey)
  assert.equal(ui.customEntryKey(policyModel.value.rules[0]), currentKey)
  assert.equal(ui.entryOptionsFor(7)[0].value, currentKey)
  assert.equal(ui.entryOptionsFor(8)[0].disabled, true)
})

test('WarpAccountsSection ignores stale poll snapshot while POST /probe is in flight and guards duplicate delete', async t => {
  toasts = []
  const clock = fakeClock()
  const listCalls = []
  const probeReq = deferred()
  const deleteReq = deferred()
  let deleteCount = 0
  let unmount = () => {}

  const accountA = {
    id: 1, name: 'warp-a', status: 'active', bound_node_id: null,
    probe: { status: 'ok', warp_mode: 'on', exit_ip: '1.1.1.1', loc: 'US', colo: 'SJC', rtt_ms: 20, error: '', checked_at: '2026-12-01T00:00:00Z' },
    probe_run: { id: 10, state: 'running', server_id: 1, requested_at: '2026-12-01T00:01:00Z' },
  }
  const accountB = {
    id: 2, name: 'warp-b', status: 'active', bound_node_id: null,
    probe: { status: 'ok', warp_mode: 'on', exit_ip: '2.2.2.2', loc: 'JP', colo: 'NRT', rtt_ms: 30, error: '', checked_at: '2026-11-30T00:00:00Z' },
    probe_run: null,
  }

  const ui = component(
    t,
    'WarpAccountsSection',
    {},
    {
      ...clock.globals,
      onMounted: () => {},
      onUnmounted: cb => { unmount = cb },
      useToastStore: () => ({ show: (msg, tone) => toasts.push({ msg, tone }) }),
      fetchAllPages: async () => ({ items: [] }),
      listServers: async () => ({ items: [] }),
      getWarpSettings: async () => ({ customised: false, params: { api_version: '', user_agent: '', cf_client_version: '' } }),
      putWarpSettings: async () => ({}),
      createWarpAccount: async () => ({}),
      registerWarpAccount: async () => ({}),
      updateWarpAccount: async () => ({}),
      deleteWarpAccount: () => {
        deleteCount += 1
        return deleteReq.promise
      },
      probeWarpAccount: () => probeReq.promise,
      listWarpAccounts: () => {
        const pending = deferred()
        listCalls.push(pending)
        return pending.promise
      },
      formatDateTime: () => '',
    },
    ['accounts', 'probingIds', 'pollProbes', 'probeAccount', 'confirmDelete', 'deleting', 'remove'],
  )

  ui.accounts.value = [accountA, accountB]

  // Poll starts before clicking probe on accountB.
  const poll1 = ui.pollProbes()
  const probeB = ui.probeAccount(accountB)
  assert.equal(ui.probingIds.value.has(2), true)

  // Stale snapshot from before POST /probe resolves with accountB.probe_run === null.
  listCalls[0].resolve([accountA, accountB])
  await poll1
  assert.equal(ui.probingIds.value.has(2), true)
  assert.deepEqual(toasts, [])

  // POST /probe finishes, triggering a fresh poll that observes the new probe_run.
  probeReq.resolve({ run: { id: 11 }, server_id: 1 })
  await tick()
  assert.equal(listCalls.length, 2)
  listCalls[1].resolve([
    accountA,
    { ...accountB, probe_run: { id: 11, state: 'running', server_id: 1, requested_at: '2026-12-01T00:02:00Z' } },
  ])
  await probeB
  assert.equal(ui.probingIds.value.has(2), true)
  assert.deepEqual(toasts, [])

  // Duplicate delete click while deleting is ignored.
  ui.confirmDelete.value = accountB
  const rm1 = ui.remove()
  const rm2 = ui.remove()
  assert.equal(ui.deleting.value, true)
  assert.equal(deleteCount, 1)
  deleteReq.resolve()
  await tick()
  listCalls[2].resolve([accountA])
  await rm1
  await rm2
  assert.equal(ui.deleting.value, false)
  assert.equal(ui.confirmDelete.value, null)

  unmount()
})

test('WarpAccountsSection binds a settled account to a machine and guards duplicate binds', async t => {
  toasts = []
  const clock = fakeClock()
  const updates = []
  const listCalls = []

  const free = { id: 7, name: 'warp-free', status: 'active', server_id: null, probe: null, probe_run: null }
  const bound = { id: 8, name: 'warp-bound', status: 'active', server_id: 2, probe: null, probe_run: null }

  const ui = component(
    t,
    'WarpAccountsSection',
    {},
    {
      ...clock.globals,
      onMounted: () => {},
      onUnmounted: () => {},
      useToastStore: () => ({ show: (msg, tone) => toasts.push({ msg, tone }) }),
      fetchAllPages: async () => ({ items: [] }),
      listServers: async () => ({ items: [] }),
      getWarpSettings: async () => ({ customised: false, params: { api_version: '', user_agent: '', cf_client_version: '' } }),
      putWarpSettings: async () => ({}),
      createWarpAccount: async () => ({}),
      registerWarpAccount: async () => ({}),
      updateWarpAccount: (id, input) => {
        const pending = deferred()
        updates.push({ id, input, ...pending })
        return pending.promise
      },
      deleteWarpAccount: async () => {},
      probeWarpAccount: async () => ({}),
      listWarpAccounts: () => {
        const pending = deferred()
        listCalls.push(pending)
        return pending.promise
      },
      formatDateTime: () => '',
      serverStatusInfo: status => ({ label: status === 'active' ? '在线' : '离线', tone: 'success' }),
    },
    ['accounts', 'servers', 'bindingIds', 'bindServerOptions', 'bindAccount', 'error'],
  )

  ui.accounts.value = [free, bound]
  ui.servers.value = [
    { id: 1, name: 'US-1', status: 'active' },
    { id: 2, name: 'JP-1', status: 'active' },
  ]

  // 已被其他账户占用的机器置灰，避免撞上后端 409。
  const options = ui.bindServerOptions.value
  assert.equal(options[0].value, 0)
  assert.equal(options[0].disabled, true)
  assert.equal(options.find(option => option.value === 1).disabled, false)
  assert.equal(options.find(option => option.value === 2).disabled, true)

  // 请求未返回时重复选择只发一次 PUT。
  const first = ui.bindAccount(free, 1)
  const second = ui.bindAccount(free, 1)
  assert.equal(updates.length, 1)
  assert.equal(updates[0].id, 7)
  assert.deepEqual(updates[0].input, { server_id: 1 })
  assert.equal(ui.bindingIds.value.has(7), true)

  updates[0].resolve({ id: 7, server_id: 1 })
  await tick()
  assert.equal(listCalls.length, 1)
  listCalls[0].resolve([{ ...free, server_id: 1 }, bound])
  await first
  await second

  assert.equal(ui.bindingIds.value.has(7), false)
  assert.equal(ui.accounts.value[0].server_id, 1)
  assert.deepEqual(toasts, [{ msg: '已绑定到 US-1', tone: 'success' }])

  // 失败时解除 pending 并把原因交给 ErrorBanner，下拉保持占位项可直接重试。
  const retry = ui.bindAccount(free, 1)
  assert.equal(updates.length, 2)
  updates[1].reject(new Error('this server already has a warp account bound'))
  await retry
  assert.equal(ui.bindingIds.value.has(7), false)
  assert.match(ui.error.value, /already has a warp account/)
  assert.equal(listCalls.length, 1)
  assert.equal(toasts.length, 1)
})

test('RealitySection cancels in-flight SNI recommend and drops stale results on server switch', async t => {
  const clock = fakeClock()
  const detectionCalls = []
  const runCalls = []
  const models = {
    privateKey: ref(''),
    publicKey: ref(''),
    shortId: ref(''),
    serverName: ref(''),
    serverPort: ref(443),
    allowInsecure: ref(false),
  }
  const ui = component(
    t,
    'node-form/RealitySection',
    { isEdit: false, submitting: false, serverId: 1 },
    {
      ...clock.globals,
      onMounted: () => {},
      onUnmounted: () => {},
      defineModel: name => models[name],
      generateRealityKeypair: async () => ({ private_key: '', public_key: '', short_id: '' }),
      getServerDetections: serverId => {
        const pending = deferred()
        detectionCalls.push({ serverId, ...pending })
        return pending.promise
      },
      runServerDetection: serverId => {
        const pending = deferred()
        runCalls.push({ serverId, ...pending })
        return pending.promise
      },
      ApiError: FakeApiError,
      sniCDNLabel: v => v,
    },
    ['recommend', 'recommending', 'candidates', 'recommendError'],
  )

  const first = ui.recommend()
  assert.equal(ui.recommending.value, true)
  assert.equal(detectionCalls[0].serverId, 1)

  // Switch server mid-recommend: recommending resets immediately and stale result is dropped.
  ui.props.serverId = 2
  await tick()
  assert.equal(ui.recommending.value, false)

  detectionCalls[0].resolve({ sni: [{ host: 'old.example', status: 'ok', rtt_ms: 10, cdn: 'CF' }], runs: [] })
  await first
  assert.deepEqual(ui.candidates.value, [])
  assert.equal(models.serverName.value, '')
  assert.equal(ui.recommending.value, false)
})

test('overview store resets SSE retry state after a live snapshot and after stopPolling', async t => {
  const timers = fakeTimers()
  const events = mockEventsStream()
  const store = loadOverviewStore(t, {
    ...timers.globals,
    getDashboard: async () => zeroDashboard,
    openDashboardEvents: events.open,
  })

  store.startPolling()
  assert.equal(events.streams.length, 1)
  // First disconnect schedules retry.
  events.streams[0].handlers.error()
  assert.equal(timers.withDelay(60000), 1)
  timers.fire(60000)
  assert.equal(events.streams.length, 2)

  // Retry succeeds and receives a live snapshot; a later transient disconnect gets a fresh retry.
  events.streams[1].handlers.snapshot({ ...zeroDashboard, users_total: 5 })
  events.streams[1].handlers.error()
  assert.equal(timers.withDelay(60000), 1)

  // Subsequent retry fails without any snapshot -> SSE paused for this session.
  timers.fire(60000)
  assert.equal(events.streams.length, 3)
  events.streams[2].handlers.error()
  assert.equal(timers.withDelay(60000), 0)

  // Stopping and restarting polling resets eventsFailed so SSE is retried.
  store.stopPolling()
  store.startPolling()
  assert.equal(events.streams.length, 4)
  store.stopPolling()
})

test('UserDetailBasic resets rotatingSubscription and ignores stale mutations across user switch', async t => {
  const rotateReq = deferred()
  const saveReq = deferred()
  const aliceUser = {
    id: 1, username: 'alice', status: 'active', uuid: 'a', created_at: '2026-01-01T00:00:00Z',
    started_at: null, expires_at: null,
  }
  const bobUser = {
    id: 2, username: 'bob', status: 'active', uuid: 'b', created_at: '2026-01-02T00:00:00Z',
    started_at: null, expires_at: null,
  }
  const ui = component(t, 'user/UserDetailBasic', { user: aliceUser }, {
    toDataURL: async () => 'data:image/png;base64,',
    getUserSubscription: async id => ({ configured: true, url: `https://sub.example/${id}` }),
    createUserSubscription: async () => ({ configured: false, url: null }),
    rotateUserSubscription: () => rotateReq.promise,
    updateUser: () => saveReq.promise,
    useCopyFeedback: () => ({ copied: ref(false), copy: async () => true }),
    formatDateTime: () => '',
    displayUserStatus: () => ({ label: '', tone: 'success' }),
  }, ['rotateSubscription', 'rotatingSubscription', 'subscription', 'usernameDraft', 'saveUsername'])
  await tick()

  const rot = ui.rotateSubscription()
  assert.equal(ui.rotatingSubscription.value, true)
  ui.usernameDraft.value = 'alice-new'
  const save = ui.saveUsername()

  // Switch to bob while alice's requests are in flight.
  ui.props.user = bobUser
  await tick()
  assert.equal(ui.rotatingSubscription.value, false)

  rotateReq.resolve({ configured: true, url: 'https://sub.example/stale-alice' })
  saveReq.resolve({ ...aliceUser, username: 'alice-new' })
  await rot
  await save
  await tick()
  assert.equal(ui.subscription.value.url, 'https://sub.example/2')
  assert.deepEqual(ui.emitted, [])
})

test('NodeFormDialog ignores stale detail responses after reopen', async t => {
  const detailCalls = []
  const nodeA = {
    id: 10, server_id: 1, name: 'N1', address: 'a.example', protocol: 'vless',
    tags: [], ipv6_enabled: false, ipv6_address: '', server: v6Server,
  }
  const nodeB = {
    id: 11, server_id: 2, name: 'N2', address: 'b.example', protocol: 'shadowsocks',
    tags: [], ipv6_enabled: false, ipv6_address: '', server: v6Server,
  }
  const ui = component(
    t,
    'NodeFormDialog',
    { open: false, node: nodeA },
    {
      createNode: async () => ({}),
      updateNode: async () => ({}),
      getNode: id => {
        const pending = deferred()
        detailCalls.push({ id, ...pending })
        return pending.promise
      },
      fetchAllPages: async () => ({ items: [] }),
      listServers: async () => ({ items: [] }),
      listNodes: async () => ({ items: [] }),
      listCustomNodes: async () => ({ items: [] }),
      getCustomNodeEntries: async () => ({ entries: [] }),
      SHADOWSOCKS_METHODS: ['2022-blake3-aes-128-gcm'],
      protocolLabel: label => label,
      useToastStore: () => ({ show: () => {} }),
      ...loadModule('components/node-form/validation'),
    },
    ['loadingDetail', 'detailLoaded'],
  )

  ui.props.open = true
  await tick()
  assert.equal(detailCalls[0].id, 10)
  detailCalls[0].resolve({
    protocol: 'vless',
    server: v6Server,
    settings: {
      reality_settings: { server_name: 'www.example.com', server_port: 443 },
    },
  })
  await tick()
  assert.equal(ui.detailLoaded.value, true)

  // Closing and reopening for nodeB: stale detail response for nodeA cannot clear loadingDetail.
  ui.props.open = false
  await tick()
  ui.props.node = nodeA
  ui.props.open = true
  await tick()
  const staleCall = detailCalls[1]
  ui.props.open = false
  await tick()
  ui.props.node = nodeB
  ui.props.open = true
  await tick()
  assert.equal(ui.loadingDetail.value, true)
  staleCall.resolve({ protocol: 'vless', server: v6Server, settings: {} })
  await tick()
  assert.equal(ui.loadingDetail.value, true)
  assert.equal(ui.detailLoaded.value, false)
  detailCalls[2].resolve({ protocol: 'shadowsocks', server: v6Server, settings: { cipher: '2022-blake3-aes-128-gcm' } })
  await tick()
  assert.equal(ui.loadingDetail.value, false)
  assert.equal(ui.detailLoaded.value, true)
})

test('late node detail keeps protocol fields edited while the response was pending', async t => {
  const pending = deferred()
  const updates = []
  const vmessNode = {
    id: 12, server_id: 1, name: 'VM-1', address: 'vm.example.com', port: 443, protocol: 'vmess',
    tags: [], ipv6_enabled: false, ipv6_address: '', server: v6Server,
  }
  const ui = component(
    t,
    'NodeFormDialog',
    { open: false, node: vmessNode },
    {
      updateNode: async (id, payload) => {
        updates.push({ id, payload })
        return {}
      },
      getNode: () => pending.promise,
      generateRealityKeypair: async () => ({}),
      SHADOWSOCKS_METHODS: ['2022-blake3-aes-128-gcm'],
      protocolLabel: label => label,
      ...loadModule('components/node-form/validation'),
    },
    ['loadingDetail', 'detailLoaded', 'network', 'networkPath', 'networkHost', 'vmessTLS', 'vlessMode',
      'settingsPayload', 'validationMessage', 'submit'],
  )
  ui.props.open = true
  await tick()
  assert.equal(ui.loadingDetail.value, true)
  // The protocol block is disabled while the detail loads; the snapshot guard
  // must still hold for an edit that raced the response.
  ui.network.value = 'ws'
  ui.networkPath.value = '/user-path'
  ui.vmessTLS.value = false

  pending.resolve({
    protocol: 'vmess',
    server: v6Server,
    settings: {
      network: 'grpc',
      network_settings: { service_name: 'stored-service' },
      tls: { server_name: 'stored.example.com' },
    },
  })
  await tick()
  assert.equal(ui.loadingDetail.value, false)
  assert.equal(ui.detailLoaded.value, true)
  assert.equal(ui.network.value, 'ws')
  assert.equal(ui.networkPath.value, '/user-path')
  assert.equal(ui.vmessTLS.value, false)
  assert.equal(ui.validationMessage.value, '')

  await ui.submit()
  assert.equal(updates.length, 1)
  assert.equal(updates[0].payload.settings.network, 'ws')
  assert.equal(updates[0].payload.settings.network_settings.path, '/user-path')
  assert.deepEqual(updates[0].payload.settings.tls, { server_name: '' })

  const vlessPending = deferred()
  const vlessUpdates = []
  const vless = component(
    t,
    'NodeFormDialog',
    { open: false, node: { ...vmessNode, id: 13, name: 'VL-1', protocol: 'vless' } },
    {
      updateNode: async (id, payload) => {
        vlessUpdates.push({ id, payload })
        return {}
      },
      getNode: () => vlessPending.promise,
      generateRealityKeypair: async () => ({}),
      SHADOWSOCKS_METHODS: ['2022-blake3-aes-128-gcm'],
      protocolLabel: label => label,
      ...loadModule('components/node-form/validation'),
    },
    ['loadingDetail', 'network', 'networkPath', 'vlessMode', 'validationMessage', 'submit'],
  )
  vless.props.open = true
  await tick()
  vless.vlessMode.value = 0
  vless.network.value = 'httpupgrade'
  vless.networkPath.value = '/user-upgrade'
  vlessPending.resolve({
    protocol: 'vless',
    server: v6Server,
    settings: {
      network: 'tcp',
      tls: 2,
      reality_settings: { server_name: 'www.example.com', server_port: 443, short_id: 'abcd' },
    },
  })
  await tick()
  assert.equal(vless.vlessMode.value, 0)
  assert.equal(vless.network.value, 'httpupgrade')
  assert.equal(vless.validationMessage.value, '')
  await vless.submit()
  assert.equal(vlessUpdates.length, 1)
  assert.equal(vlessUpdates[0].payload.settings.network, 'httpupgrade')
  assert.equal(vlessUpdates[0].payload.settings.network_settings.path, '/user-upgrade')
  assert.equal(vlessUpdates[0].payload.settings.tls, 0)
  assert.equal(vlessUpdates[0].payload.settings.reality_settings, undefined)

  // The interaction layer keeps the whole protocol block inert while the
  // detail request or a submit is in flight.
  const source = readFileSync(new URL('../src/components/NodeFormDialog.vue', import.meta.url), 'utf8')
  assert.match(source, /<fieldset\s+class="protocol-fields"\s+:disabled="loadingDetail \|\| submitting"/)
})

test('WS path validation counts UTF-8 bytes like the Go backend', () => {
  const { validateNodeForm } = loadModule('components/node-form/validation')
  const form = {
    isEdit: false,
    detailLoaded: false,
    serverId: undefined,
    serverChoice: 3,
    name: 'node',
    address: 'host.example',
    ipv6Enabled: false,
    ipv6Address: '',
    port: 443,
    rate: 1,
    tags: [],
    protocol: 'vmess',
    ssCipher: '2022-blake3-aes-128-gcm',
    needsNewSettings: true,
    vlessMode: 2,
    usesStreamTLS: false,
    network: 'ws',
    networkHost: '',
    networkPath: '/',
    serviceName: '',
    vlessPrivateKey: '',
    vlessServerName: '',
    vlessServerPort: 443,
    vlessShortId: '',
    hy2Up: null,
    hy2Down: null,
    hy2ObfsPassword: '',
    hy2HopInterval: '',
    tlsServerName: '',
    tlsCertificate: '',
    tlsPrivateKey: '',
    snellPSK: '',
  }

  const tooLong = `/${'中'.repeat(342)}`
  assert.ok(tooLong.length <= 1024)
  assert.equal(Buffer.byteLength(tooLong, 'utf8'), 1027)
  assert.equal(
    validateNodeForm({ ...form, networkPath: tooLong }),
    '路径须以 / 开头，最长 1024 字节，不能包含空格、?、# 或 %',
  )
  assert.equal(
    validateNodeForm({ ...form, network: 'httpupgrade', networkPath: tooLong }),
    '路径须以 / 开头，最长 1024 字节，不能包含空格、?、# 或 %',
  )

  // Exactly 1024 bytes passes, and a mixed ASCII/multibyte path at the limit too.
  const exact = `/${'中'.repeat(341)}`
  assert.equal(Buffer.byteLength(exact, 'utf8'), 1024)
  assert.equal(validateNodeForm({ ...form, networkPath: exact }), '')
  const mixed = `/${'中'.repeat(340)}abc`
  assert.equal(Buffer.byteLength(mixed, 'utf8'), 1024)
  assert.equal(validateNodeForm({ ...form, network: 'httpupgrade', networkPath: mixed }), '')

  // The path input must not cap characters, or long multibyte paths cannot be typed.
  const stream = readFileSync(new URL('../src/components/node-form/StreamSection.vue', import.meta.url), 'utf8')
  const pathInput = stream.match(/<input\s+id="stream-path"[\s\S]*?>/)[0]
  assert.doesNotMatch(pathInput, /maxlength/)
})

function backupSection(context, mocks = {}) {
  const { ApiError } = loadModule('api/http')
  return component(context, 'BackupSection', { safetyBackup: '' }, {
    ApiError,
    onMounted: fn => fn(),
    onBeforeUnmount: fn => context.after(fn),
    formatBytes: value => `${value} B`,
    useToastStore: () => ({ show() {} }),
    previewBackup: async () => ({ confirmation: 'one-time', expires_at: '2099-01-01T00:00:00Z' }),
    cancelBackupPreview: async () => {},
    listSafetyBackups: async () => ({ items: [] }),
    downloadSafetyBackup: async () => new globalThis.Blob(['backup']),
    deleteSafetyBackup: async () => {},
    ...mocks,
  }, [
    'mode', 'password', 'repeatedPassword', 'adminPassword', 'includeHistory', 'file', 'preview',
    'confirming', 'busy', 'error', 'operation', 'phase', 'uploadPercent',
    'canCancel', 'cancelOperation', 'safetyItems', 'deleteTarget', 'confirmDeleteSafety',
    'downloadSafety', 'loadSafetyBackups', 'loadingSafety',
    'submit', 'restore',
  ])
}

test('backup export accepts short and long independent passwords without trimming', async context => {
  const requests = []
  const ui = backupSection(context, {
    exportBackup: async (password, adminPassword, options) => {
      requests.push([password, adminPassword, options?.includeHistory])
      throw new Error('simulated failure')
    },
  })
  assert.equal(ui.includeHistory.value, true)
  const password = '密'
  const longPassword = ` ${'🔐'.repeat(65)} `
  for (const [secret, repeat, admin, history] of [
    [password, password, password, true],
    [password, 'different password', 'admin', true],
    ['', '', 'admin', true],
    ['   ', '   ', 'admin', true],
    [longPassword, longPassword, 'admin', true],
    [password, password, 'admin', false],
  ]) {
    ui.password.value = secret
    ui.repeatedPassword.value = repeat
    ui.adminPassword.value = admin
    ui.includeHistory.value = history
    await ui.submit()
    assert.equal(ui.adminPassword.value, '')
  }
  assert.deepEqual(requests, [[longPassword, 'admin', true], [password, 'admin', false]])
})

test('changing files, editing passwords and expiry invalidate backup confirmation', async context => {
  const cancelled = []
  const ui = backupSection(context, {
    cancelBackupPreview: async token => { cancelled.push(token) },
  })
  ui.mode.value = 'restore'
  ui.file.value = { name: 'one.vnbak' }
  ui.password.value = 'long backup password'
  await ui.submit()
  ui.adminPassword.value = 'admin'
  await ui.submit()
  assert.equal(ui.confirming.value, true)
  ui.file.value = { name: 'two.vnbak' }
  assert.equal(ui.confirming.value, false)
  assert.equal(ui.preview.value, null)
  assert.equal(ui.adminPassword.value, '')
  assert.deepEqual(cancelled, ['one-time'])
  await ui.submit()
  ui.password.value = 'another password'
  assert.equal(ui.preview.value, null)
  assert.deepEqual(cancelled, ['one-time', 'one-time'])
  await ui.submit()
  ui.preview.value.expires_at = '2000-01-01T00:00:00Z'
  ui.adminPassword.value = 'admin'
  await ui.submit()
  assert.equal(ui.confirming.value, false)
  assert.match(ui.error.value, /过期/)
})

test('backup restore requires explicit confirmation, prevents duplicate writes and reports the safety path', async context => {
  const { ApiError } = loadModule('api/http')
  const pending = deferred()
  const requests = []
  const cancelled = []
  let failAuthOnce = true
  const ui = backupSection(context, {
    ApiError,
    cancelBackupPreview: async token => { cancelled.push(token) },
    restoreBackup(...args) {
      requests.push(args)
      if (failAuthOnce) {
        failAuthOnce = false
        return Promise.reject(new ApiError(403, 'forbidden', '当前管理员密码错误'))
      }
      return pending.promise
    },
  })
  ui.mode.value = 'restore'
  ui.file.value = { name: 'one.vnbak', size: 1024 }
  ui.password.value = 'long backup password'
  await ui.submit()
  ui.adminPassword.value = 'wrong-admin'
  await ui.restore()
  assert.equal(requests.length, 0)
  // Wrong admin password (403) preserves preview so user can retry without re-uploading.
  await ui.submit()
  await ui.restore()
  assert.match(ui.error.value, /当前管理员密码错误/)
  assert.equal(ui.adminPassword.value, '')
  assert.notEqual(ui.preview.value, null)
  assert.deepEqual(cancelled, [])

  ui.adminPassword.value = 'admin'
  await ui.submit()
  const first = ui.restore()
  await ui.restore()
  assert.equal(ui.busy.value, true)
  assert.deepEqual(requests, [
    ['long backup password', 'wrong-admin', 'one-time'],
    ['long backup password', 'admin', 'one-time'],
  ])
  pending.resolve({ safety_backup: '/data/backups/recovery.vnbak' })
  await first
  assert.equal(ui.preview.value, null)
  assert.equal(ui.password.value, '')
  assert.equal(ui.adminPassword.value, '')
  // Completing a restore must not fire a spurious DELETE /api/backups/preview.
  assert.deepEqual(cancelled, [])
  assert.deepEqual(ui.emitted.slice(-2), [['busy', false], ['restored', '/data/backups/recovery.vnbak']])
})

test('BackupSection loads and deletes server safety backups with confirmation', async context => {
  const deleted = []
  const item = { name: 'before-restore-20261224-120000-ABC.vnbak', size: 2048, created_at: '2026-12-24T12:00:00Z' }
  const ui = backupSection(context, {
    listSafetyBackups: async () => ({ items: [item] }),
    deleteSafetyBackup: async name => { deleted.push(name) },
  })
  await new Promise(resolve => setTimeout(resolve, 0))
  assert.deepEqual(ui.safetyItems.value, [item])
  ui.deleteTarget.value = item
  await ui.confirmDeleteSafety()
  assert.deepEqual(deleted, [item.name])
  assert.deepEqual(ui.safetyItems.value, [])
  assert.equal(ui.deleteTarget.value, null)
})

test('BackupSection saves a pending safety download after leaving the page', async context => {
  const pending = deferred()
  const blob = new globalThis.Blob(['backup'])
  const downloads = []
  let unmount
  const ui = backupSection(context, {
    onBeforeUnmount: fn => { unmount = fn },
    downloadSafetyBackup: () => pending.promise,
    window: {
      URL: { createObjectURL: file => file === blob ? 'blob:backup' : 'blob:unexpected' },
      setTimeout() {},
    },
    document: {
      createElement: () => ({ click() { downloads.push([this.href, this.download]) } }),
    },
  })
  const name = 'before-restore-ABC.vnbak'
  const download = ui.downloadSafety({ name })
  unmount()
  pending.resolve(blob)
  await download
  assert.deepEqual(downloads, [['blob:backup', name]])
})

test('BackupSection reports failed safety downloads after leaving the page', async context => {
  const pending = deferred()
  const toasts = []
  let unmount
  const ui = backupSection(context, {
    onBeforeUnmount: fn => { unmount = fn },
    downloadSafetyBackup: () => pending.promise,
    useToastStore: () => ({ show: (...args) => toasts.push(args) }),
  })
  const download = ui.downloadSafety({ name: 'before-restore-ABC.vnbak' })
  unmount()
  pending.reject(new Error('download failed'))
  await download
  assert.equal(toasts.length, 1)
  assert.match(toasts[0][0], /download failed/)
  assert.equal(toasts[0][1], 'danger')
})

test('BackupSection ignores a pre-delete refresh that returns after deletion', async context => {
  const item = { name: 'before-restore-ABC.vnbak' }
  const other = { name: 'before-restore-DEF.vnbak' }
  const stale = deferred()
  const lists = [{ items: [item] }, stale.promise, { items: [other] }]
  const ui = backupSection(context, {
    listSafetyBackups: () => lists.shift(),
  })
  await Promise.resolve()
  assert.deepEqual(ui.safetyItems.value, [item])
  const refresh = ui.loadSafetyBackups()
  ui.deleteTarget.value = item
  await ui.confirmDeleteSafety()
  stale.resolve({ items: [item, other] })
  await refresh
  assert.deepEqual(ui.safetyItems.value, [other])
  assert.equal(ui.loadingSafety.value, false)
})

test('BackupSection clears only the matching restore notice after successful deletion', async context => {
  const page = component(context, '../pages/SettingsPage', {}, {
    reactive, onMounted() {}, useToastStore: () => ({}), useOverviewStore: () => ({}),
    DefaultClashMetaTemplate: '', DefaultSingBoxTemplate: '',
    Database: {}, DatabaseBackup: {}, FileCode2: {}, Globe: {}, KeyRound: {}, Radio: {}, Send: {}, Shield: {}, ShieldCheck: {},
  }, ['safetyBackup', 'onSafetyDeleted'])
  const name = 'before-restore-ABC.vnbak'
  const path = `/data/backups/${name}`
  page.safetyBackup.value = path
  let failDelete = false
  const ui = backupSection(context, {
    defineEmits: () => (event, deleted) => {
      if (event === 'safetyDeleted') page.onSafetyDeleted(deleted)
    },
    deleteSafetyBackup: async () => {
      if (failDelete) throw new Error('delete failed')
    },
  })
  ui.deleteTarget.value = { name: 'before-restore-DEF.vnbak' }
  await ui.confirmDeleteSafety()
  assert.equal(page.safetyBackup.value, path)
  failDelete = true
  ui.deleteTarget.value = { name }
  await ui.confirmDeleteSafety()
  assert.equal(page.safetyBackup.value, path)
  failDelete = false
  ui.deleteTarget.value = { name }
  await ui.confirmDeleteSafety()
  assert.equal(page.safetyBackup.value, '')
})

test('backup preview and restore track upload progress, phase transitions and cancel rules', async context => {
  const { ApiError } = loadModule('api/http')
  const toasts = []
  let previewOpts
  let previewPending = deferred()
  let restorePending = deferred()
  const ui = backupSection(context, {
    ApiError,
    useToastStore: () => ({ show(msg) { toasts.push(msg) } }),
    previewBackup(_file, _password, options) {
      previewOpts = options
      options.signal.addEventListener('abort', () => {
        previewPending.reject(new ApiError(0, 'aborted', '已取消操作'))
      })
      return previewPending.promise
    },
    restoreBackup() {
      return restorePending.promise
    },
  })

  ui.mode.value = 'restore'
  ui.file.value = { name: 'demo.vnbak', size: 1000 }
  ui.password.value = 'backup-pass'

  // Preview can be cancelled while uploading or processing without showing an error banner.
  const cancelled = ui.submit()
  assert.equal(ui.operation.value, 'preview')
  assert.equal(ui.phase.value, 'uploading')
  assert.equal(ui.canCancel.value, true)
  previewOpts.onProgress({ loaded: 400, total: 1000, percent: 40 })
  assert.equal(ui.uploadPercent.value, 40)
  previewOpts.onUploadComplete()
  assert.equal(ui.phase.value, 'processing')
  assert.equal(ui.uploadPercent.value, 100)
  assert.equal(ui.canCancel.value, true)
  ui.cancelOperation()
  await cancelled
  assert.equal(ui.error.value, '')
  assert.equal(ui.phase.value, 'idle')
  assert.equal(toasts.at(-1), '已取消当前操作')

  // Complete a preview, then start restore: reuses staged file directly in processing phase (no re-upload, cancel locked).
  previewPending = deferred()
  const previewRun = ui.submit()
  previewPending.resolve({ confirmation: 'tok-1', expires_at: '2099-01-01T00:00:00Z' })
  await previewRun
  ui.adminPassword.value = 'admin-pass'
  await ui.submit()
  assert.equal(ui.confirming.value, true)

  const restoreRun = ui.restore()
  assert.equal(ui.confirming.value, false)
  assert.equal(ui.operation.value, 'restore')
  assert.equal(ui.phase.value, 'processing')
  assert.equal(ui.canCancel.value, false)
  restorePending.resolve({ safety_backup: '/data/backups/safe.vnbak' })
  await restoreRun
  assert.equal(ui.phase.value, 'idle')
})

test('backup export transitions from exporting to downloading with real progress', async context => {
  const { ApiError } = loadModule('api/http')
  let exportOpts
  const exportPending = deferred()
  const ui = backupSection(context, {
    ApiError,
    exportBackup(_password, _admin, options) {
      exportOpts = options
      options.signal.addEventListener('abort', () => {
        exportPending.reject(new ApiError(0, 'aborted', '已取消操作'))
      })
      return exportPending.promise
    },
  })
  ui.password.value = 'backup-pass'
  ui.repeatedPassword.value = 'backup-pass'
  ui.adminPassword.value = 'admin-pass'

  const runPromise = ui.submit()
  assert.equal(ui.operation.value, 'export')
  assert.equal(ui.phase.value, 'exporting')
  assert.equal(ui.canCancel.value, true)
  exportOpts.onProgress({ loaded: 600, total: 1000, percent: 60 })
  assert.equal(ui.phase.value, 'downloading')
  assert.equal(ui.uploadPercent.value, 60)
  assert.equal(ui.canCancel.value, true)
  ui.cancelOperation()
  await runPromise
  assert.equal(ui.phase.value, 'idle')
  assert.equal(ui.error.value, '')
})

test('backup API keeps binary downloads and multipart uploads separate from JSON and error envelopes', async context => {
  const requests = []
  const originalWindow = globalThis.window
  const originalFetch = globalThis.fetch
  context.after(() => {
    if (originalWindow === undefined) delete globalThis.window
    else globalThis.window = originalWindow
    globalThis.fetch = originalFetch
  })
  globalThis.window = { location: { origin: 'https://panel.example' } }
  const client = loadModule('api/backups')
  const file = new globalThis.File(['ciphertext'], 'sample.vnbak')
  globalThis.fetch = async (url, options) => {
    requests.push({ url, ...options })
    if (options.method === 'DELETE') {
      return new globalThis.Response(null, { status: 204 })
    }
    if (url.endsWith('/export') || url.includes('/safety/before-restore-')) {
      return new globalThis.Response(file, { headers: { 'Content-Type': 'application/octet-stream' } })
    }
    if (url.endsWith('/safety')) {
      return globalThis.Response.json({ items: [{ name: 'before-restore-1.vnbak', size: 10, created_at: '2026-12-24T00:00:00Z' }] })
    }
    return globalThis.Response.json({})
  }
  assert.equal(await (await client.exportBackup('backup', 'admin', { includeHistory: false })).text(), 'ciphertext')
  await client.previewBackup(file, 'backup')
  await client.cancelBackupPreview('ticket')
  await client.restoreBackup('backup', 'admin', 'ticket')
  const safetyList = await client.listSafetyBackups()
  assert.equal(safetyList.items.length, 1)
  assert.equal(await (await client.downloadSafetyBackup('before-restore-1.vnbak')).text(), 'ciphertext')
  await client.deleteSafetyBackup('before-restore-1.vnbak')
  assert.deepEqual(
    requests.map(request => `${request.method} ${request.url}`),
    [
      'POST https://panel.example/api/backups/export',
      'POST https://panel.example/api/backups/preview',
      'DELETE https://panel.example/api/backups/preview?confirmation=ticket',
      'POST https://panel.example/api/backups/restore',
      'GET https://panel.example/api/backups/safety',
      'GET https://panel.example/api/backups/safety/before-restore-1.vnbak',
      'DELETE https://panel.example/api/backups/safety/before-restore-1.vnbak',
    ],
  )
  assert.deepEqual(JSON.parse(requests[0].body), {
    password: 'backup',
    admin_password: 'admin',
    include_history: false,
  })
  assert.equal(requests[1].headers, undefined)
  assert.equal(requests[1].body.get('file'), file)
  assert.equal(requests[1].body.get('password'), 'backup')
  assert.equal(requests[1].body.has('admin_password'), false)
  assert.equal(requests[1].credentials, 'include')
  assert.equal(requests[2].body, undefined)
  assert.deepEqual(JSON.parse(requests[3].body), {
    password: 'backup',
    admin_password: 'admin',
    confirmation: 'ticket',
  })
  assert.equal(requests[3].headers['Content-Type'], 'application/json')
  globalThis.fetch = async () => globalThis.Response.json({ error: { code: 'forbidden', message: 'invalid password' } }, { status: 403 })
  await assert.rejects(client.exportBackup('bad', 'bad'), { status: 403, code: 'forbidden', message: 'invalid password' })
  globalThis.fetch = async () => new globalThis.Response('<html>413 Request Entity Too Large</html>', { status: 413 })
  await assert.rejects(client.previewBackup(file, 'backup'), err => {
    assert.equal(err.status, 413)
    assert.equal(err.code, 'payload_too_large')
    assert.match(err.message, /client_max_body_size/)
    return true
  })
  globalThis.fetch = async () => globalThis.Response.json({ error: { code: 'payload_too_large', message: '备份文件或数据量超过上限' } }, { status: 413 })
  await assert.rejects(client.previewBackup(file, 'backup'), { status: 413, code: 'payload_too_large', message: '备份文件或数据量超过上限' })
  globalThis.fetch = async () => new globalThis.Response('<html>redirect</html>')
  await assert.rejects(client.exportBackup('bad', 'bad'), { code: 'bad_response' })
})

test('requestUpload uses XMLHttpRequest progress, abort and gateway 413/504 hints in browser runtime', async context => {
  const originalWindow = globalThis.window
  const originalXHR = globalThis.XMLHttpRequest
  context.after(() => {
    if (originalWindow === undefined) delete globalThis.window
    else globalThis.window = originalWindow
    if (originalXHR === undefined) delete globalThis.XMLHttpRequest
    else globalThis.XMLHttpRequest = originalXHR
  })
  globalThis.window = { location: { origin: 'https://panel.example' } }
  const instances = []
  class FakeXHR {
    constructor() {
      this.upload = {}
      this.status = 0
      this.responseText = ''
      this.withCredentials = false
      this.aborted = false
      instances.push(this)
    }
    open(method, url) {
      this.method = method
      this.url = url
    }
    send(body) {
      this.body = body
    }
    abort() {
      this.aborted = true
      this.onabort?.()
    }
  }
  globalThis.XMLHttpRequest = FakeXHR

  const { previewBackup } = loadModule('api/backups')
  const file = new globalThis.File(['payload'], 'sample.vnbak')
  const progressEvents = []
  let completed = false
  const pending = previewBackup(file, 'secret', {
    onProgress: p => progressEvents.push(p),
    onUploadComplete: () => { completed = true },
  })
  const xhr = instances.at(-1)
  assert.equal(xhr.method, 'POST')
  assert.equal(xhr.url, 'https://panel.example/api/backups/preview')
  assert.equal(xhr.withCredentials, true)
  xhr.upload.onprogress({ lengthComputable: true, loaded: 250, total: 1000 })
  xhr.upload.onload()
  assert.deepEqual(progressEvents, [{ loaded: 250, total: 1000, percent: 25 }])
  assert.equal(completed, true)
  xhr.status = 200
  xhr.responseText = JSON.stringify({ confirmation: 'ok' })
  xhr.onload()
  assert.deepEqual(await pending, { confirmation: 'ok' })

  // Non-JSON 413 from Nginx / CDN surfaces a clear reverse-proxy hint.
  const rejected413 = previewBackup(file, 'secret')
  const xhr413 = instances.at(-1)
  xhr413.status = 413
  xhr413.responseText = '<html><title>413 Request Entity Too Large</title></html>'
  xhr413.onload()
  await assert.rejects(rejected413, err => {
    assert.equal(err.status, 413)
    assert.equal(err.code, 'payload_too_large')
    assert.match(err.message, /HTTP 413/)
    return true
  })

  // AbortSignal cancels an in-flight XHR upload cleanly.
  const controller = new AbortController()
  const aborted = previewBackup(file, 'secret', { signal: controller.signal })
  const xhrAbort = instances.at(-1)
  controller.abort()
  assert.equal(xhrAbort.aborted, true)
  await assert.rejects(aborted, { status: 0, code: 'aborted' })
})

test('requestBlob uses XMLHttpRequest download progress, blob error parsing and abort in browser runtime', async context => {
  const originalWindow = globalThis.window
  const originalXHR = globalThis.XMLHttpRequest
  context.after(() => {
    if (originalWindow === undefined) delete globalThis.window
    else globalThis.window = originalWindow
    if (originalXHR === undefined) delete globalThis.XMLHttpRequest
    else globalThis.XMLHttpRequest = originalXHR
  })
  globalThis.window = { location: { origin: 'https://panel.example' } }
  const instances = []
  class FakeBlobXHR {
    constructor() {
      this.headers = {}
      this.responseHeaders = {}
      this.status = 0
      this.response = null
      this.responseType = ''
      this.withCredentials = false
      this.aborted = false
      instances.push(this)
    }
    open(method, url) {
      this.method = method
      this.url = url
    }
    setRequestHeader(k, v) {
      this.headers[k] = v
    }
    getResponseHeader(k) {
      return this.responseHeaders[k] ?? null
    }
    send(body) {
      this.body = body
    }
    abort() {
      this.aborted = true
      this.onabort?.()
    }
  }
  globalThis.XMLHttpRequest = FakeBlobXHR

  const { exportBackup } = loadModule('api/backups')
  const progressEvents = []
  const pending = exportBackup('backup-pass', 'admin-pass', {
    includeHistory: false,
    onProgress: p => progressEvents.push(p),
  })
  const xhr = instances.at(-1)
  assert.equal(xhr.method, 'POST')
  assert.equal(xhr.url, 'https://panel.example/api/backups/export')
  assert.equal(xhr.responseType, 'blob')
  assert.equal(xhr.headers['Content-Type'], 'application/json')
  assert.deepEqual(JSON.parse(xhr.body), {
    password: 'backup-pass',
    admin_password: 'admin-pass',
    include_history: false,
  })
  xhr.status = 200
  xhr.responseHeaders['Content-Type'] = 'application/octet-stream'
  xhr.onprogress({ lengthComputable: true, loaded: 500, total: 1000 })
  assert.deepEqual(progressEvents, [{ loaded: 500, total: 1000, percent: 50 }])
  xhr.response = new globalThis.Blob(['encrypted-bytes'])
  xhr.onload()
  assert.equal(await (await pending).text(), 'encrypted-bytes')

  // Error JSON inside a blob response is parsed cleanly into ApiError.
  const rejected = exportBackup('backup-pass', 'wrong-admin', { onProgress: () => {} })
  const xhrErr = instances.at(-1)
  xhrErr.status = 403
  xhrErr.response = new globalThis.Blob([JSON.stringify({ error: { code: 'forbidden', message: '当前管理员密码错误' } })])
  xhrErr.onload()
  await assert.rejects(rejected, { status: 403, code: 'forbidden', message: '当前管理员密码错误' })

  // AbortSignal cancels an in-flight download cleanly.
  const controller = new AbortController()
  const aborted = exportBackup('backup-pass', 'admin-pass', {
    signal: controller.signal,
    onProgress: () => {},
  })
  const xhrAbort = instances.at(-1)
  controller.abort()
  assert.equal(xhrAbort.aborted, true)
  await assert.rejects(aborted, { status: 0, code: 'aborted' })
})

test('template and guard regression invariants stay intact', () => {
  const settings = readFileSync(new URL('../src/pages/SettingsPage.vue', import.meta.url), 'utf8')
  assert.match(settings, /v-else-if="activeSection === 'freshness'"/)
  assert.match(settings, /<BackupSection\s+v-else-if="activeSection === 'backup'"/)
  assert.match(settings, /@safety-deleted="onSafetyDeleted"/)
  assert.match(settings, /<AdminPasswordSection\s+v-else-if="activeSection === 'account'"/)
  assert.match(settings, /v-if="activeSection !== 'certs' && activeSection !== 'warp' && activeSection !== 'backup' && activeSection !== 'account'"/)
  const backup = readFileSync(new URL('../src/components/BackupSection.vue', import.meta.url), 'utf8')
  assert.match(backup, /<ConfirmDialog\s+:open="confirming"[\s\S]*@confirm="restore"[\s\S]*@cancel="!busy && \(confirming = false\)"/)

  const warp = readFileSync(new URL('../src/components/WarpAccountsSection.vue', import.meta.url), 'utf8')
  assert.match(warp, /@cancel="confirmDelete = null"/)
  assert.match(warp, /:loading="deleting"/)

  const nodeDialog = readFileSync(new URL('../src/components/NodeFormDialog.vue', import.meta.url), 'utf8')
  assert.match(nodeDialog, /:server-id="props\.node\?\.server_id \?\? props\.serverId \?\? \(serverChoice \?\? undefined\)"/)

  const visits = readFileSync(new URL('../src/pages/VisitsPage.vue', import.meta.url), 'utf8')
  assert.match(visits, /if \(!value \|\| \(!customRange\.value && value === topRange\.value\)\) return/)

  const login = readFileSync(new URL('../src/pages/LoginPage.vue', import.meta.url), 'utf8')
  assert.match(login, /!redirect\.startsWith\('\/\/'\)/)
  assert.match(login, /!redirect\.startsWith\('\/\\\\'\)/)

  // A tab left open across a redeploy must not silently drop navigation when
  // the old hashed chunk 404s: once-reload recovery has to stay wired.
  const routerSource = readFileSync(new URL('../src/router/index.ts', import.meta.url), 'utf8')
  assert.match(routerSource, /router\.onError\(/)
  assert.match(routerSource, /failed to fetch dynamically imported module/)
  assert.match(routerSource, /window\.location\.assign\(to\.fullPath\)/)

  // Reorder drags start from the explicit handle only; a draggable whole row
  // swallows the click that opens the detail page.
  const table = readFileSync(new URL('../src/components/DataTable.vue', import.meta.url), 'utf8')
  assert.doesNotMatch(table, /:draggable="props\.draggable"/)
  const servers = readFileSync(new URL('../src/pages/ServersPage.vue', import.meta.url), 'utf8')
  assert.match(servers, /class="drag-handle"\s+draggable="true"/)
  const agentUpdateStatus = readFileSync(new URL('../src/components/AgentUpdateStatus.vue', import.meta.url), 'utf8')
  // 是否需要更新 Agent 由面板按代码摘要判定（agent_outdated），前端不再比较版本号字符串
  assert.match(agentUpdateStatus, /update\?\.reason && server\.agent_outdated/)
  assert.doesNotMatch(agentUpdateStatus, /agentPanelVersionMismatch|panel_version/)
  const serversPage = readFileSync(new URL('../src/pages/ServersPage.vue', import.meta.url), 'utf8')
  assert.match(serversPage, /return row\.agent_outdated/)
  assert.doesNotMatch(serversPage, /agentPanelVersionMismatch/)

  const userCreate = readFileSync(new URL('../src/components/UserCreateDialog.vue', import.meta.url), 'utf8')
  assert.match(userCreate, /v-if="!followGroupTemplate"\s+class="field"\s*>\s*<label>流量重置<\/label>/)

  // AppSelect 的触发按钮 + Teleport 面板是双根节点：必须显式关闭自动继承并把 $attrs
  // 绑到按钮上，否则父级传入的 class / id / title / aria-* 会被 Vue 静默丢弃
  // （<label for> 关联、tooltip、尺寸覆盖全部失效）。AppMultiSelect 结构相同，同样守卫。
  for (const name of ['AppSelect', 'AppMultiSelect']) {
    const source = readFileSync(new URL(`../src/components/ui/${name}.vue`, import.meta.url), 'utf8')
    assert.match(source, /inheritAttrs: false/)
    assert.match(source, /v-bind="\$attrs"/)
  }
  // 父组件的 scope id 同样不会落到触发按钮上，覆盖样式只能走 :deep()。
  assert.match(warp, /\.warp-acts :deep\(\.probe-server-select\)/)
  assert.match(warp, /\.warp-form :deep\(\.is-placeholder \.value\)/)
  // 删除是级联的：绑定中的账户也能删，按钮不能再按 server_id 置灰。
  assert.doesNotMatch(warp, /:disabled="account\.server_id !== null"/)
  assert.match(warp, /:message="deleteMessage\(confirmDelete\)"/)
  // 表格在卡片内自然布局：滚动容器只保留无边框的溢出保护（正常宽度不可见），
  // 不设最小宽度，列内容收缩换行，不允许行高亮/操作按钮溢出卡片。
  assert.doesNotMatch(warp, /warp-table-box/)
  assert.match(warp, /class="warp-table-scroll"/)
  assert.match(warp, /role="region"\s+tabindex="0"\s+aria-label="WARP 账户列表"/)
  assert.doesNotMatch(warp, /min-width: 11\d\dpx/)
  assert.doesNotMatch(warp, /\.probe-cell \{[^}]*min-width/)
})

test('online users aggregate visible connections and close only the confirmed selection', async t => {
  const session = { user_id: 7, username: 'alice', node_id: 2, node: 'node', server: 'server',
    host: 'example.com', network: 'tcp', upload: 10, download: 15, started: 30, active: 40 }
  const data = ref({ items: [
    { ...session, id: 'first', server_id: 3, ip: '192.0.2.1' },
    { ...session, id: 'second', server_id: 4, ip: '192.0.2.2', started: 10, active: 60 },
    { ...session, id: 'third', server_id: 5, ip: '192.0.2.3', user_id: 8, username: 'bob' },
  ] })
  const posts = []
  const ui = component(t, 'LiveConnections', {}, {
    useSnapshot: () => ({ data, load: async () => {} }),
    usePolling() {},
    useToastStore: () => ({ show() {} }),
    request: async (url, options) => {
      posts.push([url, options.body.items])
      return { queued: 2 }
    },
  }, ['mode', 'query', 'rows', 'pending', 'disconnect'])
  ui.mode.value = 'users'
  assert.equal(ui.rows.value.length, 2)
  const user = ui.rows.value[0]
  assert.deepEqual([user.upload, user.download, user.started, user.active], [20, 30, 10, 60])
  ui.pending.value = user.list
  data.value.items.push({ ...session, id: 'new', ip: '192.0.2.4', server_id: 6 })
  await ui.disconnect()
  assert.deepEqual(posts, [['/api/connections/close', [
    { id: 'first', server_id: 3 }, { id: 'second', server_id: 4 },
  ]]])
  ui.query.value = '192.0.2.2'
  assert.equal(ui.rows.value[0].list.length, 1)
})

test('a late speed poll cannot replace a newly queued measurement', async t => {
  const stale = deferred()
  const ui = component(t, 'NodeSpeed', { nodeId: 17, enabled: true }, {
    usePolling() {},
    useToastStore: () => ({ show() {} }),
    request(url, options) {
      assert.equal(url, '/api/nodes/17/speed')
      return options.method === 'GET' ? stale.promise : Promise.resolve({ state: 'queued' })
    },
  }, ['update', 'running', 'data'])
  const poll = ui.update('GET')
  await ui.update('POST')
  stale.resolve({ state: 'idle' })
  await poll
  assert.equal(ui.data.value.state, 'queued')
  assert.equal(ui.running.value, true)
})

function serverDetailKeyPage(t, { getServer, getAgentKey, generateAgentKey, resetAgentKey }) {
  const { useServerDetailData } = loadModule('composables/useServerDetailData', {
    vue: { ref, onUnmounted: () => {} },
    '@/api/servers': { getServer, getAgentKey },
    '@/api/visits': {},
    '@/api/http': { errorMessage: err => String(err?.message ?? err) },
  })
  const ui = component(t, '../pages/ServerDetailPage', {}, {
    useServerDetailData,
    useRoute: () => ({ params: { id: '1' }, query: {} }),
    useRouter: () => ({}),
    useToastStore: () => ({ show: () => {} }),
    onMounted: () => {},
    onUnmounted: () => {},
    generateAgentKey,
    resetAgentKey,
  }, [
    'server', 'agentKey', 'agentKeyError', 'agentKeyStatus', 'loadAgentKey', 'load',
    'showResetKeyConfirm', 'rotateAgentKey', 'rotatingAgentKey', 'error',
  ])
  ui.server.value = { id: 1, hy2_status: { backend: 'nftables', ipv4: true }, hy2_rules: [{ node_id: 1 }] }
  return ui
}

const keyEndpoints = issued => ({
  generateAgentKey: async id => { issued.push(['generate', id]); return { agent_key: 'new-key' } },
  resetAgentKey: async id => { issued.push(['reset', id]); return { agent_key: 'new-key' } },
})

test('Agent Key reset clears HY2 status even if stale reads finish late and refresh fails', async t => {
  const staleDetail = deferred()
  const staleKey = deferred()
  const refresh = deferred()
  const reads = [staleDetail, refresh]
  const issued = []
  const ui = serverDetailKeyPage(t, {
    getServer: () => reads.shift().promise,
    getAgentKey: () => staleKey.promise,
    ...keyEndpoints(issued),
  })
  ui.agentKeyStatus.value = 'ready'
  ui.agentKey.value = 'old-key'
  ui.showResetKeyConfirm.value = true
  const pending = [ui.load(), ui.loadAgentKey()]
  await ui.rotateAgentKey('reset')
  assert.deepEqual(issued, [['reset', 1]], 'a reset must call the explicit reset endpoint')
  assert.equal(ui.showResetKeyConfirm.value, false)
  assert.equal(ui.server.value.hy2_status, undefined)
  assert.equal(ui.server.value.hy2_rules.length, 1)
  assert.equal(ui.agentKey.value, 'new-key')
  assert.equal(ui.agentKeyStatus.value, 'ready')

  staleDetail.resolve({ id: 1, hy2_status: { ipv4: true } })
  staleKey.resolve({ agent_key: 'old-key' })
  await Promise.all(pending)
  refresh.reject(new Error('refresh failed'))
  await tick()
  assert.match(ui.error.value, /refresh failed/)
  assert.equal(ui.agentKey.value, 'new-key')
  assert.equal(ui.agentKeyStatus.value, 'ready')
  assert.equal(ui.server.value.hy2_status, undefined)
})

// The P1: a UI that could not read the key used to show "生成 Key", and the
// panel's upsert then replaced a live key. Only the panel's explicit "no key"
// may lead to a first-time generate; the endpoint itself refuses otherwise.
test('Agent Key generate is only attempted from the explicit no-key state', async t => {
  const issued = []
  const ui = serverDetailKeyPage(t, {
    getAgentKey: async () => ({ agent_key: 'existing' }),
    ...keyEndpoints(issued),
  })
  for (const status of ['idle', 'loading', 'ready', 'error']) {
    ui.agentKeyStatus.value = status
    await ui.rotateAgentKey('generate')
  }
  assert.deepEqual(issued, [], 'an unread, unreadable or existing key must never be generated over')
  assert.equal(ui.rotatingAgentKey.value, false)

  ui.agentKeyStatus.value = 'missing'
  await ui.rotateAgentKey('generate')
  assert.deepEqual(issued, [['generate', 1]])
  assert.equal(ui.agentKey.value, 'new-key')
  assert.equal(ui.agentKeyStatus.value, 'ready')
  assert.equal(ui.agentKeyError.value, '')
})

test('a first-time generate refused with 409 reveals the key that appeared meanwhile', async t => {
  const keyReads = []
  const ui = serverDetailKeyPage(t, {
    getAgentKey: async id => { keyReads.push(id); return { agent_key: 'created-elsewhere' } },
    generateAgentKey: async () => { throw new FakeApiError(409, 'agent key already exists; reset it instead') },
    resetAgentKey: async () => { throw new Error('reset must not run') },
  })
  ui.agentKeyStatus.value = 'missing'
  await ui.rotateAgentKey('generate')
  assert.deepEqual(keyReads, [1], 'the refusal must trigger a fresh read, not an error')
  assert.equal(ui.agentKey.value, 'created-elsewhere')
  assert.equal(ui.agentKeyStatus.value, 'ready')
  assert.equal(ui.agentKeyError.value, '')
  assert.equal(ui.rotatingAgentKey.value, false)
})

test('a failed Agent Key rotation keeps the last HY2 report', async t => {
  const ui = serverDetailKeyPage(t, {
    resetAgentKey: async () => { throw new Error('rotation failed') },
  })
  ui.agentKeyStatus.value = 'ready'
  await ui.rotateAgentKey('reset')
  assert.equal(ui.server.value.hy2_status.ipv4, true)
  assert.match(ui.agentKeyError.value, /rotation failed/)
})

test('the Agent tab gates 生成 Key on the explicit no-key status, never on an empty key string', () => {
  const source = readFileSync(new URL('../src/components/server-detail/ServerDetailAgent.vue', import.meta.url), 'utf8')
  // The generate button is reachable only from `missing`.
  assert.match(source, /v-else-if="agentKeyStatus === 'missing'"\s+type="button"\s+class="btn small"\s+:disabled="generatingAgentKey"\s+@click="\$emit\('generate'\)"/)
  // An empty `agentKey` (loading, failed read, unreadable) no longer shows it.
  assert.doesNotMatch(source, /v-if="agentKey"/)
  assert.doesNotMatch(source, /v-else>\s*<button[^>]*@click="\$emit\('generate'\)"/)
  assert.match(source, /const hasKey = computed\(\(\) => props\.agentKeyStatus === 'ready' && props\.agentKey !== ''\)/)
  // While reading or after a failed read the only key-changing action is the
  // confirmed reset; a failed read additionally offers to retry the read.
  assert.match(source, /v-else-if="agentKeyStatus === 'error'"[\s\S]*?@click="\$emit\('retry-load'\)"[\s\S]*?@click="\$emit\('request-reset'\)"/)
  assert.match(source, /v-else\s+type="button"\s+class="btn small"\s+disabled\s+>\s+读取中…/)
  // The page forwards the status and the retry, and routes reset through its
  // own confirmation dialog.
  const page = readFileSync(new URL('../src/pages/ServerDetailPage.vue', import.meta.url), 'utf8')
  assert.match(page, /:agent-key-status="agentKeyStatus"/)
  assert.match(page, /@retry-load="loadAgentKey"/)
  assert.match(page, /@request-reset="showResetKeyConfirm = true"/)
  assert.match(page, /if \(action === 'generate' && agentKeyStatus\.value !== 'missing'\) return/)
  assert.match(page, /action === 'reset' \? resetAgentKey\(current\.id\) : generateAgentKey\(current\.id\)/)
  // The key read is owned by load() itself, not chained onto one caller.
  assert.doesNotMatch(page, /load\(\)\.then\(/)
  const composable = readFileSync(new URL('../src/composables/useServerDetailData.ts', import.meta.url), 'utf8')
  assert.match(composable, /server\.value = detail\n\s+ensureAgentKeyLoaded\(\)/)
  // An empty 200 is a failed read, and a plain 409 conflict only means "no
  // key" when the server detail shows no agent row (older panels used the
  // same code for an undecryptable key).
  assert.match(composable, /agentKeyStatus\.value = 'error'\n\s+agentKeyError\.value = '面板未返回 Agent Key/)
  assert.match(composable, /conflict && !agentRowPresent \? 'missing' : 'error'/)
})

test('Agent Key reads only count the panel\'s explicit conflict as "not generated"', async t => {
  const reads = []
  const { useServerDetailData } = loadModule('composables/useServerDetailData', {
    vue: { ref, onUnmounted: fn => t.after(fn) },
    '@/api/servers': {
      // Server 3 exposes an agent row (a key exists) in its detail.
      getServer: async id => makeServer(id, `server-${id}`, id === 3 ? { agent: { id: 9, version: '1.0.0' } } : {}),
      getAgentKey: () => reads.shift(),
      getServerTraffic: async () => ({}),
    },
    '@/api/visits': {},
    '@/api/http': { errorMessage: err => String(err?.message ?? err) },
  })
  const serverId = ref(1)
  const ui = useServerDetailData(serverId, { replace: () => Promise.resolve() })

  // Still reading: the page must not offer a generate.
  reads.push(new Promise(() => {}))
  void ui.loadAgentKey()
  assert.equal(ui.agentKeyStatus.value, 'loading')
  assert.equal(ui.agentKeyLoading.value, true)
  reads.push(Promise.resolve({ agent_key: 'revealed' }))
  await ui.loadAgentKey()
  assert.equal(ui.agentKeyStatus.value, 'ready')
  assert.equal(ui.agentKey.value, 'revealed')

  for (const [label, failure, code] of [
    ['transport failure', new Error('网络连接失败'), undefined],
    ['server error', new FakeApiError(500, 'internal'), undefined],
    ['undecryptable key', new FakeApiError(409, 'agent key cannot be decrypted; reset it first'), 'agent_key_unreadable'],
  ]) {
    failure.code = code
    reads.push(Promise.reject(failure))
    await ui.loadAgentKey()
    assert.equal(ui.agentKeyStatus.value, 'error', label)
    assert.equal(ui.agentKey.value, '', label)
    assert.notEqual(ui.agentKeyError.value, '', label)
  }

  // Only the plain 409 conflict ("no agent key for this server") means absent.
  const absent = new FakeApiError(409, 'no agent key for this server; generate one first')
  absent.code = 'conflict'
  reads.push(Promise.reject(absent))
  await ui.loadAgentKey()
  assert.equal(ui.agentKeyStatus.value, 'missing')
  assert.equal(ui.agentKeyError.value, '')
  assert.equal(ui.agentKeyLoading.value, false)

  // A 200 without a key is a bad response, not "nothing generated yet".
  reads.push(Promise.resolve({ agent_key: '' }))
  await ui.loadAgentKey()
  assert.equal(ui.agentKeyStatus.value, 'error')
  assert.match(ui.agentKeyError.value, /未返回/)
  assert.equal(ui.agentKey.value, '')

  // A server switch drops the previous answer (the page calls resetSession
  // from its route watcher); the key of the new server is then read by
  // whichever load lands its detail.
  serverId.value = 2
  ui.resetSession()
  assert.equal(ui.agentKeyStatus.value, 'idle')
  reads.push(Promise.resolve({ agent_key: 'key-2' }))
  assert.equal(await ui.load(), true)
  assert.equal(ui.agentKey.value, 'key-2')
  assert.equal(ui.agentKeyStatus.value, 'ready')

  // Panels from before the split answered plain 409 conflict for an
  // undecryptable key as well. With the server's agent row present that is a
  // key which exists but cannot be shown — never an invitation to generate.
  serverId.value = 3
  ui.resetSession()
  reads.push(Promise.resolve({ agent_key: 'key-3' }))
  assert.equal(await ui.load(), true)
  assert.equal(ui.agentKeyStatus.value, 'ready')
  const oldPanelUnreadable = new FakeApiError(409, 'agent key cannot be decrypted; reset it first')
  oldPanelUnreadable.code = 'conflict'
  reads.push(Promise.reject(oldPanelUnreadable))
  await ui.loadAgentKey()
  assert.equal(ui.agentKeyStatus.value, 'error')
  assert.equal(ui.agentKey.value, '')
  assert.match(ui.agentKeyError.value, /cannot be decrypted/)
})

test('UserDetailBasic sing-box deep link explicitly requests flag=sing-box', async t => {
  const ui = component(t, 'user/UserDetailBasic', {
    user: { id: 1, username: 'alice', uuid: 'u-1', status: 'active', created_at: '2026-01-01T00:00:00Z' },
  }, {
    getUserSubscription: async () => ({ configured: true, url: 'https://panel.example.com/s/tok123' }),
    createUserSubscription: async () => ({ configured: true, url: null }),
    rotateUserSubscription: async () => ({ configured: true, url: null }),
    updateUser: async () => ({}),
    toDataURL: async () => 'data:image/png;base64,ok',
    useCopyFeedback: () => ({ copied: ref(false), copy: async () => {} }),
    displayUserStatus: () => ({ label: '正常', tone: 'success' }),
    formatDateTime: s => s,
  }, ['singBoxSubscriptionUrl', 'singBoxLink'])
  await tick()
  assert.equal(ui.singBoxSubscriptionUrl.value, 'https://panel.example.com/s/tok123?flag=sing-box')
  assert.equal(
    ui.singBoxLink.value,
    'sing-box://import-remote-profile?url=https%3A%2F%2Fpanel.example.com%2Fs%2Ftok123%3Fflag%3Dsing-box#alice',
  )
})

test('AdminPasswordSection validates inputs, rotates password, clears fields and reconnects SSE', async t => {
  const calls = []
  let reconnected = 0
  const toasts = []
  const ui = component(t, 'AdminPasswordSection', {}, {
    changeAdminPassword: async (cur, next) => { calls.push({ cur, next }) },
    useAuthStore: () => ({ username: 'root' }),
    useOverviewStore: () => ({ reconnectEvents: () => { reconnected++ } }),
    useToastStore: () => ({ show: msg => toasts.push(msg) }),
  }, ['currentPassword', 'newPassword', 'confirmPassword', 'error', 'submit'])

  ui.currentPassword.value = 'old-password-1'
  ui.newPassword.value = 'short'
  ui.confirmPassword.value = 'short'
  await ui.submit()
  assert.match(ui.error.value, /至少需要 8/)
  assert.equal(calls.length, 0)

  ui.newPassword.value = 'new-strong-password-1'
  ui.confirmPassword.value = 'mismatch-password-2'
  await ui.submit()
  assert.match(ui.error.value, /不一致/)
  assert.equal(calls.length, 0)

  ui.confirmPassword.value = 'new-strong-password-1'
  await ui.submit()
  assert.equal(ui.error.value, '')
  assert.deepEqual(calls, [{ cur: 'old-password-1', next: 'new-strong-password-1' }])
  assert.equal(ui.currentPassword.value, '')
  assert.equal(ui.newPassword.value, '')
  assert.equal(ui.confirmPassword.value, '')
  assert.equal(reconnected, 1)
  assert.equal(toasts.length, 1)
})

test('SettingsPage preserves saved offline notification on unrelated edits and gates test button', async t => {
  const saved = []
  let tested = 0
  const baseSettings = {
    retention_aggregate_days: 90,
    retention_visit_days: 30,
    retention_visit_aggregate_days: 90,
    collection_visits: true,
    server_offline_after_seconds: 60,
    offline_notification_channel: 'telegram',
    subscribe_urls: '',
    subscribe_path: 's',
    subscribe_name: '',
    clash_meta_template: 'mode: rule',
    sing_box_template: '{"outbounds":[{"type":"direct","tag":"direct"}]}',
  }
  const ui = component(t, '../pages/SettingsPage', {}, {
    reactive, onMounted() {},
    useToastStore: () => ({ show() {} }),
    useOverviewStore: () => ({ reconnectEvents() {}, refresh: async () => {} }),
    getSettings: async () => ({ ...baseSettings }),
    updateSettings: async payload => {
      saved.push(payload)
      const nextChannel = payload.offline_notification ? payload.offline_notification.channel : baseSettings.offline_notification_channel
      return { ...baseSettings, ...payload, offline_notification_channel: nextChannel }
    },
    testOfflineNotification: async () => { tested++; return { ok: true } },
    DefaultClashMetaTemplate: '', DefaultSingBoxTemplate: '',
    Database: {}, DatabaseBackup: {}, FileCode2: {}, Globe: {}, KeyRound: {}, Radio: {}, Send: {}, Shield: {}, ShieldCheck: {},
  }, [
    'load', 'save', 'form', 'notifyChannel', 'notifyBotToken', 'notifyChatId',
    'notificationDirty', 'canTestNotification', 'sendTestNotification', 'error',
  ])

  await ui.load()
  assert.equal(ui.notifyChannel.value, 'telegram')
  assert.equal(ui.notificationDirty.value, false)
  assert.equal(ui.canTestNotification.value, true)

  // Saving unrelated fields omits offline_notification so saved credentials stay untouched.
  ui.form.server_offline_after_seconds = 120
  await ui.save()
  assert.equal(saved.length, 1)
  assert.equal(saved[0].offline_notification, undefined)
  assert.equal(saved[0].server_offline_after_seconds, 120)

  // Test button invokes POST endpoint when clean and enabled.
  await ui.sendTestNotification()
  assert.equal(tested, 1)

  // Partial Telegram credential edit disables test button and fails validation.
  ui.notifyBotToken.value = '123456:TOKEN'
  assert.equal(ui.notificationDirty.value, true)
  assert.equal(ui.canTestNotification.value, false)
  await ui.save()
  assert.match(ui.error.value, /Bot Token 和 Chat ID/)
  assert.equal(saved.length, 1)

  // Complete Telegram edit submits offline_notification and clears draft secrets.
  ui.notifyChatId.value = '-100123'
  await ui.save()
  assert.equal(saved.length, 2)
  assert.deepEqual(saved[1].offline_notification, {
    channel: 'telegram',
    bot_token: '123456:TOKEN',
    chat_id: '-100123',
  })
  assert.equal(ui.notifyBotToken.value, '')
  assert.equal(ui.notifyChatId.value, '')
})

test('extractSubscriptionToken and buildUsagePageUrl handle raw tokens, subscription URLs, and usage hashes', () => {
  const { extractSubscriptionToken, buildUsagePageUrl, buildClientImportLinks } = loadModule('utils/subscriptionToken')
  assert.equal(extractSubscriptionToken('  AbCdEf123_-  '), 'AbCdEf123_-')
  assert.equal(extractSubscriptionToken('https://panel.example.com/s/AbCdEf123_-'), 'AbCdEf123_-')
  assert.equal(extractSubscriptionToken('https://panel.example.com/sub/AbCdEf123_-?flag=clash-meta'), 'AbCdEf123_-')
  assert.equal(extractSubscriptionToken('https://panel.example.com/usage#AbCdEf123_-'), 'AbCdEf123_-')
  assert.equal(extractSubscriptionToken('/usage#AbCdEf123_-'), 'AbCdEf123_-')
  assert.equal(extractSubscriptionToken('/usage?token=AbCdEf123_-'), 'AbCdEf123_-')
  assert.equal(extractSubscriptionToken('https://panel.example.com/usage'), '')
  assert.equal(extractSubscriptionToken('   '), '')

  assert.equal(
    buildUsagePageUrl('https://sub.example.com/s/AbCdEf123_-', 'https://panel.example.com/'),
    'https://panel.example.com/usage#AbCdEf123_-',
  )
  assert.equal(buildUsagePageUrl('', 'https://panel.example.com'), '')

  const links = buildClientImportLinks('https://sub.example.com/s/tok', 'My Profile')
  assert.equal(links.clash, 'clash://install-config?url=https%3A%2F%2Fsub.example.com%2Fs%2Ftok')
  assert.equal(links.singBoxSubscriptionUrl, 'https://sub.example.com/s/tok?flag=sing-box')
  assert.match(links.singBox, /^sing-box:\/\/import-remote-profile\?url=.*#My%20Profile$/)
  assert.match(links.shadowrocket, /^shadowrocket:\/\/add\/sub:\/\//)
})

test('public usage API client posts token in JSON body without auth redirect', async context => {
  const originalFetch = globalThis.fetch
  const originalWindow = globalThis.window
  context.after(() => {
    globalThis.fetch = originalFetch
    if (originalWindow === undefined) delete globalThis.window
    else globalThis.window = originalWindow
  })
  globalThis.window = { location: { origin: 'https://panel.example' } }
  const calls = []
  globalThis.fetch = async (url, init) => {
    calls.push({ url, method: init.method, body: JSON.parse(init.body) })
    return globalThis.Response.json({ username: 'alice', series: [] })
  }

  const { getPublicUsage, getPublicUsageTraffic } = loadModule('api/public')
  await getPublicUsage('secret-token')
  await getPublicUsageTraffic('secret-token', {
    from: '2026-06-15T00:00:00Z',
    to: '2026-06-15T06:00:00Z',
    bucket: 'minute',
  })

  assert.deepEqual(calls, [
    {
      url: 'https://panel.example/api/public/usage',
      method: 'POST',
      body: { token: 'secret-token' },
    },
    {
      url: 'https://panel.example/api/public/usage/traffic',
      method: 'POST',
      body: {
        token: 'secret-token',
        from: '2026-06-15T00:00:00Z',
        to: '2026-06-15T06:00:00Z',
        bucket: 'minute',
      },
    },
  ])
})

test('NodesPage retains the skipped node and reason after refreshing a batch result', async t => {
  const ui = component(t, '../pages/NodesPage', {}, {
    onMounted: () => {},
    useRoute: () => ({ query: {} }),
    useRouter: () => ({}),
    useToastStore: () => ({ show: () => {} }),
    listNodes: async () => ({ items: [], total: 0 }),
    batchSetNodesStatus: async () => ({
      updated: 1, skipped: [{ id: 2, name: 'node-2', reason: 'HY2 端口范围冲突' }], missing_ids: [],
    }),
  }, ['selectedIds', 'batchSetStatus', 'error', 'load'])
  ui.selectedIds.value = [1, 2]
  await ui.batchSetStatus('active')
  assert.deepEqual(ui.selectedIds.value, [])
  assert.match(ui.error.value, /node-2.*HY2 端口范围冲突/)
  await ui.load()
  assert.equal(ui.error.value, '')
})

test('UsersPage sends quick filters, group filter and sort parameters directly to backend', async t => {
  const calls = []
  const extendCalls = []
  const resetCalls = []
  const groupCalls = []
  const ui = component(t, '../pages/UsersPage', {}, {
    onMounted: fn => fn(),
    useRouter: () => ({ push: async () => {} }),
    useToastStore: () => ({ show: () => {} }),
    listGroups: async () => ({ items: [{ id: 5, name: 'VIP' }] }),
    listUsers: async params => {
      calls.push({ ...params })
      return { items: [], total: 0, page: params.page ?? 1, page_size: params.pageSize ?? 20 }
    },
    updateUser: async () => ({}),
    deleteUser: async () => {},
    batchSetStatus: async () => ({ updated: 0, missing_ids: [] }),
    batchDeleteUsers: async () => ({ deleted: 0, missing_ids: [] }),
    batchExtendUsers: async (ids, days) => {
      extendCalls.push({ ids, days })
      return { updated: ids.length, missing_ids: [] }
    },
    batchResetUsersTraffic: async ids => {
      resetCalls.push(ids)
      return { updated: ids.length, missing_ids: [] }
    },
    batchAssignUsersGroup: async (ids, groupId) => {
      groupCalls.push({ ids, groupId })
      return { updated: ids.length, missing_ids: [] }
    },
  }, [
    'selectFilter', 'onGroupFilterChange', 'onSort', 'resetFilters', 'query', 'applySearch',
    'selectedIds', 'batchExtendDays', 'confirmBatchExtend', 'confirmBatchResetTraffic', 'batchGroupId', 'confirmBatchGroup',
  ])
  await tick()

  ui.selectFilter('online')
  await tick()
  assert.equal(calls.at(-1).online, true)
  assert.equal(calls.at(-1).status, 'active')
  assert.equal(calls.at(-1).pageSize, 20)

  ui.selectFilter('expiring')
  await tick()
  assert.equal(calls.at(-1).expiringDays, 7)

  ui.selectFilter('quota')
  await tick()
  assert.equal(calls.at(-1).nearQuota, true)

  ui.onGroupFilterChange('5')
  await tick()
  assert.equal(calls.at(-1).groupId, 5)

  ui.onSort('traffic')
  await tick()
  assert.equal(calls.at(-1).sortBy, 'traffic')
  assert.equal(calls.at(-1).sortDir, 'asc')

  ui.onSort('traffic')
  await tick()
  assert.equal(calls.at(-1).sortDir, 'desc')

  ui.resetFilters()
  await tick()
  assert.equal(calls.at(-1).groupId, undefined)
  assert.equal(calls.at(-1).sortBy, undefined)
  assert.equal(calls.at(-1).nearQuota, undefined)

  ui.selectedIds.value = [1, 2]
  ui.batchExtendDays.value = 30
  await ui.confirmBatchExtend()
  assert.deepEqual(extendCalls, [{ ids: [1, 2], days: 30 }])

  ui.selectedIds.value = [3]
  await ui.confirmBatchResetTraffic()
  assert.deepEqual(resetCalls, [[3]])

  ui.selectedIds.value = [4]
  ui.batchGroupId.value = '5'
  await ui.confirmBatchGroup()
  assert.deepEqual(groupCalls, [{ ids: [4], groupId: 5 }])
})

test('CertificatesSection validates PEM pairing and passes sync_nodes on renewal', async t => {
  const updates = []
  const ui = component(t, 'CertificatesSection', {}, {
    onMounted: fn => fn(),
    useToastStore: () => ({ show: () => {} }),
    listCertificates: async () => ({
      items: [{
        id: 9, name: 'main', domains: ['a.example.com'], issuer: 'CA',
        not_before: '2026-01-01T00:00:00Z', not_after: '2027-01-01T00:00:00Z',
        node_count: 2, node_ids: [1, 2], created_at: '2026-01-01T00:00:00Z', updated_at: '2026-01-01T00:00:00Z',
      }],
    }),
    createCertificate: async () => ({}),
    updateCertificate: async (id, input) => {
      updates.push({ id, input })
      return { certificate: {}, synced_nodes: 2, failed_nodes: [] }
    },
    applyCertificate: async () => ({ applied: 2, failed: [] }),
    deleteCertificate: async () => {},
    formatDate: s => s,
  }, ['items', 'openEdit', 'formCert', 'formKey', 'formSyncNodes', 'formError', 'submitForm'])
  await tick()

  ui.openEdit(ui.items.value[0])
  ui.formCert.value = '-----BEGIN CERTIFICATE-----\nNEW'
  ui.formKey.value = ''
  await ui.submitForm()
  assert.match(ui.formError.value, /必须同时提供/)
  assert.equal(updates.length, 0)

  ui.formKey.value = '-----BEGIN PRIVATE KEY-----\nNEW'
  ui.formSyncNodes.value = true
  await ui.submitForm()
  assert.equal(updates.length, 1)
  assert.equal(updates[0].id, 9)
  assert.equal(updates[0].input.sync_nodes, true)
})

test('a stale preview cannot enable confirmation after changing the target group', async t => {
  const calls = []
  const ui = component(t, 'BatchDialog', {
    scope: 'users', ids: [17], action: 'group', groupId: '',
  }, {
    window: { clearTimeout() {} },
    request(url, { body }) {
      const task = deferred()
      calls.push({ url, body, ...task })
      return task.promise
    },
  }, ['ready', 'impact'])
  ui.props.groupId = '8'
  await Promise.resolve()
  assert.equal(calls[1].url, '/api/users/batch-preview')
  assert.deepEqual(calls[1].body, { ids: [17], action: 'group', group_id: 8 })
  calls[0].resolve({ impact: { users: [17], lost: ['alice'] } })
  await Promise.resolve()
  assert.equal(ui.ready.value, false)
  calls[1].resolve({ impact: { users: [17], lost: [] } })
  await Promise.resolve()
  assert.equal(ui.ready.value, true)
  assert.deepEqual(ui.impact.value.lost, [])
})

test('health polling preserves edits and manual-only mode clears automatic removal', async t => {
  const calls = []
  const ui = component(t, 'NodeHealthPanel', { nodeId: 17, enabled: true }, {
    usePolling() {},
    useToastStore: () => ({ show() {} }),
    async request(url, options) {
      calls.push({ url, ...options })
      return options.body ?? { interval_minutes: 10, auto_hide: true, fail_after: 3, recover_after: 2, notify: false }
    },
  }, ['form', 'update'])
  await ui.update('GET')
  ui.form.value.interval_minutes = 0
  await ui.update('GET')
  await ui.update('PUT')
  assert.equal(calls[2].url, '/api/nodes/17/health')
  assert.equal(calls[2].body.interval_minutes, 0)
  assert.equal(calls[2].body.auto_hide, false)
})

test('LiveConnections filters by user and node dropdowns and keeps selected labels when empty', t => {
  const base = { host: 'example.com', port: 443, network: 'tcp', upload: 10, download: 20, started: 10, active: 20, closing: false }
  const data = ref({
    items: [
      { ...base, id: '1', server_id: 1, server: 'srv-a', node_id: 10, node: 'HK', user_id: 1, username: 'alice', ip: '192.0.2.1' },
      { ...base, id: '2', server_id: 1, server: 'srv-a', node_id: 11, node: 'JP', user_id: 1, username: 'alice', ip: '192.0.2.1' },
      { ...base, id: '3', server_id: 2, server: 'srv-b', node_id: 10, node: 'HK', user_id: 2, username: 'bob', ip: '192.0.2.2' },
    ],
  })
  const ui = component(t, 'LiveConnections', {}, {
    useSnapshot: () => ({ data, load: async () => {} }),
    usePolling() {},
    useToastStore: () => ({ show() {} }),
  }, ['userFilter', 'nodeFilter', 'query', 'userOptions', 'nodeOptions', 'rows', 'hasFilters', 'resetFilters'])

  assert.deepEqual(ui.userOptions.value, [
    { value: '', label: '全部用户' },
    { value: '1', label: 'alice (2)' },
    { value: '2', label: 'bob (1)' },
  ])
  assert.deepEqual(ui.nodeOptions.value, [
    { value: '', label: '全部节点' },
    { value: '10', label: 'HK · srv-a (2)' },
    { value: '11', label: 'JP · srv-a (1)' },
  ])

  ui.userFilter.value = '1'
  assert.equal(ui.rows.value.length, 2)
  ui.nodeFilter.value = '11'
  assert.equal(ui.rows.value.length, 1)
  assert.equal(ui.rows.value[0].id, '2')
  assert.equal(ui.hasFilters.value, true)

  // If the selected user/node disconnects on a later poll, keep its option readable with (0).
  data.value = { items: [data.value.items[2]] }
  assert.equal(ui.rows.value.length, 0)
  assert.ok(ui.userOptions.value.some(opt => opt.value === '1' && opt.label === 'alice (0)'))
  assert.ok(ui.nodeOptions.value.some(opt => opt.value === '11' && opt.label === 'JP · srv-a (0)'))

  ui.resetFilters()
  assert.equal(ui.hasFilters.value, false)
  assert.equal(ui.rows.value.length, 1)
})

test('TablePaginator computes item ranges and stable page number windows', t => {
  const ui = component(t, 'TablePaginator', { page: 1, pageSize: 20, total: 47 }, {}, [
    'rangeStart', 'rangeEnd', 'visiblePages', 'changePage', 'changePageSize',
  ])
  assert.equal(ui.rangeStart.value, 1)
  assert.equal(ui.rangeEnd.value, 20)
  assert.deepEqual(ui.visiblePages.value, [1, 2, 3])

  ui.props.page = 3
  assert.equal(ui.rangeStart.value, 41)
  assert.equal(ui.rangeEnd.value, 47)

  ui.props.total = 240
  ui.props.page = 1
  assert.deepEqual(ui.visiblePages.value, [1, 2, 3, 4, 5, 'ellipsis-right', 12])
  ui.props.page = 6
  assert.deepEqual(ui.visiblePages.value, [1, 'ellipsis-left', 5, 6, 7, 'ellipsis-right', 12])
  ui.props.page = 11
  assert.deepEqual(ui.visiblePages.value, [1, 'ellipsis-left', 8, 9, 10, 11, 12])

  ui.changePage(2)
  ui.changePageSize(50)
  assert.deepEqual(ui.emitted, [['change', 2, 20], ['change', 1, 50]])
})
function makeUser(id, username) {
  return {
    id,
    username,
    status: 'active',
    uuid: `uuid-${id}`,
    created_at: '2026-01-01T00:00:00Z',
    started_at: null,
    expires_at: null,
    group_ids: [],
  }
}

function userDetailPage(t, overrides = {}) {
  const route = reactive({ params: { id: '1' }, query: {} })
  const routerCalls = []
  const toasts = []
  const deletes = []
  let mounted
  let unmount = () => {}
  const users = { 1: makeUser(1, 'alice'), 2: makeUser(2, 'bob') }
  const mocks = {
    useRoute: () => route,
    useRouter: () => ({ replace: target => { routerCalls.push(target); return Promise.resolve() } }),
    useToastStore: () => ({ show: (message, tone) => toasts.push({ message, tone }) }),
    ApiError: FakeApiError,
    getUser: async id => users[id] ?? makeUser(id, `user-${id}`),
    getUserNodes: async () => ({ node_ids: [], group_node_ids: [] }),
    getUserCustomNodes: async () => ({
      custom_node_ids: [], custom_node_entries: [],
      group_custom_node_ids: [], group_custom_node_entries: [],
    }),
    getUserTraffic: async () => ({}),
    updateUser: async (id, payload) => ({ ...(users[id] ?? makeUser(id, `user-${id}`)), ...payload }),
    deleteUser: async id => { deletes.push(id) },
    fetchAllPages: async loader => loader(1),
    listNodes: async () => ({ items: [], total: 0, page: 1, page_size: 100 }),
    listServers: async () => ({ items: [], total: 0, page: 1, page_size: 100 }),
    listCustomNodes: async () => ({ items: [] }),
    listGroups: async () => ({ items: [] }),
    avatarColor: () => '',
    nameInitials: () => '',
    formatDate: () => '',
    displayUserStatus: () => ({ label: '', tone: 'success' }),
    onMounted: fn => { mounted = fn },
    onUnmounted: fn => { unmount = fn },
    ...overrides,
  }
  const ui = component(t, '../pages/UserDetailPage', {}, mocks, [
    'user', 'loading', 'error', 'userId', 'showDeleteConfirm', 'deleteTarget',
    'openDeleteConfirm', 'closeDeleteConfirm', 'confirmDeleteUser', 'toggleUserStatus',
    'statusUpdating', 'deleting', 'loadCore', 'onUserUpdated',
  ])
  return { ...ui, route, routerCalls, toasts, deletes, users, mount: () => mounted(), unmount: () => unmount() }
}

test('user route change clears old detail and closes the delete confirmation bound to the old ID', async t => {
  const pendingUser = deferred()
  const ui = userDetailPage(t, {
    getUser: id => id === 1 ? Promise.resolve(makeUser(1, 'alice')) : pendingUser.promise,
  })
  ui.mount()
  await tick()
  assert.equal(ui.user.value.id, 1)

  ui.openDeleteConfirm()
  assert.equal(ui.showDeleteConfirm.value, true)
  assert.deepEqual(ui.deleteTarget.value, { id: 1, username: 'alice' })

  ui.route.params.id = '2'
  await tick()
  assert.equal(ui.user.value, null, 'old detail must be cleared while the new route loads')
  assert.equal(ui.showDeleteConfirm.value, false)
  assert.equal(ui.deleteTarget.value, null)
  assert.equal(ui.loading.value, true)

  await ui.confirmDeleteUser()
  assert.deepEqual(ui.deletes, [], 'a closed confirmation cannot delete the next user')

  pendingUser.resolve(makeUser(2, 'bob'))
  await tick()
  assert.equal(ui.user.value.id, 2)
  await ui.confirmDeleteUser()
  assert.deepEqual(ui.deletes, [], 'stale confirmation remains closed after the next user loads')
})

test('user status and delete callbacks from the old route are ignored after a user switch', async t => {
  const updateReq = deferred()
  const deleteReq = deferred()
  const ui = userDetailPage(t, {
    updateUser: () => updateReq.promise,
    deleteUser: id => {
      ui.deletes.push(id)
      return deleteReq.promise
    },
  })
  ui.mount()
  await tick()

  const toggling = ui.toggleUserStatus()
  assert.equal(ui.statusUpdating.value, true)
  ui.openDeleteConfirm()
  const deleting = ui.confirmDeleteUser()
  assert.equal(ui.deleting.value, true)
  assert.deepEqual(ui.deletes, [1])

  ui.route.params.id = '2'
  await tick()
  assert.equal(ui.user.value.id, 2)
  assert.equal(ui.statusUpdating.value, false)
  assert.equal(ui.deleting.value, false)

  updateReq.reject(new Error('stale status failure'))
  await toggling
  assert.equal(ui.error.value, '', 'old failures must not leak into the new user')
  assert.equal(ui.user.value.id, 2)
  assert.deepEqual(ui.toasts, [])

  deleteReq.resolve()
  await deleting
  assert.deepEqual(ui.toasts, [], 'old delete must not announce success on the new route')
  assert.deepEqual(ui.routerCalls, [], 'old delete must not navigate away from the new user')
})

test('unmounted user detail ignores the late 404 and does not redirect', async t => {
  const pending = deferred()
  const ui = userDetailPage(t, {
    getUser: () => pending.promise,
  })
  const loading = ui.loadCore()
  ui.unmount()
  pending.reject(new FakeApiError(404, 'user not found'))
  await loading
  assert.equal(ui.error.value, '')
  assert.deepEqual(ui.routerCalls, [])
})

function makeServer(id, name, extra = {}) {
  return {
    id,
    name,
    status: 'active',
    region: 'hk',
    ip: '',
    observed_ip: '',
    revision: 1,
    last_seen_at: null,
    agent: null,
    nodes: [],
    ...extra,
  }
}

function serverDetailPage(t, setup = {}) {
  const route = reactive({ params: { id: setup.routeId ?? '1' }, query: {} })
  const routerCalls = []
  const toasts = []
  const calls = { servers: [], agentKeys: [], deletes: [], updates: [], visits: [] }
  const servers = { 1: makeServer(1, 'HK-1'), 2: makeServer(2, 'JP-1'), ...(setup.servers ?? {}) }
  let mounted
  let unmount = () => {}
  const getServer = setup.getServer ?? (async id => {
    calls.servers.push(id)
    return servers[id]
  })
  const getAgentKey = setup.getAgentKey ?? (async id => {
    calls.agentKeys.push(id)
    return { agent_key: `key-${id}` }
  })
  const getServerVisits = setup.getServerVisits ?? (async (id, params) => {
    calls.visits.push({ id, ...params })
    return { items: [], total: 0, page: params.page, page_size: params.pageSize }
  })
  const { useServerDetailData } = loadModule('composables/useServerDetailData', {
    vue: { ref, onUnmounted: fn => t.after(fn) },
    '@/api/servers': {
      getServer: (...args) => getServer(...args),
      getAgentKey: (...args) => getAgentKey(...args),
      getServerTraffic: async () => ({}),
    },
    '@/api/visits': { getServerVisits: (...args) => getServerVisits(...args) },
    '@/api/http': { errorMessage: err => String(err?.message ?? err) },
  })
  const ui = component(t, '../pages/ServerDetailPage', {}, {
    useRoute: () => route,
    useRouter: () => ({
      replace: target => {
        routerCalls.push(target)
        if (target && typeof target === 'object' && 'query' in target) route.query = target.query
        return Promise.resolve()
      },
    }),
    useServerDetailData,
    useToastStore: () => ({ show: (message, tone) => toasts.push({ message, tone }) }),
    window: { setInterval: () => 1, clearInterval: () => {} },
    document: { hidden: true },
    onMounted: fn => { mounted = fn },
    onUnmounted: fn => { unmount = fn },
    deleteNode: id => setup.deleteNode ? setup.deleteNode(id) : Promise.resolve(),
    updateNode: (id, payload) => {
      if (setup.updateNode) return setup.updateNode(id, payload)
      calls.updates.push({ id, payload })
      return Promise.resolve({})
    },
    deleteServer: id => {
      calls.deletes.push(id)
      return setup.deleteServer ? setup.deleteServer(id) : Promise.resolve()
    },
    generateAgentKey: async id => ({ agent_key: `new-${id}` }),
    resetAgentKey: async id => ({ agent_key: `reset-${id}` }),
    updateServer: (id, payload) => {
      calls.updates.push({ id, payload })
      return setup.updateServer ? setup.updateServer(id, payload) : Promise.resolve({})
    },
    errorMessage: err => String(err?.message ?? err),
    regionCode: () => '',
    formatRelative: () => '',
    serverStatusInfo: () => ({ label: '', tone: 'muted' }),
  }, [
    'server', 'loading', 'error', 'serverId', 'showDeleteConfirm', 'deleteServerTarget',
    'deleting', 'statusUpdating', 'openDeleteServerConfirm', 'closeDeleteServerConfirm',
    'confirmDeleteServer', 'toggleStatus', 'openDeleteNode', 'closeDeleteNode',
    'confirmDeleteNode', 'deleteNodeTarget', 'deletingNode', 'nodeStatusUpdatingId',
    'toggleNodeStatus', 'agentKey', 'agentKeyStatus', 'load',
  ])
  return { ...ui, route, routerCalls, toasts, calls, servers, mount: () => mounted(), unmount: () => unmount() }
}

// The race behind the P1: the route switches while a dialog of the previous
// server is still saving. Its `saved` handler reloads the page, which used to
// supersede the new server's first load and, with it, the chained Agent Key
// read — leaving "尚未生成 / 生成 Key" on a server that had a key.
test('a stale dialog save reloading the new server cannot skip its Agent Key read', async t => {
  const keyReads = []
  const firstDetail = deferred()
  let detailCalls = 0
  const ui = serverDetailPage(t, {
    getServer: id => {
      detailCalls += 1
      if (id === 1) return Promise.resolve(makeServer(1, 'HK-1'))
      // Server 2's first load (from the route watcher) hangs; the reload
      // triggered by the stale dialog callback resolves at once.
      return detailCalls === 2 ? firstDetail.promise : Promise.resolve(makeServer(2, 'JP-1'))
    },
    getAgentKey: async id => {
      keyReads.push(id)
      return { agent_key: `key-${id}` }
    },
  })
  ui.mount()
  await tick()
  assert.equal(ui.server.value.id, 1)
  assert.deepEqual(keyReads, [1])

  ui.route.params.id = '2'
  await tick()
  assert.equal(ui.server.value, null)
  assert.equal(ui.loading.value, true)
  assert.deepEqual(keyReads, [1])

  // The edit dialog of server 1 finishes saving now: its handler calls load().
  await ui.load()
  assert.equal(ui.server.value.id, 2)
  assert.deepEqual(keyReads, [1, 2], 'the key must be read once the detail of the new server lands')
  assert.equal(ui.agentKey.value, 'key-2')
  assert.equal(ui.agentKeyStatus.value, 'ready')

  // The superseded first load finishing late changes nothing.
  firstDetail.resolve(makeServer(2, 'JP-1 stale'))
  await tick()
  assert.equal(ui.agentKey.value, 'key-2')
  assert.equal(ui.agentKeyStatus.value, 'ready')
  assert.equal(ui.loading.value, false)

  // Later refreshes never re-read the key.
  await ui.load()
  assert.deepEqual(keyReads, [1, 2])
})

test('server route change clears the old detail, closes confirmations and ignores stale delete callbacks', async t => {
  const pendingServer = deferred()
  const pendingDelete = deferred()
  const ui = serverDetailPage(t, {
    getServer: id => id === 1 ? Promise.resolve(makeServer(1, 'HK-1')) : pendingServer.promise,
    deleteServer: () => pendingDelete.promise,
  })
  ui.mount()
  await tick()
  assert.equal(ui.server.value.id, 1)

  ui.openDeleteServerConfirm()
  assert.equal(ui.showDeleteConfirm.value, true)
  assert.deepEqual(ui.deleteServerTarget.value, { id: 1, name: 'HK-1' })
  const deleting = ui.confirmDeleteServer()
  assert.equal(ui.deleting.value, true)
  assert.deepEqual(ui.calls.deletes, [1])

  ui.route.params.id = '2'
  await tick()
  assert.equal(ui.server.value, null, 'old server detail must be cleared immediately')
  assert.equal(ui.showDeleteConfirm.value, false)
  assert.equal(ui.deleteServerTarget.value, null)
  assert.equal(ui.deleting.value, false)
  assert.equal(ui.loading.value, true)

  pendingDelete.resolve()
  await deleting
  assert.deepEqual(ui.toasts, [])
  assert.deepEqual(ui.routerCalls, [], 'stale delete must not navigate away')

  await ui.confirmDeleteServer()
  assert.deepEqual(ui.calls.deletes, [1], 'closed confirmation cannot delete the next server')

  pendingServer.resolve(makeServer(2, 'JP-1'))
  await tick()
  assert.equal(ui.server.value.id, 2)
})

test('server status and node callbacks from the old route do not mutate the new server', async t => {
  const statusReq = deferred()
  const nodeReq = deferred()
  const ui = serverDetailPage(t, {
    updateServer: () => statusReq.promise,
    updateNode: () => nodeReq.promise,
  })
  ui.mount()
  await tick()

  const toggling = ui.toggleStatus()
  const node = { id: 11, name: 'HK-SS', status: 'active', server_id: 1 }
  ui.server.value.nodes = [node]
  const togglingNode = ui.toggleNodeStatus(node)
  assert.equal(ui.statusUpdating.value, true)
  assert.equal(ui.nodeStatusUpdatingId.value, 11)

  ui.route.params.id = '2'
  await tick()
  assert.equal(ui.server.value.id, 2)
  assert.equal(ui.statusUpdating.value, false)
  assert.equal(ui.nodeStatusUpdatingId.value, null)

  statusReq.reject(new Error('stale status failure'))
  nodeReq.resolve({})
  await Promise.all([toggling, togglingNode])
  assert.equal(ui.error.value, '')
  assert.equal(ui.server.value.id, 2)
  assert.deepEqual(ui.toasts, [])
  assert.deepEqual(ui.calls.updates, [{ id: 1, payload: { status: 'disabled' } }])
})

function detailData(t, overrides = {}) {
  const serverId = ref(1)
  const { useServerDetailData } = loadModule('composables/useServerDetailData', {
    vue: { ref, onUnmounted: fn => t.after(fn) },
    '@/api/servers': {
      getServer: async id => makeServer(id, `server-${id}`),
      getAgentKey: async () => ({ agent_key: 'key-1' }),
      getServerTraffic: async () => ({}),
    },
    '@/api/visits': {
      getServerVisits: overrides.getServerVisits ??
        (async (id, params) => ({ items: [], total: 0, page: params.page, page_size: params.pageSize })),
    },
    '@/api/http': { errorMessage: err => String(err?.message ?? err) },
  })
  const ui = useServerDetailData(serverId, { replace: () => Promise.resolve() })
  return { ...ui, serverId }
}

const visit = id => ({ id, created_at: '2026-01-01T00:00:00Z', username: 'alice', user_id: 1 })
const visitsPage = (page, total, items = []) => ({ items, total, page, page_size: 10 })

test('server activity pagination refetches the last valid page when the list shrinks', async t => {
  const requests = []
  const ui = detailData(t, {
    getServerVisits: (id, params) => {
      const pending = deferred()
      requests.push({ id, ...params, ...pending })
      return pending.promise
    },
  })

  ui.onVisitPageChange(3, 10)
  assert.equal(requests.length, 1)
  assert.equal(requests[0].page, 3)

  requests[0].resolve(visitsPage(3, 15))
  await tick()
  assert.equal(requests.length, 2)
  assert.equal(requests[1].page, 2)
  assert.equal(ui.visitPage.value, 2)

  requests[1].resolve(visitsPage(2, 15, [visit(2)]))
  await tick()
  assert.equal(ui.visitPage.value, 2)
  assert.equal(ui.visitTotal.value, 15)
  assert.deepEqual(ui.visits.value.map(row => row.id), [2])
  assert.equal(ui.visitsLoading.value, false)
  assert.equal(ui.visitsError.value, '')
})

test('server activity stops retrying when the last valid page is still empty', async t => {
  const pages = []
  const ui = detailData(t, {
    getServerVisits: async (id, params) => {
      pages.push(params.page)
      return visitsPage(params.page, 15)
    },
  })

  ui.onVisitPageChange(5, 10)
  await tick()
  await tick()
  assert.deepEqual(pages, [5, 2], 'out-of-range page retries once, then stops at the valid last page')
  assert.equal(ui.visitPage.value, 2)
  assert.equal(ui.visitsLoading.value, false)
})

test('stale server activity responses cannot overwrite or retry over a newer page request', async t => {
  const requests = []
  const ui = detailData(t, {
    getServerVisits: (id, params) => {
      const pending = deferred()
      requests.push({ id, ...params, ...pending })
      return pending.promise
    },
  })

  ui.onVisitPageChange(4, 10)
  ui.onVisitPageChange(1, 10)
  assert.deepEqual(requests.map(row => row.page), [4, 1])

  requests[0].resolve(visitsPage(4, 15))
  await tick()
  assert.equal(requests.length, 2, 'stale out-of-range response must not trigger a retry')
  assert.equal(ui.visits.value.length, 0)
  assert.equal(ui.visitsLoading.value, true)

  requests[1].resolve(visitsPage(1, 15, [visit(1)]))
  await tick()
  assert.equal(ui.visits.value[0].id, 1)
  assert.equal(ui.visitPage.value, 1)
  assert.equal(ui.visitsLoading.value, false)
})

test('stale server activity retry cannot land after a later page change', async t => {
  const requests = []
  const ui = detailData(t, {
    getServerVisits: (id, params) => {
      const pending = deferred()
      requests.push({ id, ...params, ...pending })
      return pending.promise
    },
  })

  ui.onVisitPageChange(5, 10)
  requests[0].resolve(visitsPage(5, 15))
  await tick()
  assert.equal(requests.length, 2)
  assert.equal(requests[1].page, 2)

  ui.onVisitPageChange(1, 10)
  assert.equal(requests.length, 3)
  assert.equal(requests[2].page, 1)

  requests[1].resolve(visitsPage(2, 15, [visit(2)]))
  await tick()
  assert.equal(ui.visits.value.length, 0)
  assert.equal(ui.visitsLoading.value, true)

  requests[2].resolve(visitsPage(1, 15, [visit(1)]))
  await tick()
  assert.equal(ui.visits.value[0].id, 1)
  assert.equal(ui.visitPage.value, 1)
  assert.equal(ui.visitsLoading.value, false)
})

function subscriptionAccess(t, requestImpl) {
  const calls = []
  let mounted
  const ui = component(t, 'user/SubscriptionAccess', { userId: 1 }, {
    onMounted: fn => { mounted = fn },
    onUnmounted: () => {},
    formatDateTime: () => '',
    errorMessage: err => String(err?.message ?? err),
    request: (url, options) => {
      if (requestImpl) return requestImpl(url, options, calls)
      const pending = deferred()
      calls.push({ url, query: options.query, ...pending })
      return pending.promise
    },
  }, ['data', 'loading', 'error', 'load'])
  return { ...ui, calls, mount: () => mounted() }
}

const accessRow = id => ({
  id, at: 1, client: 'curl', subnet: '127.0.0.1', format: 'general',
  method: 'GET', status: 200, nodes: 1,
})
const accessPage = (page, total, items = []) => ({
  items, total, page, page_size: 10, last_at: 0, recent: 0, frequent: false,
})

test('subscription access pagination refetches the last valid page after data shrinks', async t => {
  const ui = subscriptionAccess(t)
  ui.mount()
  assert.equal(ui.calls.length, 1)
  assert.equal(ui.calls[0].query.page, 1)
  ui.calls[0].resolve(accessPage(1, 25, [accessRow(1)]))
  await tick()
  assert.equal(ui.data.value.page, 1)

  const loading = ui.load(3, 10)
  assert.equal(ui.calls[1].query.page, 3)
  ui.calls[1].resolve(accessPage(3, 15))
  await tick()
  assert.equal(ui.calls.length, 3)
  assert.equal(ui.calls[2].query.page, 2)

  ui.calls[2].resolve(accessPage(2, 15, [accessRow(2)]))
  await loading
  assert.equal(ui.data.value.page, 2)
  assert.deepEqual(ui.data.value.items.map(row => row.id), [2])
  assert.equal(ui.data.value.total, 15)
  assert.equal(ui.loading.value, false)
  assert.equal(ui.error.value, '')
})

test('subscription access does not loop when the last valid page is still empty', async t => {
  const ui = subscriptionAccess(t, (url, options, calls) => {
    calls.push({ url, query: options.query })
    return Promise.resolve(accessPage(options.query.page, 15))
  })

  await ui.load(5, 10)
  await tick()
  assert.deepEqual(ui.calls.map(call => call.query.page), [5, 2])
  assert.equal(ui.data.value.page, 2)
  assert.equal(ui.loading.value, false)
})

test('stale subscription access responses are ignored and cannot trigger retries', async t => {
  const ui = subscriptionAccess(t)
  const stale = ui.load(3, 10)
  const fresh = ui.load(1, 10)
  assert.deepEqual(ui.calls.map(call => call.query.page), [3, 1])

  ui.calls[0].resolve(accessPage(3, 15))
  await tick()
  assert.equal(ui.calls.length, 2, 'stale out-of-range response must not request the last page')
  assert.equal(ui.data.value, undefined)
  assert.equal(ui.loading.value, true)

  ui.calls[1].resolve(accessPage(1, 15, [accessRow(1)]))
  await Promise.all([stale, fresh])
  assert.equal(ui.data.value.page, 1)
  assert.deepEqual(ui.data.value.items.map(row => row.id), [1])
  assert.equal(ui.loading.value, false)
  assert.equal(ui.error.value, '')
})

test('subscription access drops responses from the previous user after switching', async t => {
  const ui = subscriptionAccess(t)
  const first = ui.load(1, 10)
  assert.equal(ui.calls[0].url, '/api/users/1/subscription/access')

  ui.props.userId = 2
  await tick()
  assert.equal(ui.calls.length, 2)
  assert.equal(ui.calls[1].url, '/api/users/2/subscription/access')

  ui.calls[0].resolve(accessPage(1, 1, [accessRow(1)]))
  await first
  assert.equal(ui.data.value, undefined)

  ui.calls[1].resolve(accessPage(1, 1, [accessRow(2)]))
  await tick()
  assert.deepEqual(ui.data.value.items.map(row => row.id), [2])
  assert.equal(ui.loading.value, false)
})

test('TablePaginator clamps an out-of-range page to the last valid page for display', t => {
  const ui = component(t, 'TablePaginator', { page: 3, pageSize: 10, total: 15 }, {}, [
    'rangeStart', 'rangeEnd', 'visiblePages',
  ])
  assert.equal(ui.rangeStart.value, 11)
  assert.equal(ui.rangeEnd.value, 15)
  assert.deepEqual(ui.visiblePages.value, [1, 2])

  ui.props.total = 5
  assert.equal(ui.rangeStart.value, 1)
  assert.equal(ui.rangeEnd.value, 5)
  assert.deepEqual(ui.visiblePages.value, [1])
})

test('user delete only trusts the recorded target and unmount invalidates an in-flight delete', async t => {
  const deleteReq = deferred()
  const ui = userDetailPage(t, {
    deleteUser: id => {
      ui.deletes.push(id)
      return deleteReq.promise
    },
  })
  ui.mount()
  await tick()

  await ui.confirmDeleteUser()
  assert.deepEqual(ui.deletes, [], 'no recorded target cannot fall back to the loaded user')

  ui.openDeleteConfirm()
  ui.user.value = makeUser(2, 'bob')
  await ui.confirmDeleteUser()
  assert.deepEqual(ui.deletes, [], 'stale target cannot delete a different loaded user')

  ui.user.value = makeUser(1, 'alice')
  const deleting = ui.confirmDeleteUser()
  assert.deepEqual(ui.deletes, [1])
  ui.unmount()
  deleteReq.resolve()
  await deleting
  assert.deepEqual(ui.toasts, [])
  assert.deepEqual(ui.routerCalls, [])
})

test('server delete only trusts the recorded target and unmount invalidates an in-flight delete', async t => {
  const deleteReq = deferred()
  const ui = serverDetailPage(t, {
    deleteServer: () => deleteReq.promise,
  })
  ui.mount()
  await tick()

  await ui.confirmDeleteServer()
  assert.deepEqual(ui.calls.deletes, [], 'no recorded target cannot fall back to the loaded server')

  ui.openDeleteServerConfirm()
  ui.server.value = makeServer(2, 'JP-1')
  await ui.confirmDeleteServer()
  assert.deepEqual(ui.calls.deletes, [], 'stale target cannot delete a different loaded server')

  ui.server.value = makeServer(1, 'HK-1')
  const deleting = ui.confirmDeleteServer()
  assert.deepEqual(ui.calls.deletes, [1])
  ui.unmount()
  deleteReq.resolve()
  await deleting
  assert.deepEqual(ui.toasts, [])
  assert.deepEqual(ui.routerCalls, [])
})

test('node delete requires the recorded node server_id to match the current server', async t => {
  const deletes = []
  const ui = serverDetailPage(t, {
    deleteNode: id => {
      deletes.push(id)
      return Promise.resolve()
    },
  })
  ui.mount()
  await tick()
  const node = { id: 11, name: 'HK-SS', status: 'active', server_id: 1 }
  const firstServer = ui.server.value

  ui.openDeleteNode({ ...node, id: 12, server_id: 2 })
  assert.equal(ui.deleteNodeTarget.value, null)
  ui.openDeleteNode({ ...node, id: 13, server_id: undefined })
  assert.equal(ui.deleteNodeTarget.value, null)

  ui.openDeleteNode(node)
  assert.equal(ui.deleteNodeTarget.value.id, 11)
  ui.server.value = makeServer(2, 'JP-1')
  await ui.confirmDeleteNode()
  assert.deepEqual(deletes, [], 'new server object rejects the old node confirmation')

  ui.server.value = firstServer
  await ui.confirmDeleteNode()
  assert.deepEqual(deletes, [11])
})

test('delete confirmation state derives from recorded targets without fallbacks', () => {
  const userSource = readFileSync(new URL('../src/pages/UserDetailPage.vue', import.meta.url), 'utf8')
  assert.match(userSource, /const showDeleteConfirm = computed\(\(\) => deleteTarget\.value !== null\)/)
  assert.doesNotMatch(userSource, /deleteTarget\?\.username \?\? user/)
  assert.doesNotMatch(userSource, /deleteTarget\?\.id \?\? user/)
  assert.doesNotMatch(userSource, /deleteTarget\.value \?\?/)

  const serverSource = readFileSync(new URL('../src/pages/ServerDetailPage.vue', import.meta.url), 'utf8')
  assert.match(serverSource, /const showDeleteConfirm = computed\(\(\) => deleteServerTarget\.value !== null\)/)
  assert.doesNotMatch(serverSource, /deleteServerTarget\?\.name \?\? server/)
  assert.doesNotMatch(serverSource, /deleteServerTarget\.value \?\?/)
  assert.doesNotMatch(serverSource, /deleteNodeServerId/)
  assert.doesNotMatch(serverSource, /typeof target\.server_id === 'number'/)
})

test('useSnapshot background refresh stays quiet until it succeeds or fails', async () => {
  const { useSnapshot } = loadModule('composables/useSnapshot', {
    vue: { computed, onUnmounted: () => {}, ref, shallowRef },
    '@/api/http': { errorMessage: err => err.message },
  })
  let respond = async () => ({ value: 1 })
  let settle
  const snapshot = useSnapshot(() => respond())
  assert.equal(await snapshot.load(), true)
  assert.equal(snapshot.status.value, 'ready')

  // Polling must not flash "refreshing" on every tick once a snapshot is on screen.
  respond = () => new Promise(resolve => { settle = resolve })
  const quiet = snapshot.load({ background: true })
  assert.equal(snapshot.loading.value, false)
  assert.equal(snapshot.status.value, 'ready')
  settle({ value: 2 })
  assert.equal(await quiet, true)
  assert.equal(snapshot.data.value.value, 2)

  respond = async () => { throw new Error('boom') }
  assert.equal(await snapshot.load({ background: true }), false)
  assert.equal(snapshot.status.value, 'stale')

  // A retried failure keeps the banner up between attempts instead of blinking it away.
  respond = () => new Promise((_, reject) => { settle = reject })
  const retry = snapshot.load({ background: true })
  assert.equal(snapshot.error.value, 'boom')
  assert.equal(snapshot.status.value, 'stale')
  settle(new Error('boom'))
  assert.equal(await retry, false)

  respond = async () => ({ value: 3 })
  assert.equal(await snapshot.load({ background: true }), true)
  assert.equal(snapshot.status.value, 'ready')

  // A foreground refresh still announces itself so the UI can show 刷新中.
  respond = () => new Promise(resolve => { settle = resolve })
  const foreground = snapshot.load()
  assert.equal(snapshot.status.value, 'refreshing')
  settle({ value: 4 })
  assert.equal(await foreground, true)

  // Nothing to show yet: a first load reports loading even when asked to run in the background.
  const first = useSnapshot(() => new Promise(resolve => { settle = resolve }))
  const initial = first.load({ background: true })
  assert.equal(first.loading.value, true)
  settle({ value: 1 })
  assert.equal(await initial, true)
})

// Foreground wins: a poll tick that lands while a foreground load is in
// flight used to take the request id, so the foreground result was dropped
// and, when the poll then failed, a page that had just loaded showed
// `unavailable`. The poll is skipped instead; the other way round the
// foreground load supersedes the poll as before.
test('useSnapshot never lets a background poll supersede a foreground load', async () => {
  const { useSnapshot } = loadModule('composables/useSnapshot', {
    vue: { computed, onUnmounted: () => {}, ref, shallowRef },
    '@/api/http': { errorMessage: err => err.message },
  })
  let respond
  let polls = 0
  const snapshot = useSnapshot(() => respond())

  const firstLoad = deferred()
  respond = () => firstLoad.promise
  const foreground = snapshot.load()
  respond = async () => { polls += 1; throw new Error('poll failed') }
  assert.equal(await snapshot.load({ background: true }), false)
  assert.equal(polls, 0, 'a poll overlapping a foreground load must not even be sent')
  assert.equal(snapshot.status.value, 'loading')

  firstLoad.resolve({ value: 1 })
  assert.equal(await foreground, true)
  assert.equal(snapshot.data.value.value, 1)
  assert.equal(snapshot.error.value, '')
  assert.equal(snapshot.status.value, 'ready')

  // Same with a snapshot already on screen (manual refresh during polling).
  const manualLoad = deferred()
  respond = () => manualLoad.promise
  const refreshing = snapshot.load()
  assert.equal(snapshot.status.value, 'refreshing')
  assert.equal(await snapshot.load({ background: true }), false)
  assert.equal(polls, 0)
  manualLoad.resolve({ value: 2 })
  assert.equal(await refreshing, true)
  assert.equal(snapshot.status.value, 'ready')

  // A poll already in flight is superseded by a foreground load; its late
  // failure changes nothing.
  const poll = deferred()
  respond = () => poll.promise
  const inFlightPoll = snapshot.load({ background: true })
  const nextLoad = deferred()
  respond = () => nextLoad.promise
  const next = snapshot.load()
  poll.reject(new Error('poll failed'))
  assert.equal(await inFlightPoll, false)
  assert.equal(snapshot.error.value, '')
  assert.equal(snapshot.status.value, 'refreshing')
  nextLoad.resolve({ value: 3 })
  assert.equal(await next, true)
  assert.equal(snapshot.status.value, 'ready')

  // Once no foreground load is running, polling resumes as usual.
  respond = async () => { polls += 1; return { value: 4 } }
  assert.equal(await snapshot.load({ background: true }), true)
  assert.equal(polls, 1)
  assert.equal(snapshot.data.value.value, 4)
})

test('usePolling can leave the first load to the caller and still follows visibility', async t => {
  const originalWindow = globalThis.window
  const originalDocument = globalThis.document
  t.after(() => {
    if (originalWindow === undefined) delete globalThis.window
    else globalThis.window = originalWindow
    if (originalDocument === undefined) delete globalThis.document
    else globalThis.document = originalDocument
  })
  const intervals = []
  const listeners = {}
  const fakeDocument = {
    hidden: false,
    addEventListener: (type, fn) => { (listeners[type] ??= []).push(fn) },
    removeEventListener: () => {},
  }
  globalThis.window = {
    setInterval: (fn, ms) => { intervals.push({ fn, ms }); return intervals.length },
    clearInterval: () => {},
  }
  globalThis.document = fakeDocument
  const mounted = []
  const { usePolling } = loadModule('composables/usePolling', {
    vue: { onMounted: fn => mounted.push(fn), onUnmounted: () => {} },
  })
  let eager = 0
  let deferred = 0
  usePolling(async () => { eager += 1 }, 1000)
  usePolling(async () => { deferred += 1 }, 2000, { immediate: false })
  mounted.forEach(fn => fn())
  assert.equal(eager, 1)
  assert.equal(deferred, 0)
  assert.deepEqual(intervals.map(interval => interval.ms), [1000, 2000])
  await intervals[1].fn()
  assert.equal(deferred, 1)
  fakeDocument.hidden = true
  for (const tick of listeners.visibilitychange) await tick()
  assert.equal(eager, 1)
  assert.equal(deferred, 1)
  fakeDocument.hidden = false
  for (const tick of listeners.visibilitychange) await tick()
  assert.equal(eager, 2)
  assert.equal(deferred, 2)
})

test('DashboardPage loads the lower panels once on mount and then refreshes them in the background', async t => {
  const calls = []
  const polls = []
  const mounted = []
  const track = name => (...args) => {
    calls.push([name, ...args])
    return Promise.resolve(true)
  }
  const trend = {
    args: [],
    refresh(...args) {
      trend.args.push(args)
      return Promise.resolve(true)
    },
  }
  const ui = component(t, '../pages/DashboardPage', {}, {
    onMounted: fn => mounted.push(fn),
    onUnmounted: () => {},
    useRouter: () => ({}),
    useAuthStore: () => ({ username: 'admin' }),
    useOverviewStore: () => ({ stats: ref(null), error: '', stale: false, unavailable: false, loading: false, refresh: async () => ({}) }),
    useToastStore: () => ({ show() {} }),
    useDashboardMetrics: () => ({ metrics: ref([]) }),
    useServerFleet: () => ({ loadServers: track('servers'), loadUsersSnapshot: track('users') }),
    useUserTraffic: () => ({ loadTraffic: track('traffic') }),
    usePolling: (load, ms, options) => polls.push({ load, ms, options }),
    formatBytes: value => String(value),
  }, ['trendCardRef'])
  assert.equal(calls.length, 0)
  mounted.forEach(fn => fn())
  assert.deepEqual(calls, [['traffic'], ['servers'], ['users']])
  // Fleet load moves fastest; Agents report traffic in 60s batches; the user scan and chart are slow.
  assert.deepEqual(polls.map(poll => [poll.ms, poll.options]), [
    [10_000, { immediate: false }],
    [30_000, { immediate: false }],
    [60_000, { immediate: false }],
    [60_000, { immediate: false }],
  ])
  ui.trendCardRef.value = trend
  for (const poll of polls) await poll.load()
  assert.deepEqual(calls.slice(3), [
    ['servers', { background: true }],
    ['traffic', { background: true }],
    ['users', { background: true }],
  ])
  assert.deepEqual(trend.args, [[{ background: true }]])
})

test('NodeDetailPage refreshes on demand and polls in the background without touching an open dialog', async t => {
  const loads = []
  const polls = []
  const data = ref(null)
  const loading = ref(false)
  const error = ref('')
  const trend = {
    args: [],
    refresh(...args) {
      trend.args.push(args)
      return Promise.resolve(true)
    },
  }
  const ui = component(t, '../pages/NodeDetailPage', {}, {
    useRoute: () => ({ params: { id: '17' } }),
    getNode: async id => ({ id, name: 'hk1', status: 'active' }),
    getNodeUsers: async () => ({ user_ids: [], group_user_ids: [], users: [] }),
    useSnapshot: fetchSnapshot => ({
      data, loading, error,
      load: (...args) => { loads.push(args); return fetchSnapshot() },
    }),
    usePolling: (load, ms, options) => polls.push({ load, ms, options }),
  }, ['dialog', 'refresh', 'dismissError', 'errorVisible', 'trendCardRef'])
  // The route watcher owns the first load; polling must not repeat it on mount.
  assert.deepEqual(loads, [[]])
  assert.deepEqual(polls.map(poll => [poll.ms, poll.options]), [[10_000, { immediate: false }]])
  const poll = polls[0].load

  ui.dialog.value = 'edit'
  await poll()
  assert.deepEqual(loads, [[]])
  ui.dialog.value = null
  await poll()
  assert.deepEqual(loads.at(-1), [{ background: true }])

  // The header button refreshes the body and the trend chart in the foreground.
  ui.trendCardRef.value = trend
  ui.errorVisible.value = false
  await ui.refresh()
  assert.deepEqual(loads.at(-1), [])
  assert.deepEqual(trend.args, [[]])
  assert.equal(ui.errorVisible.value, true)

  // A dismissed banner stays dismissed while the same error repeats; a new one shows.
  error.value = '节点不存在'
  await tick()
  ui.dismissError()
  error.value = ''
  await tick()
  error.value = '节点不存在'
  await tick()
  assert.equal(ui.errorVisible.value, false)
  error.value = '网络连接失败'
  await tick()
  assert.equal(ui.errorVisible.value, true)
})
