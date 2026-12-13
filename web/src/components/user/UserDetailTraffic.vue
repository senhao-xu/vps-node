<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { Pencil, RotateCcw } from 'lucide-vue-next'
import { resetUserTraffic, updateUser } from '@/api/users'
import { errorMessage } from '@/api/http'
import type { TrafficResetMode, UpdateUserInput, UserDetail } from '@/api/types'
import AppSelect from '@/components/ui/AppSelect.vue'
import ConfirmDialog from '@/components/ConfirmDialog.vue'
import ErrorBanner from '@/components/ErrorBanner.vue'
import LoadingSpinner from '@/components/ui/LoadingSpinner.vue'
import ToggleSwitch from '@/components/ui/ToggleSwitch.vue'
import { useToastStore } from '@/stores/toast'
import type { QuotaUnit } from '@/utils/format'
import { formatBytes, formatDateTime, quotaFromInput, splitQuota } from '@/utils/format'
import { QUOTA_UNIT_OPTIONS, TRAFFIC_RESET_MODE_OPTIONS, trafficResetModeLabel } from '@/utils/labels'

const props = defineProps<{
  user: UserDetail
}>()

const emit = defineEmits<{
  (e: 'updated', user: UserDetail): void
}>()

const toast = useToastStore()
const unlimited = computed(() => props.user.transfer_enable <= 0)
const followsGroup = computed(() => props.user.traffic_source === 'group')
const hasGroup = computed(() => (props.user.group_ids?.length ?? 0) > 0)

const editing = ref(false)
const editUnlimited = ref(false)
const editValue = ref<number | null>(null)
const editUnit = ref<QuotaUnit>('GB')
const editResetMode = ref<TrafficResetMode>('none')
const saving = ref(false)
const error = ref('')
const showResetConfirm = ref(false)
const resetting = ref(false)

const UNIT_OPTIONS = [...QUOTA_UNIT_OPTIONS]
const RESET_MODE_OPTIONS = [...TRAFFIC_RESET_MODE_OPTIONS]

const RADIUS = 50
const CIRCUMFERENCE = 2 * Math.PI * RADIUS

const usedRatio = computed(() => {
  if (unlimited.value) return 0
  return Math.min(1, Math.max(0, props.user.used_percent / 100))
})

const ringStroke = computed(() => {
  if (unlimited.value) return 'var(--color-border-strong)'
  if (props.user.used_percent >= 90) return 'var(--color-danger)'
  if (props.user.used_percent >= 75) return 'var(--color-warning)'
  return 'var(--color-primary)'
})

watch(
  () => props.user.id,
  () => {
    editing.value = false
    saving.value = false
    resetting.value = false
    showResetConfirm.value = false
    error.value = ''
  },
)

watch(editing, (editingNow) => {
  if (!editingNow) return
  error.value = ''
  const split = splitQuota(props.user.transfer_enable)
  editUnlimited.value = unlimited.value
  editValue.value = unlimited.value ? 200 : split.value
  editUnit.value = unlimited.value ? 'GB' : split.unit
  editResetMode.value = props.user.traffic_reset_mode
})

function applyPreset(val: number, unit: QuotaUnit) {
  editUnlimited.value = false
  editValue.value = val
  editUnit.value = unit
}

function formatResetTime(iso: string | null): string {
  return formatDateTime(iso).slice(0, 16)
}

async function saveQuota() {
  const targetId = props.user.id
  let transferEnable = 0
  if (!editUnlimited.value) {
    const value = editValue.value
    if (typeof value !== 'number' || !Number.isFinite(value) || value < 0) {
      error.value = '请输入有效的流量额度'
      return
    }
    transferEnable = quotaFromInput(value, editUnit.value)
  }
  const input: UpdateUserInput = { transfer_enable: transferEnable }
  if (editResetMode.value !== props.user.traffic_reset_mode) {
    input.traffic_reset_mode = editResetMode.value
  }
  saving.value = true
  error.value = ''
  try {
    const updated = await updateUser(targetId, input)
    if (targetId !== props.user.id) return
    editing.value = false
    toast.show('流量设置已更新', 'success')
    emit('updated', updated)
  } catch (err) {
    if (targetId !== props.user.id) return
    error.value = errorMessage(err)
  } finally {
    if (targetId === props.user.id) saving.value = false
  }
}

async function followGroup() {
  const targetId = props.user.id
  saving.value = true
  error.value = ''
  try {
    const updated = await updateUser(targetId, { traffic_source: 'group' })
    if (targetId !== props.user.id) return
    editing.value = false
    toast.show('已切换为跟随权限组模板', 'success')
    emit('updated', updated)
  } catch (err) {
    if (targetId !== props.user.id) return
    error.value = errorMessage(err)
  } finally {
    if (targetId === props.user.id) saving.value = false
  }
}

