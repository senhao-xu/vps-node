<script setup lang="ts">
import { RouterLink } from 'vue-router'
import { ArrowLeft } from 'lucide-vue-next'

withDefaults(
  defineProps<{
    title: string
    subtitle?: string
    backTo?: string
    backTitle?: string
  }>(),
  {
    subtitle: undefined,
    backTo: undefined,
    backTitle: undefined,
  },
)
defineSlots<{
  'title-extra'?: () => unknown
  actions?: () => unknown
}>()
</script>

<template>
  <header class="page-header">
    <div class="heading">
      <RouterLink
        v-if="backTo"
        class="back-command"
        :to="backTo"
      >
        <ArrowLeft
          :size="14"
          aria-hidden="true"
        />
        <span>{{ backTitle || '返回' }}</span>
      </RouterLink>
      <div class="title-row">
        <h1 class="title">
          {{ title }}
        </h1>
        <span
          v-if="$slots['title-extra']"
          class="title-extra"
        >
          <slot name="title-extra" />
        </span>
      </div>
      <p
        v-if="subtitle"
        class="subtitle"
      >
        {{ subtitle }}
      </p>
    </div>
    <div
      v-if="$slots.actions"
      class="header-actions"
    >
      <slot name="actions" />
    </div>
  </header>
</template>

<style scoped>
.page-header {
  display: flex;
  align-items: flex-end;
  justify-content: space-between;
  gap: 16px;
  margin-bottom: 20px;
  flex-wrap: wrap;
}

.heading {
  min-width: 0;
}

.back-command {
  display: inline-flex;
  align-items: center;
  gap: 5px;
  margin-bottom: 8px;
  padding: 3px 9px;
  border: 1px solid var(--color-border-strong);
  border-radius: var(--radius-full);
  background: var(--color-surface);
  color: var(--color-text-secondary);
  font-size: 12px;
  font-weight: 550;
  transition: border-color 0.14s ease, color 0.14s ease;
}

.back-command:hover {
  border-color: var(--color-text-faint);
  color: var(--color-text);
}

.title-row {
  display: flex;
  min-width: 0;
  align-items: center;
  flex-wrap: wrap;
  gap: 10px;
}

.title {
  min-width: 0;
  margin: 0;
  overflow-wrap: anywhere;
  font-size: 22px;
  font-weight: 660;
  letter-spacing: -0.02em;
  line-height: 1.25;
}

.title-extra {
  display: inline-flex;
  flex: none;
  align-items: center;
}

.subtitle {
  max-width: 100%;
  margin: 4px 0 0;
  overflow-wrap: anywhere;
  color: var(--color-text-secondary);
  font-size: 13.5px;
}

.header-actions {
  display: inline-flex;
  align-items: center;
  flex: none;
  flex-wrap: wrap;
  justify-content: flex-end;
  gap: 8px;
}

@media (max-width: 560px) {
  .page-header {
    align-items: stretch;
    flex-direction: column;
  }

  .header-actions {
    justify-content: flex-start;
  }
}
</style>
