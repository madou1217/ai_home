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

## 从复制的路径开始写作

复制一份 Markdown 文件的绝对路径，然后打开或切回 AIH Markdown。点击编辑区出现的「打开剪贴板中的 文件名」并确认打开。也可以按 ⌘K 输入路径，或按 ⌘O 从文件选择器打开。Windows 和 Linux 使用 Ctrl 替代 ⌘。

macOS 也可以在终端直接打开刚复制的文件路径。

```sh
open -a "AIH Markdown" "$(pbpaste)"
```

在系统文件管理器中，可用「打开方式 → AIH Markdown」打开 `.md`、`.markdown`、`.mdown` 和 `.mkd`。Linux 可执行 `aih-markdown "/path/to/文档.md"`，Windows 可将完整路径传给 `aih-markdown.exe`。

## 工作区和窗口

- 点左上角当前工作区的名称即可创建、切换或重命名工作区。新建的文档归入当前工作区，旧版本的文档保留在「个人工作区」。
- 在文档库搜索文件名或路径，点击结果继续写作。要把当前文档归入另一个工作区，点击工作区名称，选择「移动当前文档」。磁盘上的文件仍在原位置。
- 点右上角「新窗口打开」或按 ⌘⇧N，让当前文档在独立窗口打开。每个窗口可以单独选文档、切工作区和全屏。再次从系统打开其他 Markdown 文件也会得到独立窗口。

## 编辑、保存和导出

在「写作」视图点击正文编辑，或切换到「双栏」同时编辑源码与右边的实时预览。点击方框即可切换任务状态。正文右侧的短横线标出当前章节，点击可展开大纲并跳转。

新文档会自动保存在文档库。要保存成磁盘文件，点击「保存」选择位置，后续更改会自动写回。对已有文件使用「另存为」，可选独立副本或共享文件链接。Windows 在无法创建符号链接时会询问是否创建快捷方式。

侧栏「从示例新建」提供公式、图表、代码和表格等文档。「导出文档」支持 HTML、EPUB、TXT、Markdown，以及通过系统打印窗口存为 PDF。

本地文件采用 UTF-8 编码，支持 BOM 和 CRLF，单文件上限为 32 MiB。写回前会核对磁盘内容。遇到外部修改时，编辑器会保留草稿，可以重新打开原文件或另存为独立副本。
