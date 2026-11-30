# Weighted bulk executor integration gate

2026-12-01 — Implementation owner: current Network Fabric development session. Pending original Idle Heartbeat owner handoff (identity not verified).

## Verified isolated revision

- Implementation: `65b10681`, branch `temp/network-weight-executor-20261201`, base `0bd603cd`. Build and scoped vet passed in the isolated worktree without main's uncommitted Idle Heartbeat and LRU changes.
- Initial real loopback two-Server run: 14 PASS, exit 0, 28 MiB + 17 bytes, 57 confirmed chunks, completed windows 20/20/17 with 50/50 → 10/90 → 10/90, actual TCP 14 / QUIC 43, SHA256 equal. Zero-payload repeat, fixed regression and failed-dial termination also passed.
- Additional real two-Server active run against the same binary: 14 PASS, exit 0. In-flight cancel with confirmed chunks; concurrent sync/async admission rejected; cancelled job has unconfirmed receipt, no publication, stable terminal progress and both endpoints' registered channels drained. New explicitly confirmed weighted job resumes persisted chunks, verifies all 57 and SHA256, starts fresh weights and performs no automatic reassignment. Receiver trust revocation during another active weighted job terminates without publication; both channel sets drain. Test Server processes exited normally.
- Logs: `.test-artifacts/network-weight-executor-20261201/{executor,active-weighted}.log`. Isolated test directories intentionally retained; no retry of restricted group cleanup. No automated unit tests added. Self-review, independent reviewer unavailable.

## Main integration blocker

Main still has uncommitted changes in `internal/runtime/clipboardruntime/fabric_bulk.go` and `fabric_bulk_session.go`, plus related transport changes. The shared result struct and send loop overlap the pending executor commit. The earlier Idle Heartbeat real run (`.test-artifacts/network-bulk-idle-20261130/idle.log`) fails at idle.py line 150, channel() assertion at line 140: no authenticated clipboard-bulk channel remains after the priority gate pause. The cause has not been established. Do not claim Idle Heartbeat is ready, or commit its unreviewed hunks together with the executor.

Integration order: identify original owner; repair and verify the idle-gate scenario and commit its own exact scope; reconcile the pending executor revision with current main in its worktree; run the weighted and active regressions on the reconciled build; land via ordinary scoped Git integration without overwriting peer changes. No branch/worktree removal until all commits are integrated and cleanup approved. Main still lacks the weighted executor; this document records acceptance of the isolated revision only. No push or deployment; cross-host, barrier idle behavior and integrated Idle Heartbeat compatibility remain open.
