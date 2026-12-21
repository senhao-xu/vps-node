<script setup lang="ts">
import { computed } from 'vue'
import { hy2BackendLabel, hy2BackendMatches } from '@/utils/hy2'
import type { Hy2Backend, Hy2HopMode, Hy2Status } from '@/api/types'
import SegmentedControl from '@/components/ui/SegmentedControl.vue'
import StatusBadge from '@/components/StatusBadge.vue'
import ToggleSwitch from '@/components/ui/ToggleSwitch.vue'

const props = defineProps<{
  isEdit: boolean
  nodeId?: number
  /** 节点监听端口，用于比对 Agent 实际上报的转发目标。 */
  port: number | null
  serverHy2Backend?: Hy2Backend
  hy2Status?: Hy2Status
}>()

const serverName = defineModel<string>('serverName', { required: true })
const certificate = defineModel<string>('certificate', { required: true })
const privateKey = defineModel<string>('privateKey', { required: true })
const up = defineModel<number | null>('up', { required: true })
const down = defineModel<number | null>('down', { required: true })
const obfsOpen = defineModel<boolean>('obfsOpen', { required: true })
const obfsPassword = defineModel<string>('obfsPassword', { required: true })
const hopOpen = defineModel<boolean>('hopOpen', { required: true })
const hopMode = defineModel<Hy2HopMode>('hopMode', { required: true })
const hopInterval = defineModel<string>('hopInterval', { required: true })
const allowInsecure = defineModel<boolean>('allowInsecure', { required: true })

const modeItems: Array<{ value: Hy2HopMode; label: string }> = [
  { value: 'auto', label: '自动分配' },
  { value: 'custom', label: '自定义' },
  { value: 'manual', label: '手动' },
]

// 服务器后端为 manual 时 Agent 不下发转发规则，节点只能手动配置转发。
const manualForced = computed(() => props.serverHy2Backend === 'manual')

const mode = computed<Hy2HopMode>({
  get: () => (manualForced.value ? 'manual' : hopMode.value),
  set: (value) => {
    if (manualForced.value) return
    const previous = hopMode.value
    hopMode.value = value
    // 自定义改回自动时清掉范围，由 Panel 重新分配。
    if (value === 'auto' && previous !== 'auto') hopInterval.value = ''
  },
})

/**
 * 关闭后重新开启默认回到自动分配，清掉旧范围让 Panel 重新申请。
 * 只响应 ToggleSwitch 的用户操作；详情异步回填走 v-model，不会触发重置。
 */
function onHopOpenUpdate(open: boolean) {
  if (open && !hopOpen.value) {
    hopMode.value = 'auto'
    hopInterval.value = ''
  }
  hopOpen.value = open
}

const manualActive = computed(() => mode.value === 'manual')
const reportedRule = computed(() => props.hy2Status?.rules?.find((rule) => rule.node_id === props.nodeId))
const backendLabel = computed(() => hy2BackendLabel(props.hy2Status?.backend ?? props.serverHy2Backend))
const backendChanged = computed(() => (
  reportedRule.value && !manualActive.value && !hy2BackendMatches(props.serverHy2Backend, props.hy2Status)
))
const rangeMatches = computed(() => {
  const match = /^(\d+)-(\d+)$/.exec(hopInterval.value.trim())
  const rule = reportedRule.value
  return match && rule && rule.start === Number(match[1]) && rule.end === Number(match[2])
})
const portChanged = computed(() => rangeMatches.value && reportedRule.value?.port !== props.port)
const appliedRule = computed(() => (
  !backendChanged.value && rangeMatches.value && !portChanged.value && (props.hy2Status?.ipv4 || props.hy2Status?.ipv6)
))
</script>

