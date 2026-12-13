<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { createGroup, updateGroup } from '@/api/groups'
import { errorMessage } from '@/api/http'
import type { CustomNode, CustomNodeEntrySelection, Group, NodeBrief, Server } from '@/api/types'
import ErrorBanner from '@/components/ErrorBanner.vue'
import ModalDialog from '@/components/ModalDialog.vue'
import NodeChecklist from '@/components/NodeChecklist.vue'
import CustomNodeEntryPickerDialog from '@/components/user/CustomNodeEntryPickerDialog.vue'
import AppSelect from '@/components/ui/AppSelect.vue'
import LoadingSpinner from '@/components/ui/LoadingSpinner.vue'
import ToggleSwitch from '@/components/ui/ToggleSwitch.vue'
import { customNodeSourceLabel } from '@/utils/labels'
import type { QuotaUnit } from '@/utils/format'
import { quotaFromInput, splitQuota } from '@/utils/format'
import { QUOTA_UNIT_OPTIONS, TRAFFIC_RESET_MODE_OPTIONS } from '@/utils/labels'

const props = withDefaults(
  defineProps<{
    open: boolean
    group?: Group | null
    nodes: NodeBrief[]
    servers: Server[]
    customNodes: CustomNode[]
  }>(),
  { group: null },
)

const emit = defineEmits<{
  (e: 'close'): void
  (e: 'saved', group: Group): void
}>()

const name = ref('')
const description = ref('')
const selectedNodeIds = ref<number[]>([])
const selectedCustomNodeIds = ref<number[]>([])
const selectedCustomEntries = ref<Record<number, string[]>>({})
const unlimited = ref(true)
const quotaValue = ref<number | null>(null)
const quotaUnit = ref<QuotaUnit>('GB')
const resetMode = ref<Group['traffic_reset_mode']>('none')
const speedLimit = ref<number>(0)
const deviceLimit = ref<number>(0)
const submitting = ref(false)
const error = ref('')

const UNIT_OPTIONS = [...QUOTA_UNIT_OPTIONS]
const RESET_MODE_OPTIONS = [...TRAFFIC_RESET_MODE_OPTIONS]

const quotaBytes = computed(() => {
  if (unlimited.value) return 0
  const value = quotaValue.value
  if (typeof value !== 'number' || !Number.isFinite(value) || value < 0) return null
  return quotaFromInput(value, quotaUnit.value)
})

const pickerOpen = ref(false)
const pickerSource = ref<CustomNode | null>(null)

const isEdit = computed(() => props.group !== null)
const title = computed(() => (isEdit.value ? '编辑权限组' : '新建权限组'))
const subtitle = computed(() =>
  isEdit.value
    ? '修改节点授权后，组内全部成员将立即同步变更（自定义节点仅影响订阅输出）；流量模板变更会同步到「跟随权限组」的成员。'
    : '将节点与自定义节点归入权限组，分配给用户即可批量授权；流量模板由未自定义的成员继承。',
)

function entryMap(entries: CustomNodeEntrySelection[]): Record<number, string[]> {
  const map: Record<number, string[]> = {}
  for (const selection of entries) {
    if (selection.entry_keys.length > 0) map[selection.custom_node_id] = [...selection.entry_keys]
  }
  return map
}

watch(
  () => [props.open, props.group] as const,
  ([open, group]) => {
    if (!open) return
    error.value = ''
    if (group) {
      name.value = group.name
      description.value = group.description
      selectedNodeIds.value = [...group.node_ids]
      selectedCustomNodeIds.value = [...group.custom_node_ids]
      selectedCustomEntries.value = entryMap(group.custom_node_entries)
      unlimited.value = group.transfer_enable <= 0
      const split = splitQuota(group.transfer_enable)
      quotaValue.value = group.transfer_enable <= 0 ? 200 : split.value
      quotaUnit.value = group.transfer_enable <= 0 ? 'GB' : split.unit
      resetMode.value = group.traffic_reset_mode
      speedLimit.value = group.speed_limit
      deviceLimit.value = group.device_limit
    } else {
      name.value = ''
      description.value = ''
      selectedNodeIds.value = []
      selectedCustomNodeIds.value = []
      selectedCustomEntries.value = {}
      unlimited.value = true
      quotaValue.value = null
      quotaUnit.value = 'GB'
      resetMode.value = 'none'
      speedLimit.value = 0
      deviceLimit.value = 0
    }
  },
)

function selectAllNodes(on: boolean) {
  selectedNodeIds.value = on ? props.nodes.map((n) => n.id) : []
}

function toggleCustom(id: number, checked: boolean) {
  selectedCustomNodeIds.value = checked
    ? [...selectedCustomNodeIds.value, id]
    : selectedCustomNodeIds.value.filter((v) => v !== id)
  if (!checked) {
    const next = { ...selectedCustomEntries.value }
    delete next[id]
    selectedCustomEntries.value = next
  }
}

