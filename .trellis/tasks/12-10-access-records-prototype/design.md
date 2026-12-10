# Technical Design - 访问记录流量分析原型

## Change boundary

### Smallest behavior gap

当前访问记录页将热门站点排行作为固定左栏、访问明细作为固定右栏，首屏视觉重点偏向逐条记录。用户选择了流量分析方向，因此原型需要把现有真实聚合数据提升为首屏主内容，并让明细成为点击排行后的钻取结果。

### Where the behavior lives

页面级信息架构、请求触发、筛选状态和热门站点到明细的联动都位于 `web/src/pages/VisitsPage.vue`。聚合排行的摘要、条形比例、加载/空状态和选择按钮已经由 `web/src/components/TopHostsRank.vue` 负责。API 查询契约在 `web/src/api/visits.ts`，本原型不改变它们。

### Expected files

- `web/src/pages/VisitsPage.vue`: 重排流量分析首屏、增加分析摘要/钻取状态、保留现有筛选和分页请求行为。
- `web/src/components/TopHostsRank.vue`: 仅在现有 props 无法表达原型所需的分析布局时做最小的展示性扩展；优先复用现有 `layout="grid"`，避免新建重复排行组件。
- `.trellis/tasks/12-10-access-records-prototype/prd.md`: 记录已确认的产品方向和验收条件。
- `.trellis/tasks/12-10-access-records-prototype/design.md`: 记录本设计边界和数据流。
- `.trellis/tasks/12-10-access-records-prototype/implement.md`: 记录实施和验证步骤。

不修改 `web/src/api/visits.ts`、`web/src/api/types.ts`、Go 后端、数据库、用户详情访问模块或全局设计系统，除非实现过程中发现现有组件契约确实无法满足原型且该扩展仍保持兼容。

## Page structure

1. `PageHeader`: “访问分析”，副标题明确当前页分析的是 Agent 上报访问记录。
2. 分析工具栏：域名搜索、用户/服务器/节点筛选、起止时间、重置；排行指标（流量/次数）和时间范围（7/30/90 天）保持可见。
3. 分析摘要：使用 `TopHostsRank` 已有的 Top N 流量、上下行构成、Top N 次数等真实聚合值。文案明确是“前 N 个热门站点”，不声称全局总量。
4. 站点排行主工作区：使用 `TopHostsRank layout="grid"`，条形长度相对当前返回列表最大值归一化；排行项可点击，提供“查看明细”语义和当前选中状态。
5. 明细钻取区：页面底部的次级工作区。默认在有排行数据时保持紧凑/弱化；点击排行项后显示当前站点筛选 chip、明细数量和表格，并滚动到明细区（使用普通 DOM `scrollIntoView`，不新增路由）。已有手动域名搜索也能触发明细区。
6. `TablePaginator`: 继续使用现有分页，明细字段和渲染保持不变。

首版不绘制趋势曲线，不展示全量站点百分比，不加入伪造的时间序列。`TopHostsRank` 的“占前 N 站点”文案可保留，因为它准确限定了分母。

## State and interaction

- 继续维护现有 `userFilter`、`serverFilter`、`nodeFilter`、`hostFilter`、时间输入、`topRange`、`topMetric`、分页和请求序列号。
- 增加一个页面级 `detailsRevealed` 或等价状态，用于表达是否已进入明细钻取；它不改变 API 语义。
- `pickHost(host)`：切换域名筛选，重置页码，显示明细区，加载明细，并将明细区滚动到可见位置。再次点击当前站点清除站点选择时，仍可保留明细区以便用户看到未过滤记录，或按现有切换行为收起；实现时选择与当前组件 active 状态一致的可预测行为。
- 手动搜索域名、其他范围筛选或重置筛选：重置页码并刷新明细；若明细区已被用户打开则保持打开，首次无站点选择时不强制突出明细。
- 时间范围和指标切换：只刷新 `getTopHosts`，不改变明细查询的 from/to 当前行为；排行时间范围由现有 `days` 参数控制。
- 服务器筛选仍清空节点筛选并重新加载节点选项。
- 加载、空和错误状态继续由 `TopHostsRank`、`DataTable` 和 `ErrorBanner` 负责，不新增裸文本状态。

## Data flow

```text
existing filter refs
  ├─> listVisits({ filters, page, pageSize }) ─> Visit[] + total ─> drill-down DataTable
  └─> getTopHosts({ scope filters, days, metric }) ─> TopHost[]
       └─> TopHostsRank derives Top-N totals, upload/download split, relative bars
```

`hostFilter` 不传给热门站点排行请求，以保持现有“点击排行筛选明细但不缩小排行列表”的行为。时间输入继续只影响明细请求；Top N 时间范围继续使用 `days`，不把两个接口的时间语义混在一起。

## Compatibility and accessibility

- 保留 `/visits` 路由、API 请求字段、分页、筛选值和现有表格列。
- 继续使用 `DataTable`，传稳定 `row-key` 和明确 `aria-label`。
- 排行项保持按钮语义、`aria-pressed` 和可见焦点；分析区标题使用语义 heading。
- 明细区的展开/钻取状态通过文本和 chip 表达，不依赖颜色。
- 页面级响应式布局在 900px、700px 以下纵向堆叠，表格仍由 `DataTable` 自己提供水平滚动，不转成卡片。
- 只使用现有语义 token，不在 Vue 文件新增硬编码颜色或独立设计体系。

## Rollback

原型只做页面层重排，任何问题都可通过回退 `VisitsPage.vue`（以及可选的 `TopHostsRank.vue` 最小扩展）恢复旧布局；不涉及数据迁移或部署配置。
