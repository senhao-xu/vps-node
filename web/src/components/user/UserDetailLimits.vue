<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { Pencil } from 'lucide-vue-next'
import { updateUser } from '@/api/users'
import { errorMessage } from '@/api/http'
import type { UserDetail } from '@/api/types'
import ErrorBanner from '@/components/ErrorBanner.vue'
import LoadingSpinner from '@/components/ui/LoadingSpinner.vue'
import { formatDateTime } from '@/utils/format'

const props = defineProps<{
  user: UserDetail
}>()

const emit = defineEmits<{
  (e: 'updated', user: UserDetail): void
}>()

const editing = ref(false)
const speedLimit = ref<number | null>(0)
const deviceLimit = ref<number | null>(0)
const saving = ref(false)
const error = ref('')

function validLimit(value: number | null): value is number {
  return value !== null && Number.isInteger(value) && value >= 0
}

watch(
  () => props.user.id,
  () => {
    editing.value = false
    saving.value = false
    error.value = ''
  },
)

watch(editing, (editingNow) => {
  if (!editingNow) return
  error.value = ''
  speedLimit.value = props.user.speed_limit
  deviceLimit.value = props.user.device_limit
})

const speedText = computed(() =>
  props.user.speed_limit > 0 ? `${props.user.speed_limit} Mbps` : '不限速',
)

const deviceText = computed(() =>
  props.user.device_limit > 0 ? `${props.user.device_limit} 台` : '不限制',
)

async function save() {
  const targetId = props.user.id
  if (!validLimit(speedLimit.value) || !validLimit(deviceLimit.value)) {
    error.value = '限速与设备数必须是不小于 0 的整数（0 表示不限制）'
    return
  }
  saving.value = true
  error.value = ''
  try {
    const updated = await updateUser(targetId, {
      speed_limit: speedLimit.value,
      device_limit: deviceLimit.value,
    })
    if (targetId !== props.user.id) return
    editing.value = false
    emit('updated', updated)
  } catch (err) {
    if (targetId !== props.user.id) return
    error.value = errorMessage(err)
  } finally {
    if (targetId === props.user.id) saving.value = false
  }
}
</script>

<template>
  <section class="card">
    <div class="card-head">
      <h2 class="card-title">
        连接概况
      </h2>
      <button
        type="button"
        class="btn ghost small"
        @click="editing = !editing"
      >
        <Pencil :size="13" />
        {{ editing ? '取消' : '编辑' }}
      </button>
    </div>
    <ErrorBanner
      :message="error"
      @dismiss="error = ''"
    />

    <dl
      v-if="!editing"
      class="kv-compact limits-kv"
    >
      <dt>限速</dt>
      <dd class="num">
        {{ speedText }}
      </dd>
      <dt>设备数限制</dt>
      <dd class="num">
        {{ deviceText }}
      </dd>
      <dt>在线设备</dt>
      <dd class="num">
        {{ props.user.online_count }} 台
      </dd>
      <dt>最后在线</dt>
      <dd class="mono text-secondary">
        {{ props.user.last_online_at ? formatDateTime(props.user.last_online_at) : '—' }}
      </dd>
    </dl>

    <div
      v-else
      class="limits-editor"
    >
      <div class="field">
        <label for="user-speed-limit">限速（Mbps，0 = 不限速）</label>
        <input
          id="user-speed-limit"
          v-model.number="speedLimit"
          class="num"
          type="number"
          min="0"
          step="1"
        >
      </div>
      <div class="field">
        <label for="user-device-limit">设备数限制（0 = 不限制）</label>
        <input
          id="user-device-limit"
          v-model.number="deviceLimit"
          class="num"
          type="number"
          min="0"
          step="1"
        >
      </div>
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
  </section>
</template>

<style scoped>
.limits-kv {
  margin-top: 14px;
}

.limits-editor {
  display: flex;
  align-items: flex-end;
  gap: var(--spacing-sm);
  flex-wrap: wrap;
  margin-top: 14px;
}

.limits-editor .field {
  flex: 1 1 140px;
}

@media (max-width: 560px) {
  .limits-editor .btn {
    width: 100%;
  }
}
</style>
