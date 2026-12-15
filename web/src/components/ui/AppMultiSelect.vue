<script setup lang="ts" generic="T extends string | number">
import { computed, nextTick, ref, watch } from 'vue'
import { Check, ChevronDown, X } from 'lucide-vue-next'
import { useClickOutside, useFloatingPanel } from './composables'

// 触发按钮 + Teleport 面板是双根节点，Vue 不会把父级 attr 自动继承到任何根节点上，
// 父级传入的 class / id / title / aria-* 会被静默丢弃。显式关闭自动继承并把 $attrs
// 绑到触发按钮上；放在最后是为了让父级显式传入的 aria-label 覆盖由 label prop
// 派生的默认值。注意：父组件的 scope id 同样不会落到这个按钮上，父级 scoped CSS 要用 :deep()。
defineOptions({ inheritAttrs: false })

const props = withDefaults(
  defineProps<{
    modelValue: T[]
    options: Array<{ value: T; label: string; dot?: string; disabled?: boolean }>
    disabled?: boolean
    label?: string
    placeholder?: string
  }>(),
  {
    disabled: false,
    label: undefined,
    placeholder: '请选择',
  },
)

const emit = defineEmits<{
  (e: 'update:modelValue', value: T[]): void
}>()

const open = ref(false)
const activeIndex = ref(-1)
const { triggerRef, panelRef, panelStyle } = useFloatingPanel(open, { matchWidth: true })

useClickOutside([triggerRef, panelRef], () => {
  open.value = false
}, open)

const selectedOptions = computed(() =>
  props.options.filter((option) => props.modelValue.includes(option.value)),
)

/** Trigger text: list labels when few are picked, otherwise "first + count". */
const summary = computed(() => {
  const picked = selectedOptions.value
  if (picked.length === 0) return ''
  if (picked.length <= 2) return picked.map((option) => option.label).join('、')
  return `${picked[0]!.label} 等 ${picked.length} 项`
})

function optionEnabled(index: number): boolean {
  return props.options[index]?.disabled !== true
}

function firstEnabledIndex(): number {
  return props.options.findIndex((_option, index) => optionEnabled(index))
}

/** Move the highlight by delta, wrapping and skipping disabled options. */
function moveActive(delta: number) {
  const total = props.options.length
  if (total === 0) return
  let index = activeIndex.value
  if (index < 0) index = delta > 0 ? -1 : total
  for (let step = 0; step < total; step++) {
    index = (index + delta + total) % total
    if (optionEnabled(index)) {
      activeIndex.value = index
      // 面板可滚动后，键盘高亮可能落在可视区外，滚动使其保持可见。
      const el = panelRef.value?.querySelectorAll<HTMLElement>('.option')[index]
      el?.scrollIntoView({ block: 'nearest' })
      return
    }
  }
}

function setActive(index: number) {
  if (optionEnabled(index)) activeIndex.value = index
}

function openPanel() {
  if (props.disabled) return
  activeIndex.value = firstEnabledIndex()
  open.value = true
}

/** Toggle one option; the panel stays open so several picks are possible. */
function toggleOption(index: number) {
  const option = props.options[index]
  if (!option || option.disabled) return
  const next = props.modelValue.includes(option.value)
    ? props.modelValue.filter((value) => value !== option.value)
    : [...props.modelValue, option.value]
  emit('update:modelValue', next)
}

function clear() {
  if (props.modelValue.length === 0) return
  emit('update:modelValue', [])
}

function togglePanel() {
  if (open.value) {
    open.value = false
    triggerRef.value?.focus()
  } else {
    openPanel()
  }
}

function onTriggerKeydown(event: KeyboardEvent) {
  if (event.key === 'ArrowDown' || event.key === 'ArrowUp' || event.key === 'Enter' || event.key === ' ') {
    event.preventDefault()
    if (open.value) return
    openPanel()
  } else if (event.key === 'Escape' && open.value) {
    event.preventDefault()
    open.value = false
  }
}

function onPanelKeydown(event: KeyboardEvent) {
  if (event.key === 'ArrowDown') {
    event.preventDefault()
    moveActive(1)
  } else if (event.key === 'ArrowUp') {
    event.preventDefault()
    moveActive(-1)
  } else if (event.key === 'Enter' || event.key === ' ') {
    event.preventDefault()
    toggleOption(activeIndex.value)
  } else if (event.key === 'Escape') {
    event.preventDefault()
    open.value = false
    triggerRef.value?.focus()
  }
}

watch(
  open,
  async (isOpen) => {
    if (isOpen) {
      await nextTick()
      panelRef.value?.focus()
    }
  },
)
</script>

