<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { createGroup, updateGroup } from '@/api/groups'
import { errorMessage } from '@/api/http'
import type { CustomNode, Group, NodeBrief, Server } from '@/api/types'
import ErrorBanner from '@/components/ErrorBanner.vue'
import ModalDialog from '@/components/ModalDialog.vue'
import NodeChecklist from '@/components/NodeChecklist.vue'
import LoadingSpinner from '@/components/ui/LoadingSpinner.vue'
import { customNodeSourceLabel } from '@/utils/labels'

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
const submitting = ref(false)
const error = ref('')

const isEdit = computed(() => props.group !== null)
const title = computed(() => (isEdit.value ? '编辑权限组' : '新建权限组'))
const subtitle = computed(() =>
  isEdit.value
    ? '修改节点授权后，组内全部成员将立即同步变更（自定义节点仅影响订阅输出）。'
    : '将节点与自定义节点归入权限组，分配给用户即可批量授权。',
)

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
    } else {
      name.value = ''
      description.value = ''
      selectedNodeIds.value = []
      selectedCustomNodeIds.value = []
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
}

function selectAllCustom(on: boolean) {
  selectedCustomNodeIds.value = on ? props.customNodes.map((c) => c.id) : []
}

async function submit() {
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

  submitting.value = true
  error.value = ''
  try {
    const payload = {
      name: trimmedName,
      description: trimmedDesc,
      node_ids: selectedNodeIds.value,
      custom_node_ids: selectedCustomNodeIds.value,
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
            自定义节点（授予整个来源的全部线路）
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
          <label
            v-for="cn in customNodes"
            :key="cn.id"
            class="custom-item"
            :class="{ checked: selectedCustomNodeIds.includes(cn.id) }"
          >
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
        </div>
      </div>
    </div>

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
  align-items: center;
  gap: var(--spacing-sm);
  min-width: 0;
  padding: 8px 10px;
  border: 1px solid var(--color-border);
  border-radius: var(--radius-md);
  background: var(--color-surface);
  cursor: pointer;
  transition: border-color 0.14s ease, background-color 0.14s ease;
}

.custom-item:hover {
  border-color: var(--color-border-strong);
}

.custom-item.checked {
  border-color: var(--color-primary);
  background: var(--color-surface-muted);
}

.custom-item input {
  flex: none;
  accent-color: var(--color-primary);
}

.custom-item .name {
  flex: 1;
  min-width: 0;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
  font-size: 13px;
  font-weight: 500;
}

.custom-item .meta {
  white-space: nowrap;
}
</style>
