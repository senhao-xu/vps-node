<script setup lang="ts">
import { computed } from 'vue'
import { ChevronLeft, ChevronRight } from 'lucide-vue-next'

type PageToken = number | 'ellipsis-left' | 'ellipsis-right'

const props = withDefaults(
  defineProps<{
    page: number
    pageSize: number
    total: number
    pageSizeOptions?: number[]
    /** Render as a flush card footer (with top rule, muted surface, and horizontal padding). */
    flush?: boolean
  }>(),
  {
    pageSizeOptions: () => [10, 20, 50, 100],
    flush: false,
  },
)

const emit = defineEmits<{
  (e: 'change', page: number, pageSize: number): void
}>()

const safePageSize = computed(() => Math.max(1, props.pageSize))
const totalPages = computed(() => Math.max(1, Math.ceil(props.total / safePageSize.value)))
const safePage = computed(() => Math.min(Math.max(1, props.page), totalPages.value))

const rangeStart = computed(() =>
  props.total > 0 ? Math.min((safePage.value - 1) * safePageSize.value + 1, props.total) : 0,
)
const rangeEnd = computed(() =>
  props.total > 0 ? Math.min(safePage.value * safePageSize.value, props.total) : 0,
)

const visiblePages = computed<PageToken[]>(() => {
  const total = totalPages.value
  const current = safePage.value
  if (total <= 7) {
    return Array.from({ length: total }, (_, index) => index + 1)
  }
  if (current <= 4) {
    return [1, 2, 3, 4, 5, 'ellipsis-right', total]
  }
  if (current >= total - 3) {
    return [1, 'ellipsis-left', total - 4, total - 3, total - 2, total - 1, total]
  }
  return [1, 'ellipsis-left', current - 1, current, current + 1, 'ellipsis-right', total]
})

function changePage(page: number) {
  const clamped = Math.min(Math.max(1, page), totalPages.value)
  if (clamped !== props.page) emit('change', clamped, props.pageSize)
}

function changePageSize(size: number) {
  if (size !== props.pageSize) emit('change', 1, size)
}
</script>

<template>
  <div
    v-if="props.total > 0 || props.page > 1"
    class="paginator"
    :class="{ flush: props.flush }"
  >
    <div class="total">
      <template v-if="props.total > 0">
        <span>第</span>
        <strong class="total-num">{{ rangeStart.toLocaleString() }}–{{ rangeEnd.toLocaleString() }}</strong>
        <span>条</span>
        <span
          class="total-sep"
          aria-hidden="true"
        >·</span>
        <span>共</span>
        <strong class="total-num">{{ props.total.toLocaleString() }}</strong>
        <span>条</span>
      </template>
      <template v-else>
        <span>共</span>
        <strong class="total-num">0</strong>
        <span>条</span>
      </template>
    </div>

    <div class="controls">
      <label class="size">
        <span class="size-label">每页</span>
        <select
          class="size-select"
          aria-label="每页显示条数"
          :value="props.pageSize"
          @change="changePageSize(Number(($event.target as HTMLSelectElement).value))"
        >
          <option
            v-for="size in props.pageSizeOptions"
            :key="size"
            :value="size"
          >{{ size }} 条</option>
        </select>
      </label>

      <span
        class="divider"
        aria-hidden="true"
      />

      <nav
        class="pager"
        aria-label="分页"
      >
        <button
          type="button"
          class="page-btn nav-btn"
          aria-label="上一页"
          :disabled="safePage <= 1"
          @click="changePage(safePage - 1)"
        >
          <ChevronLeft :size="14" />
        </button>

        <div class="page-numbers">
          <template
            v-for="token in visiblePages"
            :key="token"
          >
            <span
              v-if="typeof token !== 'number'"
              class="page-ellipsis"
              aria-hidden="true"
            >…</span>
            <button
              v-else
              type="button"
              class="page-btn num-btn"
              :class="{ active: token === safePage }"
              :aria-current="token === safePage ? 'page' : undefined"
              :aria-label="`第 ${token} 页`"
              @click="changePage(token)"
            >
              {{ token }}
            </button>
          </template>
        </div>

        <span class="page-compact">
          <strong class="total-num">{{ safePage }}</strong>
          <span class="compact-slash">/</span>
          <span>{{ totalPages }}</span>
        </span>

        <button
          type="button"
          class="page-btn nav-btn"
          aria-label="下一页"
          :disabled="safePage >= totalPages"
          @click="changePage(safePage + 1)"
        >
          <ChevronRight :size="14" />
        </button>
      </nav>
    </div>
  </div>
