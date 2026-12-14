<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { getUserNodes, putUserNodes } from '@/api/users'
import { getUserCustomNodes, putUserCustomNodes } from '@/api/customNodes'
import { errorMessage } from '@/api/http'
import type { CustomNode, CustomNodeEntrySelection, NodeBrief, Server } from '@/api/types'
import ErrorBanner from '@/components/ErrorBanner.vue'
import LoadingSpinner from '@/components/ui/LoadingSpinner.vue'
import NodeChecklist from '@/components/NodeChecklist.vue'
import CustomNodeEntryPickerDialog from '@/components/user/CustomNodeEntryPickerDialog.vue'
import { customNodeSourceLabel } from '@/utils/labels'

const props = defineProps<{
  userId: number
  nodes: NodeBrief[]
  servers: Server[]
  nodeIds: number[]
  customNodes: CustomNode[]
  customNodeIds: number[]
  customNodeEntries: CustomNodeEntrySelection[]
  /** Inherited from permission groups (read-only here). */
  groupNodeIds: number[]
  groupCustomNodeIds: number[]
  /** Entry scope the user's permission groups impose (absent = all entries). */
  groupCustomNodeEntries: CustomNodeEntrySelection[]
}>()

const emit = defineEmits<{
  (
    e: 'saved',
    nodeIds: number[],
    customNodeIds: number[],
    customNodeEntries: CustomNodeEntrySelection[],
    groupCustomNodeEntries: CustomNodeEntrySelection[],
  ): void
  (
    e: 'resynced',
    nodeIds: number[],
    customNodeIds: number[],
    customNodeEntries: CustomNodeEntrySelection[],
    groupCustomNodeEntries: CustomNodeEntrySelection[],
  ): void
}>()

const selected = ref<number[]>([])
const selectedCustom = ref<number[]>([])
const selectedCustomEntries = ref<Record<number, string[]>>({})
const dirty = ref(false)
const saving = ref(false)
const error = ref('')
const savedTip = ref(false)

const pickerOpen = ref(false)
const pickerSource = ref<CustomNode | null>(null)

const effectiveNodeCount = computed(
  () => new Set([...selected.value, ...props.groupNodeIds]).size,
)

function customInherited(id: number): boolean {
  return props.groupCustomNodeIds.includes(id) && !selectedCustom.value.includes(id)
}

function entryMap(entries: CustomNodeEntrySelection[]): Record<number, string[]> {
  const map: Record<number, string[]> = {}
  for (const selection of entries) {
    if (selection.entry_keys.length > 0) map[selection.custom_node_id] = [...selection.entry_keys]
  }
  return map
}

function sortedKeys(keys: string[]): string {
  return [...keys].sort().join(',')
}

function entriesEqual(
  local: Record<number, string[]>,
  remote: CustomNodeEntrySelection[],
): boolean {
  const remoteMap = new Map<number, string>()
  for (const selection of remote) {
    if (selection.entry_keys.length > 0) {
      remoteMap.set(selection.custom_node_id, sortedKeys(selection.entry_keys))
    }
  }
  const localIds = Object.keys(local).map(Number).filter((id) => (local[id]?.length ?? 0) > 0)
  if (localIds.length !== remoteMap.size) return false
  return localIds.every((id) => remoteMap.get(id) === sortedKeys(local[id] ?? []))
}

watch(
  () => [props.userId, props.nodeIds, props.customNodeIds, props.customNodeEntries] as const,
  () => {
    // A successful save echoes the freshly saved values back through the
    // props; that echo must keep the local selections and the saved tip.
    // Only an external change (reload, user switch) resets them.
    if (
      sameIds(props.nodeIds, selected.value) &&
      sameIds(props.customNodeIds, selectedCustom.value) &&
      entriesEqual(selectedCustomEntries.value, props.customNodeEntries)
    ) {
      dirty.value = false
      return
    }
    selected.value = [...props.nodeIds]
    selectedCustom.value = [...props.customNodeIds]
    selectedCustomEntries.value = entryMap(props.customNodeEntries)
    dirty.value = false
    savedTip.value = false
    error.value = ''
    // An in-flight save for the previous user must not leave the switch
    // disabled (its finally is guarded and will skip this new user).
    saving.value = false
  },
  { immediate: true },
)

