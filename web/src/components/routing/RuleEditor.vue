<script setup lang="ts">
import { computed, ref, toRaw } from 'vue'
import { Plus, Trash2 } from 'lucide-vue-next'
import SegmentedControl from '@/components/ui/SegmentedControl.vue'
import ToggleSwitch from '@/components/ui/ToggleSwitch.vue'
import AppSelect from '@/components/ui/AppSelect.vue'
import type { RoutingExit, RoutingRule, RoutingRuleSet } from '@/api/types'
import type { CustomNode, CustomNodeEntries } from '@/api/types'
import { normalizeDefaultExit, normalizeRoutingRules } from '@/utils/routing'

const props = defineProps<{
  /** 托管节点候选（active，全部节点）；由页面加载。 */
  nodeOptions: Array<{ value: number; label: string }>
  /** 自定义来源（active）；由页面加载。 */
  customSources: CustomNode[]
  /** 按来源缓存的无网络 IO 线路列表；页面在 source-selected 时加载。 */
  entriesBySource: Record<number, CustomNodeEntries | undefined>
  /** 正在加载线路的来源 id 或集合（null = 无）。 */
  loadingEntriesFor: number | Set<number> | null
}>()

const emit = defineEmits<{
  /** 规则选中（或切换）了自定义来源：页面据此加载该来源的线路缓存。 */
  (e: 'source-selected', sourceID: number): void
}>()

const policy = defineModel<Pick<RoutingRuleSet, 'default_exit' | 'rules'>>('policy', { required: true })

if (!policy.value || typeof policy.value !== 'object') {
  policy.value = { default_exit: { type: 'direct' }, rules: [] }
}
policy.value.default_exit = normalizeDefaultExit(policy.value.default_exit)
policy.value.rules = normalizeRoutingRules(policy.value.rules)

const defaultExit = computed<RoutingExit>(() => normalizeDefaultExit(policy.value ? policy.value.default_exit : undefined))
const rules = computed<RoutingRule[]>(() => {
  const value = policy.value ? policy.value.rules : undefined
  return Array.isArray(value) ? value : []
})

/** 与后端 internal/singbox/routing.go 的 allowlist 保持一致。 */
const GEOSITE_PRESETS: Array<{ key: string; label: string }> = [
  { key: 'openai', label: 'OpenAI / ChatGPT' },
  { key: 'netflix', label: 'Netflix' },
  { key: 'youtube', label: 'YouTube' },
  { key: 'telegram', label: 'Telegram' },
  { key: 'google', label: 'Google' },
  { key: 'microsoft', label: 'Microsoft' },
  { key: 'apple', label: 'Apple' },
  { key: 'github', label: 'GitHub' },
  { key: 'spotify', label: 'Spotify' },
  { key: 'tiktok', label: 'TikTok' },
  { key: 'twitter', label: 'Twitter / X' },
  { key: 'cn', label: '国内网站' },
]

const GEOIP_PRESETS: Array<{ key: string; label: string }> = [
  { key: 'cn', label: '中国大陆' },
  { key: 'us', label: '美国' },
  { key: 'jp', label: '日本' },
  { key: 'hk', label: '香港' },
  { key: 'tw', label: '台湾' },
  { key: 'sg', label: '新加坡' },
]

type ExitKind = 'direct' | 'warp' | 'managed' | 'custom' | 'reject'
/** 默认出口不接受「拦截」（后端保存时返回 422 validation）。 */
type DefaultExitKind = Exclude<ExitKind, 'reject'>

function exitKind(exit: RoutingExit): ExitKind {
  if (!exit || typeof exit !== 'object') return 'direct'
  switch (exit.type) {
    case 'direct':
    case 'warp':
    case 'managed':
    case 'custom':
    case 'reject':
      return exit.type
    default:
      return 'direct'
  }
}

