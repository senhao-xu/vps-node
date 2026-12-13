# Detection Guidelines

> Conventions for the Agent-executed detection framework (IP / unlock / back-route detection).

---

## Scenario: Adding a new detection type

### 1. Scope / Trigger
- Trigger: adding a new detection type (e.g. `unlock`, `back_route`) or changing the detection run lifecycle / protocol.

### 2. Signatures
- Agent detector: `agentruntime.Detector { Type() string; Run(ctx, params json.RawMessage) ([]agentclient.IPResultItem-or-type-specific, error) }`, registered into `DetectorRegistry` in `cmd/agent/main.go`.
- Panel agent routes: `GET /api/agent/detections/pending`, `POST /api/agent/detection-results` (handlers in `internal/web/agent_detection.go`).
- Panel admin routes: `POST /api/servers/:id/detections/:type/run`, `GET /api/servers/:id/detections` (handlers in `internal/web/detection_admin.go`).
- Repo: `internal/repo/detection.go` — runs CRUD + per-type snapshot upserts. One snapshot table per type, PK `(server_id, <dimension key>)`, latest-value only.
- Types today: `ip`, `unlock`, `back_route`, `sni` (REALITY handshake-target probing; default host pool per server country lives in `internal/web/sni_candidates.go`, the agent probe in `internal/agentruntime/detect_sni.go` computes `ok`/`warn`/`fail` itself — the panel stores the verdict verbatim).

### 3. Contracts
- Lifecycle: admin creates a `pending` run (tx: insert run + `epoch=epoch+1` in `server_detection_epochs`) → agent heartbeat sees `detection_epoch` > applied → pulls pending → executes (concurrency ≤2, per-run 90s timeout) → reports once → panel transitions `running → completed|failed` and upserts snapshots in ONE tx (`CompleteIPDetectionRun` pattern). Duplicate reports hit terminal-state no-op → `{"accepted":false}` 200.
- Detection channels are separate from runtime config: run creation bumps `detection_epoch`, **never** `server_revisions`; results must never touch `last_seen_at` / `status` (liveness is heartbeat-only). Regression tests: `TestAgentDetectionResultsLivenessRedLines`, e2e `TestDetectionEndToEndFlow`.
- Agent-side completeness: when a new detection type's repo writes / handler dispatch is not implemented yet, the run route stays registered and returns `422 validation` ("unsupported detection type"); agents report unknown types as `ok:false` so runs never stall.
- Results are display-only data: ≤64 items per report, RFC3339 timestamps within ±24h, over-limit → 413. Invalid/failed detections degrade (`unknown` status / run `failed` + error text) instead of blocking the whole run.

## Scenario: Back-route ASN resolution (agent)

### 1. Scope / Trigger
- Trigger: touching `internal/agentruntime/detect_backroute.go` / `backroute_asn.go`, or debugging wrong/degraded back-route lines (`未知` / `回程不可见` everywhere).

