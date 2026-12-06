# A08 · 从 Windows cmd 和 PowerShell 运行 aih ssh

Windows 11 的普通用户从 cmd 和 Windows PowerShell 5.1 启动同一份 `aih.exe`，分别访问 Windows 自身和已登记的 Ubuntu Desktop。四条路径都在远端读取了带空格的中文文件名，返回同一 Git blob ID，退出 0。用 cmd 或 PowerShell 的字面参数语法时，两个目标都逐字节收到了全部八个参数，并将远端程序的退出码 23 传回本机。

## 客户端和已登记身份

客户端取自干净提交 `c0ed1b3b354bb320c5b35ec66cce0698007004ed`，Go 1.27.4，Windows amd64。Windows 与构建端计算出的可执行文件 SHA-256 均为 `cc29728337a319555f6c47d1fcb402e8b84f5d1609cae3d34afac803c305c142`。发起进程的完整性 SID 为 `S-1-16-8192`（Medium），管理员角色为假。客户端使用系统自带的 OpenSSH 9.5p2，PowerShell 版本为 `5.1.26100.10068`。

| Windows 发往 | 使用的 SSH 身份与远端入口 |
| --- | --- |
| `madou@127.0.0.1:22` | Windows 上已有的 RSA 身份在目标既有授权中。本机 `known_hosts` 的三枚主机指纹与目标主机公钥一致。远端为 Windows 原生程序，使用 `aih ssh --windows-argv`。 |
| `book-mac` | Windows 已有别名指向 `model@192.168.3.8:22`。经原登记连接独立核对，该机为 Ubuntu Desktop，其三枚主机指纹均与 Windows 的 `known_hosts` 一致。使用 Windows 已有的 Ed25519 身份和 `aih ssh` 默认 POSIX 参数模式。 |

所有产品调用都启用了 `BatchMode=yes`、`StrictHostKeyChecking=yes`、`UpdateHostKeys=no` 和 `IdentitiesOnly=yes`。Windows SSH agent 当时已停止，WSL 没有运行的发行版。传入 Windows 的内容限于本次客户端、验收程序和私有输入文件。

## 文件、参数与退出码

两个目标各持有同一份 67 字节的 `原生 项目/报告 雪.txt`。两端独立运行 `git hash-object --no-filters -- <文件>`，与 Mac 按 Git blob 格式计算出的 `240542ca1fae565f0de1b64c31ab9edbe185395c` 一致。文件 SHA-256 为 `6ee3841f463f4410454bc00b3d9dcb8e064496830ee4a47b25eea4e9884d8744`。

| 发起 shell | Windows 目标 | Ubuntu 目标 |
| --- | --- | --- |
| cmd | Git 退出 0，八个参数一致，子进程退出 23 | Git 退出 0，八个参数一致，子进程退出 23 |
| Windows PowerShell 5.1 | 普通调用 Git 退出 0，使用 `--%` 时八个参数一致，子进程退出 23 | 普通调用 Git 退出 0，使用 `--%` 时八个参数一致，子进程退出 23 |

参数包含 `雪 · λ`、空字符串、内嵌双引号、带空格且以反斜杠结尾的 Windows 路径、单引号和方括号。远端 Windows 使用 Node，Ubuntu 使用 Python，分别将实际收到的每个参数转为 UTF-8 十六进制。在 PowerShell 5.1 用 `@数组` 直接调用原生程序时，这组输入只留下七项，空参数消失，内嵌双引号和相邻路径的边界改变。本机直接调用同一 Node 程序也逐字节得到这七项。需要保留这类字面参数时，可在 PowerShell 5.1 将 `--%` 放在 `aih.exe` 与 `ssh` 之间。普通带空格的中文路径已通过默认调用。

## 控制台与证据

首轮用隐藏进程、匿名管道捕获输出，并立即关闭标准输入。cmd 发起的第一次 Git 调用在 17 秒内未完成。直接执行系统 `ssh.exe` 的单独试验也出现了超时。50 秒窗口中，系统 SSH 日志已记录密钥获准、远端命令执行，其标准输出中有正确的远端用户名，客户端仍未自行退出。保持真实 Windows 终端的输入连接时，系统 SSH 于 0.86 秒返回用户名并退出 0。上表的普通用户调用沿用 shell 的原生输出重定向，将结果写到私有文件，四次 Git 调用均在 0.41 至 1.31 秒内正常结束。

收尾时，Windows 和 Ubuntu 分别重算了原文件 SHA-256 与 Git blob ID，结果均与运行前一致。两处私有目录均已移除。Windows 正式服务仍由 PID 6272 监听 9527，健康请求返回 HTTP 200。

原始回执位于 `.test-artifacts/r01-r18-windows-ssh-client/`。`windows-cli-build.json` 记录构建和传输摘要，`native-ground-truth.json` 记录两个目标的独立文件摘要，`full-shell-roundtrip.json` 和 `argv-and-git-summary.json` 保留十次产品调用和两次本地对照的实际输出。匿名管道和终端对照见 `long-self-n.json`、`long-book.json`、`registered-native-console-open-input.json`。[Mac 发起的四平台 SSH 实测](./2026-12-07-ssh-directory-browser.md)
