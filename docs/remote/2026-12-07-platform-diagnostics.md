# J02 / J06 · 五环境角色与指定 Home 的服务诊断

12 月 7 日，macOS、AWS Linux 和 Windows 11 的普通用户均通过 `aih doctor` 区分了空 Home、正在运行的私有服务和停止后的 Home。三机默认服务在验收前后均于 9527 返回 HTTP 200，使用其实际 Home 运行诊断时，三机都返回了物理服务的正确 PID。

## 服务身份和启动参数

基线 `a76650135` 把运行记录的 `version` 读作字符串。Go Server 发布的实际值是数字 `1`，表示记录格式。macOS 上，私有服务的健康端口为 57910、PID 为 8709。旧 CLI 在空 Home、私有服务运行和私有服务已停止这三种状态下，都报告 9527 上的服务通过，PID 均为 0。

修复后，`server.reachability` 优先使用所选 Home 的运行记录。检查 `/healthz` 返回了 AIH 服务的健康答复，再次读取记录并比对目录、PID 和操作系统提供的进程启动标记。安装收据中的二进制摘要与记录一致时，可以采用该收据的发行版本。仅凭端口返回 200 或缺少身份字段的旧记录，结果为 `warn`。Go Server 发布的记录格式保持版本 1；新 CLI 在原版 Server 的私有端口 60005 识别出 PID 13843。

| 真实运行环境 | 空 Home（9527 返回 200） | 私有服务运行，端口 / PID | 正常停止后的配置端口 | 用日常 Home 验证 9527 |
| --- | --- | --- | --- | --- |
| Mac mini M4，UID 501 | `warn` | IPv4 60265 / 14567，IPv6 60288 / 14636，均 `pass` | 60266、60289，均 `warn` | `pass`，PID 94255 |
| AWS Ubuntu ARM64，UID 1000 | `warn` | IPv4 52295 / 2960918，IPv6 56737 / 2960986，均 `pass` | 55171、43009，均 `warn` | `pass`，PID 1923290 |
| Windows 11 x64，Medium、非管理员 | `warn` | IPv4 7255 / 38664，`pass` | 7256，`warn` | `pass`，PID 6272 |

三台机器的私有 Home 里都保存了一个与命令行不同的端口。服务运行时，诊断给出实际监听地址和 `endpointSource=runtime`。停止后，专属进程退出 0，运行记录已清理，诊断改查配置端口，结果为 `endpointSource=configuration`。Windows 的专属实例通过自身的关闭端点返回 202。Mac 与 Linux 通过指向同一私有 Home 的目录软链接执行诊断，也取得同一个 PID。

当前 Go 守护进程支持回环监听。Mac 显式传入 `--host 0.0.0.0`、`--host ::` 和该机实际网卡地址时，三次均退出 1，并输出“当前 Go Server 只允许监听 loopback 地址”。把相同地址仅作为历史配置保存并正常启动，三次实际监听均为 127.0.0.1，CLI 验证通过。没有运行记录时，诊断将 IPv4 和 IPv6 通配配置分别映射到 127.0.0.1、::1；专用网卡地址仅给出范围说明。

## 平台能力和实际工作区角色

| 环境 | 12 月 6 日原始 `doctor` 通过 / 告警 / 失败 | 已在真实机器完成的操作 |
| --- | --- | --- |
| macOS arm64 / APFS | 9 / 3 / 0 | Mac 权威目录与 AWS FUSE 互读互写。Mac 诊断记录 `sandbox-exec` 可用、FUSE 后端为 `none`。 |
| AWS Linux arm64 | 8 / 4 / 0 | 原生 `/dev/fuse`、`fusermount3`、`bwrap` 可用；完成远端权威目录的挂载、写入和 Watch。 |
| Ubuntu Desktop x86_64 / ext4 | 10 / 2 / 0 | 权威端接受 AWS FUSE 写回，端点和挂载侧独立 SHA-256 相同。 |
| Windows 11 x64 / NTFS | 10 / 2 / 0 | NTFS 权威端接受 AWS FUSE 连续十次原子替换，落盘摘要吻合；Windows Watch 送达 AWS。 |
| Windows 上的 WSL2 Debian x86_64 / ext4 | 8 / 4 / 0 | WSL2 权威端与 AWS FUSE 双向读写，双方核对 SHA-256，并收到 inotify 事件。 |

12 月 6 日的计数保留了当时的服务检查实现。12 月 7 日，在同一台 Windows 上，WinFsp 正在运行，受限普通用户执行 `sc.exe query WinFsp.Launcher` 返回 5（访问被拒绝）。修复前的 CLI 将其报告为服务停止。修复后的 CLI 用 SCM 查询权限读取实际状态。受限用户得到 `warn` 和 `winfspLauncherQueryError=Access is denied.`，登记观察者得到 `pass`、状态 4 和 `winfspLauncherRunning=true`。回执见 `windows-fuse-candidate-medium.json` 和 `windows-fuse-candidate-registered.json`。

Windows、WSL2、Ubuntu 和 Mac 已实测权威端；原生 FUSE 客户端运行在 Linux。Mac 和 Windows 普通用户分别在私有空目录执行 `aih workspace native --mount-only --ack-experimental`，均退出 1，提示客户端需要 Linux FUSE，并给出权威端命令 `workspace connect --native`。两个目录保持为空。当前 Go CLI 在这两个平台提供权威端入口，跨平台桌面矩阵仍待验收。原始回执见 `native-client-platform-boundary.json`。[Mac 与 AWS](./2026-12-05-mac-aws-native-workspace-e2e.md) · [WSL2 工作区](./2026-12-07-wsl-workspace.md) · [Linux FUSE 原生 Codex](./2026-12-07-codex-native-fuse.md)

## 复验与原始记录

用业务所选目录执行 `aih doctor --home <目录> --json`，查看 `checks` 中的 `server.reachability`、`details.endpointSource`、`details.pid`，再与这个目录下的 `run/go-server-runtime.json` 比对。在三台机器的空 Home 上，普通模式均退出 0、`healthy=true`，且服务项均为 `warn`。加上 `--strict` 后三台均退出 1。

12 月 7 日回执位于 `.test-artifacts/r01-r18-j02-j06-diagnostics/`。Mac 的修复前、兼容原版生产者、IPv4/IPv6 和显式地址分别见 `mac-baseline-cli.json`、`mac-candidate-cli.json`、`mac-landed-shape.json`、`mac-listen-address-contract.json`。Linux、Windows 见 `aws-candidate-cli.json`、`windows-candidate-cli.json`，具体产物摘要与各次检查时间都在文件内。

12 月 6 日的五环境诊断及 NTFS / ext4 操作位于 `.test-artifacts/r01-r18-delivery-20261206/`。原始文件名、文件 SHA-256 和五组计数见本次证据内的 `platform-evidence-index.json`。
