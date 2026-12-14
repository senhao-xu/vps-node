<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { RouterLink, RouterView, useRoute, useRouter } from 'vue-router'
import {
  ChevronRight,
  LogOut,
  Menu,
  Monitor,
  Moon,
  Plus,
  Search,
  Sun,
  X,
  type LucideIcon,
} from 'lucide-vue-next'
import MenuSearch from '@/components/MenuSearch.vue'
import UserCreateDialog from '@/components/UserCreateDialog.vue'
import {
  isTopDialog,
  pushDialog,
  removeDialog,
  useFocusTrap,
  useScrollLock,
} from '@/components/ui/composables'
import { navigationItems, type NavigationItem } from '@/router/navigation'
import { useAuthStore } from '@/stores/auth'
import { useOverviewStore } from '@/stores/overview'
import { useThemeStore, type ThemeMode } from '@/stores/theme'
import { useToastStore } from '@/stores/toast'
import { nameInitials } from '@/utils/avatar'

const route = useRoute()
const router = useRouter()
const auth = useAuthStore()
const theme = useThemeStore()
const overview = useOverviewStore()
const toast = useToastStore()

const searchOpen = ref(false)
const createUserOpen = ref(false)
const drawerOpen = ref(false)
const sidebarRef = ref<HTMLElement | null>(null)
const mobileMedia = window.matchMedia('(max-width: 899px)')
const isMobileShell = ref(mobileMedia.matches)
const drawerActive = computed(() => isMobileShell.value && drawerOpen.value)
const drawerId = Symbol('mobile-navigation')
const appVersion = __APP_VERSION__

const toolbarTitle = computed(() => route.meta.title ?? '控制台')
const toolbarParent = computed(() => route.meta.parentTitle ?? '')
const toolbarParentPath = computed(() => route.meta.parentPath ?? '')

const themeOptions: Array<{ mode: ThemeMode; label: string; icon: LucideIcon }> = [
  { mode: 'light', label: '浅色', icon: Sun },
  { mode: 'dark', label: '深色', icon: Moon },
  { mode: 'system', label: '跟随系统', icon: Monitor },
]

const navSections = computed(() => {
  const sections: Array<{ group: string; items: NavigationItem[] }> = []
  let current: { group: string; items: NavigationItem[] } | null = null
  for (const item of navigationItems) {
    const group = item.group ?? ''
    if (!current || current.group !== group) {
      current = { group, items: [] }
      sections.push(current)
    }
    current.items.push(item)
  }
  return sections
})

const offlineServers = computed(() => {
  const stats = overview.stats
  if (!stats) return 0
  return Math.max(0, stats.servers_total - stats.servers_online)
})

const syncPulseTone = computed(() => {
  if (overview.unavailable) return 'danger'
  if (overview.stale || offlineServers.value > 0) return 'warning'
  if (overview.stats) return 'success'
  return 'muted'
})

const syncSummary = computed(() => {
  if (overview.loading && !overview.stats) return '连接 Panel 中…'
  if (overview.unavailable) return 'Panel 不可用'
  const stats = overview.stats
  if (!stats) return '等待刷新'
  const serverText = `${stats.servers_online}/${stats.servers_total} 服务器在线`
  const updated = overview.lastUpdatedAt
    ? overview.lastUpdatedAt.toLocaleTimeString('zh-CN', {
        hour: '2-digit',
        minute: '2-digit',
        second: '2-digit',
      })
    : ''
  if (overview.stale) return `数据陈旧 · ${serverText}`
  return updated ? `${serverText} · ${updated}` : serverText
})

function navBadge(item: NavigationItem): { text: string; alert: boolean } | null {
  const stats = overview.stats
  if (!stats) return null
  if (item.to === '/servers') {
    if (offlineServers.value > 0) {
      return { text: `${offlineServers.value} 离线`, alert: true }
    }
    return { text: String(stats.servers_total), alert: false }
  }
  if (item.to === '/users') {
    return { text: String(stats.users_total), alert: false }
  }
  if (item.to === '/nodes') {
    return { text: String(stats.nodes_total), alert: false }
  }
  if (item.to === '/groups') {
    return { text: String(stats.groups_total), alert: false }
  }
  return null
}

