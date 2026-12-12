<script setup lang="ts">
import AppSelect from '@/components/ui/AppSelect.vue'
import { SHADOWSOCKS_METHODS } from '@/utils/labels'

const cipher = defineModel<string>('cipher', { required: true })

const cipherOptions: Array<{ value: string; label: string }> = SHADOWSOCKS_METHODS.map(
  (method) => ({ value: method, label: method }),
)
</script>

<template>
  <div class="settings-box">
    <div class="section-label">
      Shadowsocks
    </div>
    <div class="field method-field">
      <label id="ss-cipher-label">加密方式</label>
      <AppSelect
        v-model="cipher"
        :options="cipherOptions"
        label="Shadowsocks 加密方式"
      />
    </div>
    <p class="protocol-note">
      服务端与用户密钥由 Panel 安全派生，无需手工填写密码。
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

.method-field {
  max-width: 360px;
}

@media (max-width: 560px) {
  .method-field {
    flex-basis: auto !important;
    max-width: none;
  }
}
</style>
