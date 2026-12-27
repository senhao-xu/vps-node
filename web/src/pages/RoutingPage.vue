<script setup lang="ts">
import { computed, onMounted, ref } from 'vue'
import { Plus, ArrowUp, ArrowDown, Pencil, Trash2 } from 'lucide-vue-next'
import {
  createRoutingRuleSet,
  deleteRoutingRuleSet,
  listRoutingRuleSets,
  reorderRoutingRuleSets,
  updateRoutingRuleSet,
} from '@/api/routing'
import { listNodes } from '@/api/nodes'
import { fetchAllPages } from '@/api/pagination'
import { getCustomNodeEntries, listCustomNodes } from '@/api/customNodes'
import { errorMessage } from '@/api/http'
import { useToastStore } from '@/stores/toast'
import { normalizeDefaultExit, normalizeRoutingRules } from '@/utils/routing'
import type {
  CustomNode,
  CustomNodeEntries,
  NodeBrief,
  RoutingExit,
  RoutingRuleSet,
} from '@/api/types'
import ErrorBanner from '@/components/ErrorBanner.vue'
import ModalDialog from '@/components/ModalDialog.vue'
import ConfirmDialog from '@/components/ConfirmDialog.vue'
import AppMultiSelect from '@/components/ui/AppMultiSelect.vue'
import RuleEditor from '@/components/routing/RuleEditor.vue'

const toast = useToastStore()

const ruleSets = ref<RoutingRuleSet[]>([])
const nodes = ref<NodeBrief[]>([])
const customSources = ref<CustomNode[]>([])
const loading = ref(false)
const error = ref('')

// 对话框状态
const showForm = ref(false)
const editing = ref<RoutingRuleSet | null>(null)
const submitting = ref(false)
const formError = ref('')
const name = ref('')
const enabled = ref(true)
const nodeIDs = ref<number[]>([])
/**
 * 整个策略对象用单一响应式 ref 持有：RuleEditor 通过 defineModel 就地修改
 * default_exit / rules 时，改动必须落在同一个响应式对象上才能触发更新
 * （computed get/set 包装会在每次读取时生成新对象，子组件的属性赋值会丢失）。
 */
const policyModel = ref<{ default_exit: RoutingExit; rules: RoutingRuleSet['rules'] }>({
  default_exit: { type: 'direct' },
  rules: [],
})

// 自定义线路缓存（无网络 IO 的本地读取），按来源懒加载。
const entriesBySource = ref<Record<number, CustomNodeEntries | undefined>>({})
const loadingEntriesFor = ref<Set<number>>(new Set())

const confirmDelete = ref<RoutingRuleSet | null>(null)
const deleting = ref(false)

const nodeOptions = computed(() =>
  nodes.value.map((n) => ({
    value: n.id,
    label: `${n.server.name} / ${n.name} · ${n.protocol} :${n.port}`,
  })),
)

const activeNodeOptions = computed(() =>
  nodes.value
    .filter((n) => n.status === 'active')
    .map((n) => ({
      value: n.id,
      label: `${n.server.name} / ${n.name} · ${n.protocol} :${n.port}`,
    })),
)

const nodeNameByID = computed(() => {
  const map = new Map<number, NodeBrief>()
  for (const n of nodes.value) map.set(n.id, n)
  return map
})

function exitSummary(exit: RoutingExit): string {
  switch (exit.type) {
    case 'direct':
      return '直连'
    case 'warp':
      return 'WARP'
    case 'reject':
      return '拦截'
    case 'managed': {
      const n = nodeNameByID.value.get(exit.node_id)
      return n ? `节点 · ${n.name}` : `节点 #${exit.node_id}`
    }
    case 'custom': {
      const s = customSources.value.find((source) => source.id === exit.custom_node_id)
      return s ? `自定义 · ${s.name}` : `自定义 #${exit.custom_node_id}`
    }
    default:
      return ''
  }
}

