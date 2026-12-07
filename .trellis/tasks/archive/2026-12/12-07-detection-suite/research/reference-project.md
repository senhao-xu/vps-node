# Research: 参考项目 slinxlink/node 三大检测功能实现分析

- **Query**: 分析 https://github.com/slinxlink/node 如何实现 IP 检测 / 解锁检测 / 回程检测
- **Scope**: external（clone 到 /tmp/opencode/slinx-node 阅读源码）
- **Date**: 2026-12-07
- **Clone 位置**: `/tmp/opencode/slinx-node`（depth 1，main 分支）

---

## 一、总体架构

技术栈：Go 1.26 + Gin（HTTP）+ GORM/SQLite（存储）+ Vue3/TS（前端）。解锁检测在 README.md:102 明确标注来源：
> [lmc999](https://github.com/lmc999/RegionRestrictionCheck) — 解锁检测脚本，已进行 Go 语言化改造

### 检测相关代码位置

| 文件 | 职责 |
|---|---|
| `internal/service/ip.go` | IP 检测（4 个数据源查询 + 归一化 + 入库） |
| `internal/service/unlock.go` | 解锁检测（16 个平台的 Go 化 RegionRestrictionCheck） |
| `internal/service/back_route.go` | 回程检测（调用 mtr 二进制 + IP 前缀分类） |
| `internal/api/detect.go` | 6 个 HTTP handler（读库 / 触发检测） |
| `internal/api/router.go:105-110` | 路由注册 |
| `internal/database/models.go:312-351` | IP / Unlock / BackRoute 三张表 |
| `web/src/api/detect.ts` | 前端 API 封装 |
| `web/src/view/panel/detect/{Detect,IP,Unlock,BackRoute}.vue` | 前端页面 |

### 执行模型：同步触发 + 数据库缓存（重点）

**没有任何定时调度**。grep 整个 `internal/` 只有 traffic/sync/stats 等其它 job 用 ticker，检测功能没有 cron。模式是「请求时同步执行 + 结果落库 + 读接口只查库」：

- `POST /api/detect/xxx/fetch` → 同步执行检测（内部用 goroutine 并发各子项，但 handler `wg.Wait()` 阻塞直到全部完成才返回）→ upsert 进 SQLite → 返回结果
- `GET /api/detect/xxx` → 只读数据库返回缓存结果

每条记录带 `UpdatedAt`，前端显示为「最后检测时间」。数据库表在启动时 `AutoMigrate`（`internal/database/database.go:43-45`）。

### HTTP API 一览（internal/api/router.go:105-110）

| 方法 | 路径 | 行为 |
|---|---|---|
| GET | `/api/detect/ip` | 读库返回全部 IP 记录（数组） |
| POST | `/api/detect/ip/fetch` | body `{"source": "ip.net.coffee"}`，同步查询该源并 upsert，返回单条 |
| GET | `/api/detect/unlock` | 读库返回全部解锁记录 |
| POST | `/api/detect/unlock/fetch` | 同步并发测 16 个平台，返回数组 |
| GET | `/api/detect/back-route` | 读库返回回程结果（按城市） |
| POST | `/api/detect/back-route/fetch` | 同步并发跑 9 条 mtr，返回数组 |

所有响应统一 `{"data": ...}` 或错误 `{"error": "..."}`（internal/api/detect.go）。所有 /api/detect 路由都在 `AuthMiddleware()` 之后（JWT Bearer token，密钥是 config.SecretKey，internal/api/middleware.go:12-31）。

注意一个小坑：`internal/api/detect.go:23` 里 body 缺失时的 fallback source 是 `"ipapi.is"`，但 `FetchIPInfo` 的 switch（ip.go:22-33）并不支持这个源，会走 default 返回「不支持的数据源」错误——前端始终显式传 source，所以实际不触发。

### 通用数据模型（internal/database/models.go:312-351）

```go
type IP struct {          // 表名 ip
    ID uint; IP, Source, IPVersion string   // IPVersion 恒为 "v4"
    ASN, ASNOrg string                      // ASN 形如 "AS4837" 或原始 as 字符串
    Country, City string                    // Country 为大写国家码
    Latitude, Longitude float64             // 双 0 表示没查到
    IPType string                           // isp / hosting / mobile / proxy / 空
    Native string                           // native / broadcast / 空(查不出)
    UpdatedAt time.Time
}
type Unlock struct {      // 表名 unlock
    ID uint; IP, IPVersion, Platform string
    Status string   // "true" 可用 / "false" 不可用 / "reject" 受限
    Region string   // 大写国家码，可空
    UpdatedAt time.Time
}
type BackRoute struct {   // 表名 back_route
    ID uint; City string              // shanghai / beijing / guangzhou
    Telecom, Unicom, Mobile string    // 各运营商线路类型字符串
    UpdatedAt time.Time
}
```

入库方式都是「按唯一键查 existing，有则 `Save`（复用 ID），无则 `Create`」。IP 按 `Source+IPVersion` 去重（ip.go:348-363），Unlock 按 `IP+IPVersion+Platform` 去重（unlock.go:83-95），BackRoute 按 `City` 去重（back_route.go:209-216）。

---

## 二、IP 检测（internal/service/ip.go）

### 入口

```go
func FetchIPInfo(source string) (*database.IP, error)   // ip.go:21
// source ∈ {"ip.net.coffee", "ip-api.com", "ippure.com", "ip2location.io"}
```

只查 IPv4 出口。`ip.net.coffee` 用强制 tcp4 的专用 client（ip.go:41-48，`DialContext` 里写死 `"tcp4"`），其余用默认 client（10s 超时）。

### 四个数据源的请求/响应细节

**1) ip.net.coffee（ip.go:72-149）** — 两步：
- `GET https://ip.net.coffee/cdn-cgi/trace`（强制 IPv4），逐行解析 `ip=` 拿出口 IP（Cloudflare trace 文本格式）
- `GET https://ip.net.coffee/api/ip/lookup/{ip}`，JSON 响应字段：
  ```json
  {"ip","asn"(int),"asOrganization","countryCode","city",
   "registered_country_code","is_public_service","is_datacenter",
   "isResidential","is_mobile","is_vpn","is_proxy","is_tor",
   "geo_sources":[{"src","lat","lon"}...]}
  ```