function setExitKind(rule: RoutingRule, kind: ExitKind): void {
  if (!rule || typeof rule !== 'object') return
  if (kind === 'managed') rule.exit = { type: 'managed', node_id: firstNodeID() }
  else if (kind === 'custom') {
    const sourceID = firstSourceID()
    rule.exit = { type: 'custom', custom_node_id: sourceID, entry_key: firstEntryKey() }
    if (sourceID > 0) emit('source-selected', sourceID)
  } else if (kind === 'reject') rule.exit = { type: 'reject' }
  else rule.exit = { type: kind }
}

function ensurePolicy(): Pick<RoutingRuleSet, 'default_exit' | 'rules'> {
  if (!policy.value || typeof policy.value !== 'object') {
    policy.value = { default_exit: { type: 'direct' }, rules: [] }
  }
  return policy.value
}

function ensureRules(): RoutingRule[] {
  const current = ensurePolicy()
  if (!Array.isArray(current.rules)) current.rules = []
  return current.rules
}

function currentDefaultExit(): RoutingExit {
  const current = ensurePolicy()
  current.default_exit = normalizeDefaultExit(current.default_exit)
  return current.default_exit
}

/** 默认出口与规则出口共用除「拦截」外的类型；子选项复用同一组候选。 */
function setDefaultExitKind(kind: DefaultExitKind): void {
  const current = ensurePolicy()
  if (kind === 'managed') current.default_exit = { type: 'managed', node_id: firstNodeID() }
  else if (kind === 'custom') {
    const sourceID = firstSourceID()
    current.default_exit = { type: 'custom', custom_node_id: sourceID, entry_key: firstEntryKey() }
    if (sourceID > 0) emit('source-selected', sourceID)
  } else current.default_exit = { type: kind }
}

function isLoadingEntries(sourceID: number): boolean {
  if (props.loadingEntriesFor instanceof Set) return props.loadingEntriesFor.has(sourceID)
  return props.loadingEntriesFor === sourceID
}

function defaultNodeID(): number {
  const exit = defaultExit.value
  return exit.type === 'managed' ? exit.node_id : 0
}

function setDefaultNodeID(id: number): void {
  const exit = currentDefaultExit()
  if (exit.type === 'managed') exit.node_id = id
}

function defaultSourceID(): number {
  const exit = defaultExit.value
  return exit.type === 'custom' ? exit.custom_node_id : 0
}

function setDefaultSourceID(id: number): void {
  const exit = currentDefaultExit()
  if (exit.type === 'custom') {
    exit.custom_node_id = id
    exit.entry_key = ''
    if (id > 0) emit('source-selected', id)
  }
}

function defaultEntryKey(): string {
  const exit = defaultExit.value
  return exit.type === 'custom' ? exit.entry_key : ''
}

function setDefaultEntryKey(key: string): void {
  const exit = currentDefaultExit()
  if (exit.type === 'custom') exit.entry_key = key
}

function firstNodeID(): number {
  return Array.isArray(props.nodeOptions) && props.nodeOptions.length > 0 ? props.nodeOptions[0].value : 0
}

function firstSourceID(): number {
  return Array.isArray(props.customSources) && props.customSources.length > 0 ? props.customSources[0].id : 0
}

function firstEntryKey(): string {
  return entriesFor(firstSourceID()).find(entry => entry.chain_supported)?.key ?? ''
}

function entriesFor(sourceID: number) {
  const entries = props.entriesBySource?.[sourceID]?.entries
  return Array.isArray(entries) ? entries : []
}

const exitKindItems: Array<{ value: ExitKind; label: string }> = [
  { value: 'direct', label: '直连' },
  { value: 'warp', label: 'WARP' },
  { value: 'managed', label: '托管节点' },
  { value: 'custom', label: '自定义线路' },
  { value: 'reject', label: '拦截' },
]

/** 默认出口不含「拦截」：未命中规则的流量不允许整体拒绝。 */
const defaultExitKindItems: Array<{ value: DefaultExitKind; label: string }> = [
  { value: 'direct', label: '直连' },
  { value: 'warp', label: 'WARP' },
  { value: 'managed', label: '托管节点' },
  { value: 'custom', label: '自定义线路' },
]

