<script setup lang="ts">
import ToggleSwitch from '@/components/ui/ToggleSwitch.vue'

defineProps<{
  isEdit: boolean
}>()

const serverName = defineModel<string>('serverName', { required: true })
const certificate = defineModel<string>('certificate', { required: true })
const privateKey = defineModel<string>('privateKey', { required: true })
const allowInsecure = defineModel<boolean>('allowInsecure', { required: true })
</script>

<template>
  <div class="settings-box">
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
        v-model="serverName"
        type="text"
        placeholder="留空则为明文 HTTP"
      >
    </div>
    <div class="field">
      <label for="http-certificate">PEM 证书链{{ isEdit ? '（留空保持不变）' : '' }}</label>
      <textarea
        id="http-certificate"
        v-model="certificate"
        rows="5"
        :placeholder="isEdit ? '留空保持不变' : '-----BEGIN CERTIFICATE-----'"
      />
    </div>
    <div class="field">
      <label for="http-private-key">PEM 私钥{{ isEdit ? '（留空保持不变）' : '' }}</label>
      <textarea
        id="http-private-key"
        v-model="privateKey"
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
        v-model="allowInsecure"
        label="允许不安全"
      />
    </div>
    <p class="field-hint">
      证书和私钥会加密保存并由 Panel 以内联 TLS 配置下发 Agent；启用 TLS 后经 UI 无法退回明文，编辑时两个字段必须一起替换。
    </p>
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

.protocol-note {
  margin: 0;
  color: var(--color-text-secondary);
  font-size: 12px;
}

.field-hint {
  margin: 0;
  color: var(--color-text-secondary);
  font-size: 11.5px;
  line-height: 1.5;
}
</style>
