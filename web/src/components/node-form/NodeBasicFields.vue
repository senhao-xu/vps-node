<script setup lang="ts">
import { computed } from 'vue'
import { ChevronDown, SlidersHorizontal } from 'lucide-vue-next'
import type { Protocol, Server } from '@/api/types'
import AppSelect from '@/components/ui/AppSelect.vue'
import ToggleSwitch from '@/components/ui/ToggleSwitch.vue'
import { protocolLabel } from '@/utils/labels'

const props = defineProps<{
  isEdit: boolean
  serverId?: number
  servers: Server[]
  loadingServers: boolean
  detailLoaded: boolean
  protocol: Protocol
  /** 编辑时节点原有协议；用于“切换协议”提示，未传（新建）视为 undefined。 */
  nodeProtocol?: Protocol
}>()

const emit = defineEmits<{
  // 协议切换交回父组件处理：父级会重置各协议字段并回填原设置。
  (e: 'protocolChange', next: Protocol): void
}>()

const name = defineModel<string>('name', { required: true })
const address = defineModel<string>('address', { required: true })
const port = defineModel<number | null>('port', { required: true })
const rate = defineModel<number | null>('rate', { required: true })
const serverChoice = defineModel<number | null>('serverChoice', { required: true })
const status = defineModel<'active' | 'disabled'>('status', { required: true })
const advancedOpen = defineModel<boolean>('advancedOpen', { required: true })
const ipv6Enabled = defineModel<boolean>('ipv6Enabled', { required: true })
const ipv6Address = defineModel<string>('ipv6Address', { required: true })
const tags = defineModel<string>('tags', { required: true })

const protocolOptions: Array<{ value: Protocol; label: string; dot: string }> = [
  { value: 'shadowsocks', label: protocolLabel('shadowsocks'), dot: 'success' },
  { value: 'vless', label: protocolLabel('vless'), dot: 'primary' },
  { value: 'trojan', label: protocolLabel('trojan'), dot: 'danger' },
  { value: 'vmess', label: protocolLabel('vmess'), dot: 'primary' },
  { value: 'naive', label: protocolLabel('naive'), dot: 'success' },
  { value: 'hysteria2', label: protocolLabel('hysteria2'), dot: 'warning' },
  { value: 'anytls', label: protocolLabel('anytls'), dot: 'danger' },
  { value: 'socks', label: protocolLabel('socks'), dot: 'purple' },
  { value: 'http', label: protocolLabel('http'), dot: 'info' },
  { value: 'snell', label: protocolLabel('snell'), dot: 'purple' },
]

const serverSelectValue = computed<number>({
  get: () => serverChoice.value ?? 0,
  set: (value) => {
    serverChoice.value = value === 0 ? null : value
  },
})

const serverOptions = computed<Array<{ value: number; label: string }>>(() => [
  {
    value: 0,
    label: props.loadingServers ? '加载服务器列表…' : '请选择服务器',
  },
  ...props.servers.map((server) => ({ value: server.id, label: server.name })),
])
</script>

<template>
  <div
    v-if="!isEdit && serverId === undefined"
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
        @update:model-value="emit('protocolChange', $event)"
      />
      <p
        v-if="isEdit && protocol !== nodeProtocol"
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
    <slot />
  </div>
</template>

<style scoped>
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

.field-hint {
  margin: 0;
  color: var(--color-text-secondary);
  font-size: 11.5px;
  line-height: 1.5;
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

@media (max-width: 560px) {
  .form-row {
    align-items: stretch;
    flex-direction: column;
  }

  .port-field,
  .status-field,
  .rate-field {
    flex-basis: auto !important;
    max-width: none;
  }

  .advanced-summary {
    display: none;
  }
}
</style>
