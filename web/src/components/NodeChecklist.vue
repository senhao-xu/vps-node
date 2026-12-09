<script setup lang="ts">
import { computed } from 'vue'
import type { NodeBrief, Server } from '@/api/types'
import { protocolClass, protocolShortLabel, regionCode } from '@/utils/avatar'
import { nodeStatusInfo, serverStatusInfo } from '@/utils/labels'

const props = defineProps<{
  nodes: NodeBrief[]
  servers: Server[]
  modelValue: number[]
  variant?: 'grid' | 'list'
  /** Node ids granted through permission groups: shown checked and locked. */
  inheritedIds?: number[]
  /** Allow selecting disabled nodes (used for group pre-provisioning). */
  allowDisabled?: boolean
}>()

const emit = defineEmits<{
  (e: 'update:modelValue', value: number[]): void
}>()

const groups = computed(() => {
  const serverMap = new Map(props.servers.map((s) => [s.id, s]))
  const map = new Map<
    number,
    { serverId: number; serverName: string; region: string; status: Server['status']; nodes: NodeBrief[] }
  >()
  for (const node of props.nodes) {
    let group = map.get(node.server_id)
    if (!group) {
      const srv = serverMap.get(node.server_id)
      group = {
        serverId: node.server_id,
        serverName: srv?.name ?? `Server #${node.server_id}`,
        region: srv?.region ?? '',
        status: srv?.status ?? 'active',
        nodes: [],
      }
      map.set(node.server_id, group)
    }
    group.nodes.push(node)
  }
  return [...map.values()]
})

function isSelected(node: NodeBrief): boolean {
  return props.modelValue.includes(node.id)
}

/** Granted through a permission group; the「权限组」label shows even when the node is also directly selected. */
function inGroup(node: NodeBrief): boolean {
  return props.inheritedIds?.includes(node.id) ?? false
}

/** Inherited-only: granted by a group and not directly selected (dashed + locked). */
function isInherited(node: NodeBrief): boolean {
  return inGroup(node) && !isSelected(node)
}

function selectable(node: NodeBrief): boolean {
  return Boolean(props.allowDisabled) || node.status === 'active'
}

function toggle(node: NodeBrief, checked: boolean) {
  if (isInherited(node)) return
  if (checked && !selectable(node)) return
  const next = checked
    ? [...props.modelValue, node.id]
    : props.modelValue.filter((id) => id !== node.id)
  emit('update:modelValue', next)
}

function groupSelectedCount(nodes: NodeBrief[]): number {
  return nodes.filter((n) => isSelected(n) || isInherited(n)).length
}
</script>

<template>
  <div class="node-checklist">
    <div
      v-if="groups.length === 0"
      class="empty-tip"
    >
      暂无节点，请先创建节点
    </div>
    <div
      v-for="group in groups"
      :key="group.serverId"
      class="auth-group"
    >
      <div class="auth-group-head">
        <span class="flag-badge">{{ regionCode(group.region, group.serverName) }}</span>
        <span class="group-name">{{ group.serverName }}</span>
        <i
          class="status-dot"
          :class="serverStatusInfo(group.status).tone"
        />
        <span class="group-count mono">{{ groupSelectedCount(group.nodes) }} / {{ group.nodes.length }}</span>
      </div>
      <div class="auth-items">
        <label
          v-for="node in group.nodes"
          :key="node.id"
          class="nchip"
          :class="{
            on: isSelected(node),
            inherited: isInherited(node),
            dis: !selectable(node) && !isSelected(node) && !isInherited(node),
          }"
          :title="isInherited(node) ? '来自权限组，需在权限组中修改' : undefined"
        >
          <input
            type="checkbox"
            class="nchip-input"
            :checked="isSelected(node) || isInherited(node)"
            :disabled="isInherited(node) || (!selectable(node) && !isSelected(node))"
            @change="toggle(node, ($event.target as HTMLInputElement).checked)"
          >
          <span
            class="nchip-box"
            aria-hidden="true"
          />
          <span class="nchip-name">{{ node.name }}</span>
          <span :class="protocolClass(node.protocol)">{{ protocolShortLabel(node.protocol) }}</span>
          <span
            v-if="inGroup(node)"
            class="inherit-note"
          >权限组</span>
          <span
            v-if="node.status !== 'active'"
            class="dis-note"
          >{{ nodeStatusInfo(node.status).label }}</span>
        </label>
      </div>
    </div>
  </div>
</template>

<style scoped>
.node-checklist {
  display: flex;
  flex-direction: column;
  gap: 10px;
}

.auth-group {
  border: 1px solid var(--color-border);
  border-radius: 9px;
  overflow: hidden;
}

.auth-group-head {
  display: flex;
  align-items: center;
  gap: 8px;
  padding: 8px 12px;
  background: var(--color-surface-muted);
  font-size: 12.5px;
  font-weight: 600;
}

.group-name {
  min-width: 0;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.group-count {
  margin-left: auto;
  font-size: 11.5px;
  font-weight: 500;
  color: var(--color-text-secondary);
}

.auth-items {
  display: flex;
  flex-wrap: wrap;
  gap: 8px;
  padding: 10px 12px;
  background: var(--color-surface);
}

.nchip {
  position: relative;
  display: inline-flex;
  align-items: center;
  gap: 7px;
  padding: 6px 10px 6px 8px;
  border: 1px solid var(--color-border-strong);
  border-radius: var(--radius-md);
  background: var(--color-surface);
  font-size: 12.5px;
  cursor: pointer;
  user-select: none;
  transition: border-color 0.12s ease, background-color 0.12s ease;
}

.nchip:hover:not(.dis) {
  border-color: var(--color-text-faint);
}

.nchip.on {
  border-color: var(--color-primary);
  background: var(--color-surface-muted);
}

.nchip.dis {
  opacity: 0.48;
  cursor: not-allowed;
}

.nchip-input {
  position: absolute;
  opacity: 0;
  width: 0;
  height: 0;
}

.nchip-box {
  width: 15px;
  height: 15px;
  flex: none;
  border-radius: 4px;
  border: 1.5px solid var(--color-border-strong);
  display: grid;
  place-items: center;
  transition: background-color 0.12s ease, border-color 0.12s ease;
}

.nchip.on .nchip-box {
  background: var(--color-primary);
  border-color: var(--color-primary);
}

.nchip.on .nchip-box::after {
  content: '';
  width: 7px;
  height: 4px;
  border: 2px solid var(--color-on-primary);
  border-top: 0;
  border-right: 0;
  transform: rotate(-45deg) translate(1px, -1px);
}

.nchip.inherited {
  border-style: dashed;
  border-color: var(--color-primary);
  cursor: default;
}

.nchip.inherited .nchip-box {
  background: var(--color-text-faint);
  border-color: var(--color-text-faint);
}

.nchip.inherited .nchip-box::after {
  content: '';
  width: 7px;
  height: 4px;
  border: 2px solid var(--color-on-primary);
  border-top: 0;
  border-right: 0;
  transform: rotate(-45deg) translate(1px, -1px);
}

.inherit-note {
  font-size: 11px;
  color: var(--color-primary);
}

.nchip-name {
  font-weight: 540;
}

.dis-note {
  font-size: 11px;
  color: var(--color-text-secondary);
}
</style>