<template>
  <div class="settings-box">
    <div class="section-label">
      Hysteria2 · TLS
    </div>
    <div class="form-row">
      <div class="field">
        <label for="hy2-server-name">TLS Server Name</label>
        <input
          id="hy2-server-name"
          v-model="serverName"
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
        v-model="certificate"
        rows="5"
        :placeholder="isEdit ? '留空保持不变' : '-----BEGIN CERTIFICATE-----'"
      />
    </div>
    <div class="field">
      <label for="hy2-private-key">PEM 私钥{{ isEdit ? '（留空保持不变）' : '' }}</label>
      <textarea
        id="hy2-private-key"
        v-model="privateKey"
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
          v-model.number="up"
          type="number"
          min="0"
          placeholder="选填，留空表示不限制"
        >
      </div>
      <div class="field">
        <label for="hy2-down">下行带宽（Mbps）</label>
        <input
          id="hy2-down"
          v-model.number="down"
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
        v-model="obfsOpen"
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
          v-model="obfsPassword"
          type="text"
          placeholder="选填，最长 64 字符"
        >
      </div>
    </div>
    <div class="toggle-row">
      <div class="toggle-row-text">
        <span class="toggle-row-label">端口跳跃</span>
        <span class="toggle-row-desc">Agent 自动配置 UDP 端口转发，客户端在端口范围内跳跃</span>
      </div>
      <ToggleSwitch
        label="启用端口跳跃"
        :model-value="hopOpen"
        @update:model-value="onHopOpenUpdate"
      />
    </div>
    <template v-if="hopOpen">
      <div class="field">
        <label>配置方式</label>
        <SegmentedControl
          :model-value="mode"
          :items="modeItems"
          :disabled="manualForced"
          aria-label="端口跳跃配置方式"
          block
          @update:model-value="mode = $event"
        />
        <p
          v-if="manualForced"
          class="field-hint"
        >
          该服务器端口转发管理方式为「手动管理」，节点只能使用手动转发。
        </p>
      </div>
      <div
        v-if="mode !== 'auto'"
        class="field"
      >
        <label for="hy2-hop-interval">跳跃端口范围</label>
        <input
          id="hy2-hop-interval"
          v-model="hopInterval"
          type="text"
          :placeholder="mode === 'manual' ? '必填，例如 30000-40000' : '例如 30000-40000'"
        >
      </div>
      <div
        v-else-if="mode === 'auto' && hopInterval"
        class="field"
      >
        <label for="hy2-hop-interval">已分配范围</label>
        <input
          id="hy2-hop-interval"
          :value="hopInterval"
          type="text"
          disabled
        >
      </div>
      <p
        v-if="mode === 'auto'"
        class="field-hint"
      >
        {{ hopInterval ? '该范围由 Panel 自动分配，保存时保持不变。' : '保存时自动分配 1000 个连续端口。' }}
      </p>
      <p
        v-if="mode !== 'manual'"
        class="field-hint"
      >
        请在云安全组放行跳跃范围的 UDP 流量。转发生效前订阅使用单端口。
      </p>
      <p
        v-else
        class="field-hint hop-warning"
      >
        手动模式需要填写跳跃范围并自行配置 NAT 端口转发，Agent 不会下发转发规则。
      </p>
    </template>
    <div
      v-if="isEdit && hopOpen"
      class="hop-status"
    >
      <div class="hop-status-head">
        <span class="toggle-row-label">转发状态</span>
        <StatusBadge
          v-if="manualActive"
          variant="tag"
          label="手动管理"
        />
        <StatusBadge
          v-else-if="hy2Status?.error"
          variant="tag"
          tone="danger"
          label="服务器转发异常"
        />
        <StatusBadge
          v-else-if="appliedRule"
          variant="tag"
          tone="success"
          label="转发已生效"
        />
        <StatusBadge
          v-else
          variant="tag"
          tone="warning"
          label="待确认"
        />
      </div>
      <p
        v-if="hy2Status?.error && !manualActive"
        class="hop-status-error"
      >
        <span class="hop-status-error-label">服务器上报的最近错误</span>
        {{ hy2Status.error }}
      </p>
      <p
        v-if="backendChanged"
        class="field-hint hop-warning"
      >
        服务器转发后端已切换，Agent 仍上报「{{ backendLabel }}」的状态，等待 Agent 应用最新配置。
      </p>
      <dl class="hop-status-kv">
        <dt>实际后端</dt>
        <dd>{{ backendLabel }}</dd>
        <template v-if="!manualActive && !backendChanged">
          <template v-if="reportedRule">
            <dt>Agent 规则</dt>
            <dd class="mono">
              {{ reportedRule.start }}-{{ reportedRule.end }} → {{ reportedRule.port }}
            </dd>
          </template>
          <dt>IPv4</dt>
          <dd>{{ hy2Status?.ipv4 ? '已生效' : '未生效' }}</dd>
          <dt>IPv6</dt>
          <dd>{{ hy2Status?.ipv6 ? '已生效' : '未生效' }}</dd>
        </template>
      </dl>
      <p
        v-if="hy2Status && !hy2Status.ipv6 && !manualActive && !backendChanged"
        class="field-hint"
      >
        未检测到可用的 IPv6 转发，IPv6 客户端无法使用端口跳跃。
      </p>
      <p
        v-if="!manualActive && !backendChanged && portChanged"
        class="field-hint hop-warning"
      >
        监听端口已修改，Agent 仍按旧端口 {{ reportedRule?.port }} 转发，等待 Agent 应用最新配置。
      </p>
      <p
        v-else-if="!manualActive && !backendChanged && !rangeMatches && reportedRule"
        class="field-hint hop-warning"
      >
        跳跃范围已修改，Agent 仍按 {{ reportedRule.start }}-{{ reportedRule.end }} 转发，等待 Agent 应用最新配置。
      </p>
      <p
        v-if="!hy2Status && !manualActive"
        class="field-hint hop-warning"
      >
        等待 Agent 上报转发状态。若持续等待，请检查 Agent 版本和安装权限。
      </p>
    </div>
    <div class="toggle-row">
      <div class="toggle-row-text">
        <span class="toggle-row-label">允许不安全（allow_insecure）</span>
        <span class="toggle-row-desc">仅测试环境使用，生产环境请保持关闭</span>
      </div>
      <ToggleSwitch
        v-model="allowInsecure"
        label="允许不安全"
      />
    </div>
  </div>
