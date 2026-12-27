<script setup lang="ts">
import { computed, ref, useId, watch } from 'vue'
import { createServer, updateServer } from '@/api/servers'
import { errorMessage } from '@/api/http'
import type { BillingCycle, Hy2Backend, Server, ServerStatus, TrafficAccounting } from '@/api/types'
import ErrorBanner from '@/components/ErrorBanner.vue'
import ModalDialog from '@/components/ModalDialog.vue'
import AppSelect from '@/components/ui/AppSelect.vue'
import LoadingSpinner from '@/components/ui/LoadingSpinner.vue'
import ToggleSwitch from '@/components/ui/ToggleSwitch.vue'
import { formatDate } from '@/utils/format'

const props = withDefaults(defineProps<{
  open: boolean
  server?: Server | null
}>(), { server: null })

const emit = defineEmits<{
  (e: 'close'): void
  (e: 'saved'): void
  (e: 'created', id: number): void
}>()

const fieldPrefix = `server-form-${useId()}`
const formId = `server-form-panel-${useId()}`
const isEdit = computed(() => props.server !== null)

const name = ref('')
const region = ref('')
const ip = ref('')
const ipv6 = ref('')
const notes = ref('')
const price = ref<number | null>(null)
const currency = ref('USD')
const billingCycle = ref<BillingCycle>('monthly')
const expiry = ref('')
const trafficLimit = ref<number | null>(null)
const accounting = ref<TrafficAccounting>('sum')
const resetDay = ref(1)
const publicVisible = ref(true)
const offlineNotify = ref(false)
const hy2Backend = ref<Hy2Backend>('auto')
const status = ref<ServerStatus>('active')
const submitting = ref(false)
const error = ref('')

const currencyOptions = ['USD', 'CNY', 'EUR', 'HKD', 'JPY', 'SGD', 'GBP']

const cycleOptions: Array<{ value: BillingCycle; label: string }> = [
  { value: 'monthly', label: '月付' },
  { value: 'quarterly', label: '季付' },
  { value: 'semiannual', label: '半年付' },
  { value: 'yearly', label: '年付' },
  { value: 'one_time', label: '一次性' },
]

const accountingOptions: Array<{ value: TrafficAccounting; label: string }> = [
  { value: 'sum', label: '双向合计' },
  { value: 'max', label: '取较大值' },
]

const hy2BackendOptions: Array<{ value: Hy2Backend; label: string }> = [
  { value: 'auto', label: '自动检测' },
  { value: 'nftables', label: 'nftables' },
  { value: 'iptables', label: 'iptables' },
  { value: 'manual', label: '手动管理' },
]

watch(() => props.open, (open) => {
  if (!open) return
  const server = props.server
  error.value = ''
  name.value = server?.name ?? ''
  region.value = server?.region ?? ''
  ip.value = server?.ip ?? ''
  ipv6.value = server?.ipv6 ?? ''
  notes.value = server?.notes ?? ''
  price.value = server?.price_cents ? Number((server.price_cents / 100).toFixed(2)) : null
  currency.value = server?.price_currency || 'USD'
  billingCycle.value = server?.billing_cycle || 'monthly'
  expiry.value = server?.expires_at ? formatDate(server.expires_at) : ''
  trafficLimit.value = server?.traffic_limit_bytes
    ? Number((server.traffic_limit_bytes / 1024 ** 3).toFixed(2))
    : null
  accounting.value = server?.traffic_accounting ?? 'sum'
  resetDay.value = server?.traffic_reset_day ?? 1
  publicVisible.value = server?.public_visible ?? true
  offlineNotify.value = server?.offline_notify ?? false
  hy2Backend.value = server?.hy2_backend ?? 'auto'
  status.value = server?.status === 'disabled' ? 'disabled' : 'active'
})