function sameIds(a: number[], b: number[]): boolean {
  return a.length === b.length && [...a].sort().join(',') === [...b].sort().join(',')
}

function refreshDirty() {
  dirty.value =
    !sameIds(selected.value, props.nodeIds) ||
    !sameIds(selectedCustom.value, props.customNodeIds) ||
    !entriesEqual(selectedCustomEntries.value, props.customNodeEntries)
  savedTip.value = false
}

function onSelectionChange(value: number[]) {
  selected.value = value
  refreshDirty()
}

function selectAllActive(on: boolean) {
  selected.value = on
    ? props.nodes
      .filter((n) => n.status === 'active' && !props.groupNodeIds.includes(n.id))
      .map((n) => n.id)
    : []
  refreshDirty()
}

function selectAllCustom(on: boolean) {
  selectedCustom.value = on
    ? props.customNodes
      .filter((c) => c.status === 'active' && !props.groupCustomNodeIds.includes(c.id))
      .map((c) => c.id)
    : []
  if (!on) selectedCustomEntries.value = {}
  refreshDirty()
}

function toggleCustom(customNode: CustomNode, checked: boolean) {
  if (checked && customNode.status !== 'active') return
  selectedCustom.value = checked
    ? [...selectedCustom.value, customNode.id]
    : selectedCustom.value.filter((id) => id !== customNode.id)
  if (!checked) {
    const next = { ...selectedCustomEntries.value }
    delete next[customNode.id]
    selectedCustomEntries.value = next
  }
  refreshDirty()
}

function entrySelectionCount(customNodeId: number): number {
  return selectedCustomEntries.value[customNodeId]?.length ?? 0
}

function entrySummary(customNodeId: number): string {
  const count = entrySelectionCount(customNodeId)
  return count > 0 ? `已选 ${count} 条` : '全部线路'
}

function customViaGroup(id: number): boolean {
  return props.groupCustomNodeIds.includes(id)
}

function groupEntrySummary(id: number): string {
  const count = props.groupCustomNodeEntries.find((s) => s.custom_node_id === id)?.entry_keys.length ?? 0
  return count > 0 ? `权限组 · ${count} 条线路` : '权限组 · 全部线路'
}

function openEntryPicker(customNode: CustomNode) {
  if (
    !selectedCustom.value.includes(customNode.id) ||
    customNode.status !== 'active' ||
    customViaGroup(customNode.id)
  ) {
    return
  }
  pickerSource.value = customNode
  pickerOpen.value = true
}

function onEntriesConfirmed(entryKeys: string[]) {
  const source = pickerSource.value
  pickerOpen.value = false
  if (!source) return
  const next = { ...selectedCustomEntries.value }
  if (entryKeys.length === 0) delete next[source.id]
  else next[source.id] = [...entryKeys]
  selectedCustomEntries.value = next
  refreshDirty()
}

