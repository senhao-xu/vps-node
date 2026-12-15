<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { createUser } from '@/api/users'
import { fetchAllPages } from '@/api/pagination'
import { listNodes } from '@/api/nodes'
import { listServers } from '@/api/servers'
import { listGroups } from '@/api/groups'
import { errorMessage } from '@/api/http'
import type { CreateUserInput, Group, NodeBrief, Server, TrafficResetMode, UserCreated } from '@/api/types'
import type { QuotaUnit } from '@/utils/format'
import { localInputToIso, quotaFromInput } from '@/utils/format'
import { QUOTA_UNIT_OPTIONS, TRAFFIC_RESET_MODE_OPTIONS } from '@/utils/labels'
import AppSelect from '@/components/ui/AppSelect.vue'
import ErrorBanner from '@/components/ErrorBanner.vue'
import ModalDialog from '@/components/ModalDialog.vue'
import NodeChecklist from '@/components/NodeChecklist.vue'
import OneTimeSecret from '@/components/OneTimeSecret.vue'
import CopyText from '@/components/CopyText.vue'
import LoadingSpinner from '@/components/ui/LoadingSpinner.vue'
import ToggleSwitch from '@/components/ui/ToggleSwitch.vue'

const props = defineProps<{
  open: boolean
}>()

const emit = defineEmits<{
  (e: 'close'): void
  (e: 'created', user: UserCreated): void
}>()

const nodes = ref<NodeBrief[]>([])
const servers = ref<Server[]>([])
const username = ref('')
const unlimited = ref(true)
const quotaValue = ref<number | null>(null)
const quotaUnit = ref<QuotaUnit>('GB')
const speedLimit = ref<number | null>(0)
const deviceLimit = ref<number | null>(0)
const startedAt = ref('')
const expiresAt = ref('')
const trafficResetMode = ref<TrafficResetMode>('none')
const selectedNodeIds = ref<number[]>([])
const groups = ref<Group[]>([])
const selectedGroupIds = ref<number[]>([])
const submitting = ref(false)
const error = ref('')
const created = ref<UserCreated | null>(null)

const usernamePattern = /^[A-Za-z0-9_.-]{1,64}$/

const UNIT_OPTIONS = [...QUOTA_UNIT_OPTIONS]
const RESET_MODE_OPTIONS = [...TRAFFIC_RESET_MODE_OPTIONS]

watch(
  () => props.open,
  (open) => {
    if (!open) return
    created.value = null
    error.value = ''
    username.value = ''
    unlimited.value = true
    quotaValue.value = null
    quotaUnit.value = 'GB'
    speedLimit.value = 0
    deviceLimit.value = 0
    startedAt.value = ''
    expiresAt.value = ''
    trafficResetMode.value = 'none'
    selectedNodeIds.value = []
    selectedGroupIds.value = []
    void loadRefs()
  },
)

async function loadRefs() {
  try {
    const [nodePage, serverPage, groupList] = await Promise.all([
      fetchAllPages((page) => listNodes({ page, pageSize: 100 })),
      fetchAllPages((page) => listServers({ page, pageSize: 100 })),
      listGroups(),
    ])
    nodes.value = nodePage.items
    servers.value = serverPage.items
    groups.value = groupList.items
  } catch (err) {
    error.value = errorMessage(err)
  }
}

const inheritedNodeIds = computed(() => {
  const ids = new Set<number>()
  for (const group of groups.value) {
    if (!selectedGroupIds.value.includes(group.id)) continue
    for (const id of group.node_ids) ids.add(id)
  }
  return [...ids]
})

function toggleGroup(id: number, checked: boolean) {
  selectedGroupIds.value = checked ? [id] : []
}

const followGroupTemplate = computed(() => selectedGroupIds.value.length > 0)

const quotaBytes = computed(() => {
  if (unlimited.value) return 0
  const value = quotaValue.value
  if (typeof value !== 'number' || !Number.isFinite(value) || value < 0) return null
  return quotaFromInput(value, quotaUnit.value)
})

