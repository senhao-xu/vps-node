<script setup lang="ts">
import { computed } from 'vue'
import type { Tone } from '@/utils/labels'

const props = withDefaults(
  defineProps<{
    label: string
    tone?: Tone
    variant?: 'dot' | 'tag'
  }>(),
  {
    tone: 'muted',
    variant: 'dot',
  },
)

const toneClass = computed(() => props.tone ?? 'muted')
</script>

<template>
  <span
    v-if="props.variant === 'dot'"
    class="status-inline"
    :class="toneClass"
  >
    <i
      class="status-dot"
      :class="toneClass"
      aria-hidden="true"
    />
    <span>{{ props.label }}</span>
  </span>
  <span
    v-else
    class="badge-tag"
    :class="toneClass"
  >{{ props.label }}</span>
</template>

<style scoped>
.status-inline {
  display: inline-flex;
  align-items: center;
  gap: 7px;
  font-size: 12.5px;
  font-weight: 550;
  color: var(--color-text);
  white-space: nowrap;
}

.status-inline.muted {
  color: var(--color-text-secondary);
}

.badge-tag {
  display: inline-flex;
  align-items: center;
  gap: 5px;
  height: 21px;
  padding: 0 7px;
  border-radius: 5px;
  background: var(--color-sunken);
  color: var(--color-text-ink-2);
  font-size: 11.5px;
  font-weight: 560;
  white-space: nowrap;
}

.badge-tag.success {
  background: var(--color-success-soft);
  color: var(--color-success);
}

.badge-tag.warning {
  background: var(--color-warning-soft);
  color: var(--color-warning);
}

.badge-tag.danger {
  background: var(--color-danger-soft);
  color: var(--color-danger);
}

.badge-tag.primary {
  background: var(--color-info-soft);
  color: var(--color-info);
}

.badge-tag.purple {
  background: var(--color-badge-purple-soft);
  color: var(--color-badge-purple);
}

.badge-tag.muted {
  background: var(--color-sunken);
  color: var(--color-text-secondary);
}
</style>
