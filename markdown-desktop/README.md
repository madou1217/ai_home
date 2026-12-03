# AIH Markdown 桌面版

AIH Markdown 使用系统 WebView 加载随应用打包的编辑器。打开、编辑、保存本机 Markdown 可离线使用。剪贴板历史、翻译和启动器与本机 AIH 服务联动。

## 构建

在目标操作系统安装 Rust、Node.js 和 pnpm，并准备该系统的 [Tauri 构建环境](https://v2.tauri.app/start/prerequisites/)。在仓库根目录执行以下命令。

```sh
pnpm --dir web install
cargo install tauri-cli --version "^2" --locked
cd markdown-desktop
```

| 构建系统 | 命令 | 产物目录 |
| --- | --- | --- |
| macOS | `cargo tauri build --bundles app` | `src-tauri/target/release/bundle/macos/AIH Markdown.app` |
| Windows | `cargo tauri build --bundles nsis` | `src-tauri/target/release/bundle/nsis/` |
| Linux | `cargo tauri build --bundles deb,appimage` | `src-tauri/target/release/bundle/deb/`、`src-tauri/target/release/bundle/appimage/` |

构建会先运行共享编辑器的 Vite 构建，再将前端资源嵌入可执行文件。macOS 使用 WKWebView，Windows 使用 WebView2，Linux 使用 WebKitGTK。

## 打开文件

- 点侧栏「打开文件」，或按 ⌘O（Windows / Linux 为 Ctrl+O）选择 Markdown 文件。右上角「保存」写回当前文件，「另存为」可以保存副本。
- 已复制绝对路径时，按 ⌘K（Windows / Linux 为 Ctrl+K），粘贴路径并回车，然后在系统对话框点「打开文件」。也可点侧栏「粘贴路径」。
- 在「写作」视图点击正文即可编辑，「双栏」同时显示源码与可编辑预览，可拖动分隔线调节比例。右上角可全屏，也可在独立新窗口打开当前文档。
- 在系统文件管理器中右击 Markdown 文件，选择「打开方式」中的 AIH Markdown。应用声明支持 `.md`、`.markdown`、`.mdown` 和 `.mkd`。安装程序由系统决定何时刷新关联。
- 从命令行打开时将文件路径作为参数。例如在 macOS 上执行 `open -a "AIH Markdown" "/path/to/文档.md"`，在 Linux 上执行 `aih-markdown "/path/to/文档.md"`，在 Windows 上将完整路径传给 `aih-markdown.exe`。

文件采用 UTF-8 编码，支持带 BOM 和 CRLF 的文档，单文件上限为 32 MiB。再次保存前会核对磁盘内容；若原文件已在其他窗口或程序中改动，请重新打开或另存为。
