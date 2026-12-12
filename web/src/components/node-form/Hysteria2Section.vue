<script setup lang="ts">
import ToggleSwitch from '@/components/ui/ToggleSwitch.vue'

defineProps<{
  isEdit: boolean
}>()

const serverName = defineModel<string>('serverName', { required: true })
const certificate = defineModel<string>('certificate', { required: true })
const privateKey = defineModel<string>('privateKey', { required: true })
const up = defineModel<number | null>('up', { required: true })
const down = defineModel<number | null>('down', { required: true })
const obfsOpen = defineModel<boolean>('obfsOpen', { required: true })
const obfsPassword = defineModel<string>('obfsPassword', { required: true })
const hopInterval = defineModel<string>('hopInterval', { required: true })
const allowInsecure = defineModel<boolean>('allowInsecure', { required: true })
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
    <div class="field">
      <label for="hy2-hop-interval">端口跳跃 hop_interval</label>
      <input
        id="hy2-hop-interval"
        v-model="hopInterval"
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