- IP 类型判定优先级（ip.go:108-119）：`tor||vpn||proxy → "proxy"`；`datacenter → "hosting"`；`mobile → "mobile"`；`residential → "isp"`
- 原生性（ip.go:121-128）：`countryCode == registered_country_code`（忽略大小写）→ `"native"`，否则 `"broadcast"`；`is_public_service=true` 或任一国家码为空则不判断（留空）
- 经纬度：`pickGeo` 按 `g3 > g2 > g7` 顺序取 geo_sources 里第一个 lat/lon 都非空的来源（ip.go:151-166）

**2) ip-api.com（ip.go:186-227）**：
- `GET http://ip-api.com/json/?fields=status,message,countryCode,city,lat,lon,isp,as,mobile,proxy,hosting,query`（HTTP 非 HTTPS）
- 响应：`{"status","countryCode","city","isp","as","mobile","proxy","hosting","query","lat","lon"}`
- 类型判定（ip.go:202-210）：`hosting → "hosting"` 优先，然后 `mobile → "mobile"`，`proxy → "proxy"`，都不是 → `"isp"`。不判断原生性

**3) ippure.com（ip.go:247-293）**：
- `GET https://my.ippure.com/v1/info`
- 响应：`{"ip","asn"(int),"asOrganization","country","countryCode","city","fraudScore"(int),"isResidential","isBroadcast"(指针bool),"latitude"(字符串),"longitude"(字符串)}`
- 类型：`isResidential → "isp"`，否则 `"hosting"`（ip.go:259-263）
- 原生性：`isBroadcast` 用 `*bool`，nil（字段缺失）不判断；true→broadcast、false→native（ip.go:265-271）
- 经纬度是字符串，`strconv.ParseFloat` 失败当 0（ip.go:274-275）

**4) ip2location.io（ip.go:310-342）**：
- `GET https://api.ip2location.io/`
- 响应：`{"ip","country_code","city_name","asn","as","is_proxy","latitude","longitude"}`
- 类型：仅 `is_proxy → "proxy"`，其余留空。不判断原生性

