# Lingua — independent clients

This package is the new client implementation. The V2.0 reference is in ../docs/design/lingua-v2.html. The only existing AI Home dependency is the server translation API under /v0/webui/translation/. No historical client UI modules are imported.

## Build and open
```sh
cd lingua
node build.mjs --publish-web
# macOS local debug application
CARGO_HTTP_PROXY='' npx --yes @tauri-apps/cli@2 build --debug --bundles app
```

- Web: http://127.0.0.1:9527/ui/lingua/index.html when AI Home is running.
- Chrome/Edge: enable developer mode on the browser extension page, then load the unpacked dist/extension directory.
- Firefox: load dist/firefox/manifest.json as a temporary add-on via about:debugging.
- Desktop: desktop/src-tauri/target/debug/bundle/macos/Lingua.app on macOS 13 or newer (Apple Silicon build verified).
- Windows x64: dist/windows/lingua-desktop.exe (local debug binary, no production signing). Reproduce with tools/build-windows.ps1 and verified MSVC/SDK inputs. Linux x64: dist/linux/lingua-desktop (debug binary built on Ubuntu 26.04 with isolated GTK/WebKitGTK dependencies). tools/build-linux.sh checks Tauri 2 prerequisites without using sudo.

Connect each client to the AI Home server with its management credential. Remote connections require HTTPS; loopback may use HTTP. Manually entered Web/Desktop credentials are session-only. Browser extension credentials are held in extension-local storage, not sync storage or exported configuration.

## Current verification and limitations
- Web: HTTP 200 from the running server and real browser navigation through all nine top-level pages. Unauthenticated calls correctly prompt for configuration.
- macOS ARM64: cargo check, cargo build, Tauri debug app bundle, local ad-hoc signature verification, process startup passed.
- Chrome/Edge and Firefox directories have been generated; full installation and feature verification are separate from building.
- Authenticated Web translation, cancellation, history recording and macOS native Vision OCR have been exercised against real data. Windows x64 compiled; Windows 10 guest startup and initial rendering verified; Linux x64 compilation and Ubuntu Desktop guest startup/render verified; full Windows/Linux interaction and visual regression remain open.
- PDF/DOCX layout parsing, OS-level global shortcuts, autostart/tray, and certain advanced extension settings are not yet implemented; they must not be treated as complete. Browser text-document input supports TXT, Markdown, SRT and CSV; macOS OCR uses Apple Vision in a bounded worker process; Windows/Linux use installed Tesseract with available language packs.
- Web/Desktop extension preferences are transferred via export/import rather than an automatic cross-client storage bridge.