useScrollLock(drawerActive)
useFocusTrap(sidebarRef, drawerActive)

function isActive(item: NavigationItem): boolean {
  if (item.exact) return route.path === item.to
  return route.path === item.to || route.path.startsWith(item.to + '/')
}

function openDrawer() {
  if (isMobileShell.value) drawerOpen.value = true
}

function closeDrawer() {
  drawerOpen.value = false
}

function onShellMediaChange() {
  isMobileShell.value = mobileMedia.matches
  if (!isMobileShell.value) closeDrawer()
}

function onGlobalKeydown(event: KeyboardEvent) {
  if (event.key === 'Escape' && drawerActive.value && isTopDialog(drawerId)) {
    event.preventDefault()
    closeDrawer()
    return
  }
  if ((event.metaKey || event.ctrlKey) && event.key.toLowerCase() === 'k') {
    event.preventDefault()
    closeDrawer()
    searchOpen.value = !searchOpen.value
  }
}

async function handleLogout() {
  closeDrawer()
  await auth.logout()
  void router.push({ name: 'login' })
}

function onQuickUserCreated() {
  toast.show('用户已创建', 'success')
  void overview.refresh().catch(() => undefined)
}

watch(drawerActive, (active) => {
  if (active) pushDialog(drawerId)
  else removeDialog(drawerId)
})

watch(
  () => route.fullPath,
  () => closeDrawer(),
)

onMounted(() => {
  window.addEventListener('keydown', onGlobalKeydown)
  mobileMedia.addEventListener('change', onShellMediaChange)
  overview.startPolling()
})

onBeforeUnmount(() => {
  window.removeEventListener('keydown', onGlobalKeydown)
  mobileMedia.removeEventListener('change', onShellMediaChange)
  removeDialog(drawerId)
  overview.stopPolling()
})
</script>

