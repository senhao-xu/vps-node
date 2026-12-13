<script setup lang="ts">
import { Link2, Pencil, Plus, QrCode, Trash2, Users } from 'lucide-vue-next'
import type { NodeBrief } from '@/api/types'
import DataTable, { type Column } from '@/components/DataTable.vue'
import ToggleSwitch from '@/components/ui/ToggleSwitch.vue'
import { protocolClass, protocolShortLabel } from '@/utils/avatar'

defineProps<{
  nodes: NodeBrief[]
  loading: boolean
  updatingId: number | null
}>()

defineEmits<{
  (e: 'create'): void
  (e: 'toggle', node: NodeBrief): void
  (e: 'share', node: NodeBrief): void
  (e: 'auth', node: NodeBrief): void
  (e: 'edit', node: NodeBrief): void
  (e: 'remove', node: NodeBrief): void
}>()

const nodeColumns: Column[] = [
  { key: 'name', label: '节点名称' },
  { key: 'protocol', label: '协议', width: '100px' },
  { key: 'port', label: '端口', width: '80px' },
  { key: 'rate', label: '倍率', width: '70px' },
  { key: 'tags', label: '标签' },
  { key: 'status', label: '启用', width: '70px' },
  { key: 'actions', label: '', align: 'right', width: '190px' },
]

function chainLabel(row: NodeBrief): string {
  if (row.chain_node) return `${row.chain_node.server_name} · ${row.chain_node.name}`
  if (row.chain_custom_node_name) return `自定义 · ${row.chain_custom_node_name}`
  if (row.chain_warp_name) return `WARP · ${row.chain_warp_name}`
  return ''
}
</script>

<template>
  <div>
    <div class="table-toolbar">
      <span class="text-secondary">该服务器承载的 sing-box inbound；修改后配置版本自动 +1，Agent 下次轮询生效。</span>
      <div class="toolbar-spacer" />
      <button
        type="button"
        class="btn"
        @click="$emit('create')"
      >
        <Plus :size="14" />
        添加节点
      </button>
    </div>

    <DataTable
      :columns="nodeColumns"
      :rows="nodes"
      :row-key="(row) => row.id"
      :loading="loading"
      aria-label="服务器节点列表"
    >
      <template #cell-name="{ row }">
        <div class="node-name-col">
          <strong>{{ row.name }}</strong>
          <span
            v-if="chainLabel(row)"
            class="chain-meta"
          >
            <Link2 :size="12" />
            链式 → {{ chainLabel(row) }}
          </span>
        </div>
      </template>
      <template #cell-protocol="{ row }">
        <span :class="protocolClass(row.protocol)">{{ protocolShortLabel(row.protocol) }}</span>
      </template>
      <template #cell-port="{ row }">
        <span class="mono">{{ row.port }}</span>
      </template>
      <template #cell-rate="{ row }">
        <span class="num">{{ row.rate }}×</span>
      </template>
      <template #cell-tags="{ row }">
        <div
          v-if="row.tags.length > 0"
          class="tag-list"
        >
          <span
            v-for="tag in row.tags"
            :key="tag"
            class="chip"
          >{{ tag }}</span>
        </div>
        <span
          v-else
          class="text-faint"
        >—</span>
      </template>
      <template #cell-status="{ row }">
        <ToggleSwitch
          :model-value="row.status === 'active'"
          :disabled="updatingId === row.id"
          :label="`${row.status === 'active' ? '停用' : '启用'}节点 ${row.name}`"
          @update:model-value="$emit('toggle', row)"
        />
      </template>
      <template #cell-actions="{ row }">
        <div class="row-actions">
          <button
            type="button"
            class="btn ghost small"
            @click="$emit('share', row)"
          >
            <QrCode :size="13" />
            分享
          </button>
          <button
            type="button"
            class="btn ghost small"
            @click="$emit('auth', row)"
          >
            <Users :size="13" />
            授权
          </button>
          <button
            type="button"
            class="icon-btn"
            title="编辑"
            aria-label="编辑节点"
            @click="$emit('edit', row)"
          >
            <Pencil :size="14" />
          </button>
          <button
            type="button"
            class="icon-btn danger"
            title="删除"
            aria-label="删除节点"
            @click="$emit('remove', row)"
          >
            <Trash2 :size="14" />
          </button>
        </div>
      </template>
      <template #empty>
        该服务器还没有节点，点击右上角添加
      </template>
    </DataTable>
  </div>
</template>

<style scoped>
/* Nodes tab */
.node-name-col {
  display: flex;
  flex-direction: column;
  gap: 2px;
}

.chain-meta {
  display: inline-flex;
  align-items: center;
  gap: 4px;
  font-size: 11.5px;
  color: var(--color-badge-purple);
}

.tag-list {
  display: flex;
  gap: 4px;
  flex-wrap: wrap;
}

.row-actions {
  display: inline-flex;
  align-items: center;
  justify-content: flex-end;
  gap: 4px;
}

.icon-btn {
  display: inline-grid;
  width: 26px;
  height: 26px;
  place-items: center;
  border: 0;
  border-radius: 6px;
  background: transparent;
  color: var(--color-text-secondary);
  cursor: pointer;
}

.icon-btn:hover {
  background: var(--color-sunken);
  color: var(--color-text);
}

.icon-btn.danger:hover {
  background: var(--color-danger-soft);
  color: var(--color-danger);
}
</style>
