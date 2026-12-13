<script setup lang="ts">
import { computed, onBeforeUnmount, ref, useId, watch } from 'vue'
import { X } from 'lucide-vue-next'
import {
  isTopDialog,
  pushDialog,
  removeDialog,
  useFocusTrap,
  useScrollLock,
} from '@/components/ui/composables'

const props = withDefaults(
  defineProps<{
    open: boolean
    title: string
    subtitle?: string
    width?: number
  }>(),
  {
    subtitle: undefined,
    width: undefined,
  },
)

const emit = defineEmits<{
  (e: 'close'): void
}>()

const titleId = `modal-title-${useId()}`
const dialogId = Symbol('modal-dialog')
const dialogEl = ref<HTMLElement | null>(null)

const isOpen = computed(() => props.open)
useFocusTrap(dialogEl, isOpen)
useScrollLock(isOpen)

function onKeydown(event: KeyboardEvent) {
  if (event.key !== 'Escape') return
  if (!isTopDialog(dialogId)) return
  event.stopPropagation()
  emit('close')
}

let registered = false

watch(
  () => props.open,
  (open) => {
    if (open && !registered) {
      registered = true
      pushDialog(dialogId)
      window.addEventListener('keydown', onKeydown)
    } else if (!open && registered) {
      registered = false
      removeDialog(dialogId)
      window.removeEventListener('keydown', onKeydown)
    }
  },
  { immediate: true },
)

onBeforeUnmount(() => {
  if (!registered) return
  registered = false
  removeDialog(dialogId)
  window.removeEventListener('keydown', onKeydown)
})
</script>

<template>
  <Teleport to="body">
    <div
      v-if="open"
      class="overlay"
      @mousedown.self="emit('close')"
    >
      <div
        ref="dialogEl"
        class="dialog"
        role="dialog"
        aria-modal="true"
        :aria-labelledby="titleId"
        tabindex="-1"
        :style="{ width: width ? `${width}px` : '480px' }"
      >
        <div class="dialog-header">
          <div class="dialog-heading">
            <h2
              :id="titleId"
              class="dialog-title"
            >
              {{ title }}
            </h2>
            <p
              v-if="props.subtitle"
              class="dialog-subtitle"
            >
              {{ props.subtitle }}
            </p>
          </div>
          <button
            type="button"
            class="close"
            aria-label="关闭"
            @click="emit('close')"
          >
            <X :size="16" />
          </button>
        </div>
        <div class="dialog-body">
          <slot />
        </div>
        <div
          v-if="$slots.footer"
          class="dialog-footer"
        >
          <slot name="footer" />
        </div>
      </div>
    </div>
  </Teleport>
</template>

<style scoped>
.overlay {
  position: fixed;
  inset: 0;
  z-index: 100;
  display: flex;
  align-items: center;
  justify-content: center;
  overflow: hidden;
  padding: 24px var(--spacing-md);
  background: var(--color-overlay);
  backdrop-filter: blur(2px);
}

.dialog {
  display: flex;
  max-width: 100%;
  max-height: min(88dvh, calc(100dvh - 48px));
  flex-direction: column;
  overflow: hidden;
  border: 1px solid var(--color-border);
  border-radius: var(--radius-dialog);
  background: var(--color-surface);
  box-shadow: var(--shadow-dialog);
  outline: none;
  animation: dialog-in 0.16s ease;
}

@keyframes dialog-in {
  from {
    opacity: 0;
    transform: translateY(6px) scale(0.985);
  }
  to {
    opacity: 1;
    transform: translateY(0) scale(1);
  }
}

.dialog-header {
  display: flex;
  align-items: flex-start;
  justify-content: space-between;
  gap: var(--spacing-md);
  flex: none;
  padding: 16px 18px;
  border-bottom: 1px solid var(--color-border);
}

.dialog-heading {
  min-width: 0;
}

.dialog-title {
  margin: 0;
  font-size: 15px;
  font-weight: 650;
  letter-spacing: -0.01em;
  line-height: 1.35;
}

.dialog-subtitle {
  margin: 2px 0 0;
  color: var(--color-text-secondary);
  font-size: 12px;
}

.close {
  display: inline-flex;
  width: 34px;
  height: 34px;
  flex: none;
  align-items: center;
  justify-content: center;
  padding: 0;
  border: 1px solid transparent;
  border-radius: var(--radius-sm);
  background: transparent;
  color: var(--color-text-secondary);
  cursor: pointer;
  transition: color 0.15s ease, background 0.15s ease, border-color 0.15s ease;
}

.close:hover {
  border-color: var(--color-border);
  background: var(--color-surface-muted);
  color: var(--color-text);
}

.dialog-body {
  min-height: 0;
  overflow-y: auto;
  overscroll-behavior: contain;
  padding: 18px;
}

.dialog-footer {
  display: flex;
  justify-content: flex-end;
  gap: 8px;
  flex: none;
  padding: 12px 18px;
  border-top: 1px solid var(--color-border);
  background: var(--color-surface-muted);
}

@media (max-width: 560px) {
  .overlay {
    padding: var(--spacing-sm);
  }

  .dialog {
    width: 100% !important;
    max-height: calc(100dvh - 16px);
  }

  .dialog-header,
  .dialog-body,
  .dialog-footer {
    padding-right: var(--spacing-md);
    padding-left: var(--spacing-md);
  }

  .dialog-footer {
    flex-direction: column-reverse;
  }

  .dialog-footer :deep(.btn) {
    width: 100%;
  }
}
</style>
