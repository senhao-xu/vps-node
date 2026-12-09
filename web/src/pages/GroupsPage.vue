<script setup lang="ts">
import { computed, onMounted, ref } from 'vue'
import { Plus, Users, X } from 'lucide-vue-next'
import { listCustomNodes } from '@/api/customNodes'
import { deleteGroup, listGroups } from '@/api/groups'
import { fetchAllPages } from '@/api/pagination'
import { errorMessage } from '@/api/http'
import { listNodes } from '@/api/nodes'
import { listServers } from '@/api/servers'
import type { CustomNode, Group, NodeBrief, Server } from '@/api/types'
import ConfirmDialog from '@/components/ConfirmDialog.vue'
import DataTable, { type Column } from '@/components/DataTable.vue'
import ErrorBanner from '@/components/ErrorBanner.vue'
import GroupFormDialog from '@/components/GroupFormDialog.vue'
import GroupUsersDialog from '@/components/GroupUsersDialog.vue'
import OverflowMenu, { type OverflowMenuItem } from '@/components/ui/OverflowMenu.vue'
import PageHeader from '@/components/ui/PageHeader.vue'
import SearchInput from '@/components/ui/SearchInput.vue'
import { useToastStore } from '@/stores/toast'
import { formatRelative } from '@/utils/format'

const toast = useToastStore()

const items = ref<Group[]>([])
const nodes = ref<NodeBrief[]>([])
const servers = ref<Server[]>([])
const customNodes = ref<CustomNode[]>([])
const loading = ref(false)
const error = ref('')
const query = ref('')

const formOpen = ref(false)
const editTarget = ref<Group | null>(null)
const membersTarget = ref<Group | null>(null)
const deleteTarget = ref<Group | null>(null)
const deleting = ref(false)

const columns: Column[] = [
  { key: 'name', label: '权限组' },
  { key: 'nodes', label: '节点', align: 'right', width: '90px' },
  { key: 'custom_nodes', label: '自定义节点', align: 'right', width: '110px' },
  { key: 'users', label: '成员', width: '120px' },
  { key: 'updated_at', label: '更新时间', width: '120px' },
  { key: 'actions', label: '', width: '44px' },
]

const filteredItems = computed(() => {
  const q = query.value.trim().toLowerCase()
  if (!q) return items.value
  return items.value.filter(
    (g) => g.name.toLowerCase().includes(q) || g.description.toLowerCase().includes(q),
  )
})

function rowActions(row: Group): OverflowMenuItem[] {
  return [
    { label: '成员管理', onSelect: () => (membersTarget.value = row) },
    { label: '编辑', onSelect: () => openEdit(row) },
    { label: '删除', danger: true, onSelect: () => (deleteTarget.value = row) },
  ]
}

function openCreate() {
  editTarget.value = null
  formOpen.value = true
}

function openEdit(row: Group) {
  editTarget.value = row
  formOpen.value = true
}

async function load() {
  loading.value = true
  error.value = ''
  try {
    const [groupList, nodePage, serverPage, customNodeList] = await Promise.all([
      listGroups(),
      fetchAllPages((page) => listNodes({ page, pageSize: 100 })),
      fetchAllPages((page) => listServers({ page, pageSize: 100 })),
      listCustomNodes(),
    ])
    items.value = groupList.items
    nodes.value = nodePage.items
    servers.value = serverPage.items
    customNodes.value = customNodeList.items
  } catch (err) {
    error.value = errorMessage(err)
  } finally {
    loading.value = false
  }
}

function onFormSaved() {
  const wasEdit = editTarget.value !== null
  formOpen.value = false
  editTarget.value = null
  toast.show(wasEdit ? '权限组已更新' : '权限组已创建', 'success')
  void load()
}

function onMembersSaved() {
  membersTarget.value = null
  toast.show('成员列表已更新', 'success')
  void load()
}

async function confirmDelete() {
  const target = deleteTarget.value
  if (!target) return
  deleting.value = true
  error.value = ''
  try {
    await deleteGroup(target.id)
    deleteTarget.value = null
    toast.show('权限组已删除')
    await load()
  } catch (err) {
    error.value = errorMessage(err)
  } finally {
    deleting.value = false
  }
}

onMounted(() => {
  void load()
})
</script>

<template>
  <section class="page">
    <PageHeader
      title="权限组"
      :subtitle="`共 ${items.length} 个权限组 · 统一分配节点与自定义节点，与用户单独授权取并集`"
    >
      <template #actions>
        <button
          type="button"
          class="btn"
          @click="openCreate"
        >
          <Plus :size="14" />
          新建权限组
        </button>
      </template>
    </PageHeader>

    <ErrorBanner
      :message="error"
      @dismiss="error = ''"
    />

    <div class="table-toolbar">
      <SearchInput
        v-model="query"
        placeholder="按名称或说明搜索…"
      />
      <button
        v-if="query"
        type="button"
        class="btn ghost small"
        @click="query = ''"
      >
        <X :size="13" />
        重置
      </button>
    </div>

    <DataTable
      :columns="columns"
      :rows="filteredItems"
      :row-key="(row) => row.id"
      :loading="loading"
      clickable
      aria-label="权限组列表"
      @row-click="openEdit"
    >
      <template #cell-name="{ row }">
        <div class="group-cell">
          <span class="group-name">{{ row.name }}</span>
          <small
            v-if="row.description"
            class="group-desc text-secondary"
            :title="row.description"
          >{{ row.description }}</small>
        </div>
      </template>

      <template #cell-nodes="{ row }">
        <span class="num">{{ row.node_ids.length }}</span>
      </template>

      <template #cell-custom_nodes="{ row }">
        <span class="num text-secondary">{{ row.custom_node_ids.length }}</span>
      </template>

      <template #cell-users="{ row }">
        <button
          type="button"
          class="btn ghost small member-btn"
          @click.stop="membersTarget = row"
        >
          <Users :size="13" />
          <span class="num">{{ row.user_count }}</span>
        </button>
      </template>

      <template #cell-updated_at="{ row }">
        <span class="text-secondary">{{ formatRelative(row.updated_at) }}</span>
      </template>

      <template #cell-actions="{ row }">
        <div @click.stop>
          <OverflowMenu
            :items="rowActions(row)"
            :label="`权限组 ${row.name} 的操作`"
          />
        </div>
      </template>

      <template #empty>
        {{ query ? '没有匹配的权限组' : '还没有权限组，点击右上角创建第一个权限组' }}
      </template>
    </DataTable>

    <GroupFormDialog
      :open="formOpen"
      :group="editTarget"
      :nodes="nodes"
      :servers="servers"
      :custom-nodes="customNodes"
      @close="formOpen = false"
      @saved="onFormSaved"
    />

    <GroupUsersDialog
      :open="membersTarget !== null"
      :group="membersTarget"
      @close="membersTarget = null"
      @saved="onMembersSaved"
    />

    <ConfirmDialog
      :open="deleteTarget !== null"
      title="删除权限组"
      :message="`确定删除权限组「${deleteTarget?.name ?? ''}」吗？\n组内成员将失去该组授予的节点权限（单独授权不受影响），相关服务器将在下次同步时更新。`"
      danger
      confirm-text="删除"
      :loading="deleting"
      @cancel="deleteTarget = null"
      @confirm="confirmDelete"
    />
  </section>
</template>

<style scoped>
.group-cell {
  display: flex;
  flex-direction: column;
  gap: 2px;
  min-width: 0;
}

.group-name {
  font-weight: 560;
}

.group-desc {
  max-width: 420px;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.member-btn {
  padding: 4px 8px;
}
</style>