<template>
  <div class="layout">
    <aside
      id="mobile-primary-navigation"
      ref="sidebarRef"
      aria-label="主导航"
      class="app-sidebar"
      :class="{ open: drawerActive }"
      :aria-hidden="isMobileShell && !drawerOpen ? 'true' : undefined"
      :aria-modal="drawerActive ? 'true' : undefined"
      :inert="isMobileShell && !drawerOpen"
      :role="drawerActive ? 'dialog' : undefined"
      tabindex="-1"
    >
      <div class="sidebar-head">
        <RouterLink
          class="brand"
          to="/"
          aria-label="VPS Node 仪表盘"
          @click="closeDrawer"
        >
          <span
            class="brand-logo"
            aria-hidden="true"
          />
          <span class="brand-copy">
            <strong>VPS Node</strong>
            <small class="mono">panel · {{ appVersion }}</small>
          </span>
        </RouterLink>
        <button
          type="button"
          class="sidebar-close"
          aria-label="关闭导航"
          @click="closeDrawer"
        >
          <X :size="16" />
        </button>
      </div>

      <button
        type="button"
        class="sidebar-cmdk"
        aria-haspopup="dialog"
        :aria-expanded="searchOpen"
        @click="closeDrawer(); searchOpen = true"
      >
        <Search :size="14" />
        <span>搜索或跳转…</span>
        <span class="kbd">⌘K</span>
      </button>

      <nav
        class="primary-nav"
        aria-label="主导航"
      >
        <template
          v-for="section in navSections"
          :key="section.group || 'main'"
        >
          <div
            v-if="section.group"
            class="nav-group-label"
          >
            {{ section.group }}
          </div>
          <RouterLink
            v-for="item in section.items"
            :key="item.to"
            :to="item.to"
            class="nav-item"
            :class="{ active: isActive(item) }"
            @click="closeDrawer"
          >
            <component
              :is="item.icon"
              :size="16"
              aria-hidden="true"
            />
            <span>{{ item.label }}</span>
            <span
              v-if="navBadge(item)"
              class="nav-count mono"
              :class="{ alert: navBadge(item)?.alert }"
            >{{ navBadge(item)?.text }}</span>
          </RouterLink>
        </template>
      </nav>

      <div class="sidebar-foot">
        <span
          class="admin-avatar"
          :title="auth.username || '管理员'"
        >{{ nameInitials(auth.username || 'AD') }}</span>
        <div class="admin-who">
          <strong>{{ auth.username || 'admin' }}</strong>
          <span>管理员</span>
        </div>
        <button
          type="button"
          class="foot-icon-btn"
          title="退出登录"
          aria-label="退出登录"
          @click="handleLogout"
        >
          <LogOut :size="15" />
        </button>
      </div>
    </aside>

    <button
      v-if="drawerActive"
      type="button"
      class="drawer-overlay"
      aria-label="关闭导航"
      @click="closeDrawer"
    />

    <div class="main-column">
      <header class="content-toolbar">
        <div class="mobile-shell-start">
          <button
            type="button"
            class="toolbar-icon-btn"
            aria-label="打开导航"
            aria-controls="mobile-primary-navigation"
            :aria-expanded="drawerActive"
            @click="openDrawer"
          >
            <Menu :size="17" />
          </button>
          <RouterLink
            class="mobile-brand"
            to="/"
            aria-label="VPS Node 仪表盘"
          >
            <span
              class="brand-logo small"
              aria-hidden="true"
            />
            <strong>VPS Node</strong>
          </RouterLink>
        </div>

        <nav
          class="breadcrumbs"
          aria-label="当前位置"
        >
          <template v-if="toolbarParent">
            <RouterLink
              v-if="toolbarParentPath"
              :to="toolbarParentPath"
              class="crumb-link"
            >
              {{ toolbarParent }}
            </RouterLink>
            <span
              v-else
              class="crumb-parent"
            >{{ toolbarParent }}</span>
            <ChevronRight
              :size="14"
              class="crumb-sep"
              aria-hidden="true"
            />
          </template>
          <strong class="crumb-current">{{ toolbarTitle }}</strong>
        </nav>

        <div class="toolbar-spacer" />

        <div
          class="sync-status mono"
          aria-live="polite"
        >
          <i
            class="sync-dot"
            :class="syncPulseTone"
            aria-hidden="true"
          />
          <span>{{ syncSummary }}</span>
        </div>

        <div
          class="theme-switch"
          role="group"
          aria-label="主题切换"
        >
          <button
            v-for="option in themeOptions"
            :key="option.mode"
            type="button"
            class="theme-option"
            :class="{ active: theme.mode === option.mode }"
            :title="option.label"
            :aria-label="option.label"
            :aria-pressed="theme.mode === option.mode"
            @click="theme.setMode(option.mode)"
          >
            <component
              :is="option.icon"
              :size="13"
            />
          </button>
        </div>

        <button
          type="button"
          class="btn secondary small quick-create-btn"
          @click="createUserOpen = true"
        >
          <Plus :size="14" />
          <span>新建用户</span>
        </button>
      </header>

      <main class="content">
        <RouterView />
      </main>
    </div>

    <MenuSearch
      :open="searchOpen"
      @close="searchOpen = false"
      @create-user="createUserOpen = true"
    />

    <UserCreateDialog
      :open="createUserOpen"
      @close="createUserOpen = false"
      @created="onQuickUserCreated"
    />
  </div>
</template>

<style scoped>
.layout {
  display: grid;
  grid-template-columns: var(--shell-sidebar-width) minmax(0, 1fr);
  min-height: 100vh;
  min-width: 0;
  background: var(--color-bg);
}

.app-sidebar {
  position: sticky;
  top: 0;
  z-index: 40;
  display: flex;
  width: var(--shell-sidebar-width);
  height: 100vh;
  height: 100dvh;
  min-width: 0;
  flex-direction: column;
  padding: 14px 12px;
  border-right: 1px solid var(--color-shell-border);
  background: var(--color-shell);
}

.sidebar-head {
  display: flex;
  align-items: center;
  justify-content: space-between;
  padding: 4px 6px 14px;
}

