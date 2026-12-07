<script setup lang="ts" generic="T extends string">
const props = defineProps<{
  items: Array<{ value: T; label: string }>
  modelValue: T
  ariaLabel?: string
}>()

const emit = defineEmits<{
  (e: 'update:modelValue', value: T): void
}>()

function select(value: T) {
  if (value !== props.modelValue) emit('update:modelValue', value)
}
</script>

<template>
  <div
    class="segmented"
    role="group"
    :aria-label="props.ariaLabel"
  >
    <button
      v-for="item in props.items"
      :key="item.value"
      type="button"
      class="segment"
      :class="{ active: item.value === props.modelValue }"
      :aria-pressed="item.value === props.modelValue"
      @click="select(item.value)"
    >
      {{ item.label }}
    </button>
  </div>
</template>

<style scoped>
.segmented {
  display: inline-flex;
  gap: 2px;
  padding: 3px;
  border: 1px solid var(--color-border);
  border-radius: var(--radius-md);
  background: var(--color-muted-soft);
}

.segment {
  min-height: 32px;
  padding: 3px 12px;
  border: none;
  border-radius: var(--radius-sm);
  background: transparent;
  color: var(--color-text-secondary);
  font-size: var(--font-size-sm);
  font-weight: 600;
  cursor: pointer;
  white-space: nowrap;
  transition: background 0.15s ease, color 0.15s ease, box-shadow 0.15s ease;
}

.segment:hover {
  color: var(--color-text);
}

.segment.active {
  background: var(--color-surface);
  color: var(--color-primary);
  box-shadow: var(--shadow-sm);
}
</style>