</template>

<style scoped>
.section-label {
  font-size: 11.5px;
  font-weight: 600;
  color: var(--color-text-secondary);
  text-transform: uppercase;
  letter-spacing: 0.04em;
}

.field-hint {
  margin: 0;
  color: var(--color-text-secondary);
  font-size: 11.5px;
  line-height: 1.5;
}

/* 必须位于 .field-hint 之后：两条规则同时命中提示段落时由后者覆盖颜色。 */
.hop-warning {
  padding: var(--spacing-sm);
  border: 1px solid var(--color-warning-border);
  border-radius: var(--radius-md);
  background: var(--color-warning-soft);
  color: var(--color-warning);
}

.port-field {
  flex: 0 1 110px !important;
}

.hop-status {
  margin-top: 12px;
  padding: 10px 12px;
  border: 1px solid var(--color-border);
  border-radius: var(--radius-md);
  background: var(--color-surface-muted);
}

.hop-status-head {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
  margin-bottom: 8px;
}

.hop-status-error {
  display: flex;
  flex-direction: column;
  gap: 2px;
  margin: 0 0 8px;
  color: var(--color-danger);
  font-size: 12px;
  line-height: 1.5;
  overflow-wrap: anywhere;
}

.hop-status-error-label {
  color: var(--color-text-secondary);
  font-size: 11.5px;
}

.hop-status-kv {
  display: grid;
  grid-template-columns: 88px minmax(0, 1fr);
  gap: 6px 14px;
  margin: 0;
  font-size: 12.5px;
}

.hop-status-kv dt {
  color: var(--color-text-secondary);
  font-size: 12px;
}

.hop-status-kv dd {
  margin: 0;
  color: var(--color-text);
  font-weight: 520;
}

@media (max-width: 560px) {
  .form-row {
    align-items: stretch;
    flex-direction: column;
  }

  .port-field {
    flex-basis: auto !important;
    max-width: none;
  }
}
</style>
