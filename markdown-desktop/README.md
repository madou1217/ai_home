# AIH Markdown

AIH Markdown 使用系统 WebView 加载随应用打包的编辑器。打开、编辑和保存本地 Markdown 可以离线完成；与 AI Home 的剪贴板、翻译和需求联动另需可用服务。

本说明按 2026-12-12 的当前实现重新整理。本轮没有重新执行每个平台的全部编辑、保存、导出与文件关联验收；构建命令和已有入口不等于全部业务已通过。

## 打开与编辑

安装桌面客户端后，在终端打开真实文档路径：

```sh
aih md README.md
aih md ~/notes/周报.md README.md
```

也可以使用应用的打开文件入口、系统「打开方式」，或复制绝对路径后在编辑器确认打开。macOS 使用 ⌘O，Windows / Linux 使用 Ctrl+O。应用不在默认位置时，用 `AIH_MARKDOWN_APP` 指定实际应用或可执行文件路径。

预览允许直接编辑正文；双栏模式同时显示源码与预览。任务框可切换状态，支持图片粘贴、撤销与块级操作。修改后先保存，再检查磁盘文件；正在编辑外部文件时，仍需留意其他应用的写入。

本地文件使用 UTF-8，支持 BOM、CRLF，单文件上限 32 MiB。写回前核对磁盘内容；发生外部修改时保留草稿，由用户选择重新打开或另存副本。

## 工作区、资料库与历史

工作区组织文档和待办，可以创建、切换与重命名。移动工作区归属不会自动移动磁盘文件。

在应用内创建或保存的文档进入文档库；外部打开的路径进入打开历史。独立窗口有各自的当前文档和工作区。Windows 共享文件链接受符号链接权限影响，无法创建时会提供快捷方式选项。

新文档先保存在资料库；需要磁盘文件时点击保存并选择路径。后续对已绑定文件的编辑会写回；保留独立备份时使用另存为。

## 预览与导出

编辑器提供公式、流程图、代码、表格和原始 HTML 块预览。HTML 样式限制在块内，图片和本地样式按文档位置解析；脚本、表单、iframe、事件处理器及远程样式表不会执行。缺失资源会显示占位内容。网站中的可运行 JavaScript 演示需要在浏览器打开，不能假定会在 Markdown 安全预览中运行。

流程图提供缩放、适应窗口、复制源码和全屏入口。导出入口包括 Markdown、HTML、EPUB、TXT，以及通过系统打印存为 PDF；目标格式、外部资源和具体系统打印结果需分别核对。

## 待办与 AIH 需求

本地待办可以引用文档、关联选区和创建 AIH 需求。需求创建后进入服务端需求管理；执行结束仍需正式验收才视为完成。断开服务时，本地编辑与待办可继续，联动状态在重新连接后核对。

待办链接与资料库有来源身份。复制文档到另一设备不会自动带上创建端的所有本地待办数据；磁盘 Markdown 与客户端资料库的共享范围需分别判断。

## 在目标系统构建

准备 Rust、Node.js、pnpm 与目标系统的 [Tauri 2 构建依赖](https://v2.tauri.app/start/prerequisites/)。先在仓库根目录：

```sh
pnpm --dir web install
cargo install tauri-cli --version "^2" --locked
cd markdown-desktop
```

| 系统 | 命令 | 输出目录 |
| --- | --- | --- |
| macOS | `cargo tauri build --bundles app` | `src-tauri/target/release/bundle/macos/` |
| Windows | `cargo tauri build --bundles nsis` | `src-tauri/target/release/bundle/nsis/` |
| Linux | `cargo tauri build --bundles deb,appimage` | `src-tauri/target/release/bundle/deb/`、`src-tauri/target/release/bundle/appimage/` |

macOS 使用 WKWebView，Windows 使用 WebView2，Linux 使用 WebKitGTK。构建先生成共享编辑器再嵌入应用，依赖和权限以实际目标系统为准。

[写作与翻译指南](../docs/guides/writing.md) · [文档目录](../docs/README.md) · [重写前说明](https://github.com/madou1217/ai_home/blob/ca6bc747dbc33b67f1cafbdb89d4feca3f9e6429/markdown-desktop/README.md)