/** 一个节点可能出现在多个策略中：按 position 标注生效策略。 */
function effectiveRulesetID(nodeID: number): number | null {
  for (const rs of ruleSets.value) {
    if (!rs.enabled) continue
    if (rs.node_ids.includes(nodeID)) return rs.id
  }
  return null
}

function normalizeRuleSet(rs: RoutingRuleSet): RoutingRuleSet {
  return {
    ...rs,
    node_ids: Array.isArray(rs.node_ids) ? [...rs.node_ids] : [],
    default_exit: normalizeDefaultExit(rs.default_exit),
    rules: normalizeRoutingRules(rs.rules),
  }
}

async function refresh(silent = false): Promise<void> {
  if (!silent) loading.value = true
  try {
    const [items, nodePage, sources] = await Promise.all([
      listRoutingRuleSets(),
      fetchAllPages((page) => listNodes({ page, pageSize: 100 })),
      listCustomNodes(),
    ])
    ruleSets.value = items.map(normalizeRuleSet)
    nodes.value = nodePage.items
    customSources.value = sources.items.filter((source) => source.status === 'active')
    if (!silent) error.value = ''
  } catch (err) {
    error.value = errorMessage(err)
  } finally {
    if (!silent) loading.value = false
  }
}

async function loadEntries(sourceID: number): Promise<void> {
  if (sourceID < 1 || entriesBySource.value[sourceID] || loadingEntriesFor.value.has(sourceID)) return
  const next = new Set(loadingEntriesFor.value)
  next.add(sourceID)
  loadingEntriesFor.value = next
  try {
    entriesBySource.value[sourceID] = await getCustomNodeEntries(sourceID)
  } catch (err) {
    formError.value = errorMessage(err)
  } finally {
    const updated = new Set(loadingEntriesFor.value)
    updated.delete(sourceID)
    loadingEntriesFor.value = updated
  }
}

/** 编辑回显：预取默认出口与规则里出现的自定义来源线路。 */
function prefetchEntries(): void {
  const seen = new Set<number>()
  const defaultExit = policyModel.value?.default_exit
  if (defaultExit?.type === 'custom') {
    seen.add(defaultExit.custom_node_id)
    void loadEntries(defaultExit.custom_node_id)
  }
  for (const rule of policyModel.value?.rules ?? []) {
    if (rule?.exit?.type === 'custom' && !seen.has(rule.exit.custom_node_id)) {
      seen.add(rule.exit.custom_node_id)
      void loadEntries(rule.exit.custom_node_id)
    }
  }
}

function openCreate(): void {
  editing.value = null
  name.value = ''
  enabled.value = true
  nodeIDs.value = []
  policyModel.value = { default_exit: { type: 'direct' }, rules: [] }
  formError.value = ''
  showForm.value = true
}

function openEdit(rs: RoutingRuleSet): void {
  editing.value = rs
  name.value = rs.name
  enabled.value = rs.enabled
  nodeIDs.value = Array.isArray(rs.node_ids) ? [...rs.node_ids] : []
  policyModel.value = {
    default_exit: toRawExit(rs.default_exit),
    rules: normalizeRoutingRules(rs.rules),
  }
  formError.value = ''
  showForm.value = true
  prefetchEntries()
}

function toRawExit(exit: RoutingExit): RoutingExit {
  return normalizeDefaultExit(exit)
}

