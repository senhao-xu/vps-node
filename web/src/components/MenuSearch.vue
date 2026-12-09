<script setup lang="ts">
import { computed, nextTick, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { useRouter } from 'vue-router'
import {
  Moon,
  Plus,
  Search,
  Server as ServerIcon,
  Sun,
  Users,
  Waypoints,
  type LucideIcon,
} from 'lucide-vue-next'
import { listNodes } from '@/api/nodes'
import { fetchAllPages } from '@/api/pagination'
import { listServers } from '@/api/servers'
import { listUsers } from '@/api/users'
import type { NodeBrief, Server, User } from '@/api/types'
import { navigationItems } from '@/router/navigation'
import { useThemeStore } from '@/stores/theme'
import { displayUserStatus, protocolLabel, serverStatusInfo } from '@/utils/labels'
import {
  isTopDialog,
  pushDialog,
  removeDialog,
  useFocusTrap,
  useScrollLock,
} from '@/components/ui/composables'

const props = defineProps<{
  open: boolean
}>()

const emit = defineEmits<{
  (e: 'close'): void
  (e: 'create-user'): void
}>()

interface PaletteOption {
  id: string
  group: string
  label: string
  meta?: string
  keywords: string
  icon: LucideIcon
  run: () => void
}

const router = useRouter()
const theme = useThemeStore()
const query = ref('')
const activeIndex = ref(0)
const paletteRef = ref<HTMLElement | null>(null)
const inputRef = ref<HTMLInputElement | null>(null)
const isOpen = computed(() => props.open)
const dialogId = Symbol('menu-search')

const servers = ref<Server[]>([])
const users = ref<User[]>([])
const nodes = ref<NodeBrief[]>([])
const loadingData = ref(false)
// Entries are re-fetched on open after a short TTL; a failed refresh leaves
// the timestamp untouched so the next open retries instead of being locked
// out forever by a stale `loadedOnce` flag.
const ENTITIES_TTL_MS = 60_000
let entitiesLoadedAt = 0

useScrollLock(isOpen)
useFocusTrap(paletteRef, isOpen)

async function loadEntities() {
  if (loadingData.value) return
  loadingData.value = true
  try {
    // Page through each list: palette search must find users/servers/nodes
    // beyond the backend's 100-item page cap.
    const [srvRes, usrRes, ndRes] = await Promise.allSettled([
      fetchAllPages((page) => listServers({ page, pageSize: 100 })),
      fetchAllPages((page) => listUsers({ page, pageSize: 100 })),
      fetchAllPages((page) => listNodes({ page, pageSize: 100 })),
    ])
    if (srvRes.status === 'fulfilled') servers.value = srvRes.value.items
    if (usrRes.status === 'fulfilled') users.value = usrRes.value.items
    if (ndRes.status === 'fulfilled') nodes.value = ndRes.value.items
    if (srvRes.status === 'fulfilled' || usrRes.status === 'fulfilled' || ndRes.status === 'fulfilled') {
      entitiesLoadedAt = Date.now()
    }
  } finally {
    loadingData.value = false
  }
}

const allOptions = computed<PaletteOption[]>(() => {
  const list: PaletteOption[] = []

  for (const item of navigationItems) {
    list.push({
      id: `page:${item.to}`,
      group: '页面',
      label: item.label,
      keywords: `${item.label} ${item.keywords}`,
      icon: item.icon,
      run: () => {
        emit('close')
        void router.push(item.to)
      },
    })
  }

  list.push(
    {
      id: 'act:create-user',
      group: '操作',
      label: '新建用户',
      meta: '快捷创建',
      keywords: 'create user xinjian yonghu 新建用户 创建用户',
      icon: Plus,
      run: () => {
        emit('close')
        emit('create-user')
      },
    },
    {
      id: 'act:theme',
      group: '操作',
      label: theme.resolved === 'dark' ? '切换浅色主题' : '切换深色主题',
      meta: theme.resolved === 'dark' ? '深色 → 浅色' : '浅色 → 深色',
      keywords: 'theme dark light zhuti 主题 深色 浅色',
      icon: theme.resolved === 'dark' ? Sun : Moon,
      run: () => {
        theme.setMode(theme.resolved === 'dark' ? 'light' : 'dark')
        emit('close')
      },
    },
  )

  for (const s of servers.value) {
    const ip = s.ip || s.observed_ip || ''
    list.push({
      id: `srv:${s.id}`,
      group: '服务器',
      label: s.name,
      meta: ip ? `${ip} · ${serverStatusInfo(s.status).label}` : serverStatusInfo(s.status).label,
      keywords: `${s.name} ${ip} ${s.region} server`,
      icon: ServerIcon,
      run: () => {
        emit('close')
        void router.push(`/servers/${s.id}`)
      },
    })
  }

  for (const u of users.value) {
    list.push({
      id: `usr:${u.id}`,
      group: '用户',
      label: u.username,
      meta: displayUserStatus(u).label,
      keywords: `${u.username} ${u.uuid} #${u.id} user`,
      icon: Users,
      run: () => {
        emit('close')
        void router.push(`/users/${u.id}`)
      },
    })
  }

  for (const n of nodes.value) {
    list.push({
      id: `node:${n.id}`,
      group: '节点',
      label: n.name,
      meta: `${protocolLabel(n.protocol)} · :${n.port}`,
      keywords: `${n.name} ${n.protocol} ${n.port} ${n.server.name} node`,
      icon: Waypoints,
      run: () => {
        emit('close')
        void router.push(`/nodes?q=${encodeURIComponent(n.name)}`)
      },
    })
  }

  return list
})

const filtered = computed(() => {
  const q = query.value.trim().toLowerCase()
  if (!q) {
    // Show pages + actions + first few servers/users
    const pagesAndActions = allOptions.value.filter((o) => o.group === '页面' || o.group === '操作')
    const topServers = allOptions.value.filter((o) => o.group === '服务器').slice(0, 3)
    const topUsers = allOptions.value.filter((o) => o.group === '用户').slice(0, 3)
    return [...pagesAndActions, ...topServers, ...topUsers]
  }
  const parts = q.split(/\s+/)
  return allOptions.value
    .filter((item) => {
      const hay = `${item.label} ${item.meta ?? ''} ${item.keywords}`.toLowerCase()
      return parts.every((part) => hay.includes(part))
    })
    .slice(0, 30)
})

const grouped = computed(() => {
  const groups: Array<{ name: string; items: Array<{ option: PaletteOption; index: number }> }> = []
  let current: { name: string; items: Array<{ option: PaletteOption; index: number }> } | null = null
  filtered.value.forEach((option, index) => {
    if (!current || current.name !== option.group) {
      current = { name: option.group, items: [] }
      groups.push(current)
    }
    current.items.push({ option, index })
  })
  return groups
})

watch(
  () => props.open,
  (open) => {
    if (open) {
      pushDialog(dialogId)
      query.value = ''
      activeIndex.value = 0
      if (Date.now() - entitiesLoadedAt > ENTITIES_TTL_MS) {
        void loadEntities()
      }
      void nextTick(() => inputRef.value?.focus())
    } else {
      removeDialog(dialogId)
    }
  },
)

watch(filtered, () => {
  activeIndex.value = 0
})

function onKeydown(event: KeyboardEvent) {
  if (event.key === 'ArrowDown') {
    event.preventDefault()
    if (filtered.value.length > 0) {
      activeIndex.value = (activeIndex.value + 1) % filtered.value.length
    }
  } else if (event.key === 'ArrowUp') {
    event.preventDefault()
    if (filtered.value.length > 0) {
      activeIndex.value = (activeIndex.value - 1 + filtered.value.length) % filtered.value.length
    }
  } else if (event.key === 'Enter') {
    event.preventDefault()
    const item = filtered.value[activeIndex.value]
    if (item) item.run()
  } else if (event.key === 'Escape') {
    if (!isTopDialog(dialogId)) return
    event.preventDefault()
    event.stopPropagation()
    emit('close')
  }
}

// Bound on window so Escape (and the arrow keys) keep working even when focus
// drifted outside the palette overlay.
function onWindowKeydown(event: KeyboardEvent) {
  if (!props.open) return
  onKeydown(event)
}

onMounted(() => {
  window.addEventListener('keydown', onWindowKeydown)
})

onBeforeUnmount(() => {
  window.removeEventListener('keydown', onWindowKeydown)
  removeDialog(dialogId)
})
</script>

<template>
  <Teleport to="body">
    <div
      v-if="props.open"
      class="palette-overlay"
      @mousedown.self="emit('close')"
    >
      <div
        ref="paletteRef"
        class="palette"
        role="dialog"
        aria-modal="true"
        aria-label="全局搜索与命令"
        tabindex="-1"
      >
        <div class="palette-input-row">
          <Search
            :size="17"
            class="palette-search-icon"
            aria-hidden="true"
          />
          <input
            ref="inputRef"
            v-model="query"
            type="text"
            class="palette-input"
            placeholder="搜索页面、服务器、用户、节点或操作…"
            aria-label="全局搜索"
          >
          <span class="kbd">ESC</span>
        </div>
        <div
          class="palette-list"
          role="listbox"
          aria-label="搜索结果"
        >
          <template
            v-for="group in grouped"
            :key="group.name"
          >
            <div class="palette-group">
              {{ group.name }}
            </div>
            <button
              v-for="{ option, index } in group.items"
              :key="option.id"
              type="button"
              class="palette-item"
              :class="{ active: index === activeIndex }"
              role="option"
              :aria-selected="index === activeIndex"
              @mouseenter="activeIndex = index"
              @click="option.run()"
            >
              <component
                :is="option.icon"
                :size="15"
                class="palette-icon"
                aria-hidden="true"
              />
              <span class="palette-label">{{ option.label }}</span>
              <span
                v-if="option.meta"
                class="palette-meta mono"
              >{{ option.meta }}</span>
            </button>
          </template>
          <p
            v-if="filtered.length === 0"
            class="palette-empty"
          >
            没有匹配的结果
          </p>
        </div>
      </div>
    </div>
  </Teleport>
</template>

<style scoped>
.palette-overlay {
  position: fixed;
  inset: 0;
  z-index: 300;
  display: flex;
  align-items: flex-start;
  justify-content: center;
  padding: 8vh var(--spacing-md) var(--spacing-lg);
  background: var(--color-overlay);
  backdrop-filter: blur(2px);
}

.palette {
  width: min(600px, 100%);
  overflow: hidden;
  border: 1px solid var(--color-border);
  border-radius: var(--radius-dialog);
  background: var(--color-surface);
  box-shadow: var(--shadow-dialog);
  outline: none;
  animation: palette-in 0.15s ease;
}

@keyframes palette-in {
  from {
    opacity: 0;
    transform: translateY(-6px) scale(0.985);
  }
  to {
    opacity: 1;
    transform: translateY(0) scale(1);
  }
}

.palette-input-row {
  display: flex;
  align-items: center;
  gap: 10px;
  padding: 12px 16px;
  border-bottom: 1px solid var(--color-border);
}

.palette-search-icon {
  flex: none;
  color: var(--color-text-secondary);
}

.palette-input {
  flex: 1;
  min-height: 28px;
  padding: 0;
  border: none;
  background: transparent;
  color: var(--color-text);
  font-size: 15px;
}

.palette-input:focus {
  border: none;
  box-shadow: none;
}

.palette-list {
  max-height: 390px;
  overflow-y: auto;
  padding: 6px;
}

.palette-group {
  padding: 8px 10px 4px;
  color: var(--color-text-faint);
  font-size: 11px;
  font-weight: 600;
  letter-spacing: 0.06em;
  text-transform: uppercase;
}

.palette-item {
  display: flex;
  align-items: center;
  gap: 10px;
  width: 100%;
  padding: 8px 10px;
  border: none;
  border-radius: var(--radius-md);
  background: none;
  color: var(--color-text);
  font-size: 13.5px;
  font-weight: 500;
  cursor: pointer;
  text-align: left;
  transition: background-color 0.1s ease;
}

.palette-item.active {
  background: var(--color-sunken);
  color: var(--color-text);
}

.palette-icon {
  flex: none;
  color: var(--color-text-secondary);
}

.palette-item.active .palette-icon {
  color: var(--color-accent);
}

.palette-label {
  min-width: 0;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.palette-meta {
  margin-left: auto;
  flex: none;
  color: var(--color-text-secondary);
  font-size: 11.5px;
}

.palette-empty {
  margin: 0;
  padding: 32px;
  color: var(--color-text-secondary);
  font-size: var(--font-size-sm);
  text-align: center;
}
</style>
