<script setup lang="ts">
import { useToastStore } from '@/stores/toast'

const toast = useToastStore()
</script>

<template>
  <Teleport to="body">
    <div
      class="toast-stack"
      aria-live="polite"
      aria-atomic="false"
    >
      <div
        v-for="item in toast.items"
        :key="item.id"
        class="toast-item"
        role="status"
        @click="toast.dismiss(item.id)"
      >
        <i
          class="toast-dot"
          :class="item.tone"
          aria-hidden="true"
        />
        <span>{{ item.message }}</span>
      </div>
    </div>
  </Teleport>
</template>

<style scoped>
.toast-stack {
  position: fixed;
  right: 20px;
  bottom: 20px;
  z-index: 400;
  display: flex;
  flex-direction: column;
  gap: 8px;
  pointer-events: none;
}

.toast-item {
  display: inline-flex;
  align-items: center;
  gap: 9px;
  max-width: min(360px, calc(100vw - 32px));
  padding: 10px 14px;
  border-radius: 9px;
  background: var(--color-primary);
  color: var(--color-on-primary);
  font-size: 13px;
  font-weight: 500;
  box-shadow: var(--shadow-dialog);
  pointer-events: auto;
  cursor: pointer;
  animation: toast-in 0.18s ease;
}

.toast-dot {
  width: 7px;
  height: 7px;
  flex: none;
  border-radius: var(--radius-full);
  background: var(--color-accent);
}

.toast-dot.success {
  background: var(--color-success);
}

.toast-dot.danger {
  background: var(--color-danger);
}

@keyframes toast-in {
  from {
    opacity: 0;
    transform: translateY(6px) scale(0.98);
  }
  to {
    opacity: 1;
    transform: translateY(0) scale(1);
  }
}
</style>
