<script setup lang="ts" generic="T extends Record<string, unknown>">
import { computed } from 'vue'
import { ArrowDown, ArrowUp, ArrowUpDown, Inbox } from 'lucide-vue-next'

export interface Column {
  key: string
  label: string
  align?: 'left' | 'right' | 'center'
  width?: string
  sortable?: boolean
  divider?: boolean
}

const props = withDefaults(
  defineProps<{
    columns: Column[]
    rows: T[]
    rowKey: (row: T) => string | number
    loading?: boolean
    selectable?: boolean
    canSelect?: (row: T) => boolean
    selected?: Array<string | number>
    sortKey?: string
    sortDir?: 'asc' | 'desc'
    skeletonRows?: number
    totalCount?: number
    bordered?: boolean
    clickable?: boolean
    /** Rows accept reorder drops; render a `draggable="true"` handle in a cell slot so plain clicks are never swallowed by dragstart. */
    draggable?: boolean
    minWidth?: string
    maxHeight?: string
    ariaLabel?: string
  }>(),
  {
    loading: false,
    selectable: false,
    canSelect: undefined,
    draggable: false,
    selected: () => [],
    sortKey: undefined,
    sortDir: undefined,
    skeletonRows: 5,
    totalCount: undefined,
    bordered: true,
    clickable: false,
    minWidth: undefined,
    maxHeight: undefined,
    ariaLabel: '数据表格',
  },
)

const emit = defineEmits<{
  (e: 'update:selected', keys: Array<string | number>): void
  (e: 'sort', key: string): void
  (e: 'row-click', row: T, index: number): void
  (e: 'row-drop', from: T, to: T): void
}>()

defineSlots<{
  [K in `cell-${string}`]?: (props: { row: T; index: number }) => unknown
} & {
  empty?: () => unknown
  'row-extra'?: (props: { row: T; index: number; colspan: number }) => unknown
}>()

let draggingRow: T | null = null
function startDrag(row: T, event: { dataTransfer: { effectAllowed: string } | null }) {
  draggingRow = row
  if (event.dataTransfer) event.dataTransfer.effectAllowed = 'move'
}
function dropRow(row: T) {
  if (draggingRow && props.rowKey(draggingRow) !== props.rowKey(row)) emit('row-drop', draggingRow, row)
  draggingRow = null
}

const columnSpan = computed(() => props.columns.length + (props.selectable ? 1 : 0))

const selectedSet = computed(() => new Set(props.selected))
const rowKeys = computed(() => props.rows.filter((row) => props.canSelect?.(row) ?? true).map(props.rowKey))
const allSelected = computed(
  () => rowKeys.value.length > 0 && rowKeys.value.every((key) => selectedSet.value.has(key)),
)
const someSelected = computed(
  () => !allSelected.value && rowKeys.value.some((key) => selectedSet.value.has(key)),
)

function toggleAll(checked: boolean) {
  const next = new Set(props.selected)
  for (const key of rowKeys.value) {
    if (checked) next.add(key)
    else next.delete(key)
  }
  emit('update:selected', Array.from(next))
}

function toggleRow(key: string | number, checked: boolean) {
  const next = new Set(props.selected)
  if (checked) next.add(key)
  else next.delete(key)
  emit('update:selected', Array.from(next))
}

function alignStyle(column: Column): Record<string, string> {
  return column.align ? { textAlign: column.align } : {}
}

function ariaSort(column: Column): 'ascending' | 'descending' | undefined {
  if (!column.sortable || props.sortKey !== column.key) return undefined
  return props.sortDir === 'desc' ? 'descending' : 'ascending'
}

const boxStyle = computed(() =>
  props.maxHeight ? { maxHeight: props.maxHeight } : undefined,
)

const tableStyle = computed(() =>
  props.minWidth && (props.loading || props.rows.length > 0)
    ? { minWidth: props.minWidth }
    : undefined,
)

