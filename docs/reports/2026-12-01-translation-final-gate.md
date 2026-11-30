# Lingua 0.15.0 final gate — 2026-12-01

Scope: freeze existing translation infrastructure. Commercial Provider live calls, Firefox and public code-signing/notarization are excluded from this internal RC gate. All upstream requests used synthetic credentials and local protocol fixtures, not paid commercial calls.

## Reproducible baseline

Detached worktree at 62dc473ba65675a7032a4f82b58a33f88e9fc109, excluding concurrent working-copy changes. AIH Server and CLI rebuilt from that tree. Existing Node dependencies reused; the first missing-dependency run failed and the rerun passed. Web production build reused the matching Web package manifest and existing locally installed pnpm dependencies/lockfile. No product-source modification was required in this pass.

## P0 final regression

- Go vet and four existing race-detector groups passed: translation, pluginhost, desktoptranslation, webuitranslationapi. Server and CLI builds, WebUI production build and Lingua resource generation passed. Evidence: go-race-final.log, web-final.log.
- Seven release Provider migrations, exact old KV preservation, secret redaction, plugin lifecycle/owner isolation and shared persistent cache across restart: passed. Eight fault-injection scenarios passed: 429 fallback, partial SSE no replay, 12-way identical-request coalescing, unauthorized cached result denial, actual upstream cancellation, corrupt-cache fail-open, host crash recovery and 40 sequential calls. Evidence: migration-final.log, fault-final.log.
- Actual browser Studio, Web Lingua and Chromium MV3 extension: 27/27 checks, zero page JavaScript errors, two upstream requests for two distinct inputs, exit 0. Evidence: client-final.log, client-acceptance.json, screenshots.
- Windows x64 Release GUI with rebuilt Server: connection, shared cache, new translation, repeated cache and history passed. Actual UI Automation console session; two upstream requests; task and fixture exit 0. Evidence: windows-final.log.
- macOS ARM64 Release GUI with rebuilt Server: connection, shared cache, new translation, repeat cache, history all passed; two upstream requests. Outer harness returned 1 after functional assertions solely because an isolated Homebrew temporary cache directory was still being written during deletion. Subsequent bounded cleanup verified the temporary root no longer exists. Evidence: mac-final.log. Do not represent the original harness exit as zero.
- Linux Debian x86_64: actual 0.14.0 DEB executable -> 0.15.0 DEB executable -> 0.14.0 in an isolated install/data root. Old, upgraded and rolled-back GTK/WebKitGTK applications each translated and displayed appropriate history, using the rebuilt Server. Shared WSLg initially failed on input/display initialization. Independent authenticated Xvfb on a private mount namespace with private X11 socket directory resolved it; application ran as unprivileged user. No shared X11 directory permission change, and the private display was torn down. Four upstream requests including server cache prime; exit 0. Evidence: linux-private-cross-version.log, linux-private-x11.sh, linux-private-gui.py. This closes the previously open Linux full cross-version rollback GUI gate. Earlier macOS and Windows cross-version and Linux system installation/removal evidence remains valid for those tested artifacts.

## P0 security review

Reviewed data-plane versus management authorization, provider-owner configuration storage, release identity reservation, generation/lease lifecycle, endpoint validation, response bounds and cancellation, and credential/permission-scoped caching. Actual isolated HTTP checks confirmed unauthorized management configuration read/write/cache clear rejected, public data-plane management routes unavailable, unsupported endpoint scheme/userinfo/query/fragment rejected, original KV unchanged, cache unchanged. Existing migration/fault evidence also covers redaction, plugin credential non-inheritance and unauthorized cache denial. Evidence: security-boundary.log.

Existing Plugin Host is a trusted plugin execution environment, not an OS sandbox for hostile arbitrary JavaScript. This is a local self-review with actual boundary tests, not independent approval or penetration testing. No independent reviewer available; that gate remains open.

## P1 stability

Warmed mixed workload, 180 seconds sustained request phase plus 20 seconds idle observation. 413 measured iterations; 533 upstream requests including prewarm. No failed translation assertions or process replacement. Server FDs 71 -> 65, Node FDs 19 -> 19; Server RSS KiB 94480 -> 94928, Node RSS KiB 65744 -> 66624. Exit 0. Evidence: soak-final.log. Bounded final stress gate passed, but this is NOT the proposed 1–2-hour soak; that duration remains unverified.

## Disposition

Linux rollback closed; final functional matrix and bounded stability passed for tested versions/environments. No further feature expansion or refactor recommended. Internal RC can be frozen as a candidate with independent review and multi-hour soak explicitly outstanding; public distribution signing and commercial interfaces remain separate. No production deployment or signing; no forced Git operations. Evidence under ignored .test-artifacts/translation-final-20261201/. Other simultaneous changes are not covered by this baseline.