function validate(): string {
  if (name.value.trim() === '') return '请输入策略名称'
  if (nodeIDs.value.length === 0) return '请至少绑定一个入站节点'
  const { default_exit: defaultExit, rules } = policyModel.value
  if (!defaultExit || typeof defaultExit !== 'object') return '默认出口配置无效，请重新选择'
  if (defaultExit.type === 'managed' && (defaultExit as { node_id: number }).node_id < 1) {
    return '默认出口为托管节点时必须选择节点'
  }
  if (defaultExit.type === 'custom') {
    const exit = defaultExit as { custom_node_id: number; entry_key: string }
    if (exit.custom_node_id < 1 || exit.entry_key === '') return '默认出口为自定义线路时必须选择来源与线路'
  }
  for (let i = 0; i < rules.length; i++) {
    const rule = rules[i]
    if (!rule || !rule.exit) return `第 ${i + 1} 条分流规则无效`
    const hasMatcher =
      rule.domains_suffix.length > 0 ||
      rule.rule_sets.length > 0 ||
      rule.geoip.length > 0 ||
      rule.ip_cidr.length > 0 ||
      rule.ip_is_private
    if (!hasMatcher) return `第 ${i + 1} 条分流规则至少需要配置一项匹配条件`
    if (rule.exit.type === 'managed' && rule.exit.node_id < 1) return `第 ${i + 1} 条规则未选择出站节点`
    if (rule.exit.type === 'custom' && (rule.exit.custom_node_id < 1 || rule.exit.entry_key === '')) {
      return `第 ${i + 1} 条规则未选择自定义线路`
    }
  }
  return ''
}

async function submit(): Promise<void> {
  const problem = validate()
  if (problem) {
    formError.value = problem
    return
  }
  submitting.value = true
  formError.value = ''
  const payload = {
    name: name.value.trim(),
    enabled: enabled.value,
    node_ids: [...nodeIDs.value],
    default_exit: policyModel.value.default_exit,
    rules: policyModel.value.rules,
  }
  try {
    if (editing.value) {
      await updateRoutingRuleSet(editing.value.id, payload)
      toast.show('分流规则已更新，绑定节点所在服务器将自动重载配置', 'success')
    } else {
      await createRoutingRuleSet(payload)
      toast.show('分流规则已创建，绑定节点所在服务器将自动重载配置', 'success')
    }
    showForm.value = false
    await refresh(true)
  } catch (err) {
    formError.value = errorMessage(err)
  } finally {
    submitting.value = false
  }
}

async function toggleEnabled(rs: RoutingRuleSet): Promise<void> {
  try {
    await updateRoutingRuleSet(rs.id, {
      name: rs.name,
      enabled: !rs.enabled,
      node_ids: rs.node_ids,
      default_exit: rs.default_exit,
      rules: rs.rules,
    })
    await refresh(true)
  } catch (err) {
    error.value = errorMessage(err)
  }
}

async function moveRuleSet(index: number, delta: number): Promise<void> {
  const target = index + delta
  if (target < 0 || target >= ruleSets.value.length) return
  const ids = ruleSets.value.map((rs) => rs.id)
  ;[ids[index], ids[target]] = [ids[target], ids[index]]
  try {
    await reorderRoutingRuleSets({ ids })
    await refresh(true)
  } catch (err) {
    error.value = errorMessage(err)
  }
}

async function removeRuleSet(): Promise<void> {
  if (!confirmDelete.value || deleting.value) return
  deleting.value = true
  try {
    await deleteRoutingRuleSet(confirmDelete.value.id)
    toast.show('分流规则已删除，绑定节点回落直连', 'success')
    confirmDelete.value = null
    await refresh(true)
  } catch (err) {
    error.value = errorMessage(err)
  } finally {
    deleting.value = false
  }
}

onMounted(() => {
  void refresh()
})
</script>

