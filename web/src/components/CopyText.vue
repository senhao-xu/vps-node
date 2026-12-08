<script setup lang="ts">
import { Check, Copy } from 'lucide-vue-next'
import { useCopyFeedback } from '@/utils/clipboard'

const props = withDefaults(
  defineProps<{
    text: string
    display?: string
    buttonVariant?: 'link' | 'secondary'
  }>(),
  { display: '', buttonVariant: 'link' },
)

const { copied, copy } = useCopyFeedback()

async function onCopy() {
  await copy(props.text)
}
</script>

<template>
  <span
    class="copy-text"
    :class="{ 'is-inline': props.buttonVariant === 'link' }"
  >
    <span
      class="value"
      :title="props.text"
    >{{ props.display || props.text }}</span>
    <button
      v-if="props.buttonVariant === 'link'"
      type="button"
      class="copy-icon-btn"
      :class="{ copied }"
      :title="copied ? '已复制' : '复制'"
      :aria-label="copied ? '已复制' : `复制 ${props.display || props.text}`"
      @click.stop="onCopy"
    >
      <Check
        v-if="copied"
        :size="12"
      />
      <Copy
        v-else
        :size="12"
      />
    </button>
    <button
      v-else
      type="button"
      :class="['btn', props.buttonVariant, 'small']"
      @click="onCopy"
    >
      <Check
        v-if="copied"
        :size="12"
      />
      <Copy
        v-else
        :size="12"
      />
      {{ copied ? '已复制' : '复制' }}
    </button>
  </span>
</template>

<style scoped>
.copy-text {
  display: inline-flex;
  align-items: center;
  gap: 6px;
  min-width: 0;
  max-width: 100%;
}

.value {
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.copy-icon-btn {
  display: inline-grid;
  place-items: center;
  flex: none;
  width: 22px;
  height: 22px;
  padding: 0;
  border: 1px solid transparent;
  border-radius: var(--radius-xs);
  background: transparent;
  color: var(--color-text-faint);
  cursor: pointer;
  transition: background-color 0.14s ease, border-color 0.14s ease, color 0.14s ease;
}

.copy-text:hover .copy-icon-btn {
  color: var(--color-text-secondary);
}

.copy-icon-btn:hover {
  background: var(--color-sunken);
  border-color: var(--color-border);
  color: var(--color-text);
}

.copy-icon-btn.copied {
  background: var(--color-success-soft);
  border-color: var(--color-success-border);
  color: var(--color-success);
}
</style>
