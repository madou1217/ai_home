# Lingua — independent clients

This package is the new client implementation. The V2.0 reference is in ../docs/design/lingua-v2.html. Lingua connects to the standard inference API (/v1/models and /v1/chat/completions) with an ordinary API Key, never the management API. No historical client UI modules are imported.

## 图片翻译与 OCR

在「图片翻译」中打开文件、粘贴图片或拖入截图。AIH Recorder 也可以直接发送选区。打开图片后可以先校对原文，再使用已配置的翻译服务。OCR 默认在本机运行。

macOS 使用 Apple Vision，Windows 使用 Windows OCR 和系统安装的识别语言。Linux 使用 Tesseract，Debian 可安装 `tesseract-ocr-eng`、`tesseract-ocr-chi-sim`。桌面版的「多引擎核对」会列出每个可用引擎的转写、分歧和缺失组件。引擎一致只代表转写相同。

自定义的 Tesseract 语言模型可以放在本地应用数据目录的 `com.aihome.lingua/ocr/tessdata` 中。设置 `TESSDATA_PREFIX` 可优先指定模型目录。

可选的 RapidOCR 使用 Python 3.12 环境中的 `rapidocr-onnxruntime==1.4.4`。可将虚拟环境放在系统本地应用数据目录的 `com.aihome.lingua/ocr` 下，或设置 `LINGUA_RAPIDOCR_PYTHON` 指向其解释器。命令行 `lingua-desktop --ocr-report <图片> 自动检测 verify` 输出与界面相同的候选结果，`--import-png` 从标准输入接收 PNG 并打开工作台。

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

## Native single-instance lifecycle

Since 0.4.x, the desktop GUI uses a per-user OS file lock and authenticated loopback IPC. Equal/lower SemVer launches activate the owner and exit. Newer versions request a graceful handoff, wait for the owner lock to be released, restore window placement and the current text draft, and show the new window after rendering. Handoff text is temporary and does not include management credentials. Unresponsive owners fail closed; OCR CLI workers are exempt. Rust 1.89+ is required for native file locking. Pre-0.4 legacy binaries do not participate in this protocol and must be retired during migration. On macOS, an explicit version upgrade must execute the new binary or use open -n; Launch Services may otherwise reopen the running bundle.

Test: `cargo test --locked --manifest-path desktop/src-tauri/Cargo.toml instance::tests`.

## Selection translation and browser onboarding (0.5.0)

The dedicated 划词翻译 page owns all selection settings: trigger, target language, placement, source visibility, font size, auto-copy, browser context menu, delay and length. The browser extension installation/connection center links to this page rather than duplicating settings. In non-extension contexts these are a local profile; apply them in the actual extension using its configuration-code import. Profiles explicitly transfer supported preferences, site rules, glossary, theme and endpoint, never credentials or translation history. Existing credentials are retained only if the endpoint matches.

Native browser preparation detects installed Chrome, Edge and Firefox, extracts packaged resources to a stable app-owned directory, and requests opening its browser extension management page and folder. Chromium unpacked installation/reload still requires user confirmation; Firefox temporary installation expires on restart unless distributed as a signed add-on. No browser policies or profile files are modified. First extension install opens the options page. Use the clipboard profile import to apply settings in a single operation. Desktop cross-application translation currently requires explicit copying to the clipboard; system-wide automatic selection capture is not implemented.

Regression: `node tools/selection-regression.mjs` with Playwright and Chromium/Edge exercises the actual extension against a controlled local SSE fixture. Run `node build.mjs` before all native builds; the native executable embeds both dist/extension and dist/firefox.

## Native quick translation (0.6.0)

The native selection page registers Ctrl+Alt+Y through the OS global-hotkey service; shortcut failures never prevent the main workbench from opening. macOS reads the focused Accessibility selection only after explicit invocation and requires user-granted permission; Windows uses UI Automation TextPattern, excluding password controls; X11 reads the explicit primary selection. Wayland is intentionally clipboard-only. No synthetic copy or passive global selection monitor is used.

The pre-created quick window is a separate WebView driven by an in-memory Rust request state. It waits for a rendered presentation acknowledgement, cancels on close, supports retry/stop/partial text, and uses revision checks against stale callbacks. A first-response timeout, idle timeout and configurable total timeout bound native requests. The connection catalog uses a revision-aware refresh so a stale service cannot overwrite the newly configured connection. The selected text is not persisted; the main workbench receives data via explicit IPC. Native permissions and production model access must be verified per machine.

## Inference-only connection (0.8.0)

All clients now use the caller's ordinary API Key with the OpenAI-compatible model
catalog and streaming Chat Completions endpoints. Server-side settings/provider
mutation and control-plane credential inheritance have been removed. API model
selection is local, filtered by advertised text/Chat Completions capabilities;
the default uses the configured model or the first eligible catalog entry.
Translation prompts and glossary data are sent through standard inference,
with no automatic replay after a partially received stream. Desktop and Web
credentials are session-only; extension credentials use the new
linguaApiConnection storage record. The obsolete Lingua connection record is
retired without copying its credential. Re-enter an API Key after upgrading.
The extension stores no management credential. Profile import/export never
contains credentials. No server route, quota, or permission change is required.

## Typography (0.9.0)

The app uses the same variable Inter and Noto Sans SC faces as Launcher, with
locally packaged WOFF2 resources and their SIL OFL notices. The workbench,
native quick popup, extension settings and extension popup share typography.css.
The browser selection overlay uses app-private FontFace aliases and does not
change the host document's font family. No system-wide font installation or
network font service is required. UI text uses 13px, descriptions 12px, metadata
11px, section titles 16px and page titles 24px; the translation reading surface
uses 16px, with the quick translation result respecting the user font setting
(17px default). Weight and line height are defined centrally. Native caption
fonts remain OS-owned. Uncovered scripts (notably Hangul) use system fallback;
rasterization and native DPI scaling remain platform-specific.

## Runtime and visual build identity (0.10.0)

The native Tauri host uses WKWebView on macOS, WebView2 on Windows, and GTK3 /
WebKitGTK 4.1 on Linux. Launcher has a separate GTK4 host using WebKitGTK 6.0;
the two GTK ABIs cannot be substituted. The Windows installer configuration
explicitly enables the WebView2 bootstrapper. Linux Debian/Ubuntu packages
declare the WebKitGTK runtime dependencies; use apt install ./lingua-*.deb.
tools/package-linux.sh accepts an amd64 executable and output .deb path.
The current Linux build targets glibc 2.39+.
Use lingua-desktop --build-info to identify the exact embedded UI revision,
without creating a GUI or taking the instance lease.
design-tokens.css defines common spacing, corner, scrollbar and motion values,
including reduced/off overrides. The build injects the same tokens into the
browser selection shadow stylesheet, and computes build-info.json across all
source UI resources. Native caption controls are unchanged.

## Native icons (0.10.1)

The original Lingua artwork is unchanged. Windows embeds an ICO containing
16/24/32/48/64/128/256px alpha-aware frames and applies native small/large
window icons for the current DPI. Linux GTK windows register a full icon list
(16 through 512px); the Debian package installs matching hicolor assets and
uses the observed X11 WM_CLASS (Lingua-desktop). Native caption controls and
macOS artwork remain unchanged.
