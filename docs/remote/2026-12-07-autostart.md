# J04 四台实机的 AIH 开机注册和当前进程 · 2026-12-07

**J04 部分完成。** AWS 与另一台 Ubuntu 主机都启用了 systemd 用户服务和 linger。Mac 通过 GUI 用户域的 LaunchAgent 启动，Windows 通过交互登录任务启动。四台的 `127.0.0.1:9527/healthz` 均返回 HTTP 200、`ok=true`、`service=aih-server`。每台当前的服务实例都晚于本机最近一次开机，当前候选版本在新开机后的恢复仍待验。

北京时间 00:58–01:01，通过正在运行的本机 AIH Server 读取与 WebUI「SSH 主机」相同的 `GET /v1/management/webui/ssh-connections`，HTTP 200 返回下表四条连接。SSH 使用登记的账号、端口、密钥文件或现有 agent，并验证既有主机密钥。全程只读，下表时间为 UTC。

| WebUI 主机 | 系统服务管理器中的实际注册 | OS 最近开机 | 当前 9527 进程启动 | PID / 本机监听 |
| --- | --- | --- | --- | --- |
| AWS | Ubuntu 26.04.1 ARM64。用户 `com.meadeo.ai_home.service` 为 `enabled/active/running`，`WantedBy=default.target`，`Linger=yes`，`Restart=always` | 11-21 06:04:01 | 12-03 07:25:32 | 1923290，回环 9527、9528 |
| Linux - desired.cn:22008 | Ubuntu 26.04.1 x86_64。相同用户 unit 为 `enabled/active/running`，`WantedBy=default.target`，`Linger=yes`，`Restart=always` | 08-23 17:37:03 | 11-28 18:15:28 | 3349533，回环 9527、9528 |
| Local Mac | macOS 27.2.1 ARM64。GUI 域 `gui/501/com.meadeo.ai_home` 运行中，`RunAtLoad=true`，`KeepAlive.SuccessfulExit=false`。同名 system 域作业未注册 | 11-30 01:32:42 | 12-05 06:15:06 | 94255，回环 9527、9528，另有应用内回环监听 |
| Windows - MeaDeo | Windows 11 Pro for Workstations，10.0.26300。计划任务 `\com.meadeo.ai_home` 已启用，`MSFT_TaskLogonTrigger`、`Interactive`、`Limited`。该名称没有 SCM 服务 | 11-28 17:22:24.500 | 12-06 15:58:46.097 | 6272，回环 9527、9528 |

## 实际运行的版本

| 主机 | 运行映像的版本依据 | 运行二进制 SHA-256 |
| --- | --- | --- |
| AWS | 安装目录 `1.0.17-rc.1-linux-arm64-22f290d0`。进程映像嵌入 Go 1.27.3、Git `61ef7d887594`、`vcs.modified=true` | `573696c1f7a33fbf00a189acc45d9751a1482067398861fdb80394cf98540b7a` |
| Linux - desired.cn:22008 | 安装目录 `1.0.16-linux-x64-d9b60b69`。进程映像嵌入 Go 1.27.3、Git `297096020949`、`vcs.modified=true` | `8986f74bb574a1ad24f9f8b53d6ce74fb708851e3edcfdc21e2917ad843144d8` |
| Local Mac | LaunchAgent 运行桌面应用 1.2.0（build 3），PID 94238。其直接子进程 94255 使用工作区二进制，嵌入 Go 1.27.4、Git `c8a441cdd02a`、`vcs.modified=false`。映射的可执行文件与取哈希的磁盘文件 inode 相同 | `cbe2b40e5a371b0aa7d4b044977e8b29cb218b3cc21b32c9494069e62601a646` |
| Windows - MeaDeo | 安装目录 `1.0.17-rc.1-win32-x64-82ce1ec37047`。进程映像路径对应的文件嵌入 Go 1.27.4、Git `d79da5298481`、`vcs.modified=false` | `82ce1ec37047c1847c715aa275abe4125acc29563db52a7c0a8a61492940b42b` |

两个 Linux 主机的 `MainPID` 均直接拥有 9527，unit 的 `ExecMainStartTimestamp` 与操作系统的 PID 创建时间一致。Linux - desired.cn:22008 还保留了指向旧 1.0.1 候选目录的 `com.meadeo.ai_home.af8e9f54.service`，状态为 `disabled/inactive`。

