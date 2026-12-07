<script setup lang="ts">
import { RouterLink } from 'vue-router'
import { ArrowLeft, type LucideIcon } from 'lucide-vue-next'

withDefaults(
  defineProps<{
    title: string
    eyebrow: string
    subtitle?: string
    backTo: string
    backLabel: string
    icon: LucideIcon
    monogram?: string
  }>(),
  {
    subtitle: undefined,
    monogram: undefined,
  },
)

defineSlots<{
  status?: () => unknown
  meta?: () => unknown
  actions?: () => unknown
}>()
</script>

<template>
  <header class="resource-header">
    <div class="resource-header-main">
      <div class="resource-identity">
        <span
          class="resource-icon"
          aria-hidden="true"
        >
          <component
            :is="icon"
            :size="20"
          />
          <span v-if="monogram">{{ monogram }}</span>
        </span>
        <div class="resource-copy">
          <div class="resource-kicker-row">
            <RouterLink
              class="resource-back"
              :to="backTo"
            >
              <ArrowLeft :size="13" />
              <span>{{ backLabel }}</span>
            </RouterLink>
            <span
              class="resource-kicker-sep"
              aria-hidden="true"
            >/</span>
            <span class="resource-eyebrow">{{ eyebrow }}</span>
          </div>
          <div class="resource-title-row">
            <h1>{{ title }}</h1>
            <slot name="status" />
            <p
              v-if="subtitle"
              class="resource-subtitle"
            >
              {{ subtitle }}
            </p>
          </div>
        </div>
      </div>

      <div
        v-if="$slots.actions"
        class="resource-actions"
      >
        <slot name="actions" />
      </div>
    </div>

    <div
      v-if="$slots.meta"
      class="resource-meta"
    >
      <slot name="meta" />
    </div>
  </header>
</template>

<style scoped>
.resource-header {
  position: relative;
  margin-bottom: 12px;
  overflow: hidden;
  border: 1px solid var(--color-border);
  border-radius: var(--radius-lg);
  background: var(--color-surface);
  box-shadow: var(--shadow-card);
}

.resource-header::before {
  content: '';
  position: absolute;
  top: 0;
  right: 0;
  left: 0;
  height: 3px;
  background: var(--color-brand-gradient);
}

.resource-kicker-row {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: 6px;
  margin-bottom: 4px;
}

.resource-back {
  display: inline-flex;
  align-items: center;
  gap: 4px;
  padding: 2px 8px;
  border: 1px solid var(--color-border);
  border-radius: var(--radius-full);
  background: var(--color-surface-muted);
  color: var(--color-text-secondary);
  font-size: var(--font-size-xs);
  font-weight: 600;
  line-height: 1.4;
  transition: border-color 0.15s ease, background 0.15s ease, color 0.15s ease;
}

.resource-back:hover {
  border-color: var(--color-primary-border);
  background: var(--color-primary-soft);
  color: var(--color-primary);
}

.resource-kicker-sep {
  color: var(--color-border-strong);
  font-size: var(--font-size-xs);
}

.resource-header-main {
  display: flex;
  min-width: 0;
  align-items: center;
  justify-content: space-between;
  gap: var(--spacing-md);
  padding: 14px 18px;
}

.resource-identity {
  display: flex;
  min-width: 0;
  align-items: center;
  gap: 12px;
}

.resource-icon {
  display: grid;
  width: 44px;
  height: 44px;
  flex: none;
  place-items: center;
  border: 1px solid var(--color-primary-border);
  border-radius: var(--radius-md);
  background: var(--color-primary-soft);
  color: var(--color-primary);
  font-size: 12px;
  font-weight: 800;
  box-shadow: var(--shadow-sm);
}

.resource-icon span {
  display: none;
}

.resource-copy {
  min-width: 0;
}

.resource-eyebrow {
  color: var(--color-primary);
  font-size: var(--font-size-xs);
  font-weight: 700;
  letter-spacing: 0.05em;
  text-transform: uppercase;
}

.resource-title-row {
  display: flex;
  min-width: 0;
  align-items: baseline;
  flex-wrap: wrap;
  gap: 8px;
}

.resource-title-row h1 {
  min-width: 0;
  margin: 0;
  overflow-wrap: anywhere;
  font-size: clamp(20px, 2vw, 24px);
  font-weight: 760;
  letter-spacing: -0.02em;
  line-height: 1.25;
}

.resource-subtitle {
  margin: 0;
  overflow-wrap: anywhere;
  color: var(--color-text-secondary);
  font-size: var(--font-size-xs);
}

.resource-actions {
  display: inline-flex;
  flex: none;
  align-items: center;
  flex-wrap: wrap;
  justify-content: flex-end;
  gap: 6px;
}

.resource-meta {
  display: flex;
  min-width: 0;
  align-items: stretch;
  flex-wrap: wrap;
  border-top: 1px solid var(--color-border);
  background: var(--color-surface-muted);
}

.resource-meta :deep(.resource-meta-item) {
  display: flex;
  min-width: 150px;
  flex: 1 1 180px;
  align-items: center;
  gap: 7px;
  padding: 7px 16px;
  border-left: 1px solid var(--color-border);
  color: var(--color-text-secondary);
  font-size: var(--font-size-xs);
}

.resource-meta :deep(.resource-meta-item:first-child) {
  border-left: 0;
}

.resource-meta :deep(.resource-meta-item svg) {
  flex: none;
  color: var(--color-primary);
}

.resource-meta :deep(.resource-meta-item strong) {
  color: var(--color-text);
  font-weight: 650;
}

@media (max-width: 700px) {
  .resource-header-main {
    align-items: stretch;
    flex-direction: column;
    padding-inline: var(--spacing-md);
  }

  .resource-title-row h1 {
    font-size: 21px;
  }

  .resource-actions {
    justify-content: flex-start;
  }

  .resource-meta :deep(.resource-meta-item) {
    min-width: 50%;
    padding-inline: var(--spacing-md);
  }
}

@media (max-width: 420px) {
  .resource-identity {
    align-items: flex-start;
  }

  .resource-icon {
    width: 42px;
    height: 42px;
  }

  .resource-meta :deep(.resource-meta-item) {
    min-width: 100%;
    border-top: 1px solid var(--color-border);
    border-left: 0;
  }

  .resource-meta :deep(.resource-meta-item:first-child) {
    border-top: 0;
  }
}
</style>