<template>
  <div class="page">
    <div class="page-head">
      <div>
        <h1 class="page-title">
          分流规则
        </h1>
        <p class="page-desc">
          把入口节点的流量按有序规则分流到直连、托管节点、自定义线路、WARP 或拦截。节点按列表顺序取首个命中的启用策略；未绑定的节点保持直连。保存后绑定节点所在服务器自动重载配置。
        </p>
      </div>
      <button
        type="button"
        class="btn"
        @click="openCreate"
      >
        <Plus :size="14" />
        <span>新建策略</span>
      </button>
    </div>

    <ErrorBanner
      :message="error"
      @dismiss="error = ''"
    />

    <div
      v-if="loading"
      class="page-loading"
    >
      加载中…
    </div>

    <div
      v-else-if="ruleSets.length === 0"
      class="empty"
    >
      <p>还没有分流策略：所有节点当前全部直连。</p>
      <p class="text-secondary">
        新建策略 → 绑定入站节点 → 配置规则与默认出口。典型用法：国内分类（cn）直连，OpenAI/Telegram 走 WARP 或指定落地节点。
      </p>
    </div>

    <div
      v-else
      class="rs-list"
    >
      <div
        v-for="(rs, index) in ruleSets"
        :key="rs.id"
        class="rs-card"
        :class="{ disabled: !rs.enabled }"
      >
        <div class="rs-order">
          <span class="rs-position mono">{{ index + 1 }}</span>
          <div class="rs-order-acts">
            <button
              type="button"
              class="btn secondary tiny"
              :disabled="index === 0"
              title="上移（更早生效）"
              @click="moveRuleSet(index, -1)"
            >
              <ArrowUp :size="12" />
            </button>
            <button
              type="button"
              class="btn secondary tiny"
              :disabled="index === ruleSets.length - 1"
              title="下移"
              @click="moveRuleSet(index, 1)"
            >
              <ArrowDown :size="12" />
            </button>
          </div>
        </div>
        <div class="rs-main">
          <div class="rs-title">
            <strong>{{ rs.name }}</strong>
            <span
              class="badge"
              :class="rs.enabled ? 'badge-success' : 'badge-muted'"
            >{{ rs.enabled ? '启用' : '停用' }}</span>
          </div>
          <div class="rs-meta">
            <span>默认出口：<strong>{{ exitSummary(rs.default_exit) }}</strong></span>
            <span>规则 {{ rs.rules.length }} 条</span>
            <span>绑定 {{ rs.node_ids.length }} 个节点</span>
            <span class="text-secondary mono">{{ rs.node_ids.map((id) => nodeNameByID.get(id)?.name ?? `#${id}`).join('、') || '未绑定' }}</span>
          </div>
          <p
            v-if="rs.enabled"
            class="rs-effective text-secondary"
          >
            生效节点：{{ nodes.filter((n) => effectiveRulesetID(n.id) === rs.id).map((n) => n.name).join('、') || '（无——绑定节点被更靠前的策略接管）' }}
          </p>
        </div>
        <div class="rs-acts">
          <button
            type="button"
            class="btn secondary small"
            @click="toggleEnabled(rs)"
          >
            {{ rs.enabled ? '停用' : '启用' }}
          </button>
          <button
            type="button"
            class="btn secondary small"
            @click="openEdit(rs)"
          >
            <Pencil :size="12" />
            <span>编辑</span>
          </button>
          <button
            type="button"
            class="btn secondary small danger"
            @click="confirmDelete = rs"
          >
            <Trash2 :size="12" />
          </button>
        </div>
      </div>
    </div>

    <ModalDialog
      :open="showForm"
      :title="editing ? `编辑策略 · ${editing.name}` : '新建分流策略'"
      :subtitle="'选择入站节点，配置有序规则与默认出口'"
      :width="680"
      @close="!submitting && (showForm = false)"
    >
      <ErrorBanner
        :message="formError"
        @dismiss="formError = ''"
      />
      <div class="form">
        <div class="field">
          <label for="rs-name">策略名称</label>
          <input
            id="rs-name"
            v-model="name"
            type="text"
            placeholder="例如 国内直连-AI走WARP"
          >
        </div>

        <div class="field">
          <label>入站节点（绑定后该节点的流量按本策略分流）</label>
          <AppMultiSelect
            v-model="nodeIDs"
            :options="nodeOptions"
            label="入站节点"
            placeholder="请选择入站节点"
          />
          <p
            v-if="nodes.length === 0"
            class="field-hint"
          >
            暂无节点，请先在节点页创建。
          </p>
        </div>

        <RuleEditor
          v-model:policy="policyModel"
          :node-options="activeNodeOptions"
          :custom-sources="customSources"
          :entries-by-source="entriesBySource"
          :loading-entries-for="loadingEntriesFor"
          @source-selected="loadEntries"
        />

        <div class="form-acts">
          <button
            type="button"
            class="btn secondary"
            @click="showForm = false"
          >
            取消
          </button>
          <button
            type="button"
            class="btn"
            :disabled="submitting"
            @click="submit"
          >
            {{ submitting ? '保存中…' : editing ? '保存修改' : '创建策略' }}
          </button>
        </div>
      </div>
    </ModalDialog>

    <ConfirmDialog
      :open="confirmDelete !== null"
      title="删除分流规则"
      :message="`确认删除分流规则「${confirmDelete?.name ?? ''}」？其绑定节点将回落直连。`"
      confirm-text="删除"
      danger
      :loading="deleting"
      @confirm="removeRuleSet"
      @cancel="confirmDelete = null"
    />
  </div>
