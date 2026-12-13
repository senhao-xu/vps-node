<script setup lang="ts">
import { ref, toRaw } from 'vue'
import { Plus, Trash2 } from 'lucide-vue-next'
import SegmentedControl from '@/components/ui/SegmentedControl.vue'
import ToggleSwitch from '@/components/ui/ToggleSwitch.vue'
import { emptyEgressRule, type EgressPolicy, type EgressRule } from './types'

const policy = defineModel<EgressPolicy>('policy', { required: true })

/** 与后端 internal/singbox/egress.go 的 allowlist 保持一致。 */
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

const exitItems: Array<{ value: 'direct' | 'warp'; label: string }> = [
  { value: 'direct', label: '直连' },
  { value: 'warp', label: 'WARP' },
]

function addRule(): void {
  if (policy.value.rules.length >= 32) return
  policy.value.rules.push(emptyEgressRule())
}

function removeRule(index: number): void {
  policy.value.rules.splice(index, 1)
}

function move(index: number, delta: number): void {
  const target = index + delta
  if (target < 0 || target >= policy.value.rules.length) return
  const rules = policy.value.rules
  ;[rules[index], rules[target]] = [rules[target], rules[index]]
}

function togglePreset(rule: EgressRule, key: string): void {
  const at = rule.rule_sets.indexOf(key)
  if (at >= 0) rule.rule_sets.splice(at, 1)
  else rule.rule_sets.push(key)
}

function toggleGeoIP(rule: EgressRule, key: string): void {
  const at = rule.geoip.indexOf(key)
  if (at >= 0) rule.geoip.splice(at, 1)
  else rule.geoip.push(key)
}

type CsvField = 'domains_suffix' | 'ip_cidr'

const drafts = new WeakMap<EgressRule, Partial<Record<CsvField, string>>>()
const draftTick = ref(0)

function parseCsv(raw: string): string[] {
  return raw
    .split(/[,\n]/)
    .map((item) => item.trim())
    .filter((item) => item !== '')
}

function csv(rule: EgressRule, field: CsvField): string {
  void draftTick.value
  const entry = drafts.get(toRaw(rule))
  if (entry && entry[field] !== undefined) {
    return entry[field]!
  }
  return rule[field].join(', ')
}

function writeCsv(rule: EgressRule, field: CsvField, raw: string): void {
  const rawRule = toRaw(rule)
  const entry = drafts.get(rawRule) ?? {}
  entry[field] = raw
  drafts.set(rawRule, entry)
  draftTick.value += 1
  rule[field] = parseCsv(raw)
}

function syncCsvDraft(rule: EgressRule, field: CsvField): void {
  const rawRule = toRaw(rule)
  const entry = drafts.get(rawRule)
  if (!entry || entry[field] === undefined) return
  delete entry[field]
  draftTick.value += 1
}

function summary(rule: EgressRule): string {
  const parts: string[] = []
  if (rule.rule_sets.length > 0) parts.push(`分类×${rule.rule_sets.length}`)
  if (rule.geoip.length > 0) parts.push(`地区×${rule.geoip.length}`)
  if (rule.domains_suffix.length > 0) parts.push(`域名×${rule.domains_suffix.length}`)
  if (rule.ip_cidr.length > 0) parts.push(`IP×${rule.ip_cidr.length}`)
  if (rule.ip_is_private) parts.push('私网')
  return parts.length > 0 ? parts.join(' + ') : '未配置匹配条件'
}
</script>

<template>
  <div class="egress-editor">
    <div class="field">
      <label>未命中规则的出口</label>
      <SegmentedControl
        :model-value="policy.default_exit"
        :items="exitItems"
        aria-label="默认出口"
        @update:model-value="policy.default_exit = $event as 'direct' | 'warp'"
      />
    </div>

    <div class="rules-head">
      <span class="rules-title">分流规则（自上而下，首条命中生效）</span>
      <button
        type="button"
        class="btn secondary small"
        :disabled="policy.rules.length >= 32"
        @click="addRule"
      >
        <Plus :size="12" />
        <span>添加规则</span>
      </button>
    </div>

    <div
      v-if="policy.rules.length === 0"
      class="rules-empty"
    >
      未添加规则：全部流量走上方选择的默认出口。
    </div>
    <div
      v-for="(rule, index) in policy.rules"
      :key="index"
      class="rule-card"
    >
      <div class="rule-head">
        <span class="rule-index">#{{ index + 1 }} {{ summary(rule) }}</span>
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
            :disabled="index === policy.rules.length - 1"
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
          :model-value="rule.exit"
          :items="exitItems"
          @update:model-value="rule.exit = $event as 'direct' | 'warp'"
        />
      </div>
      <div class="field">
        <label>预设分类</label>
        <div class="preset-grid">
          <button
            v-for="preset in GEOSITE_PRESETS"
            :key="preset.key"
            type="button"
            class="preset-chip"
            :class="{ active: rule.rule_sets.includes(preset.key) }"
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
            :class="{ active: rule.geoip.includes(preset.key) }"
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
.egress-editor {
  display: flex;
  flex-direction: column;
  gap: var(--spacing-md);
  margin-top: var(--spacing-sm);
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
</style>
