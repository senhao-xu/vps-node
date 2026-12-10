# 实施计划 - 访问记录流量分析原型

## Ordered checklist

1. **确认基线和页面契约**
   - 对照 `prd.md`、`design.md` 与当前 `VisitsPage.vue`、`TopHostsRank.vue`。
   - 保持当前工作树其他改动不被覆盖；仅编辑本任务范围内文件。
2. **重排访问分析页面**
   - 将页面标题和工具栏调整为流量分析优先的信息层级。
   - 将时间范围/指标切换与筛选上下文放在分析工作区上方。
   - 使用现有 `TopHostsRank` 的 grid 布局作为主分析区，保留真实 Top-N 摘要和相对排行条。
3. **实现明细钻取状态**
   - 保留域名点击、手动域名搜索、清除筛选和分页请求。
   - 点击热门站点后展示明细工作区、显示筛选 chip，并滚动到明细位置。
   - 保持现有访问记录字段、用户/服务器链接和流量 tooltip。
4. **响应式与状态检查**
   - 检查分析区在桌面和窄屏下的堆叠方式。
   - 确保加载、错误、空数据、无排行但可查明细等状态都有明确表现。
   - 如无必要，不修改 `TopHostsRank.vue`；若必须扩展，保持 props 向后兼容，并同时检查 `UserVisits.vue`。
5. **静态质量验证**
   - 运行 `cd web && npm run typecheck`。
   - 运行 `cd web && npm run lint`。
   - 运行 `cd web && npm run build`。
   - 检查 `git diff`，确认没有 API、后端或无关文件变更。
6. **原型核对**
   - 使用项目运行方式打开访问记录页面，核对桌面/窄屏布局、排行点击钻取、指标切换、时间范围和重置行为。
   - 若运行环境不可用，至少记录静态验证结果和未完成的手工核对。

## Validation commands

```bash
cd web && npm run typecheck
cd web && npm run lint
cd web && npm run build
```

## Risk and rollback points

- **风险：**将明细默认弱化后，用户可能找不到无排行时的记录入口。保留清晰的“访问明细”标题/按钮或始终可见的次级区，保证现有能力可达。
- **风险：**`TopHostsRank` 同时被全局访问页和用户详情使用。优先只改变 `VisitsPage` 的布局调用，不改变共享组件语义。
- **风险：**筛选请求与排行请求时间参数不同。不要把 `from/to` 和 `days` 互相转换。
- **回滚：**先回退 `VisitsPage.vue`，再按需回退共享组件扩展；不需要数据库或接口回滚。

## Validation result

- [x] 用户已确认流量分析方向。
- [x] 用户已确认分析优先、明细次级的单页结构。
- [x] `prd.md`、`design.md`、`implement.md` 已完成并经过用户确认。
- [x] 任务状态已切换为 `in_progress` 后才编辑产品代码。
- [x] `cd web && npm run typecheck` 通过。
- [x] `cd web && npm run lint` 通过。
- [x] `cd web && npm run build` 通过。
- [x] `git diff --check` 通过，未修改 API、后端或共享排行组件。
- [ ] 浏览器端到端核对未完成：开发服务器和页面已启动，但访问 `/visits` 被鉴权重定向到登录页，当前环境没有管理员凭据和后端数据服务，因此无法进入真实访问分析页面。

`npm test` 在 Windows 环境下有 2 个与本次页面改动无关的失败：测试固定调用 `/bin/sh`，当前系统返回 `spawnSync /bin/sh ENOENT`；其余 19 个测试通过。