.brand,
.mobile-brand {
  display: inline-flex;
  align-items: center;
  gap: 10px;
  min-width: 0;
  color: var(--color-shell-text);
  white-space: nowrap;
}

.brand:hover,
.mobile-brand:hover {
  color: var(--color-shell-text);
}

.brand-logo {
  position: relative;
  display: grid;
  width: 28px;
  height: 28px;
  flex: none;
  place-items: center;
  border-radius: 8px;
  background: var(--color-shell-badge-bg);
}

.brand-logo.small {
  width: 24px;
  height: 24px;
  border-radius: 7px;
}

.brand-logo::after {
  content: '';
  width: 8px;
  height: 8px;
  border-radius: var(--radius-full);
  background: var(--color-accent);
  box-shadow: 0 0 0 3px color-mix(in srgb, var(--color-accent) 28%, transparent);
}

.brand-logo.small::after {
  width: 6px;
  height: 6px;
}

.brand-copy {
  display: flex;
  flex-direction: column;
  min-width: 0;
  line-height: 1.2;
}

.brand-copy strong {
  font-size: 14px;
  font-weight: 700;
  letter-spacing: -0.01em;
}

.brand-copy small {
  font-size: 11px;
  color: var(--color-text-secondary);
}

.sidebar-close {
  display: none;
  width: 30px;
  height: 30px;
  align-items: center;
  justify-content: center;
  border: 1px solid var(--color-border);
  border-radius: var(--radius-sm);
  background: var(--color-surface);
  color: var(--color-text-secondary);
  cursor: pointer;
}

.sidebar-cmdk {
  display: flex;
  align-items: center;
  gap: 8px;
  width: 100%;
  padding: 7px 10px;
  margin-bottom: 10px;
  border: 1px solid var(--color-border);
  border-radius: var(--radius-md);
  background: var(--color-surface);
  color: var(--color-text-secondary);
  font-size: 13px;
  cursor: pointer;
  transition: border-color 0.14s ease, color 0.14s ease;
}

.sidebar-cmdk:hover {
  border-color: var(--color-border-strong);
  color: var(--color-text);
}

.sidebar-cmdk .kbd {
  margin-left: auto;
}

.primary-nav {
  display: flex;
  min-width: 0;
  flex-direction: column;
  gap: 2px;
  overflow-y: auto;
  flex: 1;
}

.nav-group-label {
  padding: 14px 10px 5px;
  color: var(--color-text-faint);
  font-size: 11px;
  font-weight: 600;
  letter-spacing: 0.08em;
  text-transform: uppercase;
}

.nav-item {
  position: relative;
  display: flex;
  min-width: 0;
  align-items: center;
  gap: 10px;
  padding: 7px 10px;
  border-radius: var(--radius-sm);
  color: var(--color-shell-muted);
  font-size: 13.5px;
  font-weight: 500;
  transition: background-color 0.12s ease, color 0.12s ease;
}

.nav-item:hover {
  background: var(--color-shell-hover);
  color: var(--color-shell-text);
}

.nav-item.active {
  background: var(--color-shell-active);
  color: var(--color-shell-text);
  font-weight: 600;
  box-shadow: var(--shadow-sm), inset 0 0 0 1px var(--color-border);
}

.nav-item.active::before {
  content: '';
  position: absolute;
  left: -12px;
  top: 7px;
  bottom: 7px;
  width: 3px;
  border-radius: 0 3px 3px 0;
  background: var(--color-accent);
}

.nav-count {
  margin-left: auto;
  font-size: 11px;
  color: var(--color-text-secondary);
}

.nav-count.alert {
  color: var(--color-danger);
  font-weight: 600;
}

.sidebar-foot {
  display: flex;
  align-items: center;
  gap: 10px;
  margin-top: auto;
  padding-top: 12px;
  border-top: 1px solid var(--color-shell-border);
}

.admin-avatar {
  display: grid;
  width: 28px;
  height: 28px;
  flex: none;
  place-items: center;
  border-radius: var(--radius-full);
  background: var(--color-primary);
  color: var(--color-on-primary);
  font-size: 11px;
  font-weight: 700;
}

