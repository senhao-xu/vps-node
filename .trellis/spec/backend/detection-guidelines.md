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

### 3. Contracts
- Lifecycle: admin creates a `pending` run (tx: insert run + `epoch=epoch+1` in `server_detection_epochs`) → agent heartbeat sees `detection_epoch` > applied → pulls pending → executes (concurrency ≤2, per-run 90s timeout) → reports once → panel transitions `running → completed|failed` and upserts snapshots in ONE tx (`CompleteIPDetectionRun` pattern). Duplicate reports hit terminal-state no-op → `{"accepted":false}` 200.
- Detection channels are separate from runtime config: run creation bumps `detection_epoch`, **never** `server_revisions`; results must never touch `last_seen_at` / `status` (liveness is heartbeat-only). Regression tests: `TestAgentDetectionResultsLivenessRedLines`, e2e `TestDetectionEndToEndFlow`.
- Agent-side completeness: when a new detection type's repo writes / handler dispatch is not implemented yet, the run route stays registered and returns `422 validation` ("unsupported detection type"); agents report unknown types as `ok:false` so runs never stall.
- Results are display-only data: ≤64 items per report, RFC3339 timestamps within ±24h, over-limit → 413. Invalid/failed detections degrade (`unknown` status / run `failed` + error text) instead of blocking the whole run.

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