async function save() {
  const userId = props.userId
  if (!userId) return
  saving.value = true
  error.value = ''
  try {
    const entriesPayload: CustomNodeEntrySelection[] = selectedCustom.value
      .filter((id) => entrySelectionCount(id) > 0)
      .map((id) => ({ custom_node_id: id, entry_keys: [...(selectedCustomEntries.value[id] ?? [])] }))
    const [nodesResult, customResult] = await Promise.allSettled([
      putUserNodes(userId, selected.value),
      putUserCustomNodes(userId, selectedCustom.value, entriesPayload),
    ])
    // The user may have switched pages while the requests were in flight;
    // never touch state that belongs to the previous user.
    if (userId !== props.userId) return
    if (nodesResult.status === 'fulfilled' && customResult.status === 'fulfilled') {
      emit(
        'saved',
        nodesResult.value.node_ids,
        customResult.value.custom_node_ids,
        customResult.value.custom_node_entries,
        customResult.value.group_custom_node_entries,
      )
      dirty.value = false
      savedTip.value = true
      return
    }
    const nodesReason = nodesResult.status === 'rejected' ? nodesResult.reason : null
    const customReason = customResult.status === 'rejected' ? customResult.reason : null
    if (nodesReason !== null && customReason !== null) {
      // Both failed: nothing was stored, keep the local selections for retry.
      error.value = `节点授权保存失败：${errorMessage(nodesReason)}；自定义节点授权保存失败：${errorMessage(customReason)}`
      return
    }
    // Partial failure: one PUT landed and the other did not. Refetch both
    // grants from the server and rebuild the local selections so the panel
    // cannot diverge from the stored state.
    const [userNodes, userCustomNodes] = await Promise.all([
      getUserNodes(userId),
      getUserCustomNodes(userId),
    ])
    if (userId !== props.userId) return
    selected.value = [...userNodes.node_ids]
    selectedCustom.value = [...userCustomNodes.custom_node_ids]
    selectedCustomEntries.value = entryMap(userCustomNodes.custom_node_entries)
    dirty.value = false
    savedTip.value = false
    emit(
      'resynced',
      userNodes.node_ids,
      userCustomNodes.custom_node_ids,
      userCustomNodes.custom_node_entries,
      userCustomNodes.group_custom_node_entries,
    )
    error.value =
      nodesReason !== null
        ? `节点授权保存失败：${errorMessage(nodesReason)}；已恢复为服务器当前状态，请重试`
        : `自定义节点授权保存失败：${errorMessage(customReason)}；已恢复为服务器当前状态，请重试`
  } catch (err) {
    if (userId !== props.userId) return
    error.value = errorMessage(err)
  } finally {
    if (userId === props.userId) saving.value = false
  }
}
</script>

<template>
  <div class="card">
    <div class="card-head">
      <div class="head-title">
        <h2 class="card-title">
          节点授权
        </h2>
        <span class="count-badge">{{ effectiveNodeCount }} / {{ nodes.length }}</span>
      </div>
      <div class="card-head-actions">
        <span
          v-if="savedTip"
          class="saved-tip"
        >已保存</span>
        <button
          type="button"
          class="btn ghost small"
          @click="selectAllActive(true)"
        >
          全选
        </button>
        <button
          type="button"
          class="btn ghost small"
          @click="selectAllActive(false)"
        >
          清空
        </button>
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
          保存授权
        </button>
      </div>
    </div>
    <p class="text-secondary tip">
      这里是用户的单独授权，与所属权限组的授权取并集；虚线标记「权限组」的项来自权限组，需在权限组中修改。保存后立即生效，Agent 将在下次同步时应用。自定义节点仅影响订阅输出。
    </p>
    <ErrorBanner
      :message="error"
      @dismiss="error = ''"
    />
    <NodeChecklist
      :nodes="props.nodes"
      :servers="props.servers"
      :model-value="selected"
      :inherited-ids="props.groupNodeIds"
      variant="list"
      @update:model-value="onSelectionChange"
    />
    <template v-if="customNodes.length > 0">
      <div class="custom-title-row">
        <div class="custom-title-head">
          <h3 class="custom-title">
            自定义节点
          </h3>
          <span class="count-badge">{{ selectedCustom.length }} / {{ customNodes.length }}</span>
        </div>
        <div class="custom-title-actions">
          <button
            type="button"
            class="btn ghost small"
            @click="selectAllCustom(true)"
          >
            全选
          </button>
          <button
            type="button"
            class="btn ghost small"
            @click="selectAllCustom(false)"
          >
            清空
          </button>
        </div>
      </div>
      <div class="custom-node-list">
        <div
          v-for="customNode in customNodes"
          :key="customNode.id"
          class="custom-node-item"
          :class="{
            disabled: customNode.status !== 'active' && !selectedCustom.includes(customNode.id) && !customInherited(customNode.id),
            checked: selectedCustom.includes(customNode.id),
            inherited: customInherited(customNode.id),
          }"
        >
          <div class="custom-node-head">
            <label class="custom-node-toggle">
              <input
                type="checkbox"
                :checked="selectedCustom.includes(customNode.id) || customInherited(customNode.id)"
                :disabled="customInherited(customNode.id) || (customNode.status !== 'active' && !selectedCustom.includes(customNode.id))"
                @change="toggleCustom(customNode, ($event.target as HTMLInputElement).checked)"
              >
              <span
                class="name"
                :title="customNode.name"
              >{{ customNode.name }}</span>
            </label>
            <span
              v-if="props.groupCustomNodeIds.includes(customNode.id)"
              class="meta chip inherit-chip"
              title="线路范围由权限组决定，请在权限组中修改"
            >{{ groupEntrySummary(customNode.id) }}</span>
            <span class="meta chip">{{ customNodeSourceLabel(customNode.source_type) }}</span>
          </div>
          <div
            v-if="selectedCustom.includes(customNode.id)"
            class="custom-node-actions"
          >
            <span class="meta chip">
              {{ customViaGroup(customNode.id) ? groupEntrySummary(customNode.id) : entrySummary(customNode.id) }}
            </span>
            <button
              type="button"
              class="btn small secondary"
              :disabled="customNode.status !== 'active' || customViaGroup(customNode.id)"
              :title="customViaGroup(customNode.id) ? '线路范围由权限组决定，请在权限组中修改' : undefined"
              @click="openEntryPicker(customNode)"
            >
              选择线路
            </button>
          </div>
        </div>
      </div>
    </template>

    <CustomNodeEntryPickerDialog
      :open="pickerOpen"
      :node="pickerSource"
      :selected-keys="pickerSource ? selectedCustomEntries[pickerSource.id] ?? [] : []"
      @close="pickerOpen = false"
      @confirm="onEntriesConfirmed"
    />
  </div>
