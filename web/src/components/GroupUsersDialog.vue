<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { getGroupUsers, putGroupUsers } from '@/api/groups'
import { errorMessage } from '@/api/http'
import type { Group, User } from '@/api/types'
import ErrorBanner from '@/components/ErrorBanner.vue'
import ModalDialog from '@/components/ModalDialog.vue'
import StatusBadge from '@/components/StatusBadge.vue'
import EmptyState from '@/components/ui/EmptyState.vue'
import LoadingSpinner from '@/components/ui/LoadingSpinner.vue'
import SearchInput from '@/components/ui/SearchInput.vue'
import { formatDateTime } from '@/utils/format'
import { displayUserStatus } from '@/utils/labels'

const props = withDefaults(
  defineProps<{
    open: boolean
    group?: Group | null
  }>(),
  { group: null },
)

const emit = defineEmits<{
  (e: 'close'): void
  (e: 'saved'): void
}>()

const users = ref<User[]>([])
const memberIds = ref<number[]>([])
const selected = ref<number[]>([])
const query = ref('')
const loading = ref(false)
const saving = ref(false)
const error = ref('')
const savedTip = ref(false)

const filteredUsers = computed(() => {
  const q = query.value.trim().toLowerCase()
  if (!q) return users.value
  return users.value.filter(
    (u) => u.username.toLowerCase().includes(q) || u.uuid.toLowerCase().includes(q),
  )
})

const allFilteredSelected = computed(
  () =>
    filteredUsers.value.length > 0 &&
    filteredUsers.value.every((u) => selected.value.includes(u.id)),
)
const someFilteredSelected = computed(
  () =>
    filteredUsers.value.some((u) => selected.value.includes(u.id)) &&
    !allFilteredSelected.value,
)
const dirty = computed(() => !sameIds(selected.value, memberIds.value))

function sameIds(a: number[], b: number[]): boolean {
  return a.length === b.length && [...a].sort().join(',') === [...b].sort().join(',')
}

function toggleAllFiltered(checked: boolean) {
  const next = new Set(selected.value)
  for (const u of filteredUsers.value) {
    if (checked) next.add(u.id)
    else next.delete(u.id)
  }
  selected.value = [...next]
  savedTip.value = false
}

function toggleUser(user: User, checked: boolean) {
  selected.value = checked
    ? [...selected.value, user.id]
    : selected.value.filter((id) => id !== user.id)
  savedTip.value = false
}

let loadSeq = 0

async function load() {
  const group = props.group
  if (!group) return
  const seq = ++loadSeq
  loading.value = true
  error.value = ''
  try {
    const result = await getGroupUsers(group.id)
    if (seq !== loadSeq) return
    users.value = result.users
    memberIds.value = [...result.user_ids]
    selected.value = [...result.user_ids]
    savedTip.value = false
  } catch (err) {
    if (seq !== loadSeq) return
    error.value = errorMessage(err)
  } finally {
    if (seq === loadSeq) loading.value = false
  }
}

async function save() {
  const group = props.group
  if (!props.open || !group || !dirty.value) return
  const seq = ++loadSeq
  saving.value = true
  error.value = ''
  try {
    const result = await putGroupUsers(group.id, selected.value)
    if (!props.open || seq !== loadSeq) return
    users.value = result.users
    memberIds.value = [...result.user_ids]
    selected.value = [...result.user_ids]
    savedTip.value = true
    emit('saved')
  } catch (err) {
    if (seq !== loadSeq) return
    error.value = errorMessage(err)
  } finally {
    if (seq === loadSeq) saving.value = false
  }
}

watch(
  () => props.open,
  (open) => {
    if (!open) {
      loadSeq++
      loading.value = false
      saving.value = false
      return
    }
    users.value = []
    memberIds.value = []
    selected.value = []
    query.value = ''
    void load()
  },
)
</script>