async function resetTraffic() {
  const targetId = props.user.id
  resetting.value = true
  error.value = ''
  try {
    const updated = await resetUserTraffic(targetId)
    if (targetId !== props.user.id) return
    showResetConfirm.value = false
    toast.show('已用流量已清零', 'success')
    emit('updated', updated)
  } catch (err) {
    if (targetId !== props.user.id) return
    error.value = errorMessage(err)
  } finally {
    if (targetId === props.user.id) resetting.value = false
  }
}
</script>

<template>
  <div class="card">
    <div class="card-head">
      <h2 class="card-title">
        流量额度
      </h2>
      <div class="card-head-actions">
        <button
          type="button"
          class="btn ghost small"
          @click="showResetConfirm = true"
        >
          <RotateCcw :size="13" />
          重置
        </button>
        <button
          type="button"
          class="btn ghost small"
          @click="editing = !editing"
        >
          <Pencil :size="13" />
          {{ editing ? '取消' : '编辑' }}
        </button>
      </div>
    </div>

    <ErrorBanner
      :message="error"
      @dismiss="error = ''"
    />

    <div
      v-if="!editing"
      class="ring-wrap"
    >
      <div class="ring">
        <svg
          width="118"
          height="118"
          viewBox="0 0 118 118"
          aria-hidden="true"
        >
          <circle
            cx="59"
            cy="59"
            :r="RADIUS"
            fill="none"
            stroke="var(--color-sunken)"
            stroke-width="10"
          />
          <!-- A zero-length round-cap dash renders as a stray dot; hide it. -->
          <circle
            v-if="usedRatio > 0"
            cx="59"
            cy="59"
            :r="RADIUS"
            fill="none"
            :stroke="ringStroke"
            stroke-width="10"
            stroke-linecap="round"
            :stroke-dasharray="`${CIRCUMFERENCE * usedRatio} ${CIRCUMFERENCE}`"
          />
        </svg>
        <div class="ring-center">
          <strong class="num">{{ unlimited ? '∞' : `${Math.round(props.user.used_percent)}%` }}</strong>
          <span>{{ unlimited ? '不限额' : '已使用' }}</span>
        </div>
      </div>

      <div class="stat-list">
        <div class="stat-row">
          <span>参数来源</span>
          <strong
            class="source-badge"
            :class="{ group: followsGroup }"
          >{{ followsGroup ? '跟随权限组' : '自定义' }}</strong>
        </div>
        <div class="stat-row">
          <span>总额度</span>
          <strong class="num">{{ unlimited ? '不限' : formatBytes(props.user.transfer_enable) }}</strong>
        </div>
        <div class="stat-row">
          <span>已使用</span>
          <strong class="num">{{ formatBytes(props.user.used_bytes) }}</strong>
        </div>
        <div class="stat-row">
          <span>剩余</span>
          <strong class="num">{{ unlimited ? '不限' : formatBytes(props.user.remaining_bytes) }}</strong>
        </div>
        <div class="stat-row">
          <span>↑ 上传</span>
          <strong class="num">{{ formatBytes(props.user.u) }}</strong>
        </div>
        <div class="stat-row">
          <span>↓ 下载</span>
          <strong class="num">{{ formatBytes(props.user.d) }}</strong>
        </div>
        <div
          v-if="props.user.traffic_reset_mode !== 'none'"
          class="stat-row"
        >
          <span>流量重置</span>
          <strong>{{ trafficResetModeLabel(props.user.traffic_reset_mode) }}</strong>
        </div>
        <div
          v-if="props.user.next_reset_at"
          class="stat-row"
        >
          <span>下次重置</span>
          <strong class="num">{{ formatResetTime(props.user.next_reset_at) }}</strong>
        </div>
        <div
          v-if="props.user.last_reset_at"
          class="stat-row"
        >
          <span>上次重置</span>
          <strong class="num">{{ formatResetTime(props.user.last_reset_at) }}</strong>
        </div>
      </div>
    </div>

    <div
      v-else
      class="quota-editor"
    >
      <div
        v-if="followsGroup"
        class="follow-banner"
      >
        该用户当前跟随权限组流量模板；修改下方任一项将自动转为自定义配置。
      </div>

      <label class="toggle-row panel">
        <span class="toggle-row-text">
          <span class="toggle-row-label">不限流量</span>
          <span class="toggle-row-desc">关闭后可设置流量配额</span>
        </span>
        <ToggleSwitch
          v-model="editUnlimited"
          label="不限流量"
        />
      </label>

      <div
        v-if="!editUnlimited"
        class="quota-inputs"
      >
        <input
          v-model.number="editValue"
          class="quota-input num"
          type="number"
          min="0"
          step="any"
        >
        <div class="unit-cell">
          <AppSelect
            v-model="editUnit"
            :options="UNIT_OPTIONS"
            label="额度单位"
          />
        </div>
        <div class="presets">
          <button
            type="button"
            class="btn secondary small"
            @click="applyPreset(100, 'GB')"
          >
            100 GB
          </button>
          <button
            type="button"
            class="btn secondary small"
            @click="applyPreset(200, 'GB')"
          >
            200 GB
          </button>
          <button
            type="button"
            class="btn secondary small"
            @click="applyPreset(500, 'GB')"
          >
            500 GB
          </button>
          <button
            type="button"
            class="btn secondary small"
            @click="applyPreset(1, 'TB')"
          >
            1 TB
          </button>
        </div>
      </div>

      <div class="toggle-row panel">
        <span class="toggle-row-text">
          <span class="toggle-row-label">流量重置</span>
          <span class="toggle-row-desc">到期自动清零已用流量，总额度不变</span>
        </span>
        <div class="reset-cell">
          <AppSelect
            v-model="editResetMode"
            :options="RESET_MODE_OPTIONS"
            label="流量重置周期"
          />
        </div>
      </div>

      <div class="editor-acts">
        <button
          v-if="!followsGroup && hasGroup"
          type="button"
          class="btn small secondary"
          :disabled="saving"
          title="放弃自定义配置，重新继承所属权限组的流量模板"
          @click="followGroup"
        >
          跟随权限组
        </button>
        <button
          type="button"
          class="btn small"
          :class="{ 'is-loading': saving }"
          :disabled="saving"
          @click="saveQuota"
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
      :open="showResetConfirm"
      title="重置流量"
      :message="`确定重置用户「${props.user.username}」的已用流量吗？\n已用流量将清零，不影响流量总额度。`"
      confirm-text="重置"
      :loading="resetting"
      @cancel="showResetConfirm = false"
      @confirm="resetTraffic"
    />
  </div>
