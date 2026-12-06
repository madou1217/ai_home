# SSH 目录选择与 Windows 原生参数（A08）

2026-12-07，使用 AIH WebUI 已登记的 Local Mac、Windows - MeaDeo、Ubuntu MacBook 和 AWS，分别读取实际磁盘上的同一份临时文件。四台机器通过既有 Agent 或文件密钥认证，目录浏览使用已经登记的主机指纹。服务及浏览器验收使用独立 AIH Home。

## 桌面和移动目录选择器

原版 Windows 浏览接口返回 HTTP 200，但中文和希腊字母变成了替换字符。从 `C:/Users` 返回上级时，接口给出 `C:`，下一次请求返回 HTTP 500。修复版以 UTF-8 返回 Windows 家目录和目录项，盘符根统一为 `C:\`。桌面与移动端共享逐级生成的面包屑。`C:`、`C:/`、`C:\` 三种输入均可到达同一盘符根。

四台主机的目录中都存在 `项目 α O'Brien [1]`、`财务 O'Brien [3].txt` 和 `内层 β`。完整接口与目录选择视图在两级目录上逐项返回相同子目录和父路径。Chrome 158 在 1440×920 桌面和 390×844 触屏视口各完成 13 次真实 Windows 浏览请求。两次都从用户家目录回到盘符根，逐项打开中文目录，使用上级与中间面包屑折返，最后将完整绝对路径写回创建工作空间表单。移动端使用 Chrome 触屏模拟。目录弹窗与抽屉在两种尺寸下均通过实际截图和样式检查。

Windows 临时目录含 635 个目录、478 个文件时，旧的完整列举曾耗时 15.016 秒并超时。另一次同目录完整列举在 1.905 秒完成。现场计时中，读取 1,114 项的 `LinkType` 一次用了 14.966 秒。`?view=directories` 让 PowerShell 在文件系统提供程序中先筛选目录，仅对目录重解析点查询链接类型。已合并版本三次返回 635 至 636 个目录，耗时 1.550、1.643、1.485 秒。未指定该视图的 API 仍返回完整元数据。在真实 NTFS 普通目录、junction 以及同一文件的两个硬链接上，完整接口返回的类型、大小和修改时间与旧结果逐项一致，选择器只列出普通目录。

## 原生 Windows 可执行文件

从 Mac 运行下面的命令可向 Windows 原生程序传递文件路径。`--windows-argv` 放在 SSH 的目标和 `--` 分隔符之前。

```sh
aih ssh --windows-argv user@windows-host -- git hash-object -- "C:\My Project\notes.txt"
```

`--` 后的 `--help` 传给远端程序。Windows PowerShell 负责启动原生进程，文件名与参数通过数据字段传递。命令以调用者现有身份运行，继承 SSH 的标准流及退出码。编码后的 Windows 命令超过 8,191 个字符时，客户端会在建连前提示改用标准输入或文件。

原版在 Windows 上读取同一文件时 Git 退出 128。修复后四个目标的 Git 均返回 `7c01422e48b2e01e19b3c7a4b90c90e51b352206`。Windows 分别由真实 `cmd.exe` 和 Windows PowerShell 执行同一条生成的命令，两者都读回该摘要。Windows 原生 Node 逐项收到了含空串、Unicode、引号、末尾反斜杠和 `--help` 的 9 个参数。Git 通过标准输入读取了 4,352 个包含任意字节的数据，摘要与本机独立计算一致。另一次子进程退出 23，客户端保留了 23。

## 版本与证据

源提交为 `7d499e5b9`（Windows 原生参数）、`e0a36e74a`（Unicode 与盘符导航）及 `c0ed1b3b3`（目录选择视图）。从最后一个干净提交独立构建的 CLI 和 Server 均记录 `vcs.modified=false`。该提交的 GitHub go-tests、provider-contract 和 web-build 均成功。三个相关 Go 包、`go vet`、Web 生产构建和 `max setup` 后的全量 TypeScript 检查通过。

本机证据目录为 `.test-artifacts/r01-r18-ssh-browse/`。`landed-build.json` 记录源码归档与二进制摘要，`*-landed-view.json` 和 `*-landed-cli.json` 保存四机结果，`windows-shell-entry-matrix.json` 保存两种解释器回执，`desktop-picker-browser.json`、`mobile-picker-browser.json` 及同名视图截图记录逐步操作。`windows-temp-original-listing.json`、`windows-temp-repeat-listing.json`、`windows-temp-landed.json` 分别记录超时、旧路径复测与已合并版本。传输握手偶发超时另行观察。

四台目标上的临时文件已经逐项核对内容并清理。三个已启动的隔离 Server 正常退出，A08 工作树在确认没有打开文件和独有提交后已移除。清理回执见同目录的 `*-fixture-cleanup.json` 和 `worktree-cleanup.json`。
