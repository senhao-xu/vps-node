<script setup lang="ts">
import EmptyState from '@/components/ui/EmptyState.vue'

export interface RankListItem {
  key: string | number
  name: string
  sub?: string
  value: string
  percent: number
  uploadRatio?: number
  to?: string
  avatarText?: string
  avatarBg?: string
}

const props = withDefaults(
  defineProps<{
    items: RankListItem[]
    loading?: boolean
    emptyText?: string
    skeletonRows?: number
    barTone?: 'accent' | 'split'
  }>(),
  {
    loading: false,
    emptyText: '暂无数据',
    skeletonRows: 5,
    barTone: 'split',
  },
)

const emit = defineEmits<{
  (e: 'select', item: RankListItem): void
}>()

function clamp(v: number): number {
  if (!Number.isFinite(v)) return 0
  return Math.min(100, Math.max(0, v))
}
</script>

<template>
  <div
    v-if="props.loading && props.items.length === 0"
    class="rank-loading"
    role="status"
    aria-label="正在加载排行数据"
  >
    <span
      v-for="n in props.skeletonRows"
      :key="n"
      class="skeleton rank-skeleton"
    />
  </div>
  <div
    v-else-if="props.items.length === 0"
    class="rank-empty"
  >
    <EmptyState :title="props.emptyText" />
  </div>
  <ol
    v-else
    class="rank-list"
  >
    <li
      v-for="(item, index) in props.items"
      :key="item.key"
      class="rank-item"
      :class="{ clickable: Boolean(item.to) }"
      @click="emit('select', item)"
    >
      <span
        class="rank-idx mono"
        aria-hidden="true"
      >{{ String(index + 1).padStart(2, '0') }}</span>
      <div class="rank-body">
        <div class="rank-head">
          <span
            v-if="item.avatarText"
            class="rank-avatar"
            :style="item.avatarBg ? { background: item.avatarBg } : undefined"
          >{{ item.avatarText }}</span>
          <span class="rank-name">{{ item.name }}</span>
          <span
            v-if="item.sub"
            class="rank-sub"
          >{{ item.sub }}</span>
        </div>
        <div class="rank-track">
          <div
            v-if="props.barTone === 'split' && item.uploadRatio !== undefined"
            class="rank-split"
            :style="{ width: `${Math.max(4, clamp(item.percent))}%` }"
          >
            <i
              class="split-down"
              :style="{ width: `${100 - clamp(item.uploadRatio)}%` }"
            />
            <i
              class="split-up"
              :style="{ width: `${clamp(item.uploadRatio)}%` }"
            />
          </div>
          <div
            v-else
            class="rank-fill"
            :style="{ width: `${Math.max(4, clamp(item.percent))}%` }"
          />
        </div>
      </div>
      <span class="rank-value mono">{{ item.value }}</span>
    </li>
  </ol>
</template>

<style scoped>
.rank-loading {
  display: flex;
  flex-direction: column;
  gap: 8px;
}

.rank-skeleton {
  display: block;
  width: 100%;
  height: 36px;
}

.rank-empty {
  flex: 1;
  display: grid;
  place-items: center;
  min-height: 120px;
}

.rank-list {
  display: flex;
  flex-direction: column;
  margin: 0;
  padding: 0;
  list-style: none;
}

.rank-item {
  display: grid;
  grid-template-columns: 22px minmax(0, 1fr) auto;
  gap: 10px;
  align-items: center;
  padding: 8px 4px;
  border-bottom: 1px dashed var(--color-border);
  transition: background-color 0.12s ease;
}

.rank-item:last-child {
  border-bottom: 0;
}

.rank-item.clickable {
  cursor: pointer;
  border-radius: var(--radius-sm);
}

.rank-item.clickable:hover {
  background: var(--color-surface-muted);
}

.rank-idx {
  font-size: 11px;
  color: var(--color-text-faint);
}

.rank-body {
  min-width: 0;
  display: flex;
  flex-direction: column;
  gap: 5px;
}

.rank-head {
  display: flex;
  align-items: center;
  gap: 6px;
  min-width: 0;
}

.rank-avatar {
  display: inline-grid;
  place-items: center;
  flex: none;
  width: 18px;
  height: 18px;
  border-radius: var(--radius-full);
  background: var(--color-primary);
  color: var(--color-on-accent);
  font-size: 9px;
  font-weight: 700;
  line-height: 1;
}

.rank-name {
  overflow: hidden;
  font-size: 12.5px;
  font-weight: 560;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.rank-sub {
  overflow: hidden;
  font-size: 11px;
  color: var(--color-text-secondary);
  text-overflow: ellipsis;
  white-space: nowrap;
}

.rank-track {
  height: 5px;
  border-radius: var(--radius-full);
  background: var(--color-sunken);
  overflow: hidden;
}

.rank-split {
  display: flex;
  height: 100%;
  border-radius: var(--radius-full);
  overflow: hidden;
}

.split-down {
  display: block;
  height: 100%;
  background: var(--color-chart-down);
}

.split-up {
  display: block;
  height: 100%;
  background: var(--color-chart-up);
}

.rank-fill {
  height: 100%;
  border-radius: var(--radius-full);
  background: var(--color-accent);
}

.rank-value {
  font-size: 12px;
  font-weight: 560;
  color: var(--color-text);
  text-align: right;
  white-space: nowrap;
}
</style>
