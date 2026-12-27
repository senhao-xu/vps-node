<script setup lang="ts">
import { computed } from 'vue'
import type { Server } from '@/api/types'
import StatusBadge from '@/components/StatusBadge.vue'
import { formatDateTime } from '@/utils/format'

const props = defineProps<{ server: Server; detail?: boolean }>()
const labels = {
  applied: ['已同步', 'success'],
  pending: ['等待同步', 'warning'],
  unknown: ['等待上报', 'muted'],
  offline: ['同步中断', 'muted'],
  sync_error: ['同步失败', 'danger'],
  apply_error: ['应用失败', 'danger'],
  disabled: ['等待停用确认', 'warning'],
} as const
const badge = computed(() => {
  const s = props.server
  if (s.status === 'disabled' && s.agent_stopped) return ['代理已停用', 'muted'] as const
  return labels[s.config_status] ?? labels.unknown
})
const lastSync = computed(() => props.server.last_sync_at
  ? formatDateTime(new Date(props.server.last_sync_at * 1000).toISOString())
  : '—')
</script>

<template>
  <div :class="{ 'sync-detail': detail }">
    <StatusBadge
      :label="badge[0]"
      :tone="badge[1]"
      variant="tag"
    />
    <template v-if="detail">
      <span>面板 <strong class="mono">r{{ server.revision }}</strong></span>
      <span>Agent <strong class="mono">{{ server.applied_revision == null ? '—' : `r${server.applied_revision}` }}</strong></span>
      <span>上次同步 {{ lastSync }}</span>
      <span v-if="server.config_generation_mismatch">等待应用恢复后的配置</span>
      <span v-if="server.status === 'disabled' && !server.agent_stopped">请保持 Agent 在线，旧版需先升级才能确认停用</span>
      <span
        v-if="server.last_sync_error"
        class="failure"
      >{{ server.last_sync_error }}</span>
    </template>
  </div>
</template>

<style scoped>
.sync-detail {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: 8px 20px;
  color: var(--color-text-secondary);
  font-size: 13px;
}
.sync-detail strong { color: var(--color-text); }
.failure { color: var(--color-danger); overflow-wrap: anywhere; }
</style>
