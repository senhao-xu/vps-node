<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { expireUserNow, updateUser } from '@/api/users'
import { errorMessage } from '@/api/http'
import type { UserDetail } from '@/api/types'
import ConfirmDialog from '@/components/ConfirmDialog.vue'
import ErrorBanner from '@/components/ErrorBanner.vue'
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

const todayDate = computed(() => formatDate(new Date().toISOString()))

const elapsedLabel = computed(() => {
  if (!props.user.expires_at) return ''
  if (remainingTone.value === 'danger') return '已到期'
  const startStr = props.user.started_at || props.user.created_at
  const start = new Date(startStr).getTime()
  if (!Number.isNaN(start) && Date.now() < start) return '未开始'
  return `已过 ${Math.round(timelinePercent.value)}%`
})

const dotPosition = computed(
  () => `clamp(7px, ${timelinePercent.value}%, calc(100% - 7px))`,
)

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
    error.value = '请选择有效的到期时间，或开启永不过期'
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
        <div class="tl-meta">
          <span class="tl-today">
            <i
              class="status-dot"
              :class="timelineTone"
              aria-hidden="true"
            />
            <span>今天</span>
            <span class="mono">{{ todayDate }}</span>
          </span>
          <span
            class="tl-pct mono"
            :class="timelineTone"
          >{{ elapsedLabel }}</span>
        </div>
        <div
          class="tl-track"
          role="progressbar"
          :aria-valuenow="Math.round(timelinePercent)"
          aria-valuemin="0"
          aria-valuemax="100"
          aria-label="有效期进度"
        >
          <div class="tl-rail">
            <i
              v-if="timelinePercent >= 0.5"
              class="tl-fill"
              :class="timelineTone"
              :style="{ width: `${timelinePercent}%` }"
            />
          </div>
          <span
            class="tl-dot"
            :class="timelineTone"
            :style="{ left: dotPosition }"
            aria-hidden="true"
          />
        </div>
        <div class="tl-labels">
          <span class="tl-endpoint">
            <span class="tl-endpoint-k">开始</span>
            <span class="mono">{{ formatDate(props.user.started_at || props.user.created_at) }}</span>
          </span>
          <span class="tl-endpoint tl-endpoint-end">
            <span class="tl-endpoint-k">到期</span>
            <span class="mono">{{ formatDate(props.user.expires_at) }}</span>
          </span>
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
  display: flex;
  flex-direction: column;
  gap: 8px;
  margin: auto 0;
  padding: 16px 0 6px;
}

.tl-meta {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
  flex-wrap: wrap;
  font-size: 11.5px;
}

.tl-today {
  display: inline-flex;
  align-items: center;
  gap: 6px;
  color: var(--color-text-ink-2);
  font-weight: 560;
}

.tl-pct {
  font-size: 11.5px;
  font-weight: 600;
  color: var(--color-text-secondary);
}

.tl-pct.warning {
  color: var(--color-warning);
}

.tl-pct.danger {
  color: var(--color-danger);
}

.tl-track {
  position: relative;
  display: flex;
  align-items: center;
  height: 14px;
}

.tl-rail {
  position: relative;
  width: 100%;
  height: 8px;
  border-radius: var(--radius-full);
  background: var(--color-sunken);
  overflow: hidden;
}

.tl-fill {
  position: absolute;
  inset: 0 auto 0 0;
  border-radius: inherit;
  background: var(--color-primary);
  transition: width 0.25s ease;
}

.tl-fill.warning {
  background: var(--color-warning);
}

.tl-fill.danger {
  background: var(--color-danger);
}

.tl-dot {
  position: absolute;
  top: 50%;
  z-index: 1;
  width: 14px;
  height: 14px;
  border: 2.5px solid var(--color-surface);
  border-radius: var(--radius-full);
  background: var(--color-accent);
  box-shadow: 0 0 0 1px var(--color-accent-border), var(--shadow-sm);
  transform: translate(-50%, -50%);
  transition: left 0.25s ease;
}

.tl-dot.warning {
  background: var(--color-warning);
  box-shadow: 0 0 0 1px var(--color-warning-border), var(--shadow-sm);
}

.tl-dot.danger {
  background: var(--color-danger);
  box-shadow: 0 0 0 1px var(--color-danger-border), var(--shadow-sm);
}

.tl-labels {
  display: flex;
  justify-content: space-between;
  gap: 8px;
  flex-wrap: wrap;
  font-size: 11.5px;
  color: var(--color-text-secondary);
}

.tl-endpoint {
  display: inline-flex;
  align-items: center;
  gap: 5px;
}

.tl-endpoint-end {
  margin-left: auto;
}

.tl-endpoint-k {
  color: var(--color-text-faint);
}

.no-exp-text {
  margin: auto 0;
  padding: 16px 0 6px;
  font-size: 13px;
}

.quick-acts {
  display: flex;
  gap: 6px;
  flex-wrap: wrap;
  padding-top: 12px;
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
