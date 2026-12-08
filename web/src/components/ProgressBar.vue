<script setup lang="ts">
import { computed } from 'vue'

const props = withDefaults(
  defineProps<{
    percent: number
    compact?: boolean
    tone?: 'auto' | 'ok' | 'warning' | 'danger' | 'accent' | 'primary'
  }>(),
  { compact: false, tone: 'auto' },
)

const clamped = computed(() => {
  if (!Number.isFinite(props.percent) || props.percent < 0) return 0
  return Math.min(100, props.percent)
})

const resolvedTone = computed(() => {
  if (props.tone !== 'auto') return props.tone
  if (clamped.value >= 90) return 'danger'
  if (clamped.value >= 75) return 'warning'
  return 'ok'
})
</script>

<template>
  <div
    class="progress"
    :class="{ compact: props.compact }"
  >
    <div class="track">
      <div
        class="fill"
        :class="resolvedTone"
        :style="{ width: `${clamped}%` }"
      />
    </div>
    <span
      v-if="!props.compact"
      class="percent num"
    >{{ clamped.toFixed(clamped % 1 === 0 ? 0 : 1) }}%</span>
  </div>
</template>

<style scoped>
.progress {
  display: flex;
  align-items: center;
  gap: 8px;
}

.track {
  flex: 1;
  min-width: 48px;
  height: 6px;
  border-radius: var(--radius-full);
  background: var(--color-sunken);
  overflow: hidden;
}

.compact .track {
  height: 4px;
  min-width: 36px;
}

.fill {
  height: 100%;
  border-radius: var(--radius-full);
  transition: width 0.2s ease;
}

.fill.primary {
  background: var(--color-primary);
}

.fill.ok {
  background: var(--color-success);
}

.fill.accent {
  background: var(--color-accent);
}

.fill.warning {
  background: var(--color-warning);
}

.fill.danger {
  background: var(--color-danger);
}

.percent {
  font-size: 12px;
  color: var(--color-text-secondary);
  min-width: 40px;
  text-align: right;
}
</style>
