<script setup lang="ts">
import { onBeforeUnmount, onMounted, ref, watch } from 'vue'
import type { LucideIcon } from 'lucide-vue-next'

export type DetailNavItem = {
  id: string
  label: string
  hint?: string
  icon: LucideIcon
}

const props = defineProps<{
  items: DetailNavItem[]
  ariaLabel?: string
}>()

const activeId = ref('')
let observer: { disconnect: () => void } | null = null

function syncHash() {
  const hash = window.location.hash.slice(1)
  activeId.value = props.items.some((item) => item.id === hash) ? hash : (props.items[0]?.id ?? '')
}

function setupObserver() {
  observer?.disconnect()
  observer = null
  if (typeof window.IntersectionObserver !== 'function') return
  const ids = props.items.map((item) => item.id)
  const elements = ids
    .map((id) => document.getElementById(id))
    .filter((el): el is HTMLElement => el !== null)
  if (elements.length === 0) return

  const visible = new Set<string>()
  const io = new window.IntersectionObserver(
    (entries) => {
      for (const entry of entries) {
        if (entry.isIntersecting) visible.add(entry.target.id)
        else visible.delete(entry.target.id)
      }
      const firstVisible = ids.find((id) => visible.has(id))
      if (firstVisible) activeId.value = firstVisible
    },
    { rootMargin: '-120px 0px -60% 0px', threshold: 0 },
  )
  for (const el of elements) io.observe(el)
  observer = io
}

watch(
  () => props.items.map((item) => item.id).join(','),
  () => {
    syncHash()
    setupObserver()
  },
)

onMounted(() => {
  syncHash()
  setupObserver()
  window.addEventListener('hashchange', syncHash)
})

onBeforeUnmount(() => {
  observer?.disconnect()
  window.removeEventListener('hashchange', syncHash)
})
</script>

<template>
  <nav
    class="detail-nav"
    :aria-label="ariaLabel ?? '详情分区'"
  >
    <a
      v-for="item in items"
      :key="item.id"
      class="detail-nav-item"
      :class="{ active: activeId === item.id }"
      :aria-current="activeId === item.id ? 'location' : undefined"
      :href="`#${item.id}`"
      @click="activeId = item.id"
    >
      <component
        :is="item.icon"
        :size="15"
        aria-hidden="true"
      />
      <strong>{{ item.label }}</strong>
    </a>
  </nav>
</template>

<style scoped>
.detail-nav {
  position: sticky;
  top: calc(var(--shell-toolbar-height) + 6px);
  z-index: 20;
  display: inline-flex;
  width: fit-content;
  max-width: 100%;
  min-width: 0;
  gap: 4px;
  margin-bottom: 12px;
  padding: 4px;
  overflow-x: auto;
  border: 1px solid var(--color-border);
  border-radius: var(--radius-md);
  background: color-mix(in srgb, var(--color-surface) 92%, transparent);
  box-shadow: var(--shadow-sm);
  scrollbar-width: thin;
  backdrop-filter: blur(12px);
}

.detail-nav-item {
  display: inline-flex;
  min-width: max-content;
  flex: 0 0 auto;
  align-items: center;
  justify-content: center;
  gap: 7px;
  padding: 6px 14px;
  border: 1px solid transparent;
  border-radius: var(--radius-sm);
  color: var(--color-text-secondary);
  transition: background 0.15s ease, color 0.15s ease, border-color 0.15s ease, box-shadow 0.15s ease;
}

.detail-nav-item:hover {
  background: var(--color-surface-muted);
  color: var(--color-text);
}

.detail-nav-item.active {
  border-color: var(--color-primary-border);
  background: var(--color-primary-soft);
  color: var(--color-primary);
  box-shadow: var(--shadow-sm);
}

.detail-nav-item svg {
  flex: none;
}

.detail-nav-item strong {
  font-size: var(--font-size-sm);
  font-weight: 650;
  line-height: 1.35;
  white-space: nowrap;
}

@media (max-width: 700px) {
  .detail-nav {
    top: calc(var(--shell-toolbar-height) + 4px);
  }

  .detail-nav-item {
    padding: 8px 13px;
  }
}
</style>
