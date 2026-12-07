# 技术设计：回程检测（三大运营商回程路由）

> 共享框架已落地（`detection-guidelines.md`）。本任务新增 `back_route` 检测类型：Agent 端 mtr 集成 + Panel 端分发臂 + UI 回程卡片 + 部署适配。契约先行。

## 1. wire 契约增量

### 1.1 结果上报（type=back_route 的 results items）

```jsonc
// POST /api/agent/detection-results，type="back_route" 时
{ "run_id": 44, "type": "back_route", "ok": true, ...,
  "results": [ { "city": "shanghai", "telecom": "CN2 GIA", "unicom": "4837", "mobile": "CMIN2" } ] }
```
- `city` ∈ {shanghai, beijing, guangzhou}（白名单校验 422）。
- 运营商值为分类字符串或 `检测失败`/`未知`。

### 1.2 管理端

- `POST /api/servers/:id/detections/back_route/run`：可用（无参数，同 unlock 语义）。
- `GET /api/servers/:id/detections` 的 `back_route` 数组：`{ "city", "telecom", "unicom", "mobile", "detected_at" }`（按 city 固定顺序 shanghai/beijing/guangzhou）。

## 2. 数据层

- 无迁移（`backroute_detection_results` 已建）。
- repo 追加：`BackRouteResult{ServerID, City, Telecom, Unicom, Mobile string; DetectedAt time.Time}` + `CompleteBackRouteDetectionRun`（单 tx，`ON CONFLICT(server_id, city)`）+ `ListBackRouteDetectionResults`（按 city 固定顺序）。

## 3. Agent 检测器 `internal/agentruntime/detect_backroute.go`

### 3.1 结构

```go
type BackRouteResultItem struct { City, Telecom, Unicom, Mobile string }
type BackRouteDetector struct { mtrPath string; targets [9]target; ... }  // mtrPath 默认 "mtr"，测试可注入 stub 脚本
```

- `Run(params)`：忽略 params；9 组（城市×运营商）并发 goroutine；每组依次尝试 3 个备用 IP，第一个 mtr 成功即用；组内全失败 → 该运营商列 `检测失败`（不拖垮整 run）。
- `exec.LookPath(mtrPath)` 失败 → 整 run 返回 error（run failed，error="mtr not found: ..."）。

### 3.2 mtr 调用与解析（照参考实现）

- 命令：`mtr --tcp --port 80 --report --report-cycles 5 --json <ip>`。
- 解析 `report.hubs[].host/Loss%`；保留 `host != "???" && Loss < 100` 的主机名；`isPublicIP` 过滤私网/环回。

### 3.3 目标 IP 表与分类规则（照参考实现 `research/reference-project.md` §四）

9 组目标（沪/京/穗 × 电信/联通/移动，各 3 备用 IP）——表原文照抄。
分类：
- 电信：公网跳点命中 `59.43.*` 计数 ≥2 → `CN2 GIA`；=1 → `CN2 GT`；否则 `163`。
- 联通：`210.51.*|218.105.*` → `9929`；`219.158.*` → `4837`；否则 `169`。
- 移动：`223.118.*|223.119.*|223.120.*` → `CMIN2`；`221.183.*|211.136.*|211.137.*` → `CMI Basic`；否则 `CMI`。
- IP 段匹配按 `.` 分段 `*` 通配（`ipHasPrefix`）。
- 结果按 city 聚合为 3 行，固定顺序输出。

## 4. Panel 侧

- `agent_detection.go`：`"back_route"` 分发臂（city 白名单 3 值 → 422；telecom/unicom/mobile ≤32 字符自由串）→ `CompleteBackRouteDetectionRun`。
- `detection_admin.go`：run 白名单全开 `{ip, unlock, back_route}`；`detectionTypeBackRoute` 的 422 分支删除。
- `dto.go`：`backRouteDetectionDTO{City,Telecom,Unicom,Mobile,DetectedAt}` + overview 填充（固定 city 顺序，空→`[]`）。
- agentclient：`BackRouteResultItem` 类型。

## 5. Web UI

- 回程卡片功能化：3 城市组（上海/北京/广州），每组 3 行（电信/联通/移动）值徽章配色：`CN2 GIA`/`9929`/`CMIN2` 绿；`CN2 GT`/`4837`/`CMI Basic` 黄；`163`/`169`/`CMI` 红；`检测失败`/空 灰（`labels.ts: backRouteLineInfo`）。
- 检测按钮走共享轮询（`pollStates` 第三键 `'back_route'`）；最后检测时间 = max detected_at。

## 6. 部署适配（deploy/）

- `deploy/Dockerfile.agent`：加装 mtr（Debian: `mtr-tiny`）。
- `deploy/agent.docker-compose.yml`：加 `cap_add: [NET_RAW]` 注释/配置说明（mtr TCP 模式需要 raw socket；缺失时代码优雅降级）。
- README 部署章节补一句：裸机安装 `mtr-tiny`（Debian）/`mtr`（RHEL），Docker 形态已内置。
- mtr 缺失时行为：run failed + 明确错误文案（不崩溃）——测试锁定。

## 7. 测试

- `detect_backroute_test.go`：stub mtr 脚本（shell 或 Go helper 输出固定 JSON）覆盖：9 组全成、单组全 IP 失败→检测失败、mtr 缺失→run error、三运营商分类全分支（GIA/GT/163、9929/4837/169、CMIN2/CMI Basic/CMI）、私网跳点过滤、Loss≥100/`???` 过滤。
- web：back_route results 落库/幂等/city 白名单 422；admin run 201；overview 顺序。
- e2e：追加 back_route 全链路（stub mtr）。
- UI 三连 + 全量验证。