function addRule(): void {
  const list = ensureRules()
  if (list.length >= 32) return
  list.push({
    exit: { type: 'direct' },
    domains_suffix: [],
    rule_sets: [],
    geoip: [],
    ip_cidr: [],
    ip_is_private: false,
  })
}

function removeRule(index: number): void {
  ensureRules().splice(index, 1)
}

function move(index: number, delta: number): void {
  const list = ensureRules()
  const target = index + delta
  if (target < 0 || target >= list.length) return
  ;[list[index], list[target]] = [list[target], list[index]]
}

type RuleListField = 'domains_suffix' | 'rule_sets' | 'geoip' | 'ip_cidr'

function ruleList(rule: RoutingRule, field: RuleListField): string[] {
  const value = rule?.[field]
  return Array.isArray(value) ? value : []
}

function ensureRuleList(rule: RoutingRule, field: RuleListField): string[] {
  if (!rule || typeof rule !== 'object') return []
  const value = rule[field]
  if (Array.isArray(value)) return value
  const next: string[] = []
  rule[field] = next
  return next
}

function togglePreset(rule: RoutingRule, key: string): void {
  const list = ensureRuleList(rule, 'rule_sets')
  const at = list.indexOf(key)
  if (at >= 0) list.splice(at, 1)
  else list.push(key)
}

function toggleGeoIP(rule: RoutingRule, key: string): void {
  const list = ensureRuleList(rule, 'geoip')
  const at = list.indexOf(key)
  if (at >= 0) list.splice(at, 1)
  else list.push(key)
}

function hasRuleSet(rule: RoutingRule, key: string): boolean {
  return ruleList(rule, 'rule_sets').includes(key)
}

function hasGeoIP(rule: RoutingRule, key: string): boolean {
  return ruleList(rule, 'geoip').includes(key)
}

/** managed 目标的节点 id 绑定（v-model 辅助）。 */
function managedNodeID(rule: RoutingRule): number {
  const exit = rule?.exit
  return exit && typeof exit === 'object' && exit.type === 'managed' ? exit.node_id : 0
}

function setManagedNodeID(rule: RoutingRule, id: number): void {
  const exit = rule?.exit
  if (exit && typeof exit === 'object' && exit.type === 'managed') exit.node_id = id
}

/** custom 目标的来源/线路绑定（v-model 辅助）。 */
function customSourceID(rule: RoutingRule): number {
  const exit = rule?.exit
  return exit && typeof exit === 'object' && exit.type === 'custom' ? exit.custom_node_id : 0
}

function setCustomSourceID(rule: RoutingRule, id: number): void {
  const exit = rule?.exit
  if (exit && typeof exit === 'object' && exit.type === 'custom') {
    exit.custom_node_id = id
    exit.entry_key = ''
    if (id > 0) emit('source-selected', id)
  }
}

function customEntryKey(rule: RoutingRule): string {
  const exit = rule?.exit
  return exit?.type === 'custom' ? exit.entry_key : ''
}

function setCustomEntryKey(rule: RoutingRule, key: string): void {
  const exit = rule?.exit
  if (exit && typeof exit === 'object' && exit.type === 'custom') exit.entry_key = key
}

type CsvField = 'domains_suffix' | 'ip_cidr'

const drafts = new WeakMap<RoutingRule, Partial<Record<CsvField, string>>>()
const draftTick = ref(0)

function parseCsv(raw: string): string[] {
  return raw
    .split(/[,\n]/)
    .map((item) => item.trim())
    .filter((item) => item !== '')
}

function csv(rule: RoutingRule, field: CsvField): string {
  void draftTick.value
  const rawRule = toRaw(rule)
  const entry = rawRule && typeof rawRule === 'object' ? drafts.get(rawRule) : undefined
  if (entry && entry[field] !== undefined) {
    return entry[field]!
  }
  return ruleList(rule, field).join(', ')
}

function writeCsv(rule: RoutingRule, field: CsvField, raw: string): void {
  const rawRule = toRaw(rule)
  if (!rawRule || typeof rawRule !== 'object') return
  const entry = drafts.get(rawRule) ?? {}
  entry[field] = raw
  drafts.set(rawRule, entry)
  draftTick.value += 1
  rule[field] = parseCsv(raw)
}

