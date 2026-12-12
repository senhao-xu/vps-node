<script setup lang="ts">
import ToggleSwitch from '@/components/ui/ToggleSwitch.vue'

defineProps<{
  isEdit: boolean
}>()

const serverName = defineModel<string>('serverName', { required: true })
const certificate = defineModel<string>('certificate', { required: true })
const privateKey = defineModel<string>('privateKey', { required: true })
const paddingScheme = defineModel<string>('paddingScheme', { required: true })
const allowInsecure = defineModel<boolean>('allowInsecure', { required: true })
</script>

<template>
  <div class="settings-box">
    <div class="section-label">
      AnyTLS · TLS
    </div>
    <div class="field">
      <label for="anytls-server-name">TLS Server Name</label>
      <input
        id="anytls-server-name"
        v-model="serverName"
        type="text"
        placeholder="例如 tls.example.com"
      >
    </div>
    <div class="field">
      <label for="anytls-certificate">PEM 证书链{{ isEdit ? '（留空保持不变）' : '' }}</label>
      <textarea
        id="anytls-certificate"
        v-model="certificate"
        rows="5"
        :placeholder="isEdit ? '留空保持不变' : '-----BEGIN CERTIFICATE-----'"
      />
    </div>
    <div class="field">
      <label for="anytls-private-key">PEM 私钥{{ isEdit ? '（留空保持不变）' : '' }}</label>
      <textarea
        id="anytls-private-key"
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
    <div class="field">
      <label for="anytls-padding">padding_scheme（可选）</label>
      <textarea
        id="anytls-padding"
        v-model="paddingScheme"
        rows="1"
        placeholder="每行或逗号分隔一个填充方案，留空使用默认"
      />
    </div>
    <p class="field-hint">
      用户 UUID 直接作为认证凭据；证书和私钥必须成对替换。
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

.field-hint {
  margin: 0;
  color: var(--color-text-secondary);
  font-size: 11.5px;
  line-height: 1.5;
}
</style>