</template>

<style scoped>
.page {
  display: flex;
  flex-direction: column;
  gap: var(--spacing-md);
}

.page-head {
  display: flex;
  align-items: flex-start;
  justify-content: space-between;
  gap: var(--spacing-md);
}

.page-title {
  margin: 0;
  font-size: 18px;
}

.page-desc {
  margin: 4px 0 0;
  color: var(--color-text-secondary);
  font-size: 12px;
  max-width: 640px;
  line-height: 1.6;
}

.page-loading {
  padding: var(--spacing-lg);
  color: var(--color-text-secondary);
}

.empty {
  padding: var(--spacing-lg);
  border: 1px dashed var(--color-border);
  border-radius: var(--radius-md);
}

.rs-list {
  display: flex;
  flex-direction: column;
  gap: var(--spacing-sm);
}

.rs-card {
  display: flex;
  gap: var(--spacing-md);
  padding: var(--spacing-sm) var(--spacing-md);
  border: 1px solid var(--color-border);
  border-radius: var(--radius-md);
  background: var(--color-surface);
  align-items: center;
}

.rs-card.disabled {
  opacity: 0.55;
}

.rs-order {
  display: flex;
  flex-direction: column;
  align-items: center;
  gap: 4px;
}

.rs-position {
  font-size: 14px;
  font-weight: 700;
  color: var(--color-text-secondary);
}

.rs-order-acts {
  display: flex;
  flex-direction: column;
  gap: 2px;
}

.rs-main {
  flex: 1;
  min-width: 0;
}

.rs-title {
  display: flex;
  align-items: center;
  gap: var(--spacing-sm);
}

.rs-meta {
  display: flex;
  flex-wrap: wrap;
  gap: var(--spacing-md);
  margin-top: 4px;
  font-size: 12px;
  color: var(--color-text);
}

.rs-effective {
  margin: 4px 0 0;
  font-size: 11.5px;
}

.rs-acts {
  display: flex;
  gap: var(--spacing-xs);
}

.badge {
  padding: 1px 8px;
  border-radius: 999px;
  font-size: 11px;
}

.badge-success {
  background: var(--color-success-soft, rgba(46, 204, 113, 0.15));
  color: var(--color-success, #27ae60);
}

.badge-muted {
  background: var(--color-surface-muted, rgba(127, 127, 127, 0.12));
  color: var(--color-text-secondary);
}

.form {
  display: flex;
  flex-direction: column;
  gap: var(--spacing-md);
}

.field-hint {
  margin: 4px 0 0;
  color: var(--color-text-secondary);
  font-size: 11.5px;
  line-height: 1.5;
}

.form-acts {
  display: flex;
  justify-content: flex-end;
  gap: var(--spacing-sm);
}

.text-secondary {
  color: var(--color-text-secondary);
}

.mono {
  font-family: var(--font-mono, monospace);
}

.danger {
  color: var(--color-danger, #c0392b);
}
</style>
