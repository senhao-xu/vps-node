# PRD: 用户详情「访问站点」增加站点流量排行

## Goal

用户详情页的「访问站点」卡片目前只展示逐条连接记录（每条已有单连接流量列，
44f5d9a 落地）。管理员无法直接回答"这个用户的流量主要花在哪些站点"。
在该卡片内增加**按站点聚合的排行区块**：站点 + 次数/流量指标切换 + 时间范围。

## Scope

**纯前端改动**（`web/src/components/user/UserVisits.vue`）。后端
`GET /api/visits/top` 已支持 `user_id` 过滤、`metric=hits|traffic`、
`days`（1–365）与 `limit`（≤200），返回 `{dest_host, hits, upload, download, total}`，
零后端修改、零 API 变更。

## Requirements

- 卡片内在记录列表上方新增「站点流量」区块：
  - 控件：时间范围 SegmentedControl（7天/30天/90天，默认 7天）+ 指标
    SegmentedControl（次数/流量，默认 次数）——选项与访问记录页「热门站点」一致。
  - 排行列表：最多 10 条，每条 = 域名 + 数值标签（流量模式 `formatBytes(total)`，
    次数模式千分位）+ ProgressBar（相对最大值，accent/compact），样式复用
    VisitsPage 的 hbar 结构（组件内局部样式，不跨页共享）。
  - 数值 hover 提示 `↑ upload · ↓ download`。
  - 加载骨架 / 空态（暂无站点聚合数据）/ 错误横幅，互斥展示。
- 行为：跟随 `userId` 变化与卡片「刷新」按钮一起重载；切换范围/指标只重载
  排行；请求带序号防竞态（与现有 records 加载同一模式）。
- 不改动现有逐条记录表格与计数徽标；不改任何共享组件/API 层。

## Acceptance Criteria

- [ ] 区块按 userId 正确过滤（请求带 user_id），切换范围/指标正确生效。
- [ ] 流量模式显示格式化字节；历史 0 字节数据不误导（流量为 0 时次数模式仍可用）。
- [ ] `npm run typecheck` + `npm run lint` + `npm run build` 通过。
- [ ] 与组线路白名单任务（并行进行中）无文件冲突；不触碰
      `UserDetailPage.vue`。