Windows 主任务最近一次在 12-06 15:58:22 UTC 运行，结果 0。任务操作为 `wscript.exe` 调用 `aih-server-launch.vbs`。当前 Server 的父进程为 PID 3636 的 `cmd.exe`，其命令指向 `aih-server-serve.cmd`，创建于 15:58:44.120。更上级父进程已退出，Task Scheduler Operational 日志处于关闭状态。任务的运行时间和启动链可相互印证，具体触发这次运行的事件没有留档。旧候选任务 `com.meadeo.ai_home.8f359ec3` 已禁用。

本次还按当前产品的名称查询了 `aih-workspace-connector` 和 `aih-clipboard-e2ee`。两台 Linux 的 system/user unit、Mac 的 system/gui 作业以及 Windows 的 SCM/计划任务均未登记这两个标准角色。AWS 开机与现有二进制运行之间发生过部署，Mac 登录前、Windows 登录前的常驻服务，各角色在新开机后的真实恢复，以及同一发布 SHA 的四机回归仍开放。11-14 的 Linux 真实重启记录覆盖的是当时隔离实例、端口 19556。[Linux 历史重启验收](../testing/autostart-linux-systemd-reboot-2026-11-14.md) · [当前角色名称与描述符](../../internal/runtime/autostart/roles.go)

## 只读复核

- **Linux**。用 `systemctl --user show com.meadeo.ai_home.service -p UnitFileState -p ActiveState -p MainPID -p Restart -p ExecMainStartTimestamp -p WantedBy` 和 `loginctl show-user "$(id -u)" -p Linger` 对照启用状态。由 `/proc/stat` 的 `btime`、`ps -p "$pid" -o lstart=`、`/proc/$pid/exe` 及该进程的监听 socket inode 核对启动时间、映像和端口。可以用 `go version -m "/proc/$pid/exe"` 读取构建标识。未安装 Go 的主机直接读取同一映像的 Go build info。
- **Mac**。用 `launchctl print "gui/$(id -u)/com.meadeo.ai_home"` 的 state、pid 和 program 字段与用户 LaunchAgents 中该作业 plist 的 RunAtLoad、KeepAlive 对照。使用 `sysctl -n kern.boottime`、`pgrep -P "$app_pid" -x aih-server` 和 `lsof -nP -a -p "$server_pid" -iTCP -sTCP:LISTEN` 核对启动时刻、直接父子关系和监听。
- **Windows**。用 `Get-ScheduledTask -TaskName com.meadeo.ai_home` 读取 Triggers、Principal 和 Actions，以 `Get-ScheduledTaskInfo -TaskName com.meadeo.ai_home` 读取上次运行，另查 `Get-CimInstance Win32_Service -Filter "Name='com.meadeo.ai_home'"`。使用 `(Get-CimInstance Win32_OperatingSystem).LastBootUpTime`、`Get-CimInstance Win32_Process -Filter "Name='aih-server.exe'"` 和 `Get-NetTCPConnection -State Listen -OwningProcess $serverPid` 核对进程身份与监听。

原始证据目录为本机 `.test-artifacts/r01-r18-j04-autostart/`。其中 `inventory.json` 对应 WebUI 主机清单，`aws.json`、`linux.json`、`mac.json`、`windows.json` 对应各机采样，另有 `linux-running-image.json`、`mac-running-image.json` 和 `windows-chain.json`。留存字段限于服务状态、程序路径、版本、端口、时间和摘要。

## Ubuntu 从空目录安装与无人登录启动

在 Mac 上新建一台独立的 Ubuntu 24.04.4 ARM64 虚拟机，分配一块独立的 ext4 虚拟磁盘，宿主文件系统挂载数为零。通过正式入口 `aih server autostart install --role server` 安装 systemd 用户服务，用户已有 `Linger=yes`。试验使用 Node 22.15.0，HTTP 仅监听虚拟机环回地址。

原版在用户还没有 AIH 数据目录时报告已注册并给出 PID，随后进程反复退出。服务日志为 SQLite CANTOPEN（14）。在虚拟机手工创建私有数据目录后，原版才正常运行。修复将首次写入管理和客户端密钥纳入相同的单写者租约，租约创建数据目录。修复版在另一个全新的目录直接返回 HTTP 200，数据目录权限为 0700，数据库权限为 0600。单独占用同一把 OS 写锁时，服务退出码为 1，返回 `backup_core_writer_busy`，该目录没有生成数据库。

