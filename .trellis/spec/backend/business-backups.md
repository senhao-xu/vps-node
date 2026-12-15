# Full business backups

## 1. Scope

Review `internal/backup` on every change to business tables, settings, credential derivation, snapshot consumers, or background writers. The file is not an administrator or deployment backup.

## 2. Signatures

Admin only: `POST /api/backups/export` JSON → binary; `POST /api/backups/preview` multipart → metadata and confirmation; `POST /api/backups/restore` multipart → `safety_backup`. See `docs/api-contract.md` for the field list. Frontend DTOs live in `web/src/api/types.ts`; downloads and FormData use `api/http.ts`.

## 3. Contracts

- Accept nonblank Unicode backup passwords without a character-count or composition rule. Preserve surrounding spaces, require a distinct admin password at export, and allow the full export request budget for the multipart password field. Test a single character and a multibyte password longer than 256 bytes through export, preview and restore.
- `.vnbak` v1 is an age-encrypted snapshot. Parse only the known baseline catalog, never SQL or file paths supplied by an upload. Do not write plaintext temporary data. Backups include sensitive identity material even when `PANEL_APP_KEY` is external.
- `backup.LoadIdentity` unwraps `settings.backup.identity_key` with the local app key. Only an absent setting defaults to the app key. Use business identity for HMACs and the local app key for ciphertext; swap runtime identity only after successful commit.
- `Repo.Maintenance` protects entire ordinary requests and each janitor tick. Close SSE before exclusive restore. Do not acquire this lock recursively in repository methods. Hold exclusivity through creation and verification of the encrypted safety copy, transaction, cache invalidation and identity switch.
- Write history before servers and replace trigger-generated daily aggregates with snapshot values. Preserve grants, sequence high-water marks and batch deduplication, and advance server revisions. Do not import active sessions or queued probes.

## 4. Errors

Missing session → 401, cross-site or failed reauthentication → 403, stale confirmation or competing operation → 409, excess size → 413, corrupt file or invalid passphrase → 422, throttled reauthentication → 429. Safety copy failure must abort without replacing business data. Never log request secrets or decrypted records.

## 5. Cases

Good: A→B→C across independent app keys preserves credentials through restart. Base: export and restore with the same key. Bad: swap a file after preview, reuse a token, truncate the file or interrupt a write — no partial replacement.

## 6. Checks

`go test -race ./internal/backup ./internal/web ./internal/janitor` plus `npm test` in `web`. Check table coverage, stream authentication, original subscription and Agent access, old-target rollback, SSE closure and password reset in the UI.

## 7. Wrong vs correct

Wrong: copy encrypted source columns or recompute authorizations from temporarily cached lines. Correct: re-encrypt secrets with the destination storage key and carry the source business identity separately inside the password-protected file.