前端 IP.vue 提供 4 源下拉切换，展示字段：IP 地址 / 经纬度(4 位小数) / IP 原生性(原生绿/广播黄) / IP 类型 / 国家(带旗帜 emoji) / 城市 / ASN / 运营商。

---

## 三、解锁检测（internal/service/unlock.go）— RegionRestrictionCheck 的 Go 移植

### 总体结构

```go
const uaBrowser = "Mozilla/5.0 (Windows NT 10.0; Win64; x64) ... Chrome/112.0.0.0 Safari/537.36 Edg/112.0.1722.64"  // unlock.go:16

var unlockClient = &http.Client{   // unlock.go:18-23，不跟随重定向
    Timeout: 15 * time.Second,
    CheckRedirect: func(...) error { return http.ErrUseLastResponse },
}
var followClient  = &http.Client{ Timeout: 15 * time.Second }  // 跟随重定向
```

两个 client 的区分很关键：需要读 `resp.Request.URL`（最终 URL）判断的用 `followClient`；需要看 3xx 状态码/Location 的场景本版实际都走 followClient。

**平台列表（unlock.go:50-54）**，分三组（前端 Unlock.vue:59-72 同样分组）：
- 常规：`apple, bing, google_play, steam, reddit, wikipedia`
- 流媒体：`netflix, disney, prime_video, youtube_premium, dazn, tvbanywhere, iqiyi`
- AI：`claude, chatgpt, gemini`

**入口 `FetchUnlockInfo()`（unlock.go:56-101）**：
1. `util.GetPublicIPs()`（internal/util/network.go:39-54）并发请求 `https://api4.ipify.org` / `https://api6.ipify.org` 拿出口 IP（只记录 ipv4）
2. 16 个平台各起一个 goroutine 并发检测，`sync.WaitGroup` 等全部完成
3. 每个结果包成 `database.Unlock{IP: ipv4, IPVersion: "v4", ...}` upsert 入库后返回

**核心结果结构与分发**：

```go
type UnlockResult struct {
    Platform string
    Status   string  // "true" / "false" / "reject"
    Region   string
}
func checkPlatform(platform string) UnlockResult  // unlock.go:103，纯 switch 分发
```

`reject`（受限）语义按平台不同，前端注释（Unlock.vue:93-98）：bing=风险 IP、netflix=仅自制剧、iqiyi=仅海外线路、chatgpt=仅 Web 或仅 App 可用。

### 各平台检测逻辑（重实现所需的全部细节）

**Apple（unlock.go:146-158）**：`GET https://gspe1-ssl.ls.apple.com/pep/gcc`，响应体即地区码文本（如 `cn`），非空则 `Status=true, Region=大写`。

**Bing（unlock.go:160-179）**：`GET https://www.bing.com/search?q=curl`（带 UA）。
- 响应含 `cn.bing.com` → `reject, Region=CN`
- 提取 `Region:"XX"` 字段；若含 `sj_cook.set("SRCHHPGUSR","HV"` → `reject`
- 否则 `Status=true, Region=大写`

**Google Play（unlock.go:181-204）**：`GET https://play.google.com/`，UA + `Accept-Language: en-US;q=0.9`。从 HTML 提取 `<div class="yVZQTb">` 后到 `<` 之间的国家名，截掉 ` (` 后缀，经 `regionToCountry` 映射表（unlock.go:670-722，英文国名→国家码，约 45 国）转为国家码。

**Steam（unlock.go:206-220）**：`GET https://store.steampowered.com/api/appdetails?appids=761830&filters=price_overview`（761830 是 Free to Play 游戏的定价接口）。提取 `"currency":"XX"`，经 `currencyToCountry` 映射表（unlock.go:649-668，货币→国家码 34 项）转换。

**Reddit（unlock.go:222-234）**：`GET https://www.reddit.com/`，状态码 200 → true，否则 false。

**Wikipedia（unlock.go:236-250）**：`GET https://zh.wikipedia.org/w/index.php?title=Wikipedia%3A%E6%B2%99%E7%9B%92&action=edit`（沙盒编辑页）。响应含 `banned`（不区分大小写）→ false，否则 true。

