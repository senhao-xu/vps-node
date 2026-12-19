<script setup lang="ts">
import { computed } from 'vue'

const props = defineProps<{
  host: string
  port: number
  /** 服务显示名；仅当目标 IP 命中内置网段表时出现。 */
  service?: string
}>()

const address = computed(() => {
  if (props.port <= 0) return props.host
  return props.host.includes(':') ? `[${props.host}]:${props.port}` : `${props.host}:${props.port}`
})
</script>

<template>
  <div class="target-cell">
    <span class="mono">{{ address }}</span>
    <span
      v-if="props.service"
      class="service-badge"
    >{{ props.service }}</span>
  </div>
</template>

<style scoped>
.target-cell {
  display: flex;
  flex-direction: column;
  align-items: flex-start;
  gap: 3px;
}

.service-badge {
  display: inline-flex;
  align-items: center;
  height: 17px;
  padding: 0 6px;
  border: 1px solid var(--color-accent-border);
  border-radius: var(--radius-full);
  background: var(--color-accent-soft);
  color: var(--color-accent);
  font-size: 10.5px;
  font-weight: 600;
  line-height: 1;
  white-space: nowrap;
}
</style>
