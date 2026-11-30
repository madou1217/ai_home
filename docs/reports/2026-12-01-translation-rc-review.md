# Translation RC engineering review — 2026-12-01

Scope: commercial Provider online calls and Firefox runtime excluded by user request. No separate billing or quota/rate-limit subsystem. Existing shared working tree has unrelated peer changes; only translation paths are owned by this task. Independent reviewer unavailable; documented bypass: local source review, existing regression groups and isolated actual process/HTTP/RPC fault injection, no production mutation.

## Reliability fixes and verification

- Healthy release plugin acquisition avoids the publication lock. First activation and generation transitions still use the runtime publication lock and leased snapshots.
- Distinguish caller cancellation from plugin attempt deadlines, including RPC timeout; a partial response cannot be automatically retried. Do not report cached success after caller cancellation. Independently installed providers scope cached results to operation, while release-owned providers preserve equivalent interactive operation cache sharing. Updated existing regression expectations for this intentional change (no new committed tests).
- Four existing Go regression groups (translation, pluginhost, desktoptranslation, webuitranslationapi) passed. Server and CLI builds passed.
- Isolated real AIH Server + Node Plugin Host + loopback upstream: 429 fallback, partial SSE truncation/no replay, 12 concurrent identical requests/one upstream, unauthorized warm-cache denial, cancellation observed by upstream, corrupt cache fail-open, isolated host process termination and recovery, 40 sequential requests after recovery. Fault matrix exit 0. Repeated all seven legacy config migration/cache/lifecycle/restart checks, exit 0.
- Evidence: ignored `.test-artifacts/translation-rc-20261201/{fault-matrix.py,fault-matrix.log,migration.py,migration.log}`. This is bounded stress and fault recovery evidence, not a multi-hour soak or resource-leak proof.

## Security boundary

Provider descriptors are validated before generation activation; credential keys are owner-scoped except release-owned providers; reserved bundle identities cannot be claimed by installed plugins; public views redact secret fields; credentials and cache scopes are distinct. The fault matrix verified unauthorized access to a warm cache fails. Endpoint configuration is a privileged operation; configured custom HTTP(S) endpoints may intentionally be private or loopback. Installed Node plugins run in the existing trusted Plugin Host, not a hostile-code OS sandbox. Permission declarations and provider-level credential isolation do not imply containment of arbitrary malicious JavaScript. No independent penetration/security review or signing identity was assumed.

## Integration gate

At initial inspection local main and origin/main diverged by 177 and 172 commits. Non-mutating merge-tree preview identified conflicts in 15 paths (AGY, workspace, completion, clipboard, Windows native translation and netguard), including unrelated peer work. Do not force push, reset, or choose conflict resolutions on behalf of other owners. Release synchronization remains blocked until shared main integration has been resolved and validated.
