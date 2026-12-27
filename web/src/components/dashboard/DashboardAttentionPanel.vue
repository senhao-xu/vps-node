<script setup lang="ts">
import { computed } from 'vue'
import { ChevronRight } from 'lucide-vue-next'
import type { AttentionEntry } from '@/composables/useServerFleet'
import type { SnapshotStatus } from '@/composables/useSnapshot'

const props = defineProps<{
  items: AttentionEntry[]
  serversStatus: SnapshotStatus
  usersStatus: SnapshotStatus
}>()

const emit = defineEmits<{ (e: 'retry'): void }>()

const statusText = {
  loading: '加载中',
  refreshing: '刷新中，显示上次数据',
  unavailable: '加载失败',
  stale: '刷新失败，显示上次数据',
  ready: '',
}
const sources = computed(() => [
  { label: '服务器', status: props.serversStatus },
  { label: '用户', status: props.usersStatus },
])
const complete = computed(() => sources.value.every(source => source.status === 'ready'))
const loading = computed(() => sources.value.some(source => source.status === 'loading' || source.status === 'refreshing'))
const canRetry = computed(() => sources.value.some(source => source.status === 'unavailable' || source.status === 'stale'))
const notices = computed(() => sources.value
  .filter(source => source.status !== 'ready')
  .map(source => source.label + statusText[source.status]))
const badgeTone = computed(() => {
  if (!props.items.length) return 'ok'
  return props.items.some(item => item.tone !== 'info') ? 'alert' : 'info'
})
</script>

<template>
  <aside
    class="card attention-card"
    aria-labelledby="attention-title"
  >
    <div class="attention-head">
      <h2
        id="attention-title"
        class="card-title"
      >
        需要关注
      </h2>
      <span
        v-if="complete || items.length"
        class="attention-badge mono"
        :class="badgeTone"
      >{{ items.length }}</span>
      <span class="attention-sub">{{ canRetry ? '数据不完整' : loading ? '正在汇总' : '自动汇总' }}</span>
    </div>

    <div
      v-if="!complete"
      class="attention-status"
      :class="{ warning: canRetry }"
      role="status"
    >
      <div>
        <div
          v-for="notice in notices"
          :key="notice"
        >
          {{ notice }}
        </div>
      </div>
      <button
        v-if="canRetry"
        class="btn secondary small"
        type="button"
        @click="emit('retry')"
      >
        重试
      </button>
    </div>
    <div
      v-if="loading && !items.length"
      class="attention-loading"
    >
      <span
        v-for="n in 3"
        :key="n"
        class="skeleton attention-skeleton"
      />
    </div>
    <div
      v-else-if="complete && items.length === 0"
      class="attention-empty"
    >
      一切正常 ✓
    </div>
    <div
      v-else-if="items.length"
      class="attention-list"
    >
      <RouterLink
        v-for="item in items"
        :key="item.id"
        :to="item.to"
        class="attention-row"
      >
        <span
          class="attention-ic"
          :class="item.tone"
        >
          <component
            :is="item.icon"
            :size="15"
            aria-hidden="true"
          />
        </span>
        <span class="attention-copy">
          <strong>{{ item.title }}</strong>
          <span>{{ item.detail }}</span>
        </span>
        <ChevronRight
          :size="15"
          class="attention-go"
          aria-hidden="true"
        />
      </RouterLink>
    </div>
  </aside>
</template>

<style scoped>
.attention-card {
  display: flex;
  flex-direction: column;
  padding: 0;
  overflow: hidden;
}

.attention-head {
  display: flex;
  align-items: center;
  gap: 8px;
  padding: 14px 16px 12px;
}

.attention-head .card-title {
  margin: 0;
}

.attention-badge {
  display: inline-flex;
  align-items: center;
  height: 20px;
  padding: 0 7px;
  border-radius: 5px;
  font-size: 11px;
  font-weight: 600;
}

.attention-badge.alert {
  background: var(--color-danger-soft);
  color: var(--color-danger);
}

.attention-badge.ok {
  background: var(--color-success-soft);
  color: var(--color-success);
}

.attention-badge.info {
  background: var(--color-info-soft);
  color: var(--color-info);
}

.attention-status {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
  padding: 10px 16px;
  font-size: 13px;
  color: var(--color-text-secondary);
}

.attention-status.warning {
  background: var(--color-warning-soft);
  color: var(--color-warning);
}

.attention-sub {
  margin-left: auto;
  font-size: 12px;
  color: var(--color-text-secondary);
}

.attention-loading {
  display: flex;
  flex-direction: column;
  gap: 8px;
  padding: 0 16px 16px;
}

.attention-skeleton {
  height: 44px;
}

.attention-empty {
  flex: 1;
  display: grid;
  place-items: center;
  min-height: 180px;
  padding: 24px 16px;
  border-top: 1px solid var(--color-border);
  text-align: center;
  color: var(--color-text-secondary);
  font-size: 13px;
}

.attention-row {
  display: flex;
  align-items: flex-start;
  gap: 11px;
  padding: 11px 16px;
  border-top: 1px solid var(--color-border);
  color: var(--color-text);
  transition: background-color 0.12s ease;
}

.attention-row:hover {
  background: var(--color-surface-muted);
  color: var(--color-text);
}

.attention-ic {
  display: grid;
  width: 28px;
  height: 28px;
  flex: none;
  place-items: center;
  border-radius: 7px;
}

.attention-ic.danger {
  background: var(--color-danger-soft);
  color: var(--color-danger);
}

.attention-ic.warning {
  background: var(--color-warning-soft);
  color: var(--color-warning);
}

.attention-ic.info {
  background: var(--color-info-soft);
  color: var(--color-info);
}

.attention-copy {
  flex: 1;
  min-width: 0;
  display: flex;
  flex-direction: column;
  gap: 2px;
}

.attention-copy strong {
  font-size: 13px;
  font-weight: 600;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.attention-copy span {
  font-size: 12px;
  color: var(--color-text-secondary);
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.attention-go {
  flex: none;
  align-self: center;
  color: var(--color-text-faint);
}
</style>