</template>

<style scoped>
.paginator {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 12px 16px;
  padding: 12px 2px 0;
  color: var(--color-text-secondary);
  font-size: var(--font-size-sm);
  flex-wrap: wrap;
}

.paginator.flush {
  padding: 11px 18px;
  border-top: 1px solid var(--color-border);
  background: var(--color-surface-muted);
}

.total {
  display: inline-flex;
  align-items: center;
  gap: 4px;
  color: var(--color-text-secondary);
  white-space: nowrap;
}

.total-num {
  color: var(--color-text);
  font-family: var(--font-mono);
  font-size: 12px;
  font-weight: 600;
  font-variant-numeric: tabular-nums;
}

.total-sep {
  margin: 0 2px;
  color: var(--color-text-faint);
}

.controls {
  display: inline-flex;
  align-items: center;
  gap: 12px;
}

.size {
  display: inline-flex;
  align-items: center;
  gap: 7px;
  color: var(--color-text-secondary);
  white-space: nowrap;
}

.size-label {
  font-size: var(--font-size-sm);
}

.size-select {
  height: 30px;
  min-height: 30px;
  padding: 0 26px 0 10px;
  border: 1px solid var(--color-border-strong);
  border-radius: var(--radius-sm);
  background-color: var(--color-surface);
  background-position: right 7px center;
  background-size: 13px;
  color: var(--color-text);
  font-family: var(--font-mono);
  font-size: 12px;
  font-weight: 560;
  font-variant-numeric: tabular-nums;
  box-shadow: var(--shadow-sm);
}

.size-select:hover:not(:disabled) {
  border-color: var(--color-text-faint);
}

.divider {
  width: 1px;
  height: 16px;
  flex: none;
  background: var(--color-border-strong);
}

.pager {
  display: inline-flex;
  align-items: center;
  gap: 4px;
}

.page-numbers {
  display: inline-flex;
  align-items: center;
  gap: 2px;
}

.page-compact {
  display: none;
}

.page-btn {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  min-width: 30px;
  height: 30px;
  padding: 0 7px;
  border: 1px solid transparent;
  border-radius: var(--radius-sm);
  background: transparent;
  color: var(--color-text-secondary);
  font-family: var(--font-mono);
  font-size: 12px;
  font-weight: 560;
  font-variant-numeric: tabular-nums;
  cursor: pointer;
  user-select: none;
  transition:
    background-color 0.14s ease,
    border-color 0.14s ease,
    color 0.14s ease,
    box-shadow 0.14s ease;
}

.page-btn.nav-btn {
  padding: 0;
  border-color: var(--color-border-strong);
  background: var(--color-surface);
  color: var(--color-text-ink-2);
  box-shadow: var(--shadow-sm);
}

.page-btn.nav-btn:hover:not(:disabled) {
  border-color: var(--color-text-faint);
  color: var(--color-text);
}

.page-btn.nav-btn:disabled {
  border-color: var(--color-border);
  background: transparent;
  color: var(--color-text-faint);
  box-shadow: none;
  cursor: not-allowed;
}

.page-btn.num-btn:hover:not(.active) {
  background: var(--color-sunken);
  color: var(--color-text);
}

.page-btn.num-btn.active {
  border-color: var(--color-primary);
  background: var(--color-primary);
  color: var(--color-on-primary);
  font-weight: 640;
  box-shadow: var(--shadow-sm);
  cursor: default;
}

.page-ellipsis {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  min-width: 22px;
  height: 30px;
  color: var(--color-text-faint);
  font-family: var(--font-mono);
  font-size: 12px;
  user-select: none;
}

@media (max-width: 640px) {
  .paginator {
    gap: 10px;
  }

  .paginator.flush {
    padding: 10px 14px;
  }

  .controls {
    width: 100%;
    justify-content: space-between;
    gap: 8px;
  }

  .divider,
  .page-numbers {
    display: none;
  }

  .page-compact {
    display: inline-flex;
    align-items: center;
    gap: 4px;
    padding: 0 8px;
    color: var(--color-text-secondary);
    font-family: var(--font-mono);
    font-size: 12px;
    font-variant-numeric: tabular-nums;
    white-space: nowrap;
  }

  .compact-slash {
    color: var(--color-text-faint);
  }

  .size-select {
    height: 34px;
    min-height: 34px;
  }

  .page-btn {
    min-width: 34px;
    height: 34px;
  }
}
</style>