两次均先从宿主对这台虚拟机执行 `limactl stop --force` 并确认状态为 Stopped，再重新启动。开机时独立的 systemd 观测作业在 SSH 服务接受登录前访问 `/healthz`。该作业只访问 HTTP，不启动 AIH。两次请求分别得到 35 字节 HTTP 200。

| 运行程序 | 开机至首次观测到健康 | 开机至首次通过 SSH 认证 | 当时已登录用户会话 | 存储复核 |
|---|---:|---:|---:|---|
| 原版，已建数据目录 | 5.031 秒 | 5.234 秒 | 0 | `aih.db` 快检通过，264 个 schema 对象，独立 SQLite 见证值保留 |
| 修复版，目录由产品创建 | 5.036 秒 | 5.192 秒 | 0 | 开机前后实际运行映像 SHA-256 与持久化服务配置摘要分别相同，数据库快检通过，264 个 schema 对象 |

修复候选来自 `b2d55873e` 加 `cmd/aih-server/config.go` 的自举改动。运行映像 SHA-256 为 `dc8a6995b763c21b6934955abcfc428a8fd52a069ff3ce1cbbf69dd1481124ad`。四台登记机器继续提供原服务。此轮只验了 Linux Server 角色和虚拟磁盘的强制停机。物理主机断电、Mac 与 Windows 登录前恢复、Connector 和 Clipboard 的开机部署仍待单独验收。原始记录位于本机 `.test-artifacts/r01-r18-j04-autostart/guest-*.json`。


## Ubuntu Connector 冷启动与文件读写

在同一台 Ubuntu 24.04 ARM64 专用虚机上，普通用户用 `aih server autostart install --role connector` 登记了一棵临时工作区。Connector 使用独立的 0700 数据目录和已登记的环回 Hub profile。通过正式控制面 API 写入该 profile 后，用 `aih server ls` 核对。服务配置使用 `--no-command --approval all`，Hub 确认允许文件读写，命令能力关闭。客户端是干净提交 `66b4113c3` 的 Linux ARM64 构建，运行映像 SHA-256 为 `ef5e02abfd5a172ef6ebe71fbb7f6ad049d745778239bb09d583d06c9cea2599`。

宿主三次对这台无共享挂载的虚机执行强制停机，确认 Stopped 后冷启动。三次开机均接回工作区 `wc-6b576dc180b6b746bd` 和 Connector `cn-46eba23cf11c355c75`，分别取得新的会话 ID。用户服务保持 enabled，Linger 为 yes，进程映像和 unit 的 SHA-256 与安装时一致。每次以原工作区 ID 经 Hub 核对真实文件。

| 冷启动 | 第一次成功读取 | 完成写入、磁盘比对和 RPC 回读 | 第一次 SSH 认证 | 观测依据 |
| --- | --- | --- | --- | --- |
| 第一次 | 登录后核对 | 核对停机前已写入的 4,096 字节 | 未记录相对时刻 | 本次临时观测程序和它的 unit 未刷盘，重启时均为零字节。只能确认工作区重连和原文件持久化。 |
| 第二次 | 4.738 秒 | 4.763 秒 | 4.679 秒 | 修正观测文件的落盘步骤。SSH 认证早于读取，读取时 logind 的会话数为 0，回读结束时为 1。 |
| 第三次 | 3.898 秒 | 3.914 秒 | 4.097 秒 | 此次把独立观测作业排在 SSH 服务之前。操作全程 SSH 服务均为 inactive，logind 会话数为 0。 |

第三次观测作业以普通用户运行，只调用已启动 Hub 的管理 API 和任务目录的文件接口。它读出预先写入的 4,096 个随机字节，根据读到的内容生成另一份 4,096 字节缓冲区，提交写入后分别从磁盘和 Hub 回读。写入缓冲区、磁盘和 RPC 回读的 SHA-256 均为 `c3fef15fb87e6f6438dd074d92dbedf3209bef347fa28b5facafafbf05f43075`。登录后再次用 CLI 查到一个在线工作区，并用另一份文件重复读写。收尾通过正式入口卸载服务、撤销工作区，核对十份文件后清理其目录和临时观测作业。独立 Hub 的健康请求返回 200。

所有时间按该次开机的 monotonic clock 计。原始回执位于本机 `.test-artifacts/r01-r18-j04-autostart/connector-*.json`。此轮覆盖 Linux 普通用户 Connector 和同机 Hub。实体主机断电、Mac 与 Windows 登录前恢复、Clipboard 角色仍待验收。
