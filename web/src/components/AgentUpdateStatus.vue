<script setup lang="ts">
import { computed } from 'vue'
import type { AgentUpdateState, Server } from '@/api/types'
import StatusBadge from '@/components/StatusBadge.vue'
import { agentPanelVersionMismatch, type StatusInfo } from '@/utils/labels'

const props = defineProps<{ server: Server }>()
defineEmits<{ (event: 'update'): void }>()

const statuses: Record<AgentUpdateState, StatusInfo> = {
  queued: { label: '排队中', tone: 'muted' },
  downloading: { label: '下载中', tone: 'primary' },
  restarting: { label: '校验与重启中', tone: 'primary' },
  success: { label: '更新成功', tone: 'success' },
  failed: { label: '更新失败', tone: 'danger' },
  rolled_back: { label: '已回滚', tone: 'warning' },
  cancelled: { label: '已取消', tone: 'muted' },
}
const update = computed(() => props.server.agent_update)
const action = computed(() => ['failed', 'rolled_back', 'cancelled'].includes(update.value?.state ?? '') ? '重试' : '更新')
</script>

<template>
  <div class="agent-update">
    <span
      class="mono"
      :title="update?.reason"
    >{{ server.agent_version || '—' }}</span>
    <StatusBadge
      v-if="update?.state"
      variant="tag"
      v-bind="statuses[update.state]"
    />
    <button
      v-if="update?.eligible"
      class="btn link"
      type="button"
      :aria-label="`${action} ${server.name} 的 Agent`"
      @click.stop="$emit('update')"
    >
      {{ action }}
    </button>
    <small
      v-if="update?.error || (!update?.state && update?.reason && agentPanelVersionMismatch(server.agent_version, server.panel_version))"
      class="text-secondary"
    >{{ update?.error || update?.reason }}</small>
  </div>
</template>

<style scoped>
.agent-update {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: 4px 8px;
  font-size: 12px;
  white-space: normal;
  overflow-wrap: anywhere;
}

.agent-update small {
  flex-basis: 100%;
}
</style>
