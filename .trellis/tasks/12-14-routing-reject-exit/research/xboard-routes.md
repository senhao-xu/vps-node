# XBoard「路由管理 / 路由组」参考

来源：2026-12-14 对 `cedar2025/Xboard`、`cedar2025/xboard-admin-dist`、`cedar2025/Xboard-Node` 的只读调研，以及本机 `/mnt/f/Server/Xboard/.docker/.data/database.sqlite`（2026-03-25 快照）的只读查询。

## 面板侧

- 后台菜单「路由管理」（`routeManagement`），描述"管理所有路由组，包括添加、删除、编辑等操作"；节点编辑表单里的字段叫「路由组」（多选）。
- 数据表 `v2_server_route`：`id, remarks, match (JSON 数组), action, action_value, created_at, updated_at`。
- 管理接口 `server/route/fetch | save | drop`（`app/Http/Controllers/V2/Admin/Server/RouteController.php`）。`action` 枚举：`block | direct | dns | proxy`。
- 表单文案：备注、匹配规则（每行一条，占位符 `example.com` / `*.example.com`）、动作（禁止访问 / 直连 / 指定DNS服务器进行解析 / 转发）。
- 节点绑定：`v2_server.route_ids`；下发时 `ServerService::getRoutes()` 把路由放进节点配置（`app/Services/ServerService.php:114-119,372-374`）。
- 路由更新 / 删除时 `ServerRouteObserver` 通知受影响节点同步。

## 节点侧（Xboard-Node）

`internal/kernel/singbox/config.go` `compilePanelRouteRule`（`:198-247`）：

- 去掉 `*.` 前缀；含 `/` 的值按 `ip_cidr`，其余按 `domain_suffix`。
- 动作：`direct` → `direct`；`dns` → `dns-out` 或 `action_value`；`proxy` → `action_value`；**其他（含 `block`）→ `block` 出站**。
- 规则顺序：自定义路由规则 > 自定义 Routes > 内置私网封禁 > 面板路由；`final: direct`。
- Xray 对应实现 `internal/kernel/xray/config.go:692-721`，额外支持 `geoip:` / `geosite:` 前缀。

## 已知限制（与本项目相同）

- 节点端生成的内核配置没有开启 sniff（sing-box / Xray 配置生成代码中均无）。按域名拦截依赖客户端把域名交给节点；社区反馈"配了没效果"多源于此。

## 本机快照状态

`/mnt/f/Server/Xboard` 是 Windows F 盘上的部署目录（compose 指向 `ghcr.io/cedar2025/xboard:new`），容器未在当前 Linux 环境运行。快照中 `v2_server_route` 为空，6 个节点的 `route_ids` 均为 `[]`。

## 对本任务的借鉴

- 借鉴「路由组绑定节点、按域名后缀或 IP 段匹配、动作=禁止访问」的产品形态。
- 不借鉴其数据模型：本项目已有「分流规则」，新增一种规则出口即可，绑定与生效沿用现有语义。
- 不借鉴 `dns` / `proxy` 动作：本项目的出口模型已经覆盖分流需求。
