<script setup lang="ts">
import { computed } from 'vue'
import type { CustomNode, CustomNodeEntries, CustomNodeEntry, NodeBrief, WarpAccount } from '@/api/types'
import AppSelect from '@/components/ui/AppSelect.vue'
import EmptyState from '@/components/ui/EmptyState.vue'
import LoadingSpinner from '@/components/ui/LoadingSpinner.vue'
import SegmentedControl from '@/components/ui/SegmentedControl.vue'
import WarpEgressEditor from '@/components/node-form/WarpEgressEditor.vue'
import { protocolLabel } from '@/utils/labels'
import type { ChainMode, EgressPolicy } from './types'

const props = defineProps<{
  /** 出站链候选（活跃节点，已排除自身与成环项）；由对话框加载。 */
  candidates: NodeBrief[]
  loadingCandidates: boolean
  customSources: CustomNode[]
  loadingCustomSources: boolean
  entriesResult: CustomNodeEntries | null
  loadingCustomEntries: boolean
  /** WARP 账户池；由对话框加载。 */
  warpAccounts: WarpAccount[]
  loadingWarpAccounts: boolean
  /** 自定义来源当前选中 id（null 表示未选）。变更处理在对话框。 */
  chainCustomNodeId: number | null
  storedEntryUnsupported: boolean
  /** 编辑中的节点自身 id，用于从候选中排除。 */
  selfId: number | null
}>()

const emit = defineEmits<{
  // 选中自定义来源后，由对话框清空线路选择并加载该来源的线路缓存。
  (e: 'selectSource', value: number): void
  // 在线注册一个 WARP 账户（对话框负责命名/刷新/自动选中）。
  (e: 'registerAccount'): void
}>()

const registeringAccount = defineModel<boolean>('registeringAccount', { required: true })

const mode = defineModel<ChainMode>('mode', { required: true })
const chainNodeId = defineModel<number | null>('chainNodeId', { required: true })
const entryKey = defineModel<string>('entryKey', { required: true })
const chainWarpAccountId = defineModel<number | null>('chainWarpAccountId', { required: true })
const policy = defineModel<EgressPolicy>('policy', { required: true })

type ChainModeItem = { value: ChainMode; label: string }

const chainModeItems: ChainModeItem[] = [
  { value: 'direct', label: '直连' },
  { value: 'managed', label: '托管节点' },
  { value: 'custom', label: '自定义线路' },
  { value: 'warp', label: 'WARP' },
]

const chainSelectValue = computed<number>({
  get: () => chainNodeId.value ?? 0,
  set: (value) => {
    chainNodeId.value = value === 0 ? null : value
  },
})

const warpSelectValue = computed<number>({
  get: () => chainWarpAccountId.value ?? 0,
  set: (value) => {
    chainWarpAccountId.value = value === 0 ? null : value
  },
})

/** 空闲账户 + 当前已绑定项（编辑回显时已绑定账户必须可见）。 */
const warpAccountOptions = computed<Array<{ value: number; label: string; disabled?: boolean }>>(
  () => {
    const options: Array<{ value: number; label: string; disabled?: boolean }> = [
      { value: 0, label: props.loadingWarpAccounts ? '加载 WARP 账户…' : '直连（不使用 WARP）' },
    ]
    for (const account of props.warpAccounts) {
      const boundElsewhere = account.bound_node_id !== null && account.bound_node_id !== props.selfId
      const state =
        account.status === 'paused'
          ? '（已暂停，流量将失败）'
          : account.status === 'revoked'
            ? '（已注销）'
            : ''
      options.push({
        value: account.id,
        label: `${account.name} · ${account.endpoint}:${account.endpoint_port} ${state}${boundElsewhere ? '（已被其他节点绑定）' : ''}`,
        disabled: boundElsewhere,
      })
    }
    return options
  },
)

/**
 * Chain exit candidates: active managed nodes, excluding the node itself and
 * any node whose own chain would loop back to it. Grouped by server in the
 * label; the backend re-validates the cycle check authoritatively.
 */