function syncCsvDraft(rule: RoutingRule, field: CsvField): void {
  const rawRule = toRaw(rule)
  if (!rawRule || typeof rawRule !== 'object') return
  const entry = drafts.get(rawRule)
  if (!entry || entry[field] === undefined) return
  delete entry[field]
  draftTick.value += 1
}

function summary(rule: RoutingRule): string {
  const parts: string[] = []
  const ruleSets = ruleList(rule, 'rule_sets')
  const geoIP = ruleList(rule, 'geoip')
  const domains = ruleList(rule, 'domains_suffix')
  const cidrs = ruleList(rule, 'ip_cidr')
  if (ruleSets.length > 0) parts.push(`分类×${ruleSets.length}`)
  if (geoIP.length > 0) parts.push(`地区×${geoIP.length}`)
  if (domains.length > 0) parts.push(`域名×${domains.length}`)
  if (cidrs.length > 0) parts.push(`IP×${cidrs.length}`)
  if (rule?.ip_is_private) parts.push('私网')
  return parts.length > 0 ? parts.join(' + ') : '未配置匹配条件'
}

function exitLabel(rule: RoutingRule): string {
  const kind = exitKind(rule?.exit)
  if (kind === 'managed') {
    const exit = rule?.exit
    const nodeID = exit && typeof exit === 'object' && exit.type === 'managed' ? exit.node_id : 0
    const found = props.nodeOptions.find((option) => option.value === nodeID)
    return found ? found.label : '托管节点（未选）'
  }
  if (kind === 'reject') return '拦截'
  return kind === 'warp' ? 'WARP' : kind === 'custom' ? '自定义线路' : '直连'
}

function sourceOptionsFor(): Array<{ value: number; label: string }> {
  return [
    { value: 0, label: '请选择自定义来源' },
    ...(Array.isArray(props.customSources) ? props.customSources : []).map((source) => ({ value: source.id, label: source.name })),
  ]
}

function entryOptionsFor(sourceID: number): Array<{ value: string; label: string; disabled?: boolean }> {
  const entries = entriesFor(sourceID)
  return entries.map((entry) => ({
    value: entry.key,
    label: `${entry.name} · ${entry.type} :${entry.port}${entry.chain_supported ? '' : '（不支持作为出口）'}`,
    disabled: !entry.chain_supported,
  }))
}
</script>

