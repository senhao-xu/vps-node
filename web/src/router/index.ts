import { createRouter, createWebHistory } from 'vue-router'
import { useAuthStore } from '@/stores/auth'

declare module 'vue-router' {
  interface RouteMeta {
    public?: boolean
    title?: string
    parentTitle?: string
    parentPath?: string
  }
}

export const router = createRouter({
  history: createWebHistory(),
  routes: [
    {
      path: '/status',
      name: 'status',
      component: () => import('@/pages/StatusPage.vue'),
      meta: { public: true, title: '服务状态' },
    },
    {
      path: '/usage',
      name: 'usage',
      component: () => import('@/pages/UsagePage.vue'),
      meta: { public: true, title: '流量查询' },
    },
    {
      path: '/connections',
      name: 'connections',
      component: () => import('@/pages/ConnectionsPage.vue'),
      meta: { title: '实时连接' },
    },
    {
      path: '/nodes/:id',
      name: 'node-detail',
      component: () => import('@/pages/NodeDetailPage.vue'),
      meta: { title: '节点详情', parentTitle: '节点', parentPath: '/nodes' },
    },
    {
      path: '/login',
      name: 'login',
      component: () => import('@/pages/LoginPage.vue'),
      meta: { public: true, title: '登录' },
    },
    {
      path: '/setup',
      name: 'setup',
      component: () => import('@/pages/LoginPage.vue'),
      meta: { public: true, title: '创建管理员' },
    },
    {
      path: '/',
      name: 'dashboard',
      component: () => import('@/pages/DashboardPage.vue'),
      meta: { title: '仪表盘' },
    },
    {
      path: '/users',
      name: 'users',
      component: () => import('@/pages/UsersPage.vue'),
      meta: { title: '用户' },
    },
    {
      path: '/users/:id',
      name: 'user-detail',
      component: () => import('@/pages/UserDetailPage.vue'),
      meta: { title: '用户详情', parentTitle: '用户', parentPath: '/users' },
    },
    {
      path: '/groups',
      name: 'groups',
      component: () => import('@/pages/GroupsPage.vue'),
      meta: { title: '权限组' },
    },
    {
      path: '/servers',
      name: 'servers',
      component: () => import('@/pages/ServersPage.vue'),
      meta: { title: '服务器' },
    },
    {
      path: '/nodes',
      name: 'nodes',
      component: () => import('@/pages/NodesPage.vue'),
      meta: { title: '节点' },
    },
    {
      path: '/routing',
      name: 'routing',
      component: () => import('@/pages/RoutingPage.vue'),
      meta: { title: '分流规则' },
    },
    {
      path: '/custom-nodes',
      name: 'custom-nodes',
      component: () => import('@/pages/CustomNodesPage.vue'),
      meta: { title: '自定义节点' },
    },
    {
      path: '/servers/:id',
      name: 'server-detail',
      component: () => import('@/pages/ServerDetailPage.vue'),
      meta: { title: '服务器详情', parentTitle: '服务器', parentPath: '/servers' },
    },
    {
      path: '/servers/:id/detections',
      name: 'server-detections',
      component: () => import('@/pages/ServerDetectionsPage.vue'),
      meta: { title: '线路检测', parentTitle: '服务器', parentPath: '/servers' },
    },
    {
      path: '/visits',
      name: 'visits',
      component: () => import('@/pages/VisitsPage.vue'),
      meta: { title: '访问记录' },
    },
    {
      path: '/settings',
      name: 'settings',
      component: () => import('@/pages/SettingsPage.vue'),
      meta: { title: '设置' },
    },
    {
      path: '/:pathMatch(.*)*',
      name: 'not-found',
      component: () => import('@/pages/NotFoundPage.vue'),
      meta: { title: '页面不存在' },
    },
  ],
})

router.beforeEach(async (to) => {
  if (to.meta.public) return true
  const auth = useAuthStore()
  if (auth.authenticated) return true
  const ok = await auth.hydrate()
  if (ok) return true
  return { name: 'login', query: { redirect: to.fullPath } }
})

// A tab kept open across a panel redeploy still holds the previous build's
// hashed chunk names. Navigating to a page whose chunk was already replaced
// fails the dynamic import; vue-router then drops the navigation silently,
// which users experience as "clicked the link and nothing happened". Reload
// the target route once so the fresh (no-cache) index.html points at the
// current chunks. The flag survives the reload and stops further retries if
// the chunk is genuinely missing (broken deploy) instead of looping.
const CHUNK_RELOAD_FLAG = 'panel:chunk-reload'
const CHUNK_ERROR_PATTERN =
  /failed to fetch dynamically imported module|error loading dynamically imported module|importing a module script failed|failed to load module script/i

function isChunkLoadError(error: unknown): boolean {
  return error instanceof Error && CHUNK_ERROR_PATTERN.test(error.message)
}

function readChunkReloadFlag(): boolean {
  try {
    return sessionStorage.getItem(CHUNK_RELOAD_FLAG) === '1'
  } catch {
    return false
  }
}

function writeChunkReloadFlag(value: boolean) {
  try {
    if (value) sessionStorage.setItem(CHUNK_RELOAD_FLAG, '1')
    else sessionStorage.removeItem(CHUNK_RELOAD_FLAG)
  } catch {
    // sessionStorage can be unavailable (hardened browser settings); the
    // in-memory guard below still prevents a reload loop.
  }
}

let chunkReloadAttempted = false

router.onError((error, to) => {
  if (!isChunkLoadError(error) || !to || chunkReloadAttempted) return
  if (readChunkReloadFlag()) {
    // Already reloaded once and the chunk still failed: stop retrying.
    writeChunkReloadFlag(false)
    return
  }
  chunkReloadAttempted = true
  writeChunkReloadFlag(true)
  window.location.assign(to.fullPath)
})

router.afterEach((to) => {
  writeChunkReloadFlag(false)
  document.title = to.meta.title ? `${to.meta.title} · VPS Node` : 'VPS Node'
})