const chainOptions = computed<Array<{ value: number; label: string }>>(() => {
  const selfId = props.selfId
  const linkById = new Map<number, number | null>()
  for (const node of props.candidates) linkById.set(node.id, node.chain_node_id)
  const formsCycle = (candidateId: number): boolean => {
    if (selfId === null) return false
    let current: number | null = candidateId
    let steps = 0
    while (current !== null && steps <= linkById.size) {
      if (current === selfId) return true
      current = linkById.get(current) ?? null
      steps++
    }
    return false
  }
  const options: Array<{ value: number; label: string }> = [
    { value: 0, label: props.loadingCandidates ? '加载节点列表…' : '直连（不使用出站节点）' },
  ]
  for (const node of props.candidates) {
    if (node.id === selfId || formsCycle(node.id)) continue
    options.push({
      value: node.id,
      label: `${node.server.name} / ${node.name} · ${protocolLabel(node.protocol)} :${node.port}`,
    })
  }
  return options
})

const customSourceOptions = computed<Array<{ value: number; label: string }>>(() => [
  {
    value: 0,
    label: props.loadingCustomSources ? '加载来源列表…' : '请选择自定义来源',
  },
  ...props.customSources.map((source) => ({ value: source.id, label: source.name })),
])

const customEntries = computed<CustomNodeEntry[]>(
  () => props.entriesResult?.entries ?? [],
)

function customEntryOption(entry: CustomNodeEntry): {
  value: string
  label: string
  disabled?: boolean
} {
  const base = `${entry.name} · ${entry.type} :${entry.port}`
  if (!entry.chain_supported) {
    return { value: entry.key, label: `${base}（${entry.type} 不支持作为出口）`, disabled: true }
  }
  return { value: entry.key, label: base }
}

const customEntryOptions = computed<Array<{ value: string; label: string; disabled?: boolean }>>(
  () => {
    const options = customEntries.value.map(customEntryOption)
    // Keep echoing a stored key that no longer resolves so the admin can see
    // which line used to be selected (the renderer falls back to direct).
    const stored = entryKey.value
    if (stored && !customEntries.value.some((entry) => entry.key === stored)) {
      return [{ value: stored, label: '已保存的线路（当前不可用，将回退直连）' }, ...options]
    }
    return options
  },
)

const storedEntryMissing = computed(
  () =>
    entryKey.value !== '' &&
    props.entriesResult !== null &&
    !customEntries.value.some((entry) => entry.key === entryKey.value),
)

const customEntriesEmptyTitle = computed(() => {
  const result = props.entriesResult
  if (result?.source_type === 'subscription' && !result.has_cache) {
    return '未拉取，请先更新订阅'
  }
  return '该来源暂无可选线路'
})

const customEntriesEmptyHint = computed(() => {
  const result = props.entriesResult
  if (result?.source_type === 'subscription' && !result.has_cache) {
    return '查看节点不会触发上游请求；请前往自定义节点页点击“更新订阅”生成缓存后再作为出口。'
  }
  return '该来源未解析出任何线路。'
})
</script>

