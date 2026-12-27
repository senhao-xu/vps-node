import {
  Globe2,
  Activity,
  Layers,
  LayoutDashboard,
  Link2,
  Server,
  Settings,
  Users,
  Split,
  Waypoints,
  type LucideIcon,
} from 'lucide-vue-next'

export type NavigationItem = {
  to: string
  label: string
  keywords: string
  icon: LucideIcon
  exact?: boolean
  group?: string
}

export const navigationItems: NavigationItem[] = [
  {
    to: '/',
    label: '仪表盘',
    keywords: 'dashboard yibiaopan home',
    icon: LayoutDashboard,
    exact: true,
  },
  { to: '/servers', label: '服务器', keywords: 'servers fuwuqi', icon: Server },
  { to: '/nodes', label: '节点', keywords: 'nodes jiedian', icon: Waypoints },
  { to: '/connections', label: '实时连接', keywords: 'connections sessions online 在线用户 会话', icon: Activity },
  { to: '/users', label: '用户', keywords: 'users yonghu', icon: Users },
  {
    to: '/groups',
    label: '权限组',
    keywords: 'groups quanxianzu fenzu permission plan',
    icon: Layers,
  },
  {
    to: '/routing',
    label: '分流规则',
    keywords: 'routing rules fenliu chukou shunt egress warp',
    icon: Split,
    group: '资源',
  },
  {
    to: '/custom-nodes',
    label: '自定义节点',
    keywords: 'custom nodes zidingyi jiedian links subscription dingyue',
    icon: Link2,
    group: '资源',
  },
  {
    to: '/visits',
    label: '访问记录',
    keywords: 'visits fangwen jilu sites',
    icon: Globe2,
    group: '资源',
  },
  {
    to: '/settings',
    label: '设置',
    keywords: 'settings shezhi',
    icon: Settings,
    group: '系统',
  },
]
