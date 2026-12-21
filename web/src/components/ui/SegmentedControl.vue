<script setup lang="ts" generic="T extends string">
const props = withDefaults(
  defineProps<{
    items: Array<{ value: T; label: string }>
    modelValue: T
    ariaLabel?: string
    block?: boolean
    disabled?: boolean
  }>(),
  {
    ariaLabel: undefined,
    block: false,
    disabled: false,
  },
)

const emit = defineEmits<{
  (e: 'update:modelValue', value: T): void
}>()

function select(value: T) {
  if (props.disabled) return
  if (value !== props.modelValue) emit('update:modelValue', value)
}
</script>

<template>
  <div
    class="segmented"
    :class="{ block: props.block }"
    role="group"
    :aria-label="props.ariaLabel"
    :aria-disabled="props.disabled ? 'true' : undefined"
  >
    <button
      v-for="item in props.items"
      :key="item.value"
      type="button"
      class="segment"
      :class="{ active: item.value === props.modelValue }"
      :aria-pressed="item.value === props.modelValue"
      :disabled="props.disabled"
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

.segmented.block {
  display: flex;
  width: 100%;
}

.segment {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  gap: 5px;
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

.segmented.block .segment {
  flex: 1;
  min-height: 28px;
}

.segment:disabled {
  opacity: 0.52;
  cursor: not-allowed;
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