<template>
  <div class="rule-editor">
    <div class="field">
      <label>未命中规则的出口（默认出口）</label>
      <SegmentedControl
        :model-value="defaultExit.type"
        :items="defaultExitKindItems"
        aria-label="默认出口"
        @update:model-value="setDefaultExitKind($event as DefaultExitKind)"
      />
      <div
        v-if="defaultExit.type === 'managed'"
        class="field sub-field"
      >
        <label for="default-node">出站节点</label>
        <AppSelect
          id="default-node"
          :model-value="defaultNodeID()"
          :options="nodeOptions"
          label="默认出口出站节点"
          @update:model-value="setDefaultNodeID($event)"
        />
      </div>
      <template v-if="defaultExit.type === 'custom'">
        <div class="field sub-field">
          <label for="default-src">自定义线路来源</label>
          <AppSelect
            id="default-src"
            :model-value="defaultSourceID()"
            :options="sourceOptionsFor()"
            label="默认出口自定义线路来源"
            @update:model-value="setDefaultSourceID($event)"
          />
        </div>
        <div
          v-if="defaultSourceID() > 0"
          class="field sub-field"
        >
          <label for="default-entry">线路</label>
          <div
            v-if="isLoadingEntries(defaultSourceID())"
            class="text-secondary small"
          >
            正在加载线路…
          </div>
          <AppSelect
            v-else-if="entryOptionsFor(defaultSourceID()).length > 0"
            id="default-entry"
            :model-value="defaultEntryKey()"
            :options="entryOptionsFor(defaultSourceID())"
            label="默认出口自定义线路"
            @update:model-value="setDefaultEntryKey($event)"
          />
          <div
            v-else
            class="text-secondary small"
          >
            该来源暂无可选线路（订阅来源请先在自定义节点页更新订阅）。
          </div>
        </div>
      </template>
      <p class="field-hint">
        未命中任何规则的流量走此出口；WARP 出口使用流量所在服务器绑定的 WARP 账户。
      </p>
    </div>

    <div class="rules-head">
      <span class="rules-title">分流规则（自上而下，首条命中生效；最多 32 条）</span>
      <button
        type="button"
        class="btn secondary small"
        :disabled="rules.length >= 32"
        @click="addRule"
      >
        <Plus :size="12" />
        <span>添加规则</span>
      </button>
    </div>

    <div
      v-if="rules.length === 0"
      class="rules-empty"
    >
      未添加规则：全部流量走上方选择的默认出口。
    </div>
    <div
      v-for="(rule, index) in rules"
      :key="index"
      class="rule-card"
    >
      <div class="rule-head">
        <span class="rule-index">#{{ index + 1 }} {{ summary(rule) }} → {{ exitLabel(rule) }}</span>
        <div class="rule-acts">
          <button
            type="button"
            class="btn secondary tiny"
            :disabled="index === 0"
            @click="move(index, -1)"
          >
            ↑
          </button>
          <button
            type="button"
            class="btn secondary tiny"
            :disabled="index === rules.length - 1"
            @click="move(index, 1)"
          >
            ↓
          </button>
          <button
            type="button"
            class="btn secondary tiny danger"
            @click="removeRule(index)"
          >
            <Trash2 :size="12" />
          </button>
        </div>
      </div>

      <div class="field">
        <label :for="`rule-exit-${index}`">命中后出口</label>
        <SegmentedControl
          :id="`rule-exit-${index}`"
          :model-value="exitKind(rule.exit)"
          :items="exitKindItems"
          @update:model-value="setExitKind(rule, $event as ExitKind)"
        />
        <p
          v-if="exitKind(rule.exit) === 'reject'"
          class="field-hint"
        >
          命中后直接拒绝连接；需排在会命中同一流量的规则之前才会生效。
        </p>
      </div>

      <div
        v-if="exitKind(rule.exit) === 'managed'"
        class="field"
      >
        <label :for="`rule-node-${index}`">出站节点</label>
        <AppSelect
          :id="`rule-node-${index}`"
          :model-value="managedNodeID(rule)"
          :options="nodeOptions"
          label="出站节点"
          @update:model-value="setManagedNodeID(rule, $event)"
        />
      </div>

      <template v-if="exitKind(rule.exit) === 'custom'">
        <div class="field">
          <label :for="`rule-src-${index}`">自定义线路来源</label>
          <AppSelect
            :id="`rule-src-${index}`"
            :model-value="customSourceID(rule)"
            :options="sourceOptionsFor()"
            label="自定义线路来源"
            @update:model-value="setCustomSourceID(rule, $event)"
          />
        </div>
        <div
          v-if="customSourceID(rule) > 0"
          class="field"
        >
          <label :for="`rule-entry-${index}`">线路</label>
          <div
            v-if="isLoadingEntries(customSourceID(rule))"
            class="text-secondary small"
          >
            正在加载线路…
          </div>
          <AppSelect
            v-else-if="entryOptionsFor(customSourceID(rule)).length > 0"
            :id="`rule-entry-${index}`"
            :model-value="customEntryKey(rule)"
            :options="entryOptionsFor(customSourceID(rule))"
            label="自定义线路"
            @update:model-value="setCustomEntryKey(rule, $event)"
          />
          <div
            v-else
            class="text-secondary small"
          >
            该来源暂无可选线路（订阅来源请先在自定义节点页更新订阅）。
          </div>
        </div>
      </template>

      <div class="field">
        <label>预设分类</label>
        <div class="preset-grid">
          <button
            v-for="preset in GEOSITE_PRESETS"
            :key="preset.key"
            type="button"
            class="preset-chip"
            :class="{ active: hasRuleSet(rule, preset.key) }"
            @click="togglePreset(rule, preset.key)"
          >
            {{ preset.label }}
          </button>
        </div>
      </div>
      <div class="field">
        <label>目标地区（geoip）</label>
        <div class="preset-grid">
          <button
            v-for="preset in GEOIP_PRESETS"
            :key="preset.key"
            type="button"
            class="preset-chip"
            :class="{ active: hasGeoIP(rule, preset.key) }"
            @click="toggleGeoIP(rule, preset.key)"
          >
            {{ preset.label }}
          </button>
        </div>
      </div>
      <div class="field">
        <label :for="`rule-domains-${index}`">域名后缀（逗号分隔）</label>
        <textarea
          :id="`rule-domains-${index}`"
          :value="csv(rule, 'domains_suffix')"
          rows="2"
          class="mono"
          placeholder="openai.com, claude.ai"
          @input="writeCsv(rule, 'domains_suffix', ($event.target as HTMLTextAreaElement).value)"
          @blur="syncCsvDraft(rule, 'domains_suffix')"
        />
      </div>
      <div class="field">
        <label :for="`rule-cidr-${index}`">IP / CIDR（逗号分隔）</label>
        <input
          :id="`rule-cidr-${index}`"
          :value="csv(rule, 'ip_cidr')"
          type="text"
          class="mono"
          placeholder="173.245.48.0/20, 103.21.244.0/22"
          @input="writeCsv(rule, 'ip_cidr', ($event.target as HTMLInputElement).value)"
          @blur="syncCsvDraft(rule, 'ip_cidr')"
        >
      </div>
      <div class="toggle-row">
        <div class="toggle-row-text">
          <span class="toggle-row-label">匹配私网地址</span>
          <span class="toggle-row-desc">192.168.x / 10.x 等内网目标（常配直连规则防回流）</span>
        </div>
        <ToggleSwitch
          v-model="rule.ip_is_private"
          label="匹配私网"
        />
      </div>
    </div>
  </div>
