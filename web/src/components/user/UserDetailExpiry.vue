<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { expireUserNow, updateUser } from '@/api/users'
import { errorMessage } from '@/api/http'
import type { UserDetail } from '@/api/types'
import ConfirmDialog from '@/components/ConfirmDialog.vue'
import ErrorBanner from '@/components/ErrorBanner.vue'
import ProgressBar from '@/components/ProgressBar.vue'
import StatusBadge from '@/components/StatusBadge.vue'
import LoadingSpinner from '@/components/ui/LoadingSpinner.vue'
import ToggleSwitch from '@/components/ui/ToggleSwitch.vue'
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

// Switching users must reset the inline editor, any stale error and the
// confirm dialog, otherwise the new user inherits the previous one's state.
watch(
  () => props.user.id,
  () => {
    editing.value = false
    saving.value = false
    expiring.value = false
    error.value = ''
    showExpireConfirm.value = false
  },
)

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

const timelineTone = computed<'primary' | 'warning' | 'danger'>(() => {
  if (remainingTone.value === 'danger') return 'danger'
  if (remainingTone.value === 'warning') return 'warning'
  return 'primary'
})

const remainingDays = computed(() => {
  const iso = props.user.expires_at
  if (!iso) return 0
  const time = new Date(iso).getTime()
  if (Number.isNaN(time)) return 0
  return Math.max(0, Math.ceil((time - Date.now()) / 86_400_000))
})

const heroValue = computed(() => (props.user.expires_at ? `${remainingDays.value} 天` : '∞'))

const heroLabel = computed(() => {
  if (!props.user.expires_at) return '长期有效'
  return remainingTone.value === 'danger' ? '已到期' : '剩余时间'
})

async function extendByDays(days: number) {
  const targetId = props.user.id
  saving.value = true
  error.value = ''
  try {
    const baseMs = props.user.expires_at
      ? Math.max(Date.now(), new Date(props.user.expires_at).getTime())
      : Date.now()
    const nextIso = new Date(baseMs + days * 86_400_000).toISOString()
    const updated = await updateUser(targetId, { expires_at: nextIso })
    if (targetId !== props.user.id) return
    toast.show(`有效期已延长 ${days} 天`, 'success')
    emit('updated', updated)
  } catch (err) {
    if (targetId !== props.user.id) return
    error.value = errorMessage(err)
  } finally {
    if (targetId === props.user.id) saving.value = false
  }
}

async function save() {
  const targetId = props.user.id
  const iso = noExpiry.value ? null : localInputToIso(expiresInput.value)
  if (!noExpiry.value && iso === null) {
    error.value = '请选择有效的到期时间，或开启永不过期'
    return
  }
  saving.value = true
  error.value = ''
  try {
    const updated = await updateUser(targetId, { expires_at: iso })
    if (targetId !== props.user.id) return
    editing.value = false
    toast.show('到期时间已更新', 'success')
    emit('updated', updated)
  } catch (err) {
    if (targetId !== props.user.id) return
    error.value = errorMessage(err)
  } finally {
    if (targetId === props.user.id) saving.value = false
  }
}

async function expireNow() {
  const targetId = props.user.id
  expiring.value = true
  error.value = ''
  try {
    const updated = await expireUserNow(targetId)
    if (targetId !== props.user.id) return
    showExpireConfirm.value = false
    toast.show('用户已设为立即过期')
    emit('updated', updated)
  } catch (err) {
    if (targetId !== props.user.id) return
    error.value = errorMessage(err)
  } finally {
    if (targetId === props.user.id) expiring.value = false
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
      <div class="expiry-hero">
        <strong
          class="hero-num"
          :class="timelineTone"
        >{{ heroValue }}</strong>
        <span class="hero-label">{{ heroLabel }}</span>
      </div>

      <div
        v-if="props.user.expires_at"
        class="expiry-progress"
      >
        <ProgressBar
          :percent="timelinePercent"
          :tone="timelineTone"
        />
      </div>

      <dl class="kv-compact expiry-kv">
        <dt>开始</dt>
        <dd class="mono">
          {{ formatDate(props.user.started_at || props.user.created_at) }}
        </dd>
        <dt>到期</dt>
        <dd
          class="mono"
          :class="{ 'text-secondary': !props.user.expires_at }"
        >
          {{ props.user.expires_at ? formatDate(props.user.expires_at) : '—' }}
        </dd>
      </dl>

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
          class="btn danger ghost small act-danger"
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
      <label class="toggle-row panel">
        <span class="toggle-row-text">
          <span class="toggle-row-label">永不过期</span>
          <span class="toggle-row-desc">关闭后可自定义到期时间</span>
        </span>
        <ToggleSwitch
          v-model="noExpiry"
          label="永不过期"
        />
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
          :class="{ 'is-loading': saving }"
          :disabled="saving"
          @click="save"
        >
          <LoadingSpinner
            v-if="saving"
            size="sm"
          />
          保存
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
.expiry-hero {
  display: flex;
  flex-direction: column;
  align-items: center;
  justify-content: center;
  gap: 5px;
  margin: auto 0;
  padding: 14px 0 12px;
}

.hero-num {
  font-size: 26px;
  font-weight: 600;
  letter-spacing: -0.04em;
  line-height: 1;
  color: var(--color-primary);
  font-variant-numeric: tabular-nums;
}

.hero-num.warning {
  color: var(--color-warning);
}

.hero-num.danger {
  color: var(--color-danger);
}

.hero-label {
  font-size: 11px;
  color: var(--color-text-secondary);
}

.expiry-progress {
  padding-bottom: 12px;
}

.quick-acts {
  display: flex;
  gap: 6px;
  flex-wrap: wrap;
  margin-top: auto;
  padding-top: 12px;
}

.quick-acts .act-danger {
  margin-left: auto;
}

.expiry-editor {
  flex: 1;
  display: flex;
  flex-direction: column;
  gap: 12px;
  margin-top: 14px;
}

.editor-acts {
  display: flex;
  justify-content: flex-end;
  gap: 8px;
  margin-top: auto;
  padding-top: 4px;
}
</style>