.admin-who {
  flex: 1;
  min-width: 0;
  line-height: 1.25;
}

.admin-who strong {
  display: block;
  overflow: hidden;
  font-size: 12.5px;
  font-weight: 600;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.admin-who span {
  font-size: 11px;
  color: var(--color-text-secondary);
}

.foot-icon-btn,
.toolbar-icon-btn {
  display: inline-grid;
  width: 30px;
  height: 30px;
  flex: none;
  place-items: center;
  border: 1px solid transparent;
  border-radius: var(--radius-sm);
  background: transparent;
  color: var(--color-text-secondary);
  cursor: pointer;
  transition: background-color 0.14s ease, color 0.14s ease;
}

.foot-icon-btn:hover,
.toolbar-icon-btn:hover {
  background: var(--color-sunken);
  color: var(--color-text);
}

.main-column {
  min-width: 0;
  display: flex;
  flex-direction: column;
}

.content-toolbar {
  position: sticky;
  top: 0;
  z-index: 35;
  display: flex;
  align-items: center;
  gap: 12px;
  height: var(--shell-toolbar-height);
  padding: 0 28px;
  border-bottom: 1px solid var(--color-border);
  background: var(--color-toolbar-backdrop);
  backdrop-filter: blur(10px);
}

.mobile-shell-start {
  display: none;
  align-items: center;
  gap: 8px;
}

.breadcrumbs {
  display: inline-flex;
  align-items: center;
  gap: 6px;
  min-width: 0;
  font-size: 13px;
  color: var(--color-text-secondary);
}

.crumb-link {
  color: var(--color-text-secondary);
}

.crumb-link:hover {
  color: var(--color-text);
}

.crumb-sep {
  flex: none;
  color: var(--color-text-faint);
}

.crumb-current {
  overflow: hidden;
  color: var(--color-text);
  font-weight: 600;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.sync-status {
  display: inline-flex;
  align-items: center;
  gap: 8px;
  font-size: 12px;
  color: var(--color-text-secondary);
  white-space: nowrap;
}

.sync-dot {
  width: 7px;
  height: 7px;
  border-radius: var(--radius-full);
  background: var(--color-offline);
}

.sync-dot.success {
  background: var(--color-success);
  box-shadow: 0 0 0 0 var(--color-success);
  animation: signal-pulse 2.2s infinite;
}

.sync-dot.warning {
  background: var(--color-warning);
}

.sync-dot.danger {
  background: var(--color-danger);
}

@keyframes signal-pulse {
  0% {
    box-shadow: 0 0 0 0 color-mix(in srgb, var(--color-success) 55%, transparent);
  }
  70% {
    box-shadow: 0 0 0 6px transparent;
  }
  100% {
    box-shadow: 0 0 0 0 transparent;
  }
}

.content {
  min-width: 0;
  flex: 1;
}

.drawer-overlay {
  display: none;
}

@media (max-width: 1080px) {
  .sync-status {
    display: none;
  }
}

@media (max-width: 899px) {
  .layout {
    display: block;
  }

  .app-sidebar {
    position: fixed;
    left: 0;
    z-index: 90;
    width: min(var(--shell-sidebar-width), calc(100vw - 48px));
    box-shadow: var(--shadow-dialog);
    transform: translateX(-105%);
    transition: transform 0.2s ease;
  }

  .app-sidebar.open {
    transform: translateX(0);
  }

  .sidebar-close {
    display: inline-flex;
  }

  .drawer-overlay {
    position: fixed;
    inset: 0;
    z-index: 80;
    display: block;
    width: 100%;
    height: 100%;
    padding: 0;
    border: 0;
    background: var(--color-overlay);
    cursor: pointer;
  }

  .content-toolbar {
    padding: 0 16px;
  }

  .breadcrumbs {
    display: none;
  }

  .mobile-shell-start {
    display: flex;
  }
}

@media (max-width: 560px) {
  .quick-create-btn span {
    display: none;
  }

  .quick-create-btn {
    width: 30px;
    padding: 0;
  }
}
</style>