<template>
  <ModalDialog
    :open="props.open"
    :title="`成员管理 · ${props.group?.name ?? ''}`"
    subtitle="勾选加入该权限组的用户；每个用户只能属于一个权限组，成员将自动获得组内所有节点与自定义节点（跟随模板的成员同时继承流量配置），保存后立即生效。"
    :width="560"
    @close="emit('close')"
  >
    <ErrorBanner
      :message="error"
      @dismiss="error = ''"
    />

    <div
      v-if="loading"
      class="loading"
    >
      <LoadingSpinner />
    </div>

    <template v-else-if="users.length === 0">
      <EmptyState
        title="还没有用户"
        hint="先在用户页创建用户，再回到这里分配权限组。"
      />
    </template>

    <template v-else>
      <div class="search-row">
        <SearchInput
          v-model="query"
          placeholder="按用户名或 UUID 筛选…"
        />
      </div>
      <div class="list-head">
        <label class="toggle-all">
          <input
            type="checkbox"
            :checked="allFilteredSelected"
            :indeterminate="someFilteredSelected"
            :disabled="filteredUsers.length === 0"
            aria-label="全选当前列表用户"
            @change="toggleAllFiltered(($event.target as HTMLInputElement).checked)"
          >
          <span>全选</span>
        </label>
        <span class="count chip">已选 {{ selected.length }} / {{ users.length }}</span>
        <span
          v-if="savedTip"
          class="saved-tip"
        >已保存</span>
      </div>
      <div
        v-if="filteredUsers.length === 0"
        class="empty-filter text-secondary"
      >
        没有匹配的用户
      </div>
      <div
        v-else
        class="user-list"
      >
        <label
          v-for="user in filteredUsers"
          :key="user.id"
          class="user-item"
          :class="{ checked: selected.includes(user.id) }"
        >
          <input
            type="checkbox"
            :checked="selected.includes(user.id)"
            @change="toggleUser(user, ($event.target as HTMLInputElement).checked)"
          >
          <span
            class="name"
            :title="user.username"
          >{{ user.username }}</span>
          <span class="status-cell">
            <StatusBadge
              :label="displayUserStatus(user).label"
              :tone="displayUserStatus(user).tone"
            />
          </span>
          <span
            v-if="user.expires_at"
            class="meta chip date"
          ><span class="mono">{{ formatDateTime(user.expires_at) }}</span> 到期</span>
          <span class="meta chip nodes"><span class="mono">{{ user.node_count }}</span> 节点</span>
        </label>
      </div>
    </template>

    <template #footer>
      <button
        type="button"
        class="btn secondary"
        :disabled="saving"
        @click="emit('close')"
      >
        取消
      </button>
      <button
        type="button"
        class="btn"
        :class="{ 'is-loading': saving }"
        :disabled="!dirty || saving"
        :title="dirty ? '' : '勾选变化后可保存'"
        @click="save"
      >
        <LoadingSpinner
          v-if="saving"
          size="sm"
        />
        保存成员
      </button>
    </template>
  </ModalDialog>
</template>

<style scoped>
.loading {
  display: flex;
  justify-content: center;
  padding: var(--spacing-lg) 0;
}

.search-row {
  margin-bottom: var(--spacing-sm);
}

.list-head {
  display: flex;
  align-items: center;
  gap: var(--spacing-sm);
  margin-bottom: var(--spacing-sm);
}

.toggle-all {
  display: inline-flex;
  align-items: center;
  gap: var(--spacing-xs);
  font-size: var(--font-size-sm);
  font-weight: 500;
  cursor: pointer;
}

.count {
  white-space: nowrap;
}

.saved-tip {
  margin-left: auto;
  color: var(--color-success);
  font-size: var(--font-size-sm);
}

.empty-filter {
  padding: var(--spacing-md) 0;
  text-align: center;
  font-size: var(--font-size-sm);
}

.user-list {
  display: flex;
  flex-direction: column;
  gap: var(--spacing-xs);
}

.user-item {
  display: flex;
  align-items: center;
  gap: var(--spacing-sm);
  padding: var(--spacing-sm) var(--spacing-md);
  border: 1px solid var(--color-border);
  border-radius: var(--radius-sm);
  background: var(--color-surface);
  cursor: pointer;
  transition: border-color 0.15s ease, background 0.15s ease;
}

.user-item:hover {
  border-color: var(--color-border-strong);
}

.user-item.checked {
  border-color: var(--color-primary);
  background: var(--color-primary-soft);
}

.user-item input {
  flex: none;
  accent-color: var(--color-primary);
}

.user-item .name {
  flex: 1;
  min-width: 0;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
  font-weight: 500;
}

/* Fixed slots keep 状态 / 到期 / 节点数 in the same x-position on every row. */
.user-item .status-cell {
  flex: none;
  width: 72px;
}

.user-item .meta.date {
  flex: none;
  min-width: 176px;
}

.user-item .meta.nodes {
  flex: none;
  min-width: 60px;
}

.user-item .meta {
  white-space: nowrap;
}

@media (max-width: 560px) {
  .user-item {
    flex-wrap: wrap;
  }

  .saved-tip {
    margin-left: 0;
  }
}
</style>