**Netflix（unlock.go:256-294）**：硬编码 Cookie（含 NetflixId/SecureNetflixId 等，unlock.go:257）。请求两个 title：
- `GET https://www.netflix.com/title/81280792`（非自制剧）
- `GET https://www.netflix.com/title/70143836`（非自制剧）
- 响应都含 `Oh no!` → `reject`（仅自制）
- 任一不含 → `Status=true`，Region 从 content1 提取 `"country":"XX"`

**Disney+（unlock.go:296-388）**：四步，固定 Bearer `ZGlzbmV5JmJyb3dzZXImMS4wLjA.Cu56AgSfBTDag5NiRA81oLHkDZfu5L3CKadnefEAY84`：
1. `POST https://disney.api.edge.bamgrid.com/devices`，body `{"deviceFamily":"browser","applicationRuntime":"chrome","deviceProfile":"windows","attributes":{}}`，取响应 `"assertion":"XX"`；含 `403 error` → false
2. `POST https://disney.api.edge.bamgrid.com/token`，body 是 cookie 模板第 1 行（见下）把 `DISNEYASSERTION` 替换为第 1 步 assertion；响应含 `forbidden-location` 或 `403 error` → false；取 `"refresh_token":"XX"`
3. `POST https://disney.api.edge.bamgrid.com/graph/v1/device/graphql`，body 为 cookie 模板第 8 行把 `ILOVEDISNEY` 替换为 refresh_token，取 `"countryCode":"XX"` 和 `"inSupportedLocation":true/false`
4. `GET https://disneyplus.com`，最终 URL 含 `preview` 或 `unavailable` → false
5. 结论：region 空/isUnavailable → false；`inSupportedLocation=false` → `false`（但带 Region）；`true` → `Status=true`

**Media_Cookie 模板来源（unlock.go:29-42）**：包 `init()` 里 goroutine 拉取
`https://raw.githubusercontent.com/1-stream/RegionRestrictionCheck/main/cookies`
整个文件存为全局 `mediaCookie` 字符串，第 1 行是 token 请求体（含 DISNEYASSERTION 占位符），第 8 行是 GraphQL 请求体（含 ILOVEDISNEY 占位符）。启动时拉失败则 mediaCookie 为空，Disney 检测会退化为 false。

**Prime Video（unlock.go:390-413）**：`GET https://www.primevideo.com`。含 `isServiceRestricted` → false；否则提取 `"currentTerritory":"XX"` → true。

**YouTube Premium（unlock.go:415-447）**：`GET https://www.youtube.com/premium`，UA + `accept-language: en-US,en;q=0.9` + 硬编码 Cookie（unlock.go:419，含 SOCS=CAISOAgD... 等）。
- 含 `www.google.cn` → `false, Region=CN`
- 含 `Premium is not available in your country` → false
- 提取 `"INNERTUBE_CONTEXT_GL":"XX"` 作 Region（空则 UNKNOWN）；含 `ad-free` → true

**DAZN（unlock.go:449-479）**：`POST https://startup.core.indazn.com/misl/v5/Startup`，body `{"Version":"2","LandingPageKey":"generic","Languages":"zh-CN","Platform":"web","Manufacturer":"","PromoCode":"","PlatformAttributes":{}}`，headers 带 origin/referer `https://www.dazn.com` 和固定 x-session-id。含 `security policy has been breached` → false；`"isAllowed":true` → true，Region 取 `"GeolocatedCountry":"XX"`。

**TVBAnywhere（unlock.go:481-501）**：`GET https://uapisfm.tvbanywhere.com.sg/geoip/check/platform/android`，JSON `{"country":"XX","allow_in_this_country":bool}`。allow=true → true。

**iQiyi 国际版（unlock.go:503-541）**：`GET https://www.iq.com/`，从响应 `Set-Cookie` 里找 `mod=XX` 值作地区。`NTW → TW`；`INTL → reject`（无本地化）；其余 → true。

**Claude（unlock.go:546-562）**：`GET https://claude.ai/`（followClient），看最终 URL：
- 仍是 `https://claude.ai/` 前缀 → true
- 变成 `https://www.anthropic.com/app-unavailable-in-region` → false

**ChatGPT（unlock.go:564-600）**：两步：
- `GET https://api.openai.com/compliance/cookie_requirements`，header `Authorization: Bearer null`，body 含 `unsupported_country` → result1=true
- `GET https://ios.chat.openai.com/`（UA），body 含 `vpn` → result2=true
- 组合：`!r1&&!r2 → true`；`r1&&r2 → false`；`!r1&&r2` 或 `r1&&!r2 → reject`（仅一端可用）