function display(value: unknown): string {
  if (value === null || value === undefined || value === '') return '—'
  return String(value)
}
</script>

<template>
  <div
    class="table-box"
    :class="{ plain: !props.bordered, scrollable: Boolean(props.maxHeight) }"
    :style="boxStyle"
    role="region"
    tabindex="0"
    :aria-label="props.ariaLabel"
  >
    <span
      v-if="props.columns.length >= 4 && (props.rows.length > 0 || props.loading)"
      class="table-scroll-hint"
    >左右滑动查看完整表格</span>
    <table
      class="data-table"
      :class="{ empty: !props.loading && props.rows.length === 0, compact: props.columns.length <= 3 }"
      :style="tableStyle"
    >
      <thead v-if="props.rows.length > 0 || props.loading">
        <tr>
          <th
            v-if="props.selectable"
            class="select-cell"
          >
            <input
              type="checkbox"
              aria-label="全选"
              :disabled="!rowKeys.length"
              :checked="allSelected"
              :indeterminate="someSelected"
              @change="toggleAll(($event.target as HTMLInputElement).checked)"
            >
          </th>
          <th
            v-for="column in props.columns"
            :key="column.key"
            :class="{ 'col-divider': column.divider }"
            :style="{ ...alignStyle(column), width: column.width }"
            :aria-sort="ariaSort(column)"
          >
            <button
              v-if="column.sortable"
              type="button"
              class="th-sort"
              :class="{ active: props.sortKey === column.key }"
              @click="emit('sort', column.key)"
            >
              <span>{{ column.label }}</span>
              <ArrowUp
                v-if="props.sortKey === column.key && props.sortDir === 'asc'"
                :size="13"
              />
              <ArrowDown
                v-else-if="props.sortKey === column.key"
                :size="13"
              />
              <ArrowUpDown
                v-else
                :size="13"
                class="sort-idle"
              />
            </button>
            <template v-else>
              {{ column.label }}
            </template>
          </th>
        </tr>
      </thead>
      <tbody>
        <template v-if="props.loading && props.rows.length === 0">
          <tr
            v-for="n in props.skeletonRows"
            :key="`skeleton-${n}`"
            class="skeleton-row"
          >
            <td
              v-if="props.selectable"
              class="select-cell"
            >
              <span class="skeleton skeleton-box" />
            </td>
            <td
              v-for="column in props.columns"
              :key="column.key"
              :style="alignStyle(column)"
            >
              <span class="skeleton skeleton-line" />
            </td>
          </tr>
        </template>
        <template v-else-if="props.rows.length === 0">
          <tr>
            <td
              :colspan="columnSpan"
              class="empty-cell"
            >
              <div class="table-empty">
                <Inbox
                  :size="22"
                  aria-hidden="true"
                />
                <p>
                  <slot name="empty">
                    暂无数据
                  </slot>
                </p>
              </div>
            </td>
          </tr>
        </template>
        <template v-else>
          <template
            v-for="(row, index) in props.rows"
            :key="props.rowKey(row)"
          >
            <tr
              :class="{
                selected: props.selectable && selectedSet.has(props.rowKey(row)),
                clickable: props.clickable,
              }"
              @dragstart="props.draggable && startDrag(row, $event)"
              @dragover="props.draggable && $event.preventDefault()"
              @drop="props.draggable && dropRow(row)"
              @dragend="draggingRow = null"
              @click="emit('row-click', row, index)"
            >
              <td
                v-if="props.selectable"
                class="select-cell"
              >
                <input
                  type="checkbox"
                  aria-label="选择行"
                  :disabled="props.canSelect && !props.canSelect(row)"
                  :checked="selectedSet.has(props.rowKey(row))"
                  @click.stop
                  @change="toggleRow(props.rowKey(row), ($event.target as HTMLInputElement).checked)"
                >
              </td>
              <td
                v-for="column in props.columns"
                :key="column.key"
                :class="{ 'col-divider': column.divider }"
                :style="alignStyle(column)"
              >
                <slot
                  :name="`cell-${column.key}`"
                  :row="row"
                  :index="index"
                >
                  {{ display(row[column.key]) }}
                </slot>
              </td>
            </tr>
            <slot
              name="row-extra"
              :row="row"
              :index="index"
              :colspan="columnSpan"
            />
          </template>
        </template>
      </tbody>
    </table>
  </div>
