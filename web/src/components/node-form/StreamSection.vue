<script setup lang="ts">
import { computed } from 'vue'
import type { Protocol } from '@/api/types'
import AppSelect from '@/components/ui/AppSelect.vue'
import ToggleSwitch from '@/components/ui/ToggleSwitch.vue'

const props = defineProps<{
  protocol: Protocol
  isEdit: boolean
  usesTls: boolean
}>()

const network = defineModel<string>('network', { required: true })
const path = defineModel<string>('path', { required: true })
const host = defineModel<string>('host', { required: true })
const serviceName = defineModel<string>('serviceName', { required: true })
const vlessMode = defineModel<number>('vlessMode', { required: true })
const vision = defineModel<boolean>('vision', { required: true })
const vmessTls = defineModel<boolean>('vmessTls', { required: true })
const serverName = defineModel<string>('serverName', { required: true })
const certificate = defineModel<string>('certificate', { required: true })
const privateKey = defineModel<string>('privateKey', { required: true })
const allowInsecure = defineModel<boolean>('allowInsecure', { required: true })

const modes = [
  { value: 2, label: 'Reality' },
  { value: 1, label: 'TLS' },
  { value: 0, label: '无 TLS' },
]
const transports = computed(() => {
  if (props.protocol === 'naive') {
    return [{ value: 'tcp', label: 'HTTPS · TCP' }, { value: 'udp', label: 'QUIC · UDP' }]
  }
  const options = [
    { value: 'tcp', label: 'TCP' },
    { value: 'ws', label: 'WebSocket' },
    { value: 'grpc', label: 'gRPC' },
  ]
  if (props.protocol === 'vless') options.push({ value: 'httpupgrade', label: 'HTTPUpgrade' })
  return options
})
</script>

<template>
  <div class="settings-box">
    <div class="stream-row">
      <div class="field">
        <label for="stream-network">传输方式</label>
        <AppSelect
          id="stream-network"
          v-model="network"
          :options="transports"
          label="传输方式"
        />
      </div>
      <div
        v-if="protocol === 'vless'"
        class="field"
      >
        <label for="vless-security">安全层</label>
        <AppSelect
          id="vless-security"
          v-model="vlessMode"
          :options="modes"
          label="安全层"
        />
      </div>
    </div>
    <div
      v-if="network === 'ws' || network === 'httpupgrade'"
      class="stream-row"
    >
      <div class="field">
        <label for="stream-path">路径</label>
        <input
          id="stream-path"
          v-model="path"
          type="text"
          placeholder="/"
        >
      </div>
      <div class="field">
        <label for="stream-host">Host（可选）</label>
        <input
          id="stream-host"
          v-model="host"
          type="text"
          placeholder="example.com"
          maxlength="253"
        >
      </div>
    </div>
    <div
      v-if="network === 'grpc'"
      class="field"
    >
      <label for="stream-service">gRPC 服务名</label>
      <input
        id="stream-service"
        v-model="serviceName"
        type="text"
        placeholder="例如 grpc"
        maxlength="128"
      >
    </div>
    <div
      v-if="protocol === 'vmess'"
      class="toggle-row"
    >
      <span class="toggle-row-label">启用 TLS</span>
      <ToggleSwitch
        v-model="vmessTls"
        label="启用 TLS"
      />
    </div>
    <div
      v-if="protocol === 'vless' && network === 'tcp' && vlessMode === 1"
      class="toggle-row"
    >
      <span class="toggle-row-label">XTLS Vision</span>
      <ToggleSwitch
        v-model="vision"
        label="XTLS Vision"
      />
    </div>
    <p
      v-if="protocol === 'vless' && network === 'tcp' && vlessMode === 2"
      class="text-secondary"
    >
      TCP + Reality 使用 XTLS Vision。
    </p>
    <p
      v-if="protocol === 'naive'"
      class="text-secondary"
    >
      请使用客户端信任的证书。NaiveProxy 通过通用订阅和分享链接分发。
    </p>
    <template v-if="usesTls">
      <div class="field">
        <label for="stream-sni">TLS Server Name</label>
        <input
          id="stream-sni"
          v-model="serverName"
          type="text"
          placeholder="与证书匹配的域名"
        >
      </div>
      <div class="field">
        <label for="stream-cert">PEM 证书链{{ isEdit ? '（留空保持不变）' : '' }}</label>
        <textarea
          id="stream-cert"
          v-model="certificate"
          rows="4"
          placeholder="-----BEGIN CERTIFICATE-----"
        />
      </div>
      <div class="field">
        <label for="stream-key">PEM 私钥{{ isEdit ? '（留空保持不变）' : '' }}</label>
        <textarea
          id="stream-key"
          v-model="privateKey"
          rows="4"
          placeholder="-----BEGIN PRIVATE KEY-----"
        />
      </div>
      <div
        v-if="protocol !== 'naive'"
        class="toggle-row"
      >
        <span class="toggle-row-label">客户端跳过证书验证</span>
        <ToggleSwitch
          v-model="allowInsecure"
          label="客户端跳过证书验证"
        />
      </div>
    </template>
  </div>
</template>

<style scoped>
.stream-row {
  display: grid;
  grid-template-columns: repeat(auto-fit, minmax(min(200px, 100%), 1fr));
  gap: 12px;
}

p {
  margin: 0;
  font-size: 12px;
}
</style>
