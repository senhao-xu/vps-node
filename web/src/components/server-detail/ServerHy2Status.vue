<script setup lang="ts">
import { computed } from 'vue'
import { hy2BackendLabel, hy2BackendMatches } from '@/utils/hy2'
import { TriangleAlert } from 'lucide-vue-next'
import type { Hy2Backend, Hy2Rule, Hy2Status } from '@/api/types'
import StatusBadge from '@/components/StatusBadge.vue'

const props = defineProps<{
  backend: Hy2Backend
  /** Panel 预期下发的转发规则（仅启用中的托管节点）。 */
  expectedRules: Hy2Rule[]
  status?: Hy2Status
  agentConnected: boolean
}>()

const backendLabel = computed(() => hy2BackendLabel(props.status?.backend ?? props.backend))
const backendMatches = computed(() => hy2BackendMatches(props.backend, props.status))
const manualMode = computed(() => props.backend === 'manual')

const appliedRules = computed(() => props.status?.rules ?? [])

const hasError = computed(() => Boolean(props.status?.error))

/** 服务器已切换后端，Agent 仍上报旧后端的状态。 */
const backendChanged = computed(() => (
  appliedRules.value.length > 0 && !manualMode.value && !backendMatches.value
))

function ruleApplied(rule: Hy2Rule): boolean {
  if (!backendMatches.value || !(props.status?.ipv4 || props.status?.ipv6)) return false
  return appliedRules.value.some(
    (applied) => applied.node_id === rule.node_id
      && applied.start === rule.start
      && applied.end === rule.end
      && applied.port === rule.port,
  )
}

/** 预期规则中已被 Agent 确认匹配的数量。 */
const appliedExpectedCount = computed(() => props.expectedRules.filter((rule) => ruleApplied(rule)).length)

/** 预期规则中尚未被 Agent 确认的部分，对应节点的订阅会回退为单端口。 */
const pendingRules = computed(() => props.expectedRules.filter((rule) => !ruleApplied(rule)))

const errorBadgeLabel = computed(() => {
  if (props.expectedRules.length === 0) return '转发清理异常'
  return appliedExpectedCount.value > 0 ? '部分生效' : '转发失败'
})

const needsAgentUpdate = computed(() => (
  props.expectedRules.length > 0
  && !manualMode.value
  && props.agentConnected
  && props.status === undefined
))

/** 所有预期规则都被 Agent 确认且无错误。 */
const allReady = computed(() => (
  !manualMode.value
  && !hasError.value
  && props.expectedRules.length > 0
  && pendingRules.value.length === 0
))

/** Agent 上报了预期之外的规则，通常是修改端口或范围后尚未收敛。 */
const staleRules = computed(() => appliedRules.value.filter(
  (applied) => !props.expectedRules.some(
    (rule) => rule.node_id === applied.node_id
      && rule.start === applied.start
      && rule.end === applied.end
      && rule.port === applied.port,
  ),
))

const ruleLabel = (rule: Hy2Rule) => `${rule.start}-${rule.end} → ${rule.port}`

function ruleTone(rule: Hy2Rule): 'success' | 'warning' | 'danger' {
  if (ruleApplied(rule)) return 'success'
  return hasError.value ? 'danger' : 'warning'
}
</script>

