# Execution

- [x] Freeze additive heartbeat, task and binary transport contracts, verify current server and release paths.
- [x] Build and verify signed update artifacts, test malformed inputs, implement Docker activation, startup selection and crash/timeout fallback.
- [x] Wire task dispatch and reports through existing heartbeat, asynchronous staging and graceful shutdown. Test old clients, auth, idempotency, concurrency, timeouts and restore.
- [x] Add typed server-page actions, progress, confirmation, retry and revised installation command. Update Docker/CI, operator documentation and spec exception for a program-only volume.
- [x] Run Go, UI, Compose, Docker and memory checks. No fleet upgrade or registry push.
- [x] Review scope and diffs. Reverting: pause dispatch, recreate Agent with previous trusted image and clean update volume. No DB migration or credential rotation.

## Local validation

Built signed amd64/arm64 gzip artifacts with an ephemeral key. Exercised the Linux amd64 binaries with isolated minimal scratch images, an empty test server, Docker init, automatic restart and a private volume. The panel queued v1.0.0 → v2.0.0, confirmed success after one automatic restart, and the updated Agent survived an additional manual restart. A separately signed nonresponsive test program triggered timeout rollback to v1.0.0 after two automatic restarts; the old program remained active across another restart. Only docker-init and one business process remained. Refined the panel status after the smoke test to show verification as soon as the file has been served.

Ten idle process RSS samples per build per run, measured via docker top (KiB medians; excludes docker-init): baseline 30080 vs enabled 29728, then 29824 vs 30064. These are short observations on empty servers, not a memory ceiling or an estimate of peak download/verification memory. No live traffic, registry pipeline or arm64 runtime test.