async function submit() {
  if (submitting.value) return
  const quota = Number(trafficLimit.value ?? 0)
  const amount = Number(price.value ?? 0)
  if (!name.value.trim()) {
    error.value = '请填写服务器名称'
    return
  }
  if (!Number.isFinite(amount) || amount < 0) {
    error.value = '请填写有效的价格'
    return
  }
  if (
    !Number.isFinite(quota) ||
    quota < 0 ||
    !Number.isInteger(resetDay.value) ||
    resetDay.value < 1 ||
    resetDay.value > 31
  ) {
    error.value = '请填写有效的月流量额度和重置日（1–31）'
    return
  }
  submitting.value = true
  error.value = ''
  const baseInput = {
    name: name.value.trim(),
    region: region.value.trim().toUpperCase(),
    ip: ip.value.trim(),
    ipv6: ipv6.value.trim(),
    notes: notes.value.trim(),
    price_cents: Math.round(amount * 100),
    price_currency: currency.value,
    billing_cycle: billingCycle.value,
    expires_at: expiry.value ? new Date(`${expiry.value}T23:59:59`).toISOString() : '',
    traffic_limit_bytes: Math.round(quota * 1024 ** 3),
    traffic_accounting: accounting.value,
    traffic_reset_day: resetDay.value,
    public_visible: publicVisible.value,
    offline_notify: offlineNotify.value,
    hy2_backend: hy2Backend.value,
  }
  try {
    if (props.server) {
      await updateServer(props.server.id, { ...baseInput, status: status.value })
      emit('saved')
    } else {
      const created = await createServer(baseInput)
      emit('created', created.id)
    }
    emit('close')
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
    :title="isEdit ? `编辑服务器 · ${props.server?.name ?? ''}` : '添加服务器'"
    :subtitle="isEdit ? '修改网络标识、账单流量与通知设置' : '创建后生成 Agent Key 并前往安装'"
    :width="580"
    @close="emit('close')"
  >
    <ErrorBanner
      :message="error"
      @dismiss="error = ''"
    />

    <form
      :id="formId"
      class="server-form"
      @submit.prevent="submit"
    >
      <div class="row-2">
        <div class="field">
          <label :for="`${fieldPrefix}-name`">名称</label>
          <input
            :id="`${fieldPrefix}-name`"
            v-model="name"
            type="text"
            maxlength="128"
            placeholder="例如 HK-Equinix-02"
          >
        </div>
        <div class="field">
          <label :for="`${fieldPrefix}-region`">地区 <span class="opt">可选</span></label>
          <input
            :id="`${fieldPrefix}-region`"
            v-model="region"
            class="mono"
            type="text"
            maxlength="8"
            placeholder="两位代码，如 HK / JP"
          >
        </div>
      </div>

      <div class="row-2">
        <div class="field">
          <label :for="`${fieldPrefix}-ip`">IPv4 <span class="opt">可选</span></label>
          <input
            :id="`${fieldPrefix}-ip`"
            v-model="ip"
            class="mono"
            type="text"
            :placeholder="props.server?.observed_ip ? `自动：${props.server.observed_ip}` : '留空由 Agent 自动上报'"
          >
        </div>
        <div class="field">
          <label :for="`${fieldPrefix}-ipv6`">IPv6 <span class="opt">可选</span></label>
          <input
            :id="`${fieldPrefix}-ipv6`"
            v-model="ipv6"
            class="mono"
            type="text"
            :placeholder="props.server?.observed_ipv6 ? `自动：${props.server.observed_ipv6}` : '留空自动识别'"
          >
        </div>
      </div>

      <div class="sec-divider">
        <span>账单与流量（可选）</span>
      </div>

      <div class="row-3">
        <div class="field">
          <label :for="`${fieldPrefix}-price`">价格</label>
          <div class="price-group">
            <select
              v-model="currency"
              class="currency-sel mono"
              aria-label="货币"
            >
              <option
                v-for="code in currencyOptions"
                :key="code"
                :value="code"
              >
                {{ code }}
              </option>
            </select>
            <input
              :id="`${fieldPrefix}-price`"
              v-model.number="price"
              class="num"
              type="number"
              min="0"
              step="0.01"
              placeholder="12.00"
            >
          </div>
        </div>
        <div class="field">
          <label>周期</label>
          <AppSelect
            v-model="billingCycle"
            :options="cycleOptions"
            label="付款周期"
          />
        </div>
        <div class="field">
          <label :for="`${fieldPrefix}-expiry`">到期日</label>
          <input
            :id="`${fieldPrefix}-expiry`"
            v-model="expiry"
            class="mono"
            type="date"
          >
        </div>
      </div>

      <div class="row-3">
        <div class="field">
          <label :for="`${fieldPrefix}-traffic`">月流量</label>
          <div class="input-group">
            <input
              :id="`${fieldPrefix}-traffic`"
              v-model.number="trafficLimit"
              class="num"
              type="number"
              min="0"
              step="0.01"
              placeholder="不限"
            >
            <span class="input-suffix">GB</span>
          </div>
        </div>
        <div class="field">
          <label>计费方式</label>
          <AppSelect
            v-model="accounting"
            :options="accountingOptions"
            label="流量计费方式"
          />
        </div>
        <div class="field">
          <label :for="`${fieldPrefix}-reset`">重置日</label>
          <div class="input-group">
            <input
              :id="`${fieldPrefix}-reset`"
              v-model.number="resetDay"
              class="num"
              type="number"
              min="1"
              max="31"
              step="1"
            >
            <span class="input-suffix">日</span>
          </div>
        </div>
      </div>

      <div class="field">
        <label :for="`${fieldPrefix}-notes`">备注 <span class="opt">仅管理员可见</span></label>
        <input
          :id="`${fieldPrefix}-notes`"
          v-model="notes"
          type="text"
          maxlength="2000"
          placeholder="商家、机房、用途等"
        >
      </div>

      <div class="field">
        <label>HY2 端口转发管理方式</label>
        <AppSelect
          v-model="hy2Backend"
          :options="hy2BackendOptions"
          label="HY2 端口转发管理方式"
        />
        <p class="field-hint">
          Agent 按此方式为 HY2 节点自动配置端口跳跃转发。选择「手动管理」后需在服务器上自行配置 NAT。
        </p>
      </div>

      <div class="switch-list">
        <div class="toggle-row">
          <div class="toggle-row-text">
            <span class="toggle-row-label">公开显示</span>
            <span class="toggle-row-desc">在设置中开启公开状态页后展示该服务器</span>
          </div>
          <ToggleSwitch
            v-model="publicVisible"
            label="公开显示"
          />
        </div>
        <div class="toggle-row">
          <div class="toggle-row-text">
            <span class="toggle-row-label">离线通知</span>
            <span class="toggle-row-desc">服务器心跳超时失联时触发提醒</span>
          </div>
          <ToggleSwitch
            v-model="offlineNotify"
            label="离线通知"
          />
        </div>
        <div
          v-if="isEdit"
          class="toggle-row"
        >
          <div class="toggle-row-text">
            <span class="toggle-row-label">启用状态</span>
            <span class="toggle-row-desc">禁用后 Agent 将停止代理服务，现有连接会中断。请在服务器详情确认停用结果。</span>
          </div>
          <ToggleSwitch
            :model-value="status === 'active'"
            label="启用服务器"
            @update:model-value="status = $event ? 'active' : 'disabled'"
          />
        </div>
      </div>
    </form>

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
        type="submit"
        :form="formId"
        class="btn"
        :class="{ 'is-loading': submitting }"
        :disabled="submitting"
      >
        <LoadingSpinner
          v-if="submitting"
          size="sm"
        />
        {{ submitting ? '保存中…' : isEdit ? '保存' : '创建并生成 Key' }}
      </button>
    </template>
  </ModalDialog>
</template>

<style scoped>
.server-form {
  display: flex;
  flex-direction: column;
  gap: 14px;
}

.row-2 {
  display: grid;
  grid-template-columns: repeat(2, minmax(0, 1fr));
  gap: 12px;
}

.row-3 {
  display: grid;
  grid-template-columns: repeat(3, minmax(0, 1fr));
  gap: 12px;
}

.opt {
  font-weight: 400;
  color: var(--color-text-secondary);
  font-size: 11.5px;
  margin-left: 2px;
}

.sec-divider {
  display: flex;
  align-items: center;
  gap: 10px;
  margin-top: 2px;
  color: var(--color-text-secondary);
  font-size: 11.5px;
  font-weight: 600;
}

.sec-divider::after {
  content: '';
  flex: 1;
  height: 1px;
  background: var(--color-border);
}

.price-group {
  display: flex;
  align-items: stretch;
  min-width: 0;
}

.currency-sel {
  width: 64px;
  flex: none;
  padding: 0 22px 0 8px;
  border-top-right-radius: 0;
  border-bottom-right-radius: 0;
  border-right: 0;
  background-color: var(--color-surface-muted);
  background-position: right 6px center;
  background-size: 12px;
  font-size: 11.5px;
  color: var(--color-text-secondary);
}

.price-group input {
  flex: 1;
  min-width: 0;
  border-top-left-radius: 0;
  border-bottom-left-radius: 0;
}

.switch-list {
  display: flex;
  flex-direction: column;
}

.switch-list .toggle-row {
  padding: 10px 0;
}

.switch-list .toggle-row:last-child {
  padding-bottom: 2px;
}

.field-hint {
  margin: 6px 0 0;
  color: var(--color-text-secondary);
  font-size: 11.5px;
  line-height: 1.5;
}

@media (max-width: 560px) {
  .row-2,
  .row-3 {
    grid-template-columns: minmax(0, 1fr);
  }
}
</style>