function selectAllCustom(on: boolean) {
  if (on) {
    selectedCustomNodeIds.value = props.customNodes.map((c) => c.id)
    return
  }
  selectedCustomNodeIds.value = []
  selectedCustomEntries.value = {}
}

function entrySummary(customNodeId: number): string {
  const count = selectedCustomEntries.value[customNodeId]?.length ?? 0
  return count > 0 ? `已选 ${count} 条` : '全部线路'
}

function openEntryPicker(customNode: CustomNode) {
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
}

async function submit() {
  if (submitting.value) return
  const trimmedName = name.value.trim()
  if (!trimmedName) {
    error.value = '请输入权限组名称'
    return
  }
  if (trimmedName.length > 64) {
    error.value = '名称不能超过 64 个字符'
    return
  }
  const trimmedDesc = description.value.trim()
  if (trimmedDesc.length > 256) {
    error.value = '描述不能超过 256 个字符'
    return
  }
  if (!unlimited.value && quotaBytes.value === null) {
    error.value = '请输入有效的流量额度'
    return
  }
  if (!Number.isInteger(speedLimit.value) || speedLimit.value < 0) {
    error.value = '限速必须是不小于 0 的整数（0 表示不限速）'
    return
  }
  if (!Number.isInteger(deviceLimit.value) || deviceLimit.value < 0) {
    error.value = '设备数限制必须是不小于 0 的整数（0 表示不限制）'
    return
  }

  submitting.value = true
  error.value = ''
  try {
    const custom_node_entries: CustomNodeEntrySelection[] = selectedCustomNodeIds.value
      .filter((id) => (selectedCustomEntries.value[id]?.length ?? 0) > 0)
      .map((id) => ({ custom_node_id: id, entry_keys: [...(selectedCustomEntries.value[id] ?? [])] }))
    const payload = {
      name: trimmedName,
      description: trimmedDesc,
      node_ids: selectedNodeIds.value,
      custom_node_ids: selectedCustomNodeIds.value,
      custom_node_entries,
      transfer_enable: quotaBytes.value ?? 0,
      traffic_reset_mode: resetMode.value,
      speed_limit: speedLimit.value,
      device_limit: deviceLimit.value,
    }
    const saved = props.group
      ? await updateGroup(props.group.id, payload)
      : await createGroup(payload)
    emit('saved', saved)
  } catch (err) {
    error.value = errorMessage(err)
  } finally {
    submitting.value = false
  }
}
</script>

<template>
  <ModalDialog
    :open="props.open"
    :title="title"
    :subtitle="subtitle"
    :width="640"
    @close="emit('close')"
  >
    <ErrorBanner
      :message="error"
      @dismiss="error = ''"
    />

    <div class="form">
      <div class="field">
        <label>权限组名称（必填）</label>
        <input
          v-model="name"
          type="text"
          maxlength="64"
          placeholder="例如：标准版、VIP、香港专线"
          @keyup.enter="submit"
        >
      </div>

      <div class="field">
        <label>备注说明（可选）</label>
        <input
          v-model="description"
          type="text"
          maxlength="256"
          placeholder="描述该权限组包含的节点范围或适用用户"
          @keyup.enter="submit"
        >
      </div>

      <div class="field template-field">
        <label>流量模板 <span class="template-hint">「跟随权限组」的成员继承以下配置</span></label>
        <div class="toggle-row">
          <div class="toggle-row-text">
            <span class="toggle-row-label">不限流量</span>
            <span class="toggle-row-desc">关闭后可设置模板流量配额</span>
          </div>
          <ToggleSwitch
            v-model="unlimited"
            label="不限流量"
          />
        </div>
        <div
          v-if="!unlimited"
          class="quota-row"
        >
          <input
            v-model.number="quotaValue"
            type="number"
            min="0"
            step="any"
            placeholder="额度"
          >
          <div class="unit-cell">
            <AppSelect
              v-model="quotaUnit"
              :options="UNIT_OPTIONS"
              label="额度单位"
            />
          </div>
        </div>
        <div class="template-row">
          <div class="reset-cell">
            <AppSelect
              v-model="resetMode"
              :options="RESET_MODE_OPTIONS"
              label="流量重置周期"
            />
          </div>
          <div class="num-cell">
            <label>限速（Mbps，0 = 不限）</label>
            <input
              v-model.number="speedLimit"
              type="number"
              min="0"
              step="1"
            >
          </div>
          <div class="num-cell">
            <label>设备数（0 = 不限）</label>
            <input
              v-model.number="deviceLimit"
              type="number"
              min="0"
              step="1"
            >
          </div>
        </div>
      </div>

      <div class="field">
        <div class="field-head">
          <label>
            授权节点
            <span class="count-badge">{{ selectedNodeIds.length }} / {{ nodes.length }}</span>
          </label>
          <div
            v-if="nodes.length > 0"
            class="field-actions"
          >
            <button
              type="button"
              class="btn ghost small"
              @click="selectAllNodes(true)"
            >
              全选
            </button>
            <button
              type="button"
              class="btn ghost small"
              @click="selectAllNodes(false)"
            >
              清空
            </button>
          </div>
        </div>
        <NodeChecklist
          v-model="selectedNodeIds"
          :nodes="nodes"
          :servers="servers"
          allow-disabled
        />
      </div>

      <div
        v-if="customNodes.length > 0"
        class="field"
      >
        <div class="field-head">
          <label>
            自定义节点
            <span class="count-badge">{{ selectedCustomNodeIds.length }} / {{ customNodes.length }}</span>
          </label>
          <div class="field-actions">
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
        <div class="custom-list">
          <div
            v-for="cn in customNodes"
            :key="cn.id"
            class="custom-item"
            :class="{ checked: selectedCustomNodeIds.includes(cn.id) }"
          >
            <label class="custom-item-main">
              <input
                type="checkbox"
                :checked="selectedCustomNodeIds.includes(cn.id)"
                @change="toggleCustom(cn.id, ($event.target as HTMLInputElement).checked)"
              >
              <span
                class="name"
                :title="cn.name"
              >{{ cn.name }}</span>
              <span
                v-if="cn.status !== 'active'"
                class="meta chip"
              >已停用</span>
              <span class="meta chip">{{ customNodeSourceLabel(cn.source_type) }}</span>
            </label>
            <div
              v-if="selectedCustomNodeIds.includes(cn.id)"
              class="custom-item-actions"
            >
              <span class="meta chip">{{ entrySummary(cn.id) }}</span>
              <button
                type="button"
                class="btn small secondary"
                @click="openEntryPicker(cn)"
              >
                选择线路
              </button>
            </div>
          </div>
        </div>
      </div>
    </div>

    <CustomNodeEntryPickerDialog
      :open="pickerOpen"
      :node="pickerSource"
      :selected-keys="pickerSource ? selectedCustomEntries[pickerSource.id] ?? [] : []"
      @close="pickerOpen = false"
      @confirm="onEntriesConfirmed"
    />

    <template #footer>
      <button
        type="button"
        class="btn secondary"
        :disabled="submitting"
        @click="emit('close')"
      >
        取消
      </button>
      <button
        type="button"
        class="btn"
        :class="{ 'is-loading': submitting }"
        :disabled="submitting"
        @click="submit"
      >
        <LoadingSpinner
          v-if="submitting"
          size="sm"
        />
        {{ isEdit ? '保存' : '创建' }}
      </button>
    </template>
  </ModalDialog>
