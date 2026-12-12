<script setup lang="ts">
import { RouterLink } from 'vue-router'
import { ArrowLeft, type LucideIcon } from 'lucide-vue-next'

withDefaults(
  defineProps<{
    title: string
    eyebrow?: string
    subtitle?: string
    backTo?: string
    backLabel?: string
    icon?: LucideIcon
    monogram?: string
    avatarBg?: string
  }>(),
  {
    eyebrow: undefined,
    subtitle: undefined,
    backTo: undefined,
    backLabel: undefined,
    icon: undefined,
    monogram: undefined,
    avatarBg: undefined,
  },
)

defineSlots<{
  status?: () => unknown
  meta?: () => unknown
  actions?: () => unknown
}>()
</script>

<template>
  <header class="detail-header">
    <div
      v-if="backTo"
      class="detail-back-row"
    >
      <RouterLink
        class="detail-back"
        :to="backTo"
      >
        <ArrowLeft :size="13" />
        <span>{{ backLabel || '返回' }}</span>
      </RouterLink>
    </div>

    <div class="detail-header-main">
      <div class="detail-identity">
        <div
          class="detail-avatar"
          :style="avatarBg ? { background: avatarBg, color: 'var(--color-on-accent)' } : undefined"
          aria-hidden="true"
        >
          <span
            v-if="monogram"
            class="mono"
          >{{ monogram }}</span>
          <component
            :is="icon"
            v-else-if="icon"
            :size="20"
          />
        </div>

        <div class="detail-copy">
          <div class="detail-title-row">
            <h1>{{ title }}</h1>
            <slot name="status" />
          </div>
          <div
            v-if="$slots.meta || subtitle"
            class="detail-meta"
          >
            <span
              v-if="subtitle"
              class="detail-subtitle"
            >{{ subtitle }}</span>
            <slot name="meta" />
          </div>
        </div>
      </div>

      <div
        v-if="$slots.actions"
        class="detail-actions"
      >
        <slot name="actions" />
      </div>
    </div>
  </header>
</template>

<style scoped>
.detail-header {
  margin-bottom: 14px;
}

.detail-back-row {
  margin-bottom: 6px;
}

.detail-back {
  display: inline-flex;
  align-items: center;
  gap: 5px;
  padding: 3px 9px;
  border: 1px solid var(--color-border-strong);
  border-radius: var(--radius-full);
  background: var(--color-surface);
  color: var(--color-text-secondary);
  font-size: 12px;
  font-weight: 550;
  transition: border-color 0.14s ease, color 0.14s ease;
}

.detail-back:hover {
  border-color: var(--color-text-faint);
  color: var(--color-text);
}

.detail-header-main {
  display: flex;
  align-items: center;
  gap: 16px;
  flex-wrap: wrap;
}

.detail-identity {
  display: flex;
  align-items: center;
  gap: 15px;
  min-width: 0;
  flex: 1 1 320px;
}

.detail-avatar {
  display: grid;
  width: 50px;
  height: 50px;
  flex: none;
  place-items: center;
  border-radius: 13px;
  background: var(--color-primary);
  color: var(--color-on-primary);
  font-size: 15px;
  font-weight: 700;
  letter-spacing: 0.02em;
}

.detail-copy {
  min-width: 0;
  flex: 1;
}

.detail-title-row {
  display: flex;
  align-items: center;
  gap: 10px;
  flex-wrap: wrap;
}

.detail-title-row h1 {
  margin: 0;
  font-size: 22px;
  font-weight: 660;
  letter-spacing: -0.02em;
  line-height: 1.25;
  overflow-wrap: anywhere;
}

.detail-meta {
  display: flex;
  align-items: center;
  gap: 14px;
  flex-wrap: wrap;
  margin-top: 4px;
  color: var(--color-text-secondary);
  font-size: 12.5px;
}

.detail-meta :deep(.resource-meta-item) {
  display: inline-flex;
  align-items: center;
  gap: 5px;
  color: var(--color-text-secondary);
}

.detail-meta :deep(.resource-meta-item strong) {
  color: var(--color-text);
  font-weight: 560;
}

.detail-subtitle {
  color: var(--color-text-secondary);
}

.detail-actions {
  display: inline-flex;
  align-items: center;
  gap: 8px;
  flex-wrap: wrap;
  margin-left: auto;
}

@media (max-width: 640px) {
  .detail-actions {
    margin-left: 0;
    width: 100%;
  }
}
</style>
