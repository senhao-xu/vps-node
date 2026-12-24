<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { getNodeUsers, putNodeUsers } from '@/api/nodes'
import { errorMessage } from '@/api/http'
import type { NodeBrief, User } from '@/api/types'
import EmptyState from '@/components/ui/EmptyState.vue'
import LoadingSpinner from '@/components/ui/LoadingSpinner.vue'
import ErrorBanner from '@/components/ErrorBanner.vue'
import ModalDialog from '@/components/ModalDialog.vue'
import StatusBadge from '@/components/StatusBadge.vue'
import { displayUserStatus } from '@/utils/labels'
import { formatDateTime } from '@/utils/format'

const props = withDefaults(
  defineProps<{
    open: boolean
    node?: NodeBrief | null
  }>(),
  { node: null },
)

const emit = defineEmits<{
  (e: 'close'): void
  (e: 'saved'): void
}>()

const users = ref<User[]>([])
const authorizedIds = ref<number[]>([])
const groupUserIds = ref<number[]>([])
const selected = ref<number[]>([])
const loading = ref(false)
const saving = ref(false)
const error = ref('')
const savedTip = ref(false)

const effectiveCount = computed(
  () => new Set([...selected.value, ...groupUserIds.value]).size,
)
const nonGroupUsers = computed(() =>
  users.value.filter((u) => !groupUserIds.value.includes(u.id)),
)
const allSelected = computed(
  () =>
    selected.value.length > 0 &&
    nonGroupUsers.value.every((u) => selected.value.includes(u.id)),
)
const someSelected = computed(() => selected.value.length > 0 && !allSelected.value)
const dirty = computed(() => !sameIds(selected.value, authorizedIds.value))

function sameIds(a: number[], b: number[]): boolean {
  return a.length === b.length && [...a].sort().join(',') === [...b].sort().join(',')
}

function toggleAll(checked: boolean) {
  if (checked) {
    const next = new Set(selected.value)
    for (const u of nonGroupUsers.value) next.add(u.id)
    selected.value = [...next]
  } else {
    selected.value = []
  }
  savedTip.value = false
}

function viaGroupOnly(user: User): boolean {
  return groupUserIds.value.includes(user.id) && !selected.value.includes(user.id)
}

function toggleUser(user: User, checked: boolean) {
  selected.value = checked
    ? [...selected.value, user.id]
    : selected.value.filter((id) => id !== user.id)
  savedTip.value = false
}

let loadSeq = 0

async function load() {
  const node = props.node
  if (!node) return
  const seq = ++loadSeq
  loading.value = true
  error.value = ''
  try {
    const result = await getNodeUsers(node.id)
    if (seq !== loadSeq) return
    users.value = result.users
    authorizedIds.value = [...result.user_ids]
    groupUserIds.value = [...result.group_user_ids]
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
  const node = props.node
  if (!props.open || !node || !dirty.value) return
  const seq = ++loadSeq
  saving.value = true
  error.value = ''
  try {
    const result = await putNodeUsers(node.id, selected.value)
    if (!props.open || seq !== loadSeq) return
    users.value = result.users
    authorizedIds.value = [...result.user_ids]
    groupUserIds.value = [...result.group_user_ids]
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
    authorizedIds.value = []
    groupUserIds.value = []
    selected.value = []
    void load()
  },
)
</script>

<template>
  <ModalDialog
    :open="props.open"
    :title="`节点用户授权 · ${props.node?.name ?? ''}`"
    subtitle="勾选单独授权的用户；标记「权限组」的用户已通过权限组获得该节点。保存后立即生效，Agent 将在下次同步时应用。"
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
        hint="先在用户页创建用户，再回到这里授权。"
      />
    </template>

    <template v-else>
      <div class="list-head">
        <label class="toggle-all">
          <input
            type="checkbox"
            :checked="allSelected"
            :indeterminate="someSelected"
            :disabled="nonGroupUsers.length === 0 && selected.length === 0"
            aria-label="全选单独授权用户"
            @change="toggleAll(($event.target as HTMLInputElement).checked)"
          >
          <span>全选</span>
        </label>
        <span class="count chip">已授权 {{ effectiveCount }} / {{ users.length }}</span>
        <span
          v-if="savedTip"
          class="saved-tip"
        >已保存</span>
      </div>
      <div class="user-list">
        <label
          v-for="user in users"
          :key="user.id"
          class="user-item"
          :class="{ checked: selected.includes(user.id), inherited: viaGroupOnly(user) }"
          :title="viaGroupOnly(user) ? '通过权限组获得，需在权限组中修改' : undefined"
        >
          <input
            type="checkbox"
            :checked="selected.includes(user.id) || viaGroupOnly(user)"
            :disabled="viaGroupOnly(user)"
            @change="toggleUser(user, ($event.target as HTMLInputElement).checked)"
          >
          <span
            class="name"
            :title="user.username"
          >{{ user.username }}</span>
          <span
            v-if="groupUserIds.includes(user.id)"
            class="meta chip inherit-chip"
          >权限组</span>
          <StatusBadge
            :label="displayUserStatus(user).label"
            :tone="displayUserStatus(user).tone"
          />
          <span
            v-if="user.expires_at"
            class="meta chip"
          >{{ formatDateTime(user.expires_at) }} 到期</span>
          <span class="meta chip">{{ user.node_count }} 节点</span>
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
        :disabled="!dirty || saving"
        :title="dirty ? '' : '勾选变化后可保存'"
        @click="save"
      >
        {{ saving ? '保存中…' : '保存授权' }}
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

.user-item.inherited {
  border-style: dashed;
  border-color: var(--color-primary);
  cursor: default;
}

.inherit-chip {
  color: var(--color-primary);
}

.user-item .name {
  flex: 1;
  min-width: 0;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
  font-weight: 500;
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