</template>

<style scoped>
.form {
  display: flex;
  flex-direction: column;
  gap: var(--spacing-md);
}

.template-field label {
  display: flex;
  align-items: center;
  gap: 8px;
}

.template-hint {
  font-size: 12px;
  font-weight: 400;
  color: var(--color-text-secondary);
}

.quota-row {
  display: flex;
  gap: 8px;
  align-items: center;
  margin-top: 8px;
}

.quota-row input {
  width: 140px;
}

.unit-cell {
  width: 86px;
  flex: none;
}

.template-row {
  display: flex;
  flex-wrap: wrap;
  gap: 8px;
  align-items: flex-end;
  margin-top: 8px;
}

.reset-cell {
  width: 210px;
  flex: none;
}

.num-cell {
  display: flex;
  flex-direction: column;
  gap: 4px;
}

.num-cell label {
  font-size: 12px;
  color: var(--color-text-secondary);
}

.num-cell input {
  width: 120px;
}

.field-head {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: var(--spacing-sm);
}

.field-head label {
  display: inline-flex;
  align-items: center;
  gap: 8px;
}

.field-actions {
  display: inline-flex;
  align-items: center;
  gap: 4px;
}

.custom-list {
  display: grid;
  grid-template-columns: repeat(auto-fill, minmax(220px, 1fr));
  gap: var(--spacing-sm);
}

.custom-item {
  display: flex;
  flex-direction: column;
  gap: var(--spacing-sm);
  min-width: 0;
  padding: 8px 10px;
  border: 1px solid var(--color-border);
  border-radius: var(--radius-md);
  background: var(--color-surface);
  transition: border-color 0.14s ease, background-color 0.14s ease;
}

.custom-item:hover {
  border-color: var(--color-border-strong);
}

.custom-item.checked {
  border-color: var(--color-primary);
  background: var(--color-surface-muted);
}

.custom-item-main {
  display: flex;
  align-items: center;
  gap: var(--spacing-sm);
  min-width: 0;
  cursor: pointer;
}

.custom-item-main input {
  flex: none;
  accent-color: var(--color-primary);
}

.custom-item-main .name {
  flex: 1;
  min-width: 0;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
  font-size: 13px;
  font-weight: 500;
}

.custom-item-main .meta,
.custom-item-actions .meta {
  white-space: nowrap;
}

.custom-item-actions {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: var(--spacing-sm);
  padding-top: var(--spacing-sm);
  border-top: 1px dashed var(--color-border);
}

.custom-item-actions .btn {
  flex: none;
}
</style>
