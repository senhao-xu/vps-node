<script setup lang="ts">
import AppSelect from '@/components/ui/AppSelect.vue'
import { SNELL_MODES } from '@/utils/labels'
import type { SnellMode } from '@/api/types'

defineProps<{
  isEdit: boolean
}>()

const psk = defineModel<string>('psk', { required: true })
const mode = defineModel<SnellMode>('mode', { required: true })

const snellModeOptions: Array<{ value: SnellMode; label: string }> = SNELL_MODES.map(
  (snellMode) => ({ value: snellMode, label: snellMode }),
)
</script>

<template>
  <div class="settings-box">
    <div class="section-label">
      Snell · v6 多用户
    </div>
    <div class="field">
      <label for="snell-psk">PSK{{ isEdit ? '（留空保持不变）' : '' }}</label>
      <input
        id="snell-psk"
        v-model="psk"
        type="password"
        autocomplete="new-password"
        :placeholder="isEdit ? '留空保持不变' : '12-255 个字符的共享密钥'"
      >
    </div>
    <div class="field">
      <label id="snell-mode-label">mode（模式）</label>
      <AppSelect
        v-model="mode"
        :options="snellModeOptions"
        label="Snell 模式"
      />
    </div>
    <p class="protocol-note">
      Snell 仅支持 v6 多用户模式：每位授权用户持有独立的 userkey，流量按用户归属。订阅兼容性：mihomo 需较新内核（支持 v6 userkey）；Surge / Stash 不支持 userkey，无法使用本面板的 Snell 节点；sing-box 系客户端完全支持。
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
</style>