</template>

<style scoped>
.rule-editor {
  display: flex;
  flex-direction: column;
  gap: var(--spacing-md);
}

.rules-head {
  display: flex;
  align-items: center;
  justify-content: space-between;
}

.rules-title {
  font-size: 12px;
  font-weight: 600;
  color: var(--color-text-secondary);
}

.rules-empty {
  padding: 10px 12px;
  border: 1px dashed var(--color-border);
  border-radius: var(--radius-md);
  color: var(--color-text-secondary);
  font-size: 11.5px;
}

.rule-card {
  display: flex;
  flex-direction: column;
  gap: var(--spacing-sm);
  padding: 12px;
  border: 1px solid var(--color-border);
  border-radius: var(--radius-md);
  background: var(--color-surface);
}

.rule-head {
  display: flex;
  align-items: center;
  justify-content: space-between;
}

.rule-index {
  font-size: 11.5px;
  font-weight: 600;
  color: var(--color-text-secondary);
}

.rule-acts {
  display: flex;
  gap: 4px;
}

.rule-acts .danger {
  color: var(--color-danger, #c0392b);
}

.field-hint {
  margin: 0;
  color: var(--color-text-secondary);
  font-size: 11.5px;
  line-height: 1.5;
}

.sub-field {
  margin-top: var(--spacing-sm);
  padding-left: 12px;
  border-left: 2px solid var(--color-border);
}

.preset-grid {
  display: flex;
  flex-wrap: wrap;
  gap: 6px;
}

.preset-chip {
  padding: 4px 10px;
  border: 1px solid var(--color-border);
  border-radius: 999px;
  background: var(--color-surface);
  font-size: 11.5px;
  cursor: pointer;
  color: var(--color-text, inherit);
}

.preset-chip.active {
  border-color: var(--color-brand, #5b7cfa);
  background: var(--color-brand-soft, rgba(91, 124, 250, 0.14));
  font-weight: 600;
}

.text-secondary {
  color: var(--color-text-secondary);
}

.small {
  font-size: 11.5px;
}
</style>
