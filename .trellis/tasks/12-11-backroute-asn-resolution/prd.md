# 回程检测 ASN 解析改造（参考 NodeQuality / TcpQuality）

## 背景

用户服务器（阿里云 DNS 100.100.x）实测：`whois.cymru.com` 域名解析 SERVFAIL → 旧实现 `mtr -z` 的逐跳 ASN 反查全部失败（所有跳点 `AS???`），分类退化为纯前缀匹配；且 ICMP 全滤的目标（3 个备用 IP 全部无可用公网跳点）会把格子置为「检测失败」，读感像工具坏了。

## 需求

1. ASN 解析不依赖本机 DNS 逐跳反查（参考 TcpQuality 的批量 Cymru whois + 服务端代查、NetQuality 的 nexttrace API）。
2. 消灭「探测成功但路径不可见 → 检测失败」的误导展示：新增 `回程不可见`（Hidden）状态。
3. 解析结果必须防污染：服务器上曾观测到 1.1.1.1 DoH 返回"按正序误读查询名"的假答案，需要前缀包含校验。
4. 探测节奏对齐参考项目（每跳 3 探测 → `--report-cycles 3`），并给单次 mtr 加 22s 上限，保证 90s 检测预算内完成。

## 跟进：电信列全「回程不可见」（部署后复现）

容器内用测试二进制精确复现 Agent 的 Run()：该 VPS 出现过 60-80% 丢包的骨干跳（202.97.x），某些轮次电信侧只剩上海城域网 `61.152/180.169 → AS4812`，而电信家族表只有 {4809,4134,23764} → 家族不可见。修复：

1. 电信家族补 AS4812（Chinanet 上海城域网，实测确认）。
2. 电信自有网段（59.43/202.97/202.96/219.141/219.142/106.37 + 61.152/180.169/101.95）作为权威判定，无视解析出的外来 ASN（Cymru 存在陈旧记录，如 219.141.138.246 → AS4847）。
3. cycles 3→5（骨干跳丢包高需要更多采样；22s 上限兜底）。

容器内重放验证：电信 163 ✓、联通 4837 ✓、移动 CMI/CMIN2 ✓。

## 实现

- `internal/agentruntime/backroute_asn.go`（新增）：`backRouteASNResolver` — Cymru bulk whois（TCP 43：先域名后硬编码 `216.31.12.17/.15`，一次连接批量查全部跳点）→ DoH TXT（按 IP 直连 1.1.1.1 / 8.8.8.8 / 185.222.222.222，无需域名解析）→ 失败返回空 map（分类器退回前缀表）。所有答案做前缀覆盖校验。
- `internal/agentruntime/detect_backroute.go`：去掉 `-z`、per-mtr 22s 上限；probe 语义拆分（clean-but-hidden ≠ 工具失败）；分类器 ASN 优先 + 自有网段权威兜底；联通新增 `10099`（CUG），电信新增 `CTGGIA`（AS23764）、AS4812 城域网家族。
- UI `web/src/utils/labels.ts`：CTGGIA/10099 → success，回程不可见 → muted。
- 契约 `docs/api-contract.md` 两处取值描述更新；README 中英文同步；spec `detection-guidelines.md` 新增 Back-route ASN resolution 章节。

## 验证

- `go build/vet/gofmt`、全量 `go test`、`-race`、`integration,with_quic,with_utls` 标签测试与构建、`make build`、web typecheck/build/lint 全绿。
- 临时 live 测试（已删）：真实网络下 resolver 0.83s 内正确解析 4134/9808/58807/15169。
- 用户服务器人工验证：阿里 DNS SERVFAIL、出站 TCP43 被滤、DoH 1.1.1.1/8.8.8.8 正常（且曾观测污染答案 → 前缀校验必要）。
- 部署后复现：容器内测试二进制复现电信「回程不可见」→ 修复后重放验证 163/4837/CMI ✓。