<template>
  <button
    ref="triggerRef"
    type="button"
    class="app-multiselect"
    :class="{ open }"
    :disabled="props.disabled"
    :aria-label="props.label"
    aria-haspopup="listbox"
    :aria-expanded="open"
    v-bind="$attrs"
    @click="togglePanel"
    @keydown="onTriggerKeydown"
  >
    <span
      v-if="summary !== ''"
      class="value"
    >{{ summary }}</span>
    <span
      v-else
      class="value placeholder"
    >{{ props.placeholder }}</span>
    <span
      v-if="props.modelValue.length > 0"
      class="count"
    >{{ props.modelValue.length }}</span>
    <ChevronDown
      :size="14"
      class="chevron"
    />
  </button>
  <Teleport to="body">
    <div
      v-if="open"
      ref="panelRef"
      class="app-multiselect-panel"
      role="listbox"
      aria-multiselectable="true"
      tabindex="-1"
      :style="panelStyle"
      @keydown="onPanelKeydown"
    >
      <div class="panel-head">
        <span class="panel-count">已选 {{ props.modelValue.length }} 项</span>
        <button
          type="button"
          class="panel-clear"
          :disabled="props.modelValue.length === 0"
          @click="clear"
        >
          <X :size="11" />
          <span>清空</span>
        </button>
      </div>
      <button
        v-for="(option, index) in props.options"
        :key="option.value"
        type="button"
        class="option"
        :class="{ active: index === activeIndex, selected: props.modelValue.includes(option.value) }"
        role="option"
        :aria-selected="props.modelValue.includes(option.value)"
        :aria-disabled="option.disabled ? 'true' : undefined"
        :disabled="option.disabled"
        @mouseenter="setActive(index)"
        @click="toggleOption(index)"
      >
        <span
          v-if="option.dot"
          class="status-dot"
          :class="option.dot"
        />
        <span class="option-label">{{ option.label }}</span>
        <Check
          v-if="props.modelValue.includes(option.value)"
          :size="14"
          class="check"
        />
      </button>
    </div>
  </Teleport>
</template>

<style scoped>
.app-multiselect {
  display: inline-flex;
  align-items: center;
  gap: var(--spacing-xs);
  width: 100%;
  min-height: var(--control-height);
  padding: 7px 11px;
  border: 1px solid var(--color-border);
  border-radius: var(--radius-sm);
  background: var(--color-surface);
  color: var(--color-text);
  font-size: var(--font-size-md);
  cursor: pointer;
  text-align: left;
  transition: border-color 0.15s ease, box-shadow 0.15s ease;
}

.app-multiselect:hover:not(:disabled) {
  border-color: var(--color-border-strong);
}

.app-multiselect:disabled {
  background: var(--color-muted-soft);
  color: var(--color-text-secondary);
  cursor: not-allowed;
  opacity: 0.52;
}

.value {
  flex: 1;
  min-width: 0;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.value.placeholder {
  color: var(--color-text-faint);
}

.count {
  flex: none;
  min-width: 18px;
  padding: 1px 6px;
  border-radius: 999px;
  background: var(--color-primary-soft);
  color: var(--color-primary);
  font-size: 11px;
  font-weight: 600;
  text-align: center;
}

.chevron {
  flex: none;
  color: var(--color-text-secondary);
}

.app-multiselect-panel {
  position: fixed;
  z-index: 200;
  min-width: 140px;
  max-height: 280px;
  overflow-y: auto;
  display: flex;
  flex-direction: column;
  padding: var(--spacing-xs);
  background: var(--color-surface);
  border: 1px solid var(--color-border);
  border-radius: var(--radius-md);
  box-shadow: var(--shadow-dialog);
  outline: none;
}

.panel-head {
  display: flex;
  align-items: center;
  justify-content: space-between;
  padding: 2px 8px 6px;
  border-bottom: 1px solid var(--color-border);
  margin-bottom: 4px;
}

.panel-count {
  font-size: 11px;
  color: var(--color-text-secondary);
}

.panel-clear {
  display: inline-flex;
  align-items: center;
  gap: 3px;
  padding: 2px 6px;
  border: none;
  border-radius: var(--radius-sm);
  background: none;
  color: var(--color-text-secondary);
  font-size: 11px;
  cursor: pointer;
}

.panel-clear:hover:not(:disabled) {
  background: var(--color-sunken);
  color: var(--color-text);
}

.panel-clear:disabled {
  opacity: 0.5;
  cursor: not-allowed;
}

.option {
  display: flex;
  align-items: center;
  gap: var(--spacing-sm);
  width: 100%;
  padding: 7px 10px;
  border: none;
  border-radius: var(--radius-sm);
  background: none;
  color: var(--color-text);
  font-size: var(--font-size-md);
  cursor: pointer;
  text-align: left;
}

.option.active {
  background: var(--color-primary-soft);
  color: var(--color-primary);
}

.option.selected {
  color: var(--color-primary);
  font-weight: 600;
}

.option:disabled {
  opacity: 0.52;
  cursor: not-allowed;
}

.option:disabled.active {
  background: none;
}

.option-label {
  flex: 1;
  min-width: 0;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.check {
  flex: none;
  color: var(--color-primary);
}
</style>
