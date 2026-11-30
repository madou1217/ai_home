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

## Release package acceptance

All three optimized Release builds report Lingua 0.15.0 / UI revision 8046c76e1c96746d. They were exercised against the current isolated AIH Server with real plugin host and synthetic loopback upstream. Each GUI matrix generated exactly two upstream requests for two distinct source texts, including cache prime.

| Platform | Release artifact | SHA-256 |
|---|---|---|
| macOS arm64 | Lingua_0.15.0_aarch64.dmg | 610719f9f6293a46585fb3e55bb34625dba2261b2d93d13a5c5c87da3e4f14ae |
| Windows x64 | Lingua_0.15.0_x64-setup.exe | 6441f3fb3b337beb0dfed1f32c279c43229d900be05768ab1e7c94b10512c463 |
| Linux amd64 | lingua-desktop_0.15.0_amd64.deb | 88846dc077e2f979ecb033b825a011808752e7f12c195320a642f7baa1f0b8f5 |

- macOS: DMG built (20.33 MiB), integrity verified, mounted read-only, copied app to isolated install location, ad-hoc signed test copy with isolated identity, real GUI translation/cache/history, same-version replacement/relaunch preserves history. Exit 0. Distribution signing and notarization were not performed.
- Windows: NSIS built (11.06 MiB, unsigned). Preflight found no existing Lingua installation/process. Actual silent install to dedicated directory, real WebView2 window in interactive Session 1, Server connection, cache and fresh translation, actual same-version reinstall and retained history, actual silent uninstall removed executable and registration. No /DELETEAPPDATA flag. Scheduled task and fixture connection closed; final task exit 0. Earlier test-driver log polling failed and interrupted connectivity; final run passed.
- Linux: Debian WSL2/WSLg Release build, DEB root permission issue fixed (0755), package contents and extracted build-info checked, APT simulation found dependency resolution satisfied, actual native GTK/WebKitGTK GUI from extracted package, replacement/relaunch retained history. Exit 0. No real system-wide dpkg installation or removal; Hyper-V Ubuntu unavailable. Package extraction and staged replacement are not equivalent to distribution-wide installation/upgrade certification.
- Evidence: ignored `.test-artifacts/translation-rc-20261201/{macos-release.log,macos-dmg-verify.log,mac-package-gui.log,linux-package-gui.log,windows-package-gui-verified.log}`. Windows and Linux packages remain on their authorized build host; no public publication. macOS ARM64 DMG under `lingua/desktop/src-tauri/target/release/bundle/dmg/`. No cross-version upgrade or rollback was performed; same-version replacement/reinstall verified only. No public Authenticode/Developer ID signing or notarization credential used.

## Sustained workload and race gate

- Existing Go vet and four package race-detector regression groups all passed. `go-race.log`.
- First 120-second sustained request run completed 268 iterations successfully, but FD baseline from cold warm-up rose from 57 to 76 and failed the original +16 threshold. Observed extra regular descriptors were primarily shared aih.db / aih.db-wal; Node host FDs remained 18. No leak conclusion from that run.
- Repeated after warming the same mixed concurrent workload: 270 measured iterations during 120 seconds, then 20 seconds idle; 390 upstream calls including warm-up; server and plugin host PIDs unchanged. Server FDs 80 → 74, Node FDs 19 → 19, RSS KiB server 86864 → 82288 and host 56672 → 54048. Exit 0. `soak-warmed.log`. Bounded stress/idle observation passed; not a multi-hour soak or proof against every leak.
- Final remote fetch succeeded. Divergence was 181 local-only / 172 remote-only at that point. Nonmutating merge-tree still reported 15 conflict paths across shared modules. No push, destructive history rewrite, production deploy or peer conflict resolution. `git-integration-preview.log`.

## RC disposition

Engineering and tested local-package gates pass in the above environments; public production release is not authorized as passed. Outstanding: shared main integration, distribution signing/notarization, cross-version upgrade and rollback with a known prior release, system-wide Linux install/remove and independent review. The commercial Provider and Firefox checks are explicitly excluded. No separate billing, metering or rate-limit subsystem added.