**Gemini（unlock.go:602-622）**：`GET https://gemini.google.com`（UA），正则
```go
var geminiFlag = regexp.MustCompile(`45631641\\?":true`)
```
页面转义 JSON 里 `"45631641":true` 是 Gemini 地区开放开关，匹配到 → true，否则 false。

### 工具函数

- `extractField(content, prefix, suffix)`（unlock.go:628-639）：朴素子串查找，提取 prefix 后到 suffix 前的内容
- `getLine(content, n)`（unlock.go:641-647）：取第 n 行（1-based）

---

## 四、回程检测（internal/service/back_route.go）

### 执行方式：外部 mtr 二进制（非 nexttrace、非纯 Go）

`install.sh:51,55` 安装依赖 `mtr-tiny`（Debian）或 `mtr`（RHEL）。调用命令：

```go
// back_route.go:47-48
exec.Command("mtr", "--tcp", "--port", "80",
    "--report", "--report-cycles", "5", "--json", ip).Output()
```

即 **TCP 模式、目标端口 80、5 个 cycle、JSON 输出**。解析结构（back_route.go:35-42）：

```go
type mtrReport struct {
    Report struct {
        Hubs []struct {
            Host string  `json:"host"`
            Loss float64 `json:"Loss%"`
        } `json:"hubs"`
    } `json:"report"`
}
```

只保留 `host != "???" && Loss < 100` 的跳点主机名（back_route.go:57-60）。

### 目标 IP（back_route.go:22-32）— 每运营商 3 个城市 × 3 个备用 IP

| 城市 | 电信 telecom | 联通 unicom | 移动 mobile |
|---|---|---|---|
| 上海 | 202.96.209.5, 61.129.7.1, 180.169.255.1 | 210.22.97.1, 58.247.0.1, 116.228.111.1 | 211.136.112.50, 117.131.0.1, 120.196.0.1 |
| 北京 | 219.141.140.10, 202.106.0.20, 61.51.0.1 | 123.123.123.123, 202.106.50.1, 60.247.0.1 | 221.130.33.52, 211.137.130.1, 120.197.0.1 |
| 广州 | 119.145.0.1, 113.108.0.1, 58.60.0.1 | 210.21.4.1, 120.80.0.1, 183.56.0.1 | 120.196.165.24, 211.139.0.1, 117.135.0.1 |

`runMTR` 依次尝试 3 个 IP，第一个成功的返回（back_route.go:45-67）；全失败则该城市该运营商结果为 `"检测失败"`（back_route.go:180）。

### 线路分类规则（核心！）

**通用 IP 段匹配（back_route.go:70-82）**：`ipHasPrefix(ip, "59.43.*.*")` 按 `.` 分段逐段比较，`*` 通配。

**电信 detectTelecom（back_route.go:89-106）**：统计公网跳点里命中 `59.43.*.*`（CN2 骨干）的个数：
```go
cn2Count >= 2 → "CN2 GIA"
cn2Count == 1 → "CN2 GT"
其它          → "163"
```

**联通 detectUnicom（back_route.go:108-127）**：
```go
命中 210.51.*.* 或 218.105.*.* → "9929"（优先判断）
命中 219.158.*.*             → "4837"
其它                          → "169"
```

**移动 detectMobile（back_route.go:129-151）**：
```go
命中 223.120.*.* / 223.119.*.* / 223.118.*.* → "CMIN2"（优先判断）
命中 221.183.*.* / 211.136.*.* / 211.137.*.* → "CMI Basic"
其它                                          → "CMI"
```

`isPublicIP`（back_route.go:84-87）过滤私网/回环：`net.ParseIP` 非空且 `!IsPrivate() && !IsLoopback()`。未知 ISP 返回 `"未知"`（back_route.go:162）。

### 执行与汇总（back_route.go:171-222）

`FetchBackRouteInfo()`：9 个（城市×ISP）target 并发 goroutine 各跑 mtr → 按城市聚合成 3 条 `BackRoute{City, Telecom, Unicom, Mobile}` → 按 City upsert（顺序固定 shanghai/beijing/guangzhou）。`GetBackRouteInfo()`（back_route.go:224-228）只读库按 id 升序。

前端 BackRoute.vue：城市分组（上海/北京/广州），每组三行电信/联通/移动；配色规则（BackRoute.vue:53-70）——顶级线路绿：电信 `CN2 GIA`、联通 `9929`、移动 `CMIN2`；次级黄：`CN2 GT`/`4837`/`CMI`；其余红；`未知`/`检测失败`/空灰。

---

## 五、前端页面（web/src/view/panel/detect/）

- `Detect.vue`：「线路检测」页，纵向排列三个卡片（IP / Unlock / BackRoute）
- 每个卡片右上角：最后检测时间 + 「开始检测」按钮（loading 时禁用，图标 hourglass_empty）
- `IP.vue`：源下拉（默认 `ip.net.coffee`）+ 8 项字段网格；`onMounted` 先 `getIP()` 拉缓存，点检测后 `fetchIP(source)` 只更新当前源那条
- `Unlock.vue`：三组平台卡片（流媒体/AI 工具/其他），每卡 logo（`web/src/asset/image/platform/{platform}.webp`，`import.meta.glob` 加载）+ 中文名 + 状态图标/文字 + 国旗区域。状态映射（Unlock.vue:109-117）：`true→可用(绿 check_circle)`、`false→不可用(红 cancel)`、`reject→受限(黄 do_not_disturb_on)`
- `BackRoute.vue`：城市组 × ISP 行；同页加载时先读缓存
- API 封装 `web/src/api/detect.ts:41-64`：TS interface 与后端 GORM 模型字段一一对应（Gin 默认输出大写字段名）

---

## 六、重实现清单（要点浓缩）

1. **架构**：同步触发 + SQLite 缓存 + GET 读库。无需定时器；每条记录带 UpdatedAt 给前端展示
2. **IP 检测**：4 源各一个 fetch 函数，统一归一化成 `{Source, IPVersion:"v4", IP, ASN, ASNOrg, Country(大写), City, IPType∈{isp,hosting,mobile,proxy,""}, Native∈{native,broadcast,""}, Lat, Lon}`，按 Source+IPVersion upsert
3. **解锁检测**：`UnlockResult{Platform, Status∈{true,false,reject}, Region}`；16 平台各自独立无状态函数；`followClient`（跟随重定向，用于 Claude/Disney 第 4 步）/`unlockClient`（不跟随）；统一 Chrome-Edge UA；Disney 依赖启动时拉取的 cookies 模板文件（1-stream/RegionRestrictionCheck 仓库 main 分支 cookies 文件，第 1 行 token body / 第 8 行 graphql body）
4. **回程检测**：依赖系统 `mtr` 二进制（`--tcp --port 80 --report --report-cycles 5 --json`）；9 组目标（沪/京/穗 × 电信/联通/移动，每组 3 备用 IP）；分类全靠跳点 IP 前缀匹配：电信 `59.43`（≥2 跳 GIA / 1 跳 GT / 否则 163）、联通 `210.51|218.105→9929`、`219.158→4837`、否则 169、移动 `223.118-120→CMIN2`、`221.183|211.136|211.137→CMI Basic`、否则 CMI
5. **对外暴露**：6 个 REST 端点，需 JWT 认证；响应 `{"data": [...]}` 格式；字段名大写开头（Gin 序列化 GORM struct 未加 json tag）

## Caveats

- Netflix/Cookie（unlock.go:257）、YouTube Cookie（unlock.go:419）、DAZN session-id（unlock.go:458）均为硬编码公共值，随时间可能失效（参考项目自身也如此）
- `FetchUnlockInfo` 只记录 IPv4 出口（unlock.go:57），`IPVersion` 恒 "v4"，无 IPv6 检测
- detect.go:23 的 fallback source `"ipapi.is"` 与 service 层支持的源不一致，是参考项目自身的死代码路径
- 检测全程阻塞 HTTP 请求：解锁 16 平台并发但 15s 超时上限；回程 9 组 mtr 各 5 cycles，最坏情况前端会等数十秒
- 仓库内 `doc/detect.png` 是检测页面截图（README.md:52 引用），可作 UI 参考
