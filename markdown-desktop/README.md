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

在「预览」中点击正文即可编辑。可以跨段拖选并删除，在段首按退格合并两段，按 ⌘Z 撤销。将指针移到段落、列表项、表格或代码块上，点左侧的删除按钮可一次移除整块。切换到「双栏」同时编辑源码与右边的实时预览。点击方框即可切换任务状态。正文右侧的短横线标出当前章节，点击可展开大纲并跳转。

在正文粘贴图片后，按一次退格即可删除。也可以点图片再按 Delete，或使用图片右上角的删除按钮。源码把内嵌图片收成带名称和大小的一格，点选即可整体剪切、复制或删除。撤销能恢复图片，保存或导出 Markdown 时会写入完整的图片数据。

新文档会自动保存在文档库。要保存成磁盘文件，点击「保存」选择位置，后续更改会自动写回。对已有文件使用「另存为」，可选独立副本或共享文件链接。Windows 在无法创建符号链接时会询问是否创建快捷方式。

侧栏「从示例新建」提供公式、图表、代码和表格等文档。「导出文档」支持 HTML、EPUB、TXT、Markdown，以及通过系统打印窗口存为 PDF。

本地文件采用 UTF-8 编码，支持 BOM 和 CRLF，单文件上限为 32 MiB。写回前会核对磁盘内容。遇到外部修改时，编辑器会保留草稿，可以重新打开原文件或另存为独立副本。

## 待办与需求

工作区名称下方可以切换「文档」和「待办」。在清单顶端输入事项后按回车，点击待办可以改名、引用文档或创建 AIH 需求。详情中的「复制待办链接」可粘贴到其他支持链接的工具，点开会返回创建它的桌面资料库或浏览器资料库。待办视图也可以全屏或独立开窗。

选中正文，点「关联待办」，可以使用选区新建待办，或选一项已有待办。勾选「在正文插入待办链接」会把选区变成可点击的 Markdown 链接。粘贴同一链接到第二篇文档，会为它建立反向引用。待办详情中的「添加引用」也能关联其他工作区的文档。文档改名或移动后，引用会跟随它的文档标识。

「创建 AIH 需求」允许修改标题、补充验收条件，再存入需求管理的「想法」。可以从待办进入看板，也可在需求详情返回来源待办。执行结束后待办继续等待审查，正式验收提交后自动勾选，正文链接也显示完成。网页订阅服务端事件，桌面端在前台定期获取状态，回到窗口时重新核对。断开服务期间可以继续写文档、管理本地待办，重新连接后再同步。

可以把其他工具导出的标准 Markdown 任务列表粘贴到录入框，预览后批量导入；在「复制 Markdown 清单」里复制当前工作区的任务标题与完成状态。文档原件仍可用其他 Markdown 编辑器打开。跨设备共享文件时，关联待办的资料存储在创建它的客户端。