</template>

<style scoped>
.ring-wrap {
  display: flex;
  align-items: center;
  gap: 20px;
  margin: auto 0;
  padding-top: 14px;
}

.ring {
  position: relative;
  width: 118px;
  height: 118px;
  flex: none;
}

.ring svg {
  transform: rotate(-90deg);
}

.ring-center {
  position: absolute;
  inset: 0;
  display: flex;
  flex-direction: column;
  align-items: center;
  justify-content: center;
  text-align: center;
}

.ring-center strong {
  font-size: 22px;
  font-weight: 600;
  letter-spacing: -0.04em;
  line-height: 1;
}

.ring-center span {
  margin-top: 4px;
  font-size: 11px;
  color: var(--color-text-secondary);
}

.stat-list {
  flex: 1;
  min-width: 0;
  max-width: 320px;
  display: flex;
  flex-direction: column;
  gap: 8px;
}

.stat-row {
  display: flex;
  justify-content: space-between;
  gap: 8px;
  font-size: 12.5px;
}

.stat-row span {
  color: var(--color-text-secondary);
}

.stat-row strong {
  font-weight: 600;
}

.source-badge {
  font-size: 12px;
  padding: 1px 8px;
  border-radius: 999px;
  border: 1px solid var(--color-border);
  color: var(--color-text-secondary);
}

.source-badge.group {
  border-color: var(--color-primary);
  color: var(--color-primary);
}

.follow-banner {
  padding: 8px 10px;
  border: 1px dashed var(--color-border);
  border-radius: var(--radius-md);
  font-size: 12px;
  color: var(--color-text-secondary);
}

.quota-editor {
  flex: 1;
  display: flex;
  flex-direction: column;
  gap: 12px;
  margin-top: 14px;
}

.quota-inputs {
  display: flex;
  flex-wrap: wrap;
  gap: 8px;
  align-items: center;
}

.quota-input {
  width: 120px;
}

.presets {
  display: flex;
  gap: 6px;
  flex-wrap: wrap;
  width: 100%;
}

.unit-cell {
  width: 86px;
  flex: none;
}

.reset-cell {
  flex: none;
  width: 210px;
}

@media (max-width: 480px) {
  .toggle-row.panel {
    flex-wrap: wrap;
  }

  .reset-cell {
    width: 100%;
  }
}

.editor-acts {
  display: flex;
  justify-content: flex-end;
  gap: 8px;
  margin-top: auto;
  padding-top: 4px;
}

@media (max-width: 420px) {
  .ring-wrap {
    flex-direction: column;
    align-items: stretch;
  }

  .ring {
    align-self: center;
  }

  .stat-list {
    max-width: none;
  }
}
</style>