</template>

<style scoped>
.head-title {
  display: inline-flex;
  align-items: center;
  gap: 8px;
}

.saved-tip {
  color: var(--color-success);
  font-size: var(--font-size-xs);
  font-weight: 600;
}

.tip {
  margin: 8px 0 14px;
  font-size: 12px;
}

.custom-title-row {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  justify-content: space-between;
  gap: var(--spacing-sm);
  margin: var(--spacing-md) 0 var(--spacing-sm);
}

.custom-title-head {
  display: inline-flex;
  align-items: center;
  gap: 8px;
  min-width: 0;
}

.custom-title-actions {
  display: inline-flex;
  align-items: center;
  gap: 8px;
}

.custom-title {
  margin: 0;
  font-size: 12px;
  font-weight: 620;
  color: var(--color-text-secondary);
}

.custom-node-list {
  display: grid;
  grid-template-columns: repeat(auto-fill, minmax(280px, 1fr));
  align-items: start;
  gap: var(--spacing-sm);
}

.custom-node-item {
  display: flex;
  flex-direction: column;
  gap: var(--spacing-sm);
  min-width: 0;
  padding: 10px 12px;
  border: 1px solid var(--color-border);
  border-radius: var(--radius-md);
  background: var(--color-surface);
  transition: border-color 0.14s ease, background-color 0.14s ease;
}

.custom-node-item:hover:not(.disabled) {
  border-color: var(--color-border-strong);
}

.custom-node-item.checked {
  border-color: var(--color-primary);
  background: var(--color-surface-muted);
}

.custom-node-item.inherited {
  border-style: dashed;
  border-color: var(--color-primary);
}

.custom-node-item.inherited .custom-node-toggle {
  cursor: default;
}

.inherit-chip {
  color: var(--color-primary);
}

.custom-node-item.disabled {
  color: var(--color-text-secondary);
}

.custom-node-head {
  display: flex;
  align-items: center;
  gap: var(--spacing-sm);
  min-width: 0;
}

.custom-node-actions {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: var(--spacing-sm);
  padding-top: var(--spacing-sm);
  border-top: 1px dashed var(--color-border);
}

.custom-node-toggle {
  display: flex;
  flex: 1;
  min-width: 0;
  align-items: center;
  gap: var(--spacing-sm);
  cursor: pointer;
}

.custom-node-toggle input {
  flex: none;
  accent-color: var(--color-primary);
}

.custom-node-item.disabled .custom-node-toggle {
  cursor: not-allowed;
}

.custom-node-item .name {
  flex: 1;
  min-width: 0;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
  font-weight: 500;
}

.custom-node-item .meta {
  white-space: nowrap;
}

.custom-node-item .btn.small {
  flex: none;
}

@media (max-width: 560px) {
  .card-head-actions {
    margin-left: 0;
  }

  .custom-node-list {
    grid-template-columns: minmax(0, 1fr);
  }
}
</style>