<template>
  <div class="field">
    <label id="node-chain-mode-label">出口模式</label>
    <SegmentedControl
      :model-value="mode"
      :items="chainModeItems"
      aria-label="出口模式"
      @update:model-value="mode = $event"
    />
    <p class="field-hint">
      选择本节点流量的出口：直连、经托管节点转发、使用自定义来源中的单条线路，或经 WARP 隧道落地。
    </p>
  </div>
  <div
    v-if="mode === 'managed'"
    class="field"
  >
    <label id="node-chain-label">出站节点</label>
    <AppSelect
      v-model="chainSelectValue"
      :options="chainOptions"
      :disabled="loadingCandidates"
      label="出站节点"
    />
    <p class="field-hint">
      选择后，连接本节点的流量会经该节点转发落地（链式代理）；订阅中仍只展示本节点。
    </p>
  </div>
  <div
    v-else-if="mode === 'warp'"
    class="field"
  >
    <label id="node-chain-warp-label">WARP 账户</label>
    <div class="warp-select-row">
      <AppSelect
        v-model="warpSelectValue"
        :options="warpAccountOptions"
        :disabled="loadingWarpAccounts"
        label="WARP 账户"
      />
      <button
        type="button"
        class="btn secondary small"
        :disabled="registeringAccount"
        title="向 Cloudflare 注册一个新账户并选中（点击即视为接受 WARP 条款）"
        @click="emit('registerAccount')"
      >
        {{ registeringAccount ? '注册中…' : '注册新账户' }}
      </button>
    </div>
    <p class="field-hint">
      连接本节点的流量将经 Cloudflare WARP 隧道落地，出口 IP 与服务器无关；WARP 不可用时该节点流量失败（不回退直连）。账户在「设置 → WARP 账户」中管理，一个账户只能绑定一个节点。
    </p>
    <div
      v-if="warpSelectValue !== 0"
      class="warp-egress-wrap"
    >
      <WarpEgressEditor v-model:policy="policy" />
    </div>
  </div>
  <div
    v-else-if="mode === 'custom'"
    class="field"
  >
    <label id="node-chain-source-label">自定义线路来源</label>
    <AppSelect
      :model-value="chainCustomNodeId ?? 0"
      :options="customSourceOptions"
      :disabled="loadingCustomSources"
      label="自定义线路来源"
      @update:model-value="emit('selectSource', $event)"
    />
    <p class="field-hint">
      仅启用状态的自定义来源可选；订阅来源需先“更新订阅”产生缓存。
    </p>
    <div
      v-if="chainCustomNodeId !== null"
      class="field chain-entry-field"
    >
      <label id="node-chain-entry-label">线路</label>
      <div
        v-if="loadingCustomEntries"
        class="detail-loading"
      >
        <LoadingSpinner size="sm" />
        <span>正在加载线路…</span>
      </div>
      <AppSelect
        v-else-if="customEntryOptions.length > 0"
        v-model="entryKey"
        :options="customEntryOptions"
        label="自定义线路"
      />
      <EmptyState
        v-else
        :title="customEntriesEmptyTitle"
        :hint="customEntriesEmptyHint"
      />
      <p
        v-if="storedEntryMissing"
        class="field-hint field-warning"
      >
        已保存的线路在当前来源中不存在（上游可能已更改），保存后将回退直连。
      </p>
      <p
        v-else-if="storedEntryUnsupported"
        class="field-hint field-warning"
      >
        已保存的线路类型不支持作为出口，请重新选择其他线路。
      </p>
      <p
        v-else
        class="field-hint"
      >
        入口 Agent 使用该线路自带的凭据直连外部服务器；不支持的类型置灰不可选。
      </p>
    </div>
  </div>
</template>

<style scoped>
.field-hint {
  margin: 0;
  color: var(--color-text-secondary);
  font-size: 11.5px;
  line-height: 1.5;
}

/* 必须位于 .field-hint 之后：两条规则同时命中提示段落时由后者覆盖颜色。 */
.field-warning {
  padding: var(--spacing-sm);
  border: 1px solid var(--color-warning-border);
  border-radius: var(--radius-md);
  background: var(--color-warning-soft);
  color: var(--color-warning);
}

.chain-entry-field {
  margin-top: var(--spacing-sm);
  padding-top: var(--spacing-sm);
  border-top: 1px dashed var(--color-border);
}

.detail-loading {
  display: flex;
  align-items: center;
  gap: var(--spacing-sm);
  color: var(--color-text-secondary);
  font-size: var(--font-size-sm);
}
</style>

<style scoped>
.warp-select-row {
  display: flex;
  align-items: center;
  gap: var(--spacing-sm);
}

.warp-select-row > :first-child {
  flex: 1;
  min-width: 0;
}

.warp-egress-wrap {
  margin-top: var(--spacing-md);
}
</style>
