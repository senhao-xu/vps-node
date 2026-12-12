<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { RouterLink } from 'vue-router'
import { putUserGroups } from '@/api/groups'
import { errorMessage } from '@/api/http'
import type { Group } from '@/api/types'
import ErrorBanner from '@/components/ErrorBanner.vue'
import LoadingSpinner from '@/components/ui/LoadingSpinner.vue'
import { trafficResetModeLabel } from '@/utils/labels'
import { formatBytes } from '@/utils/format'

const props = defineProps<{
  userId: number
  groups: Group[]
  groupIds: number[]
}>()

const emit = defineEmits<{
  (e: 'saved', groupIds: number[]): void
}>()

const selected = ref<number[]>([])
const saving = ref(false)
const error = ref('')

watch(
  () => [props.userId, props.groupIds] as const,
  () => {
    selected.value = [...props.groupIds]
    error.value = ''
  },
  { immediate: true },
)

const dirty = computed(
  () => [...selected.value].sort().join(',') !== [...props.groupIds].sort().join(','),
)

function toggle(id: number, checked: boolean) {
  selected.value = checked ? [id] : []
}

function trafficSummary(group: Group): string {
  const parts: string[] = []
  parts.push(group.transfer_enable > 0 ? formatBytes(group.transfer_enable) : '不限流量')
  if (group.traffic_reset_mode !== 'none') parts.push(trafficResetModeLabel(group.traffic_reset_mode))
  if (group.speed_limit > 0) parts.push(`${group.speed_limit} Mbps`)
  if (group.device_limit > 0) parts.push(`${group.device_limit} 设备`)
  return parts.join(' · ')
}

async function save() {
  const userId = props.userId
  if (!userId || !dirty.value) return
  saving.value = true
  error.value = ''
  try {
    const result = await putUserGroups(userId, selected.value)
    if (userId !== props.userId) return
    emit('saved', result.group_ids)
  } catch (err) {
    error.value = errorMessage(err)
  } finally {
    saving.value = false
  }
}
</script>

<template>
  <div class="card">
    <div class="card-head">
      <div class="head-title">
        <h2 class="card-title">
          权限组
        </h2>
        <span class="count-badge">{{ selected.length }} / {{ groups.length }}</span>
      </div>
      <div class="card-head-actions">
        <button
          type="button"
          class="btn small"
          :class="{ 'is-loading': saving }"
          :disabled="!dirty || saving"
          :title="dirty ? '' : '勾选变化后可保存'"
          @click="save"
        >
          <LoadingSpinner
            v-if="saving"
            size="sm"
          />
          保存权限组
        </button>
      </div>
    </div>
    <p class="text-secondary tip">
      用户最多属于一个权限组；选择「跟随权限组」的成员自动继承组内节点与流量模板，并与下方的单独授权取并集。
    </p>
    <ErrorBanner
      :message="error"
      @dismiss="error = ''"
    />
    <div
      v-if="groups.length === 0"
      class="empty-tip text-secondary"
    >
      还没有权限组，<RouterLink to="/groups">
        去创建
      </RouterLink>
    </div>
    <div
      v-else
      class="group-list"
    >
      <label
        v-for="group in groups"
        :key="group.id"
        class="group-item"
        :class="{ checked: selected.includes(group.id) }"
      >
        <input
          type="radio"
          name="user-group"
          :checked="selected.includes(group.id)"
          @change="toggle(group.id, ($event.target as HTMLInputElement).checked)"
        >
        <span
          class="name"
          :title="group.description || group.name"
        >{{ group.name }}</span>
        <span class="meta chip">{{ group.node_ids.length }} 节点</span>
        <span
          v-if="group.custom_node_ids.length > 0"
          class="meta chip"
        >{{ group.custom_node_ids.length }} 自定义</span>
        <span
          class="meta chip template-chip"
          :title="trafficSummary(group)"
        >{{ trafficSummary(group) }}</span>
      </label>
    </div>
  </div>
</template>

<style scoped>
.head-title {
  display: inline-flex;
  align-items: center;
  gap: 8px;
}

.tip {
  margin: 8px 0 14px;
  font-size: 12px;
}

.empty-tip {
  font-size: 13px;
}

.group-list {
  display: grid;
  grid-template-columns: repeat(auto-fill, minmax(240px, 1fr));
  gap: var(--spacing-sm);
}

.group-item {
  display: flex;
  align-items: center;
  gap: var(--spacing-sm);
  min-width: 0;
  padding: 10px 12px;
  border: 1px solid var(--color-border);
  border-radius: var(--radius-md);
  background: var(--color-surface);
  cursor: pointer;
  transition: border-color 0.14s ease, background-color 0.14s ease;
}

.group-item:hover {
  border-color: var(--color-border-strong);
}

.group-item.checked {
  border-color: var(--color-primary);
  background: var(--color-surface-muted);
}

.group-item input {
  flex: none;
  accent-color: var(--color-primary);
}

.group-item .name {
  flex: 1;
  min-width: 0;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
  font-weight: 500;
}

.group-item .meta {
  white-space: nowrap;
}

.template-chip {
  max-width: 180px;
  overflow: hidden;
  text-overflow: ellipsis;
}
</style>
