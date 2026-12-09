<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { expireUserNow, updateUser } from '@/api/users'
import { errorMessage } from '@/api/http'
import type { UserDetail } from '@/api/types'
import ConfirmDialog from '@/components/ConfirmDialog.vue'
import ErrorBanner from '@/components/ErrorBanner.vue'
import StatusBadge from '@/components/StatusBadge.vue'
import { useToastStore } from '@/stores/toast'
import { formatDate, formatRemaining, isoToLocalInput, localInputToIso } from '@/utils/format'

const props = defineProps<{
  user: UserDetail
}>()

const emit = defineEmits<{
  (e: 'updated', user: UserDetail): void
}>()

const toast = useToastStore()

const editing = ref(false)
const noExpiry = ref(false)
const expiresInput = ref('')
const saving = ref(false)
const error = ref('')
const showExpireConfirm = ref(false)
const expiring = ref(false)

watch(editing, (editingNow) => {
  if (!editingNow) return
  error.value = ''
  noExpiry.value = props.user.expires_at === null
  expiresInput.value = isoToLocalInput(props.user.expires_at)
})

const remaining = computed(() => formatRemaining(props.user.expires_at))

const remainingTone = computed<'success' | 'warning' | 'danger' | 'muted'>(() => {
  if (!props.user.expires_at) return 'muted'
  const time = new Date(props.user.expires_at).getTime()
  if (Number.isNaN(time)) return 'muted'
  const diff = time - Date.now()
  if (diff <= 0) return 'danger'
  if (diff <= 7 * 86_400_000) return 'warning'
  return 'success'
})

const timelinePercent = computed(() => {
  if (!props.user.expires_at) return 0
  const startStr = props.user.started_at || props.user.created_at
  const start = new Date(startStr).getTime()
  const end = new Date(props.user.expires_at).getTime()
  if (Number.isNaN(start) || Number.isNaN(end) || end <= start) return 100
  const ratio = (Date.now() - start) / (end - start)
  return Math.min(100, Math.max(0, ratio * 100))
})

async function extendByDays(days: number) {
  saving.value = true
  error.value = ''
  try {
    const baseMs = props.user.expires_at
      ? Math.max(Date.now(), new Date(props.user.expires_at).getTime())
      : Date.now()
    const nextIso = new Date(baseMs + days * 86_400_000).toISOString()
    const updated = await updateUser(props.user.id, { expires_at: nextIso })
    toast.show(`有效期已延长 ${days} 天`, 'success')
    emit('updated', updated)
  } catch (err) {
    error.value = errorMessage(err)
  } finally {
    saving.value = false
  }
}

async function save() {
  const iso = noExpiry.value ? null : localInputToIso(expiresInput.value)
  if (!noExpiry.value && iso === null) {
    error.value = '请选择有效的到期时间，或勾选永不过期'
    return
  }
  saving.value = true
  error.value = ''
  try {
    const updated = await updateUser(props.user.id, { expires_at: iso })
    editing.value = false
    toast.show('到期时间已更新', 'success')
    emit('updated', updated)
  } catch (err) {
    error.value = errorMessage(err)
  } finally {
    saving.value = false
  }
}

async function expireNow() {
  expiring.value = true
  error.value = ''
  try {
    const updated = await expireUserNow(props.user.id)
    showExpireConfirm.value = false
    toast.show('用户已设为立即过期')
    emit('updated', updated)
  } catch (err) {
    error.value = errorMessage(err)
  } finally {
    expiring.value = false
  }
}
</script>

<template>
  <div class="card">
    <div class="card-head">
      <h2 class="card-title">
        有效期
      </h2>
      <StatusBadge
        variant="tag"
        :label="remaining"
        :tone="remainingTone"
      />
    </div>

    <ErrorBanner
      :message="error"
      @dismiss="error = ''"
    />

    <template v-if="!editing">
      <div
        v-if="props.user.expires_at"
        class="tl-wrap"
      >
        <div class="tl-track">
          <i
            class="tl-fill"
            :style="{ width: `${timelinePercent}%` }"
          />
          <span
            class="tl-now"
            :style="{ left: `${timelinePercent}%` }"
          />
        </div>
        <div class="tl-labels mono">
          <span>{{ formatDate(props.user.started_at || props.user.created_at) }}</span>
          <span>{{ formatDate(props.user.expires_at) }}</span>
        </div>
      </div>
      <p
        v-else
        class="no-exp-text text-secondary"
      >
        未设置到期时间（长期有效）
      </p>

      <div class="quick-acts">
        <button
          type="button"
          class="btn secondary small"
          :disabled="saving"
          @click="extendByDays(30)"
        >
          +30 天
        </button>
        <button
          type="button"
          class="btn secondary small"
          :disabled="saving"
          @click="extendByDays(90)"
        >
          +90 天
        </button>
        <button
          type="button"
          class="btn secondary small"
          :disabled="saving"
          @click="extendByDays(365)"
        >
          +1 年
        </button>
        <button
          type="button"
          class="btn secondary small"
          @click="editing = true"
        >
          自定义…
        </button>
        <button
          type="button"
          class="btn danger secondary small"
          @click="showExpireConfirm = true"
        >
          立即过期
        </button>
      </div>
    </template>

    <div
      v-else
      class="expiry-editor"
    >
      <label class="checkbox-label">
        <input
          v-model="noExpiry"
          type="checkbox"
        >
        永不过期
      </label>
      <input
        v-if="!noExpiry"
        v-model="expiresInput"
        type="datetime-local"
      >
      <div class="editor-acts">
        <button
          type="button"
          class="btn secondary small"
          @click="editing = false"
        >
          取消
        </button>
        <button
          type="button"
          class="btn small"
          :disabled="saving"
          @click="save"
        >
          {{ saving ? '保存中…' : '保存' }}
        </button>
      </div>
    </div>

    <ConfirmDialog
      :open="showExpireConfirm"
      title="立即过期"
      :message="`确定让用户「${props.user.username}」立即过期吗？\n到期时间将设为当前时间，该用户将无法使用任何节点。`"
      danger
      confirm-text="立即过期"
      :loading="expiring"
      @cancel="showExpireConfirm = false"
      @confirm="expireNow"
    />
  </div>
</template>

<style scoped>
.tl-wrap {
  margin-top: 22px;
}

.tl-track {
  position: relative;
  height: 7px;
  border-radius: var(--radius-full);
  background: var(--color-sunken);
  margin-bottom: 8px;
}

.tl-fill {
  position: absolute;
  inset: 0 auto 0 0;
  border-radius: inherit;
  background: var(--color-primary);
}

.tl-now {
  position: absolute;
  top: -6px;
  width: 2px;
  height: 19px;
  background: var(--color-accent);
}

.tl-now::after {
  content: '今天';
  position: absolute;
  top: -17px;
  left: 50%;
  transform: translateX(-50%);
  font-size: 10.5px;
  font-weight: 600;
  color: var(--color-accent);
  white-space: nowrap;
}

.tl-labels {
  display: flex;
  justify-content: space-between;
  font-size: 11.5px;
  color: var(--color-text-secondary);
}

.no-exp-text {
  margin: 14px 0 0;
  font-size: 13px;
}

.quick-acts {
  display: flex;
  gap: 6px;
  flex-wrap: wrap;
  margin-top: auto;
  padding-top: 14px;
}

.expiry-editor {
  display: flex;
  flex-direction: column;
  gap: 10px;
  margin-top: 14px;
}

.editor-acts {
  display: flex;
  justify-content: flex-end;
  gap: 8px;
}
</style>
