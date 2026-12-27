<script setup lang="ts">
import type { NodeHealth } from '@/api/types'

defineProps<{ health: NodeHealth }>()
</script>

<template>
  <small
    v-if="health.checked_at"
    :title="health.error || health.mode"
  >
    <span
      v-if="health.down"
      class="text-danger"
    >{{ health.auto_hide ? '已摘除' : '异常' }}</span>
    <span
      v-else-if="health.error && !health.streak"
      class="text-secondary"
    >无法检测</span>
    <span
      v-else-if="health.error"
      class="text-warning"
    >波动</span>
    <span
      v-else
      class="text-success"
    >正常</span>
    <span v-if="!health.error"> · {{ health.latency_ms }} ms</span>
    <span v-if="health.loss != null"> · 丢包 {{ health.loss }}%</span>
    <span v-if="health.week != null"> · 7 天 {{ health.week }}%</span>
  </small>
  <small v-else-if="health.due">等待检测</small>
</template>

<style scoped>
small { font-size: 12px; color: var(--color-text-secondary); font-variant-numeric: tabular-nums; }
</style>