<template>
  <section class="card">
    <div class="card-head section-hd">
      <h2 class="card-title">
        HY2 端口跳跃
      </h2>
      <StatusBadge
        v-if="manualMode && hasError"
        variant="tag"
        tone="danger"
        label="转发清理异常"
      />
      <StatusBadge
        v-else-if="manualMode"
        variant="tag"
        label="手动管理"
      />
      <StatusBadge
        v-else-if="needsAgentUpdate"
        variant="tag"
        tone="warning"
        label="等待上报"
      />
      <StatusBadge
        v-else-if="hasError"
        variant="tag"
        tone="danger"
        :label="errorBadgeLabel"
      />
      <StatusBadge
        v-else-if="allReady"
        variant="tag"
        tone="success"
        label="转发已生效"
      />
      <StatusBadge
        v-else
        variant="tag"
        :label="expectedRules.length ? '待确认' : '未启用'"
      />
    </div>

    <template v-if="manualMode">
      <p class="hy2-note">
        该服务器使用手动端口转发。HY2 节点的跳跃范围只下发到订阅，需在服务器上自行配置 NAT。
      </p>
      <div
        v-if="hasError"
        class="hy2-error"
        role="alert"
      >
        <TriangleAlert :size="14" />
        <span>手动模式清理旧转发规则失败：{{ status?.error }}</span>
      </div>
      <p
        v-if="appliedRules.length > 0"
        class="hy2-note hy2-warning"
      >
        Agent 仍在上报 {{ appliedRules.length }} 条旧转发规则，等待清理。
      </p>
    </template>
    <p
      v-else-if="needsAgentUpdate"
      class="hy2-note hy2-warning"
    >
      正在等待 Agent 上报转发状态，订阅暂时使用单端口。若持续等待，请检查 Agent 版本和安装权限。
    </p>
    <template v-else>
      <p
        v-if="backendChanged"
        class="hy2-note hy2-warning"
      >
        服务器转发后端已切换，Agent 仍上报「{{ backendLabel }}」的状态，等待 Agent 应用最新配置。
      </p>
      <div
        v-if="hasError"
        class="hy2-error"
        role="alert"
      >
        <TriangleAlert :size="14" />
        <span>{{ status?.error }}</span>
      </div>
      <dl
        v-if="!backendChanged"
        class="kv-compact"
      >
        <dt>管理方式</dt>
        <dd>{{ backendLabel }}</dd>
        <dt>IPv4 转发</dt>
        <dd>
          <StatusBadge
            variant="tag"
            :label="status?.ipv4 ? '已生效' : '未生效'"
            :tone="status?.ipv4 ? 'success' : 'muted'"
          />
        </dd>
        <dt>IPv6 转发</dt>
        <dd>
          <StatusBadge
            variant="tag"
            :label="status?.ipv6 ? '已生效' : '未生效'"
            :tone="status?.ipv6 ? 'success' : 'muted'"
          />
        </dd>
      </dl>
      <div
        v-if="expectedRules.length > 0"
        class="hy2-rules"
      >
        <div
          v-for="rule in expectedRules"
          :key="rule.node_id"
          class="hy2-rule"
        >
          <span class="mono hy2-rule-range">{{ ruleLabel(rule) }}</span>
          <StatusBadge
            variant="tag"
            :label="ruleApplied(rule) ? '已生效' : '待确认'"
            :tone="ruleTone(rule)"
          />
        </div>
      </div>
      <p
        v-if="pendingRules.length > 0"
        class="hy2-note hy2-warning"
      >
        {{ pendingRules.length }} 条转发规则尚未被 Agent 确认，对应节点的订阅暂时只下发单端口。
      </p>
      <p
        v-if="staleRules.length > 0"
        class="hy2-note hy2-warning"
      >
        Agent 仍在上报 {{ staleRules.length }} 条旧规则，等待 Agent 应用最新配置。
      </p>
      <p
        v-if="!backendChanged && status && !status.ipv6"
        class="hy2-note"
      >
        未检测到可用的 IPv6 转发，IPv6 客户端无法使用端口跳跃。
      </p>
    </template>
  </section>
</template>

<style scoped>
.section-hd {
  margin-bottom: 14px;
}

.hy2-note {
  margin: 0;
  color: var(--color-text-secondary);
  font-size: 12px;
  line-height: 1.6;
}

.hy2-warning {
  padding: 10px 12px;
  border: 1px solid var(--color-warning-border);
  border-radius: var(--radius-md);
  background: var(--color-warning-soft);
  color: var(--color-warning);
}

.hy2-error {
  display: flex;
  align-items: flex-start;
  gap: 7px;
  margin-bottom: 12px;
  padding: 10px 12px;
  border: 1px solid var(--color-danger-soft);
  border-radius: var(--radius-md);
  background: var(--color-danger-soft);
  color: var(--color-danger);
  font-size: 12px;
  line-height: 1.5;
  overflow-wrap: anywhere;
}

.hy2-rules {
  display: flex;
  flex-direction: column;
  gap: 6px;
  margin-top: 12px;
}

.hy2-rule {
  display: flex;
  align-items: center;
  gap: 8px;
  padding: 7px 10px;
  border: 1px solid var(--color-border);
  border-radius: var(--radius-sm);
  background: var(--color-surface-muted);
  font-size: 12px;
}

.hy2-rule-range {
  color: var(--color-text);
}

</style>
