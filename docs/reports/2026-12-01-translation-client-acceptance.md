# Translation client migration acceptance — 2026-12-01

## Scope

Release-owned Provider migration (3fc76824), latest rebuilt WebUI and Lingua resources, and standalone IPC separation. The acceptance environment used an isolated AIH data root, synthetic credentials and a loopback upstream. No production routes, credentials or service processes were changed.

## Executed acceptance

- WebUI production build: passed.
- Lingua Web/Desktop/Chromium MV3/Firefox resource build: passed.
- Actual Microsoft Edge browser and actual isolated AIH Server + Plugin Host: 27/27 checks, zero page JavaScript errors. All seven Studio Provider panels displayed existing secret-configured state without returning the Key, and release plugin identity. Studio made a successful uncached translation via the original Provider ID. Web Lingua reused WebUI authorization and shared cached translation after page refresh without credential re-entry. Real MV3 Worker and content script inserted translated DOM, restored original HTML, translated after reload, and retained the extension connection.
- Browser matrix made exactly two loopback upstream requests for two distinct source texts; repeated equivalent client requests reused cached results. This is not a commercial Provider availability or quality check.
- Native Go Desktop Executor with actual Node Plugin Host: translated successfully, then hit local persistent cache. Simultaneous Server and native plugin runtimes on one data root used separate IPC addresses; Server successfully issued a fresh request after native runtime closed.
- macOS Tauri debug build (`cargo build --locked`) passed. Binary build-info and generated desktop resources both reported version 0.15.0 and UI revision 8046c76e1c96746d.
- Existing Go regression groups: translation, pluginhost, desktoptranslation and webuitranslationapi passed; AIH Server build passed.

## Fixes from acceptance

- Corrected stale UI descriptions that restricted non-streaming engines to batch-only use. Capabilities are declared by each plugin.
- Standalone desktop Plugin Host receives a private IPC path rather than sharing the server's socket; subsequent host generations use distinct IPC addresses even with an explicitly supplied socket path.

## Evidence and limitations

Evidence under ignored `.test-artifacts/translation-migration-20261201/`: client-acceptance.json, studio-provider-settings.png, studio-translation.png, web-lingua-cache.png, extension-page-translated.png, web-build-final.log, desktop-build.log, ad-hoc client/native acceptance scripts. Browser and native executor checks used real processes and actual HTTP/RPC traffic, not mocked UI or mocked Plugin Host. Initial browser checks encountered test-driver tab-navigation issues; final run 27/27 after selecting the actual tab controls.

Native GUI translation interactions in macOS/Windows/Linux and Firefox runtime were not rerun in this round; macOS build and native executor are separate evidence, not a GUI pass. No commercial Provider credentials or paid calls were used. No independent reviewer was invoked; local scoped review and actual execution were used. No new committed unit-test cases.

- Additional Swift Helper full-app protocol-only attempt: timed out at 90 seconds during native compilation; not counted as a pass. Existing native executor and Tauri build results remain separate.

## Native GUI and Swift Helper follow-up

- Rebuilt AIH Server from current main and ran real Swift Helper `__desktop-translation --protocol-only` with an isolated data directory and a 300s compiler deadline. Exit 0. This supersedes the earlier 90s compilation timeout; it is protocol-only evidence, not a Swift UI translation test.
- Actual macOS Tauri GUI: copied the rebuilt debug binary into a separately signed acceptance bundle, used an isolated HOME and distinct bundle identity, operated the real window via Accessibility and PID-targeted keyboard input. Connected using synthetic master API credentials to an isolated AIH Server. Verified server route discovery, translation and shared persistent cache hit, uncached new source, repeated source cache hit, and native history rendering. Exactly two loopback upstream requests for two source texts, including the server cache prime. Exit 0. Earlier AX URL writes did not stick; final run verified the isolated endpoint before submitting.
- Evidence: `.test-artifacts/translation-migration-20261201/native-final/{swift-helper.log,gui-translated-ax.txt,gui-history-ax.txt,gui.py,gui-server.py}`. Firefox runtime excluded from acceptance at user request.
- Windows/Linux latest native GUI translation has not been verified in this session: their previous GUI evidence predates the migration, and the existing jump-host probe did not yet return a usable connection. No guest authentication bypass or system configuration changes. Commercial Provider online availability/translation quality remains unverified: all upstreams in this acceptance were loopback protocol fixtures, no paid commercial calls. No independent reviewer invoked.

## Windows and Linux native GUI acceptance — follow-up

Both latest native builds report Lingua 0.15.0 / UI revision 8046c76e1c96746d, matching the macOS acceptance. Actual Windows x64 build SHA-256: 174542fc64feb61a5bf32457a8fae438e2efecf3d8df94b756cdb994328f55a3. Actual Linux x86_64 build SHA-256: ee5964aa9ef9ca4d224b76a9b29aa32bef603da67bddeee42f5cee07d5047eff.

- Windows: rebuilt on the Windows host with existing MSVC, SDK and Rust toolchain; actual WebView2 GUI in interactive console Session 1. UI Automation plus foreground/geometry-checked input verified real server connection, shared cache hit, uncached translation, repeat cache hit and history. Test task result 0; isolated fixture run exit 0. Exactly two upstream requests for two distinct texts, including the server cache prime.
- Linux: rebuilt in Debian x86_64 WSL2 with GTK3/WebKitGTK 4.1; actual WSLg native window on X11 display :0, AT-SPI and focus-checked input. Verified real server connection, shared cache hit, uncached translation, repeat cache hit and history. Fixture run exit 0; exactly two upstream requests for two distinct texts, including the server cache prime.
- Initial automation attempts failed due to build asset omissions, PowerShell script encoding, window focus or input delivery. The final runs used complete embedded assets and corrected automation; no production business-code changes were necessary. Windows and Linux each used an isolated actual AIH Server and Node Plugin Host, synthetic credentials and loopback protocol fixtures via private SSH forwarding. Linux used a loopback HTTP relay to the Windows-side tunnel. No commercial API charges.
- Evidence scripts under ignored `.test-artifacts/translation-migration-20261201/native-final/`: windows-uia.ps1, windows-uia-run.py, windows-uia-server.py, linux-atspi.c, linux-gui.py, linux-gui-run.py, linux-gui-server.py. Windows UIA log in the test directory on Windows host; Linux accessibility history in the isolated Linux build directory. No production service deployed. Windows and Linux GUI translation acceptance is now PASS for those tested environments. Ubuntu Hyper-V guest authentication was unavailable, so it was not tested; do not equate WSLg results with all Linux distributions or Windows versions. Firefox remains excluded by request. Commercial Provider online availability and quality remain outside this fixture acceptance. No independent reviewer invoked.