function validLimit(value: number | null): boolean {
  return value !== null && Number.isInteger(value) && value >= 0
}

const validationMessage = computed(() => {
  const name = username.value.trim()
  if (!name) return '请输入用户名'
  if (!usernamePattern.test(name)) return '用户名需为 1-64 个字符，仅限字母、数字、下划线、中划线或点'
  if (!followGroupTemplate.value && !unlimited.value && quotaBytes.value === null) return '请输入有效的流量额度'
  if (!followGroupTemplate.value && !validLimit(speedLimit.value)) return '限速必须是不小于 0 的整数（0 表示不限速）'
  if (!followGroupTemplate.value && !validLimit(deviceLimit.value)) return '设备数限制必须是不小于 0 的整数（0 表示不限制）'
  const start = localInputToIso(startedAt.value)
  const expire = localInputToIso(expiresAt.value)
  if (start && expire && expire <= start) return '到期时间必须晚于开始时间'
  return ''
})

async function submit() {
  if (submitting.value) return
  const problem = validationMessage.value
  if (problem) {
    error.value = problem
    return
  }
  error.value = ''
  submitting.value = true
  try {
    const input: CreateUserInput = {
      username: username.value.trim(),
      started_at: localInputToIso(startedAt.value),
      expires_at: localInputToIso(expiresAt.value),
      node_ids: selectedNodeIds.value,
      group_ids: selectedGroupIds.value,
    }
    if (followGroupTemplate.value) {
      input.traffic_source = 'group'
    } else {
      input.traffic_source = 'custom'
      input.transfer_enable = quotaBytes.value ?? 0
      input.speed_limit = speedLimit.value ?? 0
      input.device_limit = deviceLimit.value ?? 0
      input.traffic_reset_mode = trafficResetMode.value
    }
    const user = await createUser(input)
    created.value = user
    emit('created', user)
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
    :title="created ? '用户创建成功' : '创建用户'"
    :subtitle="created ? undefined : '创建用户并分配节点授权，Token 仅显示一次'"
    :width="560"
    @close="emit('close')"
  >
    <template v-if="created">
      <p>用户已创建，请立即保存以下一次性 Token：</p>
      <div class="created-info">
        <span class="text-secondary">用户名：</span>
        <code class="mono">{{ created.username }}</code>
      </div>
      <div class="created-info">
        <span class="text-secondary">UUID：</span>
        <code class="mono">{{ created.uuid }}</code>
      </div>
      <OneTimeSecret
        label="订阅链接"
        :value="created.subscription_url"
        hint="订阅链接可随时在用户详情页查看与复制。"
      />
      <div class="token-secret">
        <span class="text-secondary">用户 Token（仅显示一次）</span>
        <CopyText
          class="token-value"
          :text="created.token"
          :display="created.token"
        />
        <p class="token-hint">
          仅显示这一次，请立即复制保存，关闭后无法再次查看。
        </p>
      </div>
    </template>
    <template v-else>
      <ErrorBanner
        :message="error"
        @dismiss="error = ''"
      />
      <div class="form">
        <div class="field">
          <label>用户名（必填）</label>
          <input
            v-model="username"
            type="text"
            maxlength="64"
            placeholder="1-64 个字符，仅限字母、数字、_ - ."
            @keyup.enter="submit"
          >
        </div>
        <div
          v-if="!followGroupTemplate"
          class="field"
        >
          <label>流量额度</label>
          <div class="toggle-row">
            <div class="toggle-row-text">
              <span class="toggle-row-label">不限流量</span>
              <span class="toggle-row-desc">关闭后可设置流量配额</span>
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
        </div>
        <div class="form-row">
          <div
            v-if="!followGroupTemplate"
            class="field"
          >
            <label>限速（Mbps，0 = 不限速）</label>
            <input
              v-model.number="speedLimit"
              type="number"
              min="0"
              step="1"
            >
          </div>
          <div
            v-if="!followGroupTemplate"
            class="field"
          >
            <label>设备数限制（0 = 不限制）</label>
            <input
              v-model.number="deviceLimit"
              type="number"
              min="0"
              step="1"
            >
          </div>
        </div>
        <div
          v-if="followGroupTemplate"
          class="field"
        >
          <div class="follow-hint">
            流量额度、限速、设备数与重置策略将跟随所选权限组的流量模板；创建后可在用户详情中改为自定义。
          </div>
        </div>
        <div class="form-row">
          <div class="field">
            <label>开始时间（可选）</label>
            <input
              v-model="startedAt"
              type="datetime-local"
            >
          </div>
          <div class="field">
            <label>到期时间（可选，留空为永不过期）</label>
            <input
              v-model="expiresAt"
              type="datetime-local"
            >
          </div>
        </div>
        <div
          v-if="!followGroupTemplate"
          class="field"
        >
          <label>流量重置</label>
          <AppSelect
            v-model="trafficResetMode"
            :options="RESET_MODE_OPTIONS"
            label="流量重置周期"
          />
        </div>
        <div
          v-if="groups.length > 0"
          class="field"
        >
          <label>权限组（单选，成员继承组流量模板）</label>
          <div class="group-chips">
            <label
              v-for="group in groups"
              :key="group.id"
              class="group-chip"
              :class="{ on: selectedGroupIds.includes(group.id) }"
              :title="group.description || group.name"
            >
              <input
                type="checkbox"
                :checked="selectedGroupIds.includes(group.id)"
                @change="toggleGroup(group.id, ($event.target as HTMLInputElement).checked)"
              >
              <span>{{ group.name }}</span>
            </label>
          </div>
        </div>
        <div class="field">
          <label>单独授权节点（可多选，与权限组取并集）</label>
          <NodeChecklist
            v-model="selectedNodeIds"
            :nodes="nodes"
            :servers="servers"
            :inherited-ids="inheritedNodeIds"
          />
        </div>
      </div>
    </template>
    <template #footer>
      <template v-if="created">
        <button
          type="button"
          class="btn"
          @click="emit('close')"
        >
          完成
        </button>
      </template>
      <template v-else>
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
          {{ submitting ? '创建中…' : '创建' }}
        </button>
      </template>
    </template>
  </ModalDialog>
</template>

<style scoped>
.form {
  display: flex;
  flex-direction: column;
  gap: var(--spacing-md);
}

.quota-row {
  display: flex;
  align-items: center;
  gap: var(--spacing-sm);
}

.quota-row input[type='number'] {
  width: 120px;
}

.quota-row .unit-cell {
  width: 86px;
  flex: none;
}

.group-chips {
  display: flex;
  flex-wrap: wrap;
  gap: var(--spacing-sm);
}

.follow-hint {
  padding: 8px 10px;
  border: 1px dashed var(--color-border);
  border-radius: var(--radius-md);
  font-size: 12px;
  color: var(--color-text-secondary);
}

.group-chip {
  display: inline-flex;
  align-items: center;
  gap: 6px;
  padding: 6px 10px;
  border: 1px solid var(--color-border-strong);
  border-radius: var(--radius-md);
  font-size: 12.5px;
  cursor: pointer;
}

.group-chip.on {
  border-color: var(--color-primary);
  background: var(--color-surface-muted);
}

.group-chip input {
  accent-color: var(--color-primary);
}

.created-info {
  margin: 0 0 var(--spacing-sm);
}

.token-secret {
  display: flex;
  flex-direction: column;
  align-items: flex-start;
  gap: var(--spacing-xs);
}

.token-value :deep(.value) {
  font-family: var(--font-mono);
  white-space: normal;
  word-break: break-all;
}

.token-hint {
  margin: 0;
  font-size: var(--font-size-sm);
  color: var(--color-warning);
}
</style>
