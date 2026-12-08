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
  padding: 2px;
  border-radius: var(--radius-md);
  background: var(--color-sunken);
}

.segment {
  min-height: 26px;
  padding: 3px 10px;
  border: none;
  border-radius: 6px;
  background: transparent;
  color: var(--color-text-secondary);
  font-size: 12px;
  font-weight: 560;
  cursor: pointer;
  white-space: nowrap;
  transition: background-color 0.14s ease, color 0.14s ease, box-shadow 0.14s ease;
}

.segment:hover {
  color: var(--color-text);
}

.segment.active {
  background: var(--color-surface);
  color: var(--color-text);
  box-shadow: var(--shadow-sm);
}
</style>