</template>

<style scoped>
.table-box {
  overflow-x: auto;
  border: 1px solid var(--color-border);
  border-radius: var(--radius-lg);
  background: var(--color-surface);
  box-shadow: var(--shadow-card);
  scrollbar-color: var(--color-border-strong) transparent;
}

.table-box.plain {
  border: none;
  border-radius: 0;
  box-shadow: none;
}

.table-box.scrollable {
  overflow: auto;
  overscroll-behavior: contain;
}

.table-box.scrollable .data-table thead th {
  position: sticky;
  top: 0;
  z-index: 1;
}

.table-box:focus-visible {
  box-shadow: inset 0 0 0 2px var(--color-focus-ring);
  outline: none;
}

.data-table {
  width: 100%;
  min-width: 720px;
  border-collapse: separate;
  border-spacing: 0;
  font-size: var(--font-size-md);
  font-variant-numeric: tabular-nums;
}

.data-table.empty,
.data-table.compact {
  min-width: 0;
}

.table-scroll-hint {
  display: none;
}

.data-table th,
.data-table td {
  border-bottom: 1px solid var(--color-border);
  text-align: left;
  vertical-align: middle;
}

.data-table th {
  height: 36px;
  padding: 0 14px;
  background: var(--color-surface-muted);
  color: var(--color-text-secondary);
  font-size: 11.5px;
  font-weight: 560;
  white-space: nowrap;
}

.data-table td {
  padding: 10px 14px;
}

.data-table .col-divider {
  border-left: 1px solid var(--color-border);
}

.data-table tbody tr {
  transition: background-color 0.12s ease;
}

.data-table tbody tr.clickable {
  cursor: pointer;
}

.data-table tbody tr:hover {
  background: var(--color-surface-muted);
}

.data-table tbody tr.selected {
  background: var(--color-sunken);
}

.data-table tbody tr.selected td:first-child {
  box-shadow: inset 3px 0 0 var(--color-accent);
}

.data-table tbody tr:last-child td {
  border-bottom: none;
}

.select-cell {
  width: 40px;
  padding-right: 0;
}

.select-cell input {
  width: 15px;
  height: 15px;
  accent-color: var(--color-primary);
  cursor: pointer;
  vertical-align: middle;
}

.th-sort {
  display: inline-flex;
  min-height: 36px;
  align-items: center;
  gap: 4px;
  padding: 0;
  border: none;
  background: none;
  color: inherit;
  font: inherit;
  cursor: pointer;
}

.th-sort:hover,
.th-sort.active {
  color: var(--color-text);
}

.sort-idle {
  opacity: 0.45;
}

.empty-cell {
  text-align: center;
}

.table-empty {
  display: flex;
  min-height: 84px;
  flex-direction: column;
  align-items: center;
  justify-content: center;
  gap: 6px;
  padding: 24px var(--spacing-md);
  color: var(--color-text-secondary);
}

.table-empty svg {
  color: var(--color-text-faint);
}

.table-empty p {
  margin: 0;
  color: var(--color-text-secondary);
  font-size: var(--font-size-sm);
}

.skeleton-row td {
  border-bottom: 1px solid var(--color-border);
}

.skeleton-line {
  display: block;
  width: 70%;
  max-width: 140px;
  height: 12px;
}

.skeleton-box {
  display: block;
  width: 15px;
  height: 15px;
}

@media (max-width: 700px) {
  .table-scroll-hint {
    display: block;
    width: max-content;
    padding: 8px 14px;
    color: var(--color-text-secondary);
    font-size: var(--font-size-xs);
  }
}
</style>
