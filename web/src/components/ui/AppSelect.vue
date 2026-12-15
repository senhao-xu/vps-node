<script setup lang="ts" generic="T extends string | number">
import { computed, nextTick, ref, watch } from 'vue'
import { Check, ChevronDown } from 'lucide-vue-next'
import { useClickOutside, useFloatingPanel } from './composables'

// 触发按钮 + Teleport 面板是双根节点，Vue 不会把父级 attr 自动继承到任何根节点上，
// 父级传入的 class / id / title / aria-* 会被静默丢弃（<label for> 关联、尺寸覆盖、
// tooltip 全部失效）。显式关闭自动继承并把 $attrs 绑到触发按钮上；放在最后是为了让
// 父级显式传入的 aria-label 覆盖由 label prop 派生的默认值。
// 注意：父组件的 scope id 同样不会落到这个按钮上，父级 scoped CSS 要用 :deep()。
defineOptions({ inheritAttrs: false })

const props = withDefaults(
  defineProps<{
    modelValue: T
    options: Array<{ value: T; label: string; dot?: string; disabled?: boolean }>
    disabled?: boolean
    label?: string
  }>(),
  {
    disabled: false,
    label: undefined,
  },
)

const emit = defineEmits<{
  (e: 'update:modelValue', value: T): void
}>()

const open = ref(false)
const activeIndex = ref(-1)
const { triggerRef, panelRef, panelStyle } = useFloatingPanel(open, { matchWidth: true })

useClickOutside([triggerRef, panelRef], () => {
  open.value = false
}, open)

const current = computed(() => props.options.find((option) => option.value === props.modelValue))

function optionEnabled(index: number): boolean {
  return props.options[index]?.disabled !== true
}

/**
 * 占位项（disabled）即使与 modelValue 相等也不能呈现为「已选中」：它不可点选，
 * 画成主色 + 对勾会让人以为已经选过某个值。
 */
function isSelected(option: { value: T; disabled?: boolean }): boolean {
  return option.value === props.modelValue && option.disabled !== true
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
  const currentIndex = props.options.findIndex((option) => option.value === props.modelValue)
  activeIndex.value = optionEnabled(currentIndex) ? currentIndex : firstEnabledIndex()
  open.value = true
}

function selectOption(index: number) {
  const option = props.options[index]
  if (!option || option.disabled) return
  emit('update:modelValue', option.value)
  open.value = false
  triggerRef.value?.focus()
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
    selectOption(activeIndex.value)
  } else if (event.key === 'Escape') {
    event.preventDefault()
    open.value = false
    triggerRef.value?.focus()
  }
}

function togglePanel() {
  if (open.value) {
    open.value = false
    triggerRef.value?.focus()
  } else {
    openPanel()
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
    class="app-select"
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
      v-if="current?.dot"
      class="status-dot"
      :class="current.dot"
    />
    <span class="value">{{ current?.label ?? '—' }}</span>
    <ChevronDown
      :size="14"
      class="chevron"
    />
  </button>
  <Teleport to="body">
    <div
      v-if="open"
      ref="panelRef"
      class="app-select-panel"
      role="listbox"
      tabindex="-1"
      :style="panelStyle"
      @keydown="onPanelKeydown"
    >
      <button
        v-for="(option, index) in props.options"
        :key="option.value"
        type="button"
        class="option"
        :class="{ active: index === activeIndex, selected: isSelected(option) }"
        role="option"
        :disabled="option.disabled"
        :aria-disabled="option.disabled ? 'true' : undefined"
        :aria-selected="isSelected(option)"
        @mouseenter="setActive(index)"
        @click="selectOption(index)"
      >
        <span
          v-if="option.dot"
          class="status-dot"
          :class="option.dot"
        />
        <span class="option-label">{{ option.label }}</span>
        <Check
          v-if="isSelected(option)"
          :size="14"
          class="check"
        />
      </button>
    </div>
  </Teleport>
</template>

<style scoped>
.app-select {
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

.app-select:hover:not(:disabled) {
  border-color: var(--color-border-strong);
}

.app-select:disabled {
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

.chevron {
  flex: none;
  color: var(--color-text-secondary);
}

.app-select-panel {
  position: fixed;
  z-index: 200;
  min-width: 140px;
  max-height: 260px;
  overflow-y: auto;
  padding: var(--spacing-xs);
  background: var(--color-surface);
  border: 1px solid var(--color-border);
  border-radius: var(--radius-md);
  box-shadow: var(--shadow-dialog);
  outline: none;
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
