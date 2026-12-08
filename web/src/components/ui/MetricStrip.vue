<script setup lang="ts">
import { computed } from 'vue'
import type { LucideIcon } from 'lucide-vue-next'

export type MetricStripBar = {
  percent?: number
  tone?: 'primary' | 'success' | 'warning' | 'danger' | 'purple'
}

export type MetricStripItem = {
  key: string
  label: string
  value: string | number
  subValue?: string
  hint?: string
  icon?: LucideIcon
  tone?: 'default' | 'success' | 'warning' | 'danger'
  bar?: MetricStripBar
}

const props = withDefaults(
  defineProps<{
    items: MetricStripItem[]
    ariaLabel?: string
    loading?: boolean
  }>(),
  {
    ariaLabel: '关键指标',
    loading: false,
  },
)

const countClass = computed(() => 'count-' + Math.min(Math.max(props.items.length, 1), 6))

function barWidth(bar: MetricStripBar): string {
  const percent = bar.percent
  if (percent === undefined || !Number.isFinite(percent)) return '100%'
  return Math.min(100, Math.max(0, percent)) + '%'
}
</script>

<template>
  <section
    class="kpi-strip"
    :class="countClass"
    role="group"
    :aria-label="ariaLabel"
    :aria-busy="loading"
  >
    <div
      v-for="item in items"
      :key="item.key"
      class="kpi-cell"
      :class="'tone-' + (item.tone ?? 'default')"
    >
      <div class="kpi-label">
        <i
          v-if="item.tone && item.tone !== 'default'"
          class="status-dot"
          :class="item.tone"
          aria-hidden="true"
        />
        <component
          :is="item.icon"
          v-else-if="item.icon"
          :size="13"
          class="kpi-icon"
          aria-hidden="true"
        />
        <span>{{ item.label }}</span>
      </div>

      <div class="kpi-value-wrap">
        <span
          v-if="loading"
          class="kpi-skeleton skeleton"
        />
        <div
          v-else
          class="kpi-value num"
        >
          <span>{{ item.value }}</span>
          <small
            v-if="item.subValue"
            class="kpi-sub"
          >{{ item.subValue }}</small>
        </div>
      </div>

      <div
        v-if="!loading && item.hint"
        class="kpi-hint"
      >
        {{ item.hint }}
      </div>

      <div
        v-if="item.bar && item.bar.percent !== undefined && !loading"
        class="kpi-bar"
        aria-hidden="true"
      >
        <span
          class="kpi-bar-fill"
          :class="'bar-' + (item.bar.tone ?? 'primary')"
          :style="{ width: barWidth(item.bar) }"
        />
      </div>
    </div>
  </section>
</template>

<style scoped>
.kpi-strip {
  display: grid;
  background: var(--color-surface);
  border: 1px solid var(--color-border);
  border-radius: var(--radius-lg);
  box-shadow: var(--shadow-card);
  margin-bottom: 16px;
  overflow: hidden;
}

.kpi-strip.count-1 { grid-template-columns: minmax(0, 1fr); }
.kpi-strip.count-2 { grid-template-columns: repeat(2, minmax(0, 1fr)); }
.kpi-strip.count-3 { grid-template-columns: repeat(3, minmax(0, 1fr)); }
.kpi-strip.count-4 { grid-template-columns: repeat(4, minmax(0, 1fr)); }
.kpi-strip.count-5 { grid-template-columns: repeat(5, minmax(0, 1fr)); }
.kpi-strip.count-6 { grid-template-columns: repeat(6, minmax(0, 1fr)); }

.kpi-cell {
  display: flex;
  flex-direction: column;
  min-width: 0;
  padding: 16px 18px;
  border-right: 1px solid var(--color-border);
}

.kpi-cell:last-child {
  border-right: 0;
}

.kpi-label {
  display: flex;
  align-items: center;
  gap: 6px;
  color: var(--color-text-secondary);
  font-size: 12px;
  font-weight: 500;
  white-space: nowrap;
}

.kpi-icon {
  flex: none;
  color: var(--color-text-secondary);
}

.kpi-value-wrap {
  margin-top: 6px;
}

.kpi-value {
  display: flex;
  align-items: baseline;
  gap: 4px;
  color: var(--color-text);
  font-size: 26px;
  font-weight: 600;
  letter-spacing: -0.04em;
  line-height: 1.1;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.kpi-sub {
  font-size: 13px;
  font-weight: 500;
  letter-spacing: 0;
  color: var(--color-text-secondary);
}

.tone-danger .kpi-hint {
  color: var(--color-danger);
}

.tone-warning .kpi-hint {
  color: var(--color-warning);
}

.kpi-hint {
  margin-top: 6px;
  color: var(--color-text-secondary);
  font-size: 11.5px;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.kpi-skeleton {
  display: block;
  width: 60%;
  height: 26px;
}

.kpi-bar {
  height: 4px;
  margin-top: 8px;
  border-radius: var(--radius-full);
  background: var(--color-sunken);
  overflow: hidden;
}

.kpi-bar-fill {
  display: block;
  height: 100%;
  border-radius: var(--radius-full);
  transition: width 0.2s ease;
}

.kpi-bar-fill.bar-primary { background: var(--color-primary); }
.kpi-bar-fill.bar-success { background: var(--color-success); }
.kpi-bar-fill.bar-warning { background: var(--color-warning); }
.kpi-bar-fill.bar-danger { background: var(--color-danger); }
.kpi-bar-fill.bar-purple { background: var(--color-accent); }

@media (max-width: 1200px) {
  .kpi-strip.count-6,
  .kpi-strip.count-5 {
    grid-template-columns: repeat(3, minmax(0, 1fr));
  }

  .kpi-strip.count-6 .kpi-cell:nth-child(3n),
  .kpi-strip.count-5 .kpi-cell:nth-child(3n) {
    border-right: 0;
  }

  .kpi-strip.count-6 .kpi-cell:nth-child(-n + 3),
  .kpi-strip.count-5 .kpi-cell:nth-child(-n + 3) {
    border-bottom: 1px solid var(--color-border);
  }
}

@media (max-width: 780px) {
  .kpi-strip.count-4,
  .kpi-strip.count-5,
  .kpi-strip.count-6,
  .kpi-strip.count-3 {
    grid-template-columns: repeat(2, minmax(0, 1fr));
  }

  .kpi-cell {
    border-right: 1px solid var(--color-border);
    border-bottom: 1px solid var(--color-border);
  }

  .kpi-cell:nth-child(2n) {
    border-right: 0;
  }

  .kpi-cell:nth-last-child(-n + 2) {
    border-bottom: 0;
  }
}

@media (max-width: 420px) {
  .kpi-strip.count-2,
  .kpi-strip.count-3,
  .kpi-strip.count-4,
  .kpi-strip.count-5,
  .kpi-strip.count-6 {
    grid-template-columns: minmax(0, 1fr);
  }

  .kpi-cell {
    border-right: 0;
    border-bottom: 1px solid var(--color-border);
  }

  .kpi-cell:last-child {
    border-bottom: 0;
  }
}
</style>