### 2. Contracts
- mtr runs WITHOUT `-z` (`mtr -n --tcp --port 80 --report --report-cycles 5 -Z 3 -G 2 --json <ip>`), so it never does per-hop ASN lookups itself. `mtr -z` silently degrades to `AS???` on hosts whose resolver can't answer for `whois.cymru.com` (observed on Aliyun internal DNS 100.100.x: SERVFAIL for cymru, while github.com resolves fine).
- Hop IPs are batch-resolved by `backRouteASNResolver`: (1) Team Cymru bulk whois over TCP 43 (`begin/verbose/<ips>/end`, hostname first then hardcoded `216.31.12.17/216.31.12.15` because hostname resolution may be broken), (2) DoH TXT `<reversed-ip>.origin.asn.cymru.com` against by-IP resolvers (`https://1.1.1.1/dns-query`, `https://8.8.8.8/resolve`, `https://185.222.222.222/dns-query`) for networks where outbound TCP 43 is filtered.
- Every answer (whois line and DoH TXT) is validated: the returned BGP prefix must cover the queried IP. Tampered DoH answers have been observed in the wild (a 1.1.1.1 DoH path that returned data for the plain-order reading of the queried name); without the prefix check this poisons classification silently.
- Cell semantics: `检测失败` only for tooling failures (all 3 fallback IPs' mtr errored: exec failure, bad JSON, timeout); `回程不可见` when mtr ran clean but no usable public hop was seen or the carrier's network (AS/prefix family) never appeared; carriers resolve ASNs first, IP prefix tables only fill hops with no resolved ASN.
- Telecom family additionally trusts ownership blocks over the resolved ASN (`59.43/202.97/202.96/219.141/219.142/106.37` + Chinanet-SH metro `61.152/180.169/101.95`, ASN `AS4812` counts as 163-family): this network's backbone hops flap at 60-80% loss, and stale whois records exist (219.141.138.246 → AS4837-space AS4847). Family visibility via these blocks prevents metro-only paths from degrading to `回程不可见`. mtr runs with `--report-cycles 5` (backbone hops need the samples) and `-Z 3 -G 2` (probe sockets closed in 3s / gracetime 2s, NetQuality-style, so slow blackhole paths finish inside the cap); per-mtr cap is 30s and each (city, carrier) group gets a 45s phase budget — a budget-killed mtr stops the fallback walk (the next IP would share the same slow path) while instant tooling failures still walk. Worst case probes(45s) + resolver(<=28s) stays inside the 90s run deadline.
- Resolution flakiness countermeasures (a fully-dead resolution round once produced 未知/回程不可见 columns while prefix-classifiable columns stayed right): per-IP DoH bases are raced concurrently (first prefix-valid answer wins) because tampered answers force sequential retries; TCP43 dials get a short per-address budget (outbound 43 is filtered on some hosts — don't burn the whole whois budget on two SYN timeouts); successful ASNs are cached in-memory for 24h so later runs stay stable. Unicom AS10099 has a prefix table (TcpQuality list: 103.214/103.228.68/103.239.176/118.26.151/162.219.32-39+85-92/162.245.124/202.77.23/203.160.66+75) so CUG paths classify even without resolution.
- Column semantics differ from NetQuality's: those scripts label by the first China-carrier entry hop (a CMIN2-exit VPS shows 电信=CMIN2); this panel labels the destination-side network type (电信列=CN2/GT/CTGGIA/163) per the slinxlink convention. Both describe the same path.

### 3. Tests Required
- `internal/agentruntime/detect_backroute_test.go`: Cymru-driven classification via a fake TCP43 server, hidden/failed column degradation, fallback walk, context propagation.
- `backroute_asn` tests: verbose-line parsing (multi-origin ASN, prefix-must-cover validation), DoH poison-skip ordering, membership gating (unrequested IPs stay out), all-sources-dead → empty map.

### 4. Validation & Error Matrix
| Condition | Response |
|---|---|
| Malformed JSON | 400 |
| `results` > 64 | 413 |
| Unknown/reserved type, bad `source`, bad timestamps | 422 |
| Run missing or owned by another server | 404 |
| Active run of same type already exists | 409 |

### 5. Good/Base/Bad Cases
- Good: new type = new Detector + repo snapshot table + handler dispatch arm + admin route already exists (the `{type}` route pattern covers all types).
- Base: agent offline → run stays `pending`, executes on next agent heartbeat cycle.
- Bad: bumping `server_revisions` from a detection path (forces needless kernel restarts) or writing snapshots outside the claim/complete tx (breaks idempotency).

### 6. Tests Required
- Repo: create/409-active-conflict/claim & complete idempotency/epoch increments/snapshot upsert/cascade delete.
- Web: scope isolation (cross-server run → 404), duplicate-report no-op, unsupported type 422, liveness red lines, overview shape.
- E2E: full trigger→pending→results→overview chain + offline catch-up + failure path.

### 7. Wrong vs Correct
#### Wrong
```go
repo.ClaimDetectionRun(ctx, id, now)
repo.UpsertIPDetectionResults(ctx, sid, results, t)   // separate tx: crash between = claimed run with no results
repo.CompleteDetectionRun(ctx, id, "", now)
```
#### Correct
```go
accepted, err := repo.CompleteIPDetectionRun(ctx, run, results, detectedAt, errMsg, now) // one tx
```
