<script setup lang="ts">
const props = withDefaults(
  defineProps<{
    modelValue: boolean
    disabled?: boolean
    label?: string
  }>(),
  {
    disabled: false,
    label: undefined,
  },
)

const emit = defineEmits<{
  (e: 'update:modelValue', value: boolean): void
}>()

function toggle() {
  if (props.disabled) return
  emit('update:modelValue', !props.modelValue)
}
</script>

<template>
  <button
    type="button"
    role="switch"
    class="toggle"
    :class="{ on: props.modelValue }"
    :aria-checked="props.modelValue"
    :aria-label="props.label"
    :disabled="props.disabled"
    @click="toggle"
  >
    <span class="thumb" />
  </button>
</template>

<style scoped>
.toggle {
  position: relative;
  width: 32px;
  height: 18px;
  flex: none;
  padding: 2px;
  border: none;
  border-radius: var(--radius-full);
  background: var(--color-border-strong);
  cursor: pointer;
  transition: background-color 0.15s ease;
}

.toggle.on {
  background: var(--color-success);
}

.toggle:disabled {
  opacity: 0.52;
  cursor: not-allowed;
}

.thumb {
  display: block;
  width: 14px;
  height: 14px;
  border-radius: var(--radius-full);
  background: var(--color-toggle-knob);
  box-shadow: var(--shadow-sm);
  transition: transform 0.15s ease;
}

.toggle.on .thumb {
  transform: translateX(14px);
}
</style>
