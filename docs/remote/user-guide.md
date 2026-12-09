# 使用指南：连接电脑，让远程 Agent 操作项目

本页只写已经存在、命令已核对的使用方法。实验功能会明确标出，不把开发命令当作正式产品入口。

## 1. 连接远程电脑（SSH）

适合：你要在另一台电脑上打开目录、执行命令或使用远程终端。

1. 打开 AIH 的 **设置 → SSH 开发机**。
2. 点击 **添加连接**，填写远程电脑地址、端口、用户名和认证方式。
3. 保存后执行连接测试。主机密钥发生变化时不要跳过安全检查，应先核实远端主机身份。
4. 点击 **创建工作空间**，选择远程项目目录。
5. 在 Work 的远程工作区中打开项目。

已通过的真实组合：

- Mac mini → Windows OpenSSH。
- Mac mini → 实体 MacBook 上的 Ubuntu Linux（不是 macOS）。
- Mac mini → Windows SSH 跳板 → WSL2 Debian。
- Mac mini 本机 SSH。
- MacBook Ubuntu → Mac mini 的反向 SSH 临时隧道。

注意：MacBook 的硬件型号是 MacBookPro12,1，但本次验收系统是 Ubuntu 26.04.1 LTS。反向隧道已做真实测试；不同私网之间的直接 LAN SSH 尚未打通，不能把临时隧道说成永久直连。

### WSL2 怎么连接

把 WSL 发行版作为逻辑 SSH 主机保存：

- 主机：`wsl://Debian`（名称必须与 `wsl.exe --list --verbose` 一致）
- 端口：`22`
- 用户：Debian 里的 Linux 用户
- 跳板：运行该 WSL 的 Windows SSH 连接

Windows 端会在每次连接时重新查询 WSL 地址，不需要固定写死 WSL NAT IP，也不需要配置持久的 `netsh portproxy`。WSL 内仍需安装并启动 SSH Server，Windows SSH Server 需允许 TCP 转发。

## 2. 把本地项目授权给 AWS Server

适合：代码在 Mac mini 或其他本地电脑，但 Agent 和模型运行在 AWS AIH Server。

在**存放项目文件的那台电脑**上执行：

```bash
cd ~/Projects/my-app
aih workspace connect --server aws --root .
```

前提：

- 本机已经配置名为 `aws` 的 AIH Server Profile。
- 当前目录就是准备授权的项目目录。
- `aih workspace connect` 进程需要保持运行，才能继续提供工作区连接。

首次连接会创建一次性授权并保存本机工作区会话；以后可复用已保存会话并自动重连。也可以先在 WebUI 创建授权码，再用 `--code <code>` 连接。

检查是否在线：

```bash
aih workspace ls --server aws
aih remote target ls --server aws
```

检查某个工作区是否满足远程 Agent 的启动条件：

```bash
aih remote target doctor --server aws --workspace <workspace-id> --harness agy --model <model-id>
```

把 `<workspace-id>` 和 `<model-id>` 换成实际列表中的值。Doctor 是启动前检查，不保证模型账号一定能完成真实推理；真实 Agent 工具调用仍需单独验收。

在桌面 WebUI 打开「SSH 开发机 → 执行目标」。输入模型、账号、工作区或目标 ID 可搜索整个目录。点「选择并预检」查看工作区和账号的实时检查结果。浏览器按 Server 和连接配置保存选择，刷新后会重新预检。SSH 主机、跳板或工作区目录发生变更时，请重新选择。旧版 Server 的选择仅在当前页面有效。点「清除选择」可删除保存的选择。

CLI 可用 `aih remote target ls --server aws --search <关键词> --limit 10 --json` 查询同一目录。将返回的 `workspace.binding` 作为 `--workspace-binding` 传给 doctor，可核对原工作区位置。`ssh_auth_unverified` 表示直连 TCP 端口可达，SSH 身份及认证仍待验证。`ssh_destination_unverified` 表示已连通跳板 TCP 端口，最终主机仍待验证。通过「SSH 开发机」的连接测试可单独检查 SSH 认证。

### 控制 Agent 可以做什么

- 默认 `--approval=destructive`：危险命令需要审批。
- `--approval=all`：所有命令都需要审批，适合更谨慎的场景。
- `--no-command`：只开放文件能力，不开放本地命令执行。

例如：

```bash
aih workspace connect --server aws --root . --approval=all
```

命令审批可以在 WebUI（SSH 开发机 → 本地工作区）或 CLI（`aih workspace approvals ls|approve|deny <workspaceId> [approvalId]`）处理。审批记录与不可变审计日志按工作区持久化保存在本机 `<AIH_HOME_DIR>/run/workspace-jobs/approvals/<workspaceId>/permission_broker.db`，Connector 意外中断或重连后不丢失，跨工作区无法串用；`sudo` / `.env` 等默认策略禁令直接以 HTTP 403 `permission_denied` 拒绝。工作目录限制和命令审批不是操作系统级沙箱；不要把它们当作运行不可信代码的安全隔离环境。

在「SSH 开发机 → 本地工作区」点击 AI 终端按钮，可选择 **Codex、Claude、CodeBuddy 或 CodeBuddy CN** 及对应账号与模型，在 Server 上启动经 `aih_remote` MCP 桥接访问本机目录的终端（AGY 仅支持 PTY，不支持该桥接入口）。

### 原生隔离执行与受管 PTY（实验性，OS 级沙箱）

当需要在目标主机启用 OS 级隔离的 `RemoteExec` 与可续接的租约制 `RemotePTY` 时，Server 需开启 `AIH_ENABLE_NATIVE_WORKSPACE=1`，并使用 `--native` 授权码与独立的私有状态目录（`0700` / 独占 NTFS DACL，须位于工作区目录之外且在受支持的本地文件系统上，Linux 勿使用 `tmpfs`）：

```bash
# macOS（Darwin SBPL sandbox-exec + PGID 进程族）
aih workspace enroll --server aws --native --label my-mac
aih workspace connect --server aws --native --root ~/Projects/my-app --state-dir ~/.aih-state/my-app --isolated-pty --approval=all --code <code>

# Linux（需委托 cgroup v2 子树与 /usr/bin/bwrap；未委托会话会被安全拒绝 HTTP 403）
systemd-run --user --collect --property=Delegate=yes -- \
  aih workspace connect --server aws --native --root /path/to/my-app --state-dir /var/tmp/my-state --isolated-pty --approval=all --code <code>
```

- 结构化命令与隔离 PTY 统一经过工作区私有 SQLite `permission_broker.db` 策略检查（`sudo`、`.env`、`--no-preserve-root` 等默认直接返回 HTTP 403 `permission_denied`）与逐次显式审批；宿主凭据环境变量不会透传给沙箱子进程。
- 原生隔离 PTY 默认采用租约围栏控制（拒绝无租约 `input`/`read`），Linux 主机可使用 `aih workspace pty attach-init|attach-status|attach-input|attach-read|attach-resize` 维护磁盘持久化检查点，在 Server 重启或 Connector 重连后继续接回同一终端进程；结束后务必执行 `aih workspace pty cancel-owned` 确认回收。
- Windows 主机的普通 `start_job` 由命名 Windows Job Object（`KILL_ON_JOB_CLOSE`）托管进程树生命周期；若需 `--native --isolated-pty`，须显式指定已满足预检的 `--wsl-distribution <name>`（可用 `aih workspace wsl inspect --distribution <name>` 预检），不传时会安全拒绝。详细跨平台验收见 [R06 RemoteExec / PTY 验收](./2026-12-08-remoteexec-pty-r06.md)。

### 实时监听文件变化与写冲突对账（RemoteWatch）

已启用 `--native` 的工作区支持跨平台原生文件变更事件流（macOS `darwin-fsnotify-v1`、Linux `linux-inotify-mutation-v1`、Windows `windows-fsnotify-v1`），在 Server 重启或 Connector 重连后保持同一 `generation` 并续传离线变更；突发超过 2,048 条事件或目录拓扑变化时会显式返回 `reset: true` 要求消费端重扫：

```bash
# 持续输出 JSON 游标流（可指定 --require-source 校验权威端原生事件源）
aih workspace watch --server aws --workspace-id <workspace-id>

# 单次拉取或从已有游标续传
aih workspace watch --server aws --workspace-id <workspace-id> --generation <gen> --after <seq> --once
```

- 每条事件附带写源归因字段 `origin`（`aih_remotefs`、`aih_remoteexec`、`external_unmanaged`）与 `quarantined` 标记；当本机外部进程与 AIH 正在修改或已追踪的文件发生并发覆写冲突时，仅隔离冲突的单个路径，不影响同目录其余文件。
- 可通过管理 API 查看并显式清除已对账的冲突路径：`GET /v1/management/webui/workspace-connectors/<workspaceId>/conflicts` 与 `DELETE /v1/management/webui/workspace-connectors/<workspaceId>/conflicts?path=<relPath>`。
- **边界说明：** Linux `/dev/fuse` 挂载会随 RemoteWatch 实时失效缓存（重新读取和 Vim `:checktime` 立即见到最新字节），但 Linux 内核 FUSE 不会向挂载点上的第三方 `inotify`/`GIO` 合成远端修改通知；需要跨端实时事件流时请使用 `aih workspace watch`。详见 [R05 RemoteWatch 验收](./2026-12-08-remotewatch-r05.md) 与 [三方编辑器观察记录](./2026-12-07-workspace-editor-watch.md)。

### 存储预检与离线安全恢复（RemoteFS）

在启用 `--native` 可写权威工作区前，先使用 `aih workspace storage` 验证项目目录与私有状态目录位于受支持的本地文件系统（APFS / ext4 / NTFS，Linux 勿使用 `tmpfs`，且 `--state-dir` 必须位于 `--root` 之外）：

```bash
aih workspace storage --root /path/to/project --state-dir /path/to/private-state
```

当主机或进程在写入 `Finish` 前异常中断导致 SQLite Journal 留下未决 `Intent` 时，Connector 重启后会安全关闭写门禁（`write_status` 与所有新写请求均返回 HTTP `409 mutation_unresolved`，绝不静默重放）。**先停止该工作区的 Connector 与其他写入进程**，再在权威主机本地按顺序离线核对与恢复：

```bash
# 1. 检查未决变更与磁盘字节核对结果（记录 observationSha256）
aih workspace recovery inspect --root /path/to/project --state-dir /path/to/private-state --workspace-id <ws-id>

# 2. 人工确认磁盘状态后写入审计对账记录（保留原 Intent 永不重放）并查看审计日志
aih workspace recovery ack --root /path/to/project --state-dir /path/to/private-state --workspace-id <ws-id> \
  --operation-id <op-uuid> --observation-sha256 <hash> --note "verified" --accept-uncertain
aih workspace recovery audit --root /path/to/project --state-dir /path/to/private-state --workspace-id <ws-id>

# 3. 按需恢复或显式清理删除/替换保留对象（retained），以及无损压缩与回收 Journal 空间
aih workspace recovery retained list --root /path/to/project --state-dir /path/to/private-state --workspace-id <ws-id>
aih workspace recovery retained inspect --root /path/to/project --state-dir /path/to/private-state --workspace-id <ws-id> --retained-id <op-uuid> --destination restored.txt
aih workspace recovery retained restore --root /path/to/project --state-dir /path/to/private-state --workspace-id <ws-id> --retained-id <op-uuid> --action-id <new-uuid> --destination restored.txt --observation-sha256 <hash> --note "restore"
aih workspace recovery journal stats --root /path/to/project --state-dir /path/to/private-state --workspace-id <ws-id>
aih workspace recovery journal compact --root /path/to/project --state-dir /path/to/private-state --workspace-id <ws-id> --before <RFC3339-UTC> --limit 128 --note "compact" --accept-format-v2
aih workspace recovery journal reclaim --root /path/to/project --state-dir /path/to/private-state --workspace-id <ws-id> --accept-vacuum
```

- 详细四平台实测与安全边界（含 Windows NTFS `private-acl` 当前用户所有权要求及 reparse/symlink/hardlink fail-closed 约束）见 [R04 RemoteFS 闭环验收](./2026-12-08-remotefs-r04.md)。

### AWS Agent 直接开发 Mac 项目（非 Mirror，实验性）

在 Mac 已运行 `aih workspace connect --native --root ~/Projects/my-app --state-dir ~/.aih-state/my-app --approval=all` 并将项目接入隔离或转发可达的 `aih-server`（开启 `AIH_ENABLE_NATIVE_WORKSPACE=1`）后，可在具备 `/dev/fuse` 的 AWS Linux 主机上直接挂载并启动原生 Agent，**不在 AWS 生成项目镜像或复制目录**：

```bash
# 1. 启动 AWS 上的 AGY（自动通过 .agents/hooks.json 把壳命令桥接到 Mac 权威端执行，退出自动清理）
aih workspace native --harness agy --server aws-local --workspace-id <ws-id> \
  --mount /tmp/my-app-mnt --account-home <aws-agy-account-home> \
  --state-dir /var/tmp/my-agy-state --agy <agy-bin> --bridge-helper <aih-remote-command> \
  --model <model-id> --ack-experimental

# 2. 同一项目改用 AWS 上的 Codex 持久化控制器（须在 umask 077 下运行以确保 rollout 文件 0600）
umask 077
aih workspace native --harness codex --server aws-local --workspace-id <ws-id> \
  --mount /tmp/my-app-mnt --account-home <aws-codex-account-home> \
  --state-dir /var/tmp/my-codex-state --codex <codex-bin> --model <model-id> \
  --codex-session-id <uuid> --ack-experimental

# 进程退出或 Server 重启后，以原 --codex-session-id 与 --state-dir 精确恢复会话
aih workspace native --harness codex --server aws-local --workspace-id <ws-id> \
  --mount /tmp/my-app-mnt --account-home <aws-codex-account-home> \
  --state-dir /var/tmp/my-codex-state --codex <codex-bin> --model <model-id> \
  --codex-session-id <uuid> --codex-resume --ack-experimental

# 3. 同一项目改用 AWS 上的 Pi 1.4+（RPC）或 DSH 0.2.1-rc.5（ACP），并支持持久化恢复
aih workspace native --harness pi --server aws-local --workspace-id <ws-id> \
  --mount /tmp/my-app-mnt --account-home <aws-pi-home> --state-dir /tmp/my-pi-state \
  --pi <pi-bin> --provider aih --model deepseek-v4.1-flash \
  --pi-session-id <uuid> [--pi-resume] --ack-experimental

aih workspace native --harness dsh --server aws-local --workspace-id <ws-id> \
  --mount /tmp/my-app-mnt --account-home <aws-dsh-home> --state-dir /tmp/my-dsh-state \
  --dsh-node /usr/bin/node --dsh-entry <dsh-pkg>/lib/bin.js \
  --model '["aih","deepseek-v4.1-flash"]' --dsh-session-id <uuid> [--dsh-resume] --ack-experimental
```

- **执行位置与审批：** 文件读写直通 Mac 权威盘；编译、测试等需要 Mac 工具链的命令由托管 Hook（AGY）、`pi-native.ts`（Pi）、`dsh-native.mjs`（DSH）或 `run_command`（Codex）路由回 Mac 权威端执行，并逐次经过人工 `APPROVE`/`DENY` 确认与 `permission_broker.db` 审计。
- **跨 Harness 协作与拓扑可观测：** 通过 `aih collab init <room-dir>` 与 `aih collab enroll` 将多个不同 Harness（如 `pi`、`dsh`、`claude`、`codex`、`codebuddy`）加入同一协作室；原生绑定会话需经 `watch-pi`/`watch-dsh` 颁发的 `generation` 走 `mcp-live`，并可通过 `aih collab canonical-bridge` 幂等投递至远端 Server 会话队列，在 WebUI **项目办公室 → 协作拓扑**（`/ui/projects/office`）查看节点租约、边延迟与执行人工确认。详见 [R07 多 Harness 闭环验收](./2026-12-08-multi-harness-r07.md)。
- **异常退出后的 Hook 清理：** 若 AGY 进程异常中断未自动移除 `.agents/hooks.json`，确认旧会话停止后执行 `aih workspace native --recover-hook --server aws-local --workspace-id <ws-id> --state-dir /var/tmp/my-agy-state --ack-experimental` 即可按 Journal 证据安全清理。
- **跨洋延迟提示：** 实验性零 TTL `/dev/fuse` 挂载下，重型构建与全量 `git` 操作建议通过 Agent 命令工具在 Mac 权威端执行而非直接在 FUSE 挂载点运行。详见 [R03 AWS Agent 非 Mirror 开发 Mac 项目闭环验收](./2026-12-08-aws-agent-mac-dev-r03.md)。

### 撤销授权

先从 `aih workspace ls --server aws` 找到工作区 ID，再执行：

```bash
aih workspace revoke <workspace-id> --server aws
```

撤销后会同步断开 Connector（旧会话不再重连）、吊销本地未决审批授权，并立即停止 Server 上绑定该工作区的全部活跃 `connector-ai:` 桥接终端、删除工具上下文并使旧工具令牌失效。

## 3. 借用远程电脑的网络出口

适合：当前电脑需要通过一台已保存的 SSH 主机访问网络。

使用 SSH 连接对应的远程出口：

```bash
aih proxy serve --ssh <connection-id>
```

如果远端电脑运行自己的 AIH，并希望由远端自己管理代理租约，可使用：

```bash
aih proxy serve --peer <connection-id>
```

如果双方已建立 Network Fabric 互信，可直接通过 mTLS `proxy-borrow` 服务借用目标节点出口（无需远端管理密钥或远端 shell）：

```bash
# 1. 在客户端显式登记目标节点的 proxy-borrow 路径（支持 TCP / QUIC / Peer-Relay）
aih network path-add p-pb-tcp <target-node-id> <ip:port> --service proxy-borrow
aih network path-add-quic p-pb-quic <target-node-id> <ip:port> --service proxy-borrow
aih network path-add-relay p-pb-relay <target-node-id> <coordinator-ip:port> --service proxy-borrow

# 查看本机已信任对端与已登记路径（只读）
aih network peers
aih network paths

# 2. 启动本机回环代理入口（默认禁止中继；走 peer-relay 需显式传 --allow-relay 并指定协调器 NodeID）
aih proxy serve --fabric <node-id> [--fabric-path <path-id>] [--allow-relay]
```

- 在目标节点启用 `AIH_NETWORK_FABRIC_ENABLED=1` 后，可通过 WebUI **开发工具 → 网络 → 接入与隧道**（`/ui/toolkit?panel=network-access`）的「Network Fabric · 节点与路径」面板查看节点公钥、信任 Epoch、路径证据与认证 Session 快照，或通过回环管理 API `pair-confirm`（`proxyBorrow: true`）/ `proxy-borrow-authorize` 授予代理借用权限，并可随时撤销节点（所有活跃 mTLS 通道会立即终止且持久化生效）。详见 [R10 Network Fabric 闭环验收](./2026-12-09-network-fabric-r10.md)。

命令会持续运行；按 Ctrl+C 结束并释放租约。默认只在本机建立回环代理入口，**不会修改系统代理**。只有明确指定 `--system` 才会写入系统代理（`--fabric` 仅建立 loopback 入口，不支持 `--system`/`--tun`）；macOS 还需要指定 `--system-service`。

这项能力是代理出口借用，不等于 P2P 直连。

### Windows 权威工作区权限要求（NTFS）

在 Windows 主机运行 `aih workspace connect --native` 时，工作区根目录（`--root`）和私有状态目录（`--state-dir`）都必须为当前用户独占私有 NTFS DACL（否则原子替换 `atomicReplaceWin` 会因安全边界拒绝落盘）：

```cmd
icacls C:\path\to\workspace /inheritance:r /grant:r "%USERNAME%:(OI)(CI)F"
icacls C:\path\to\state /inheritance:r /grant:r "%USERNAME%:(OI)(CI)F"
```

- 在 Linux（AWS / Ubuntu Desktop / WSL2）通过 `aih workspace native --mount-only` 挂载 Windows NTFS 权威端时，默认仅允许私有 POSIX 模式（`0600`）创建文件；若需常规项目权限（如 `0644`）继承 NTFS ACL，须显式传入 `--allow-native-acl-inherit`。
- 五环境（macOS / Windows 11 / Ubuntu Desktop / WSL2 / AWS Linux）角色边界与真机复验见 [R08 五环境跨平台闭环验收](./2026-12-08-cross-platform-5env-r08.md)。

## 4. P2P 目前是什么状态

P2P 的目标是两台设备直接交换数据；协调服务器只交换连接信息，不替双方转发文件。

截至 2026-12-09：

- 已完成 **IPv4/IPv6 双栈**（`R12`）四物理主机闭环验收：RFC 5389/8489 双栈 STUN/ICE 多候选采集（`aih network p2p-gather`，自动识别并绕过 `utun`/`clash`/`sing-box` 透明代理 TUN 的 Fake-IPv4/Fake-IPv6 DNS 劫持）、IPv6 TCP/QUIC/Peer-Relay、双栈 Rendezvous v1/v2（Mac mini M4 / AWS ARM64 / Ubuntu x86_64 / 原生 Windows 11 四端全过，含 Mac 全局单播 IPv6 与严格同族校验）、IPv6 方括号 SSH（裸 `::1` 与 `[::1]` 及严格主机密钥钉扎），以及混合 IPv6/IPv4 竞速探针 `aih network probe-happy-eyeballs <node-id> <path-id>...`（支持断 IPv6→IPv4、断 IPv4→IPv6 与 `proxy-borrow` 自动故障切换，撤销错误即刻中止不降级）。详见 [R12 双栈闭环验收](./2026-12-09-dualstack-r12.md)。
- 公网协调器仍受 AWS 安全组入站仅开放 TCP 22（未开通 TCP/UDP 3478）的外部管理员权限限制；AIH 原生跨公网 NAT 打洞矩阵仍需受控协调器端口。
- MacBook 当前没有公网 IPv6 默认路由（按要求列为可选增强，不阻塞闭环）。
- `aih network` 仍属网络管理与探针入口；正式远程开发请继续使用已验证的 SSH / Workspace Connector 路径。
- 跨设备加密剪贴板（`R15`）已完成四物理主机闭环验收：支持 `aih network clipboard-e2ee sync-watch-path --auto-capture --capture-peer <node-id> --auto-paste`（覆盖 macOS `pbcopy`/`pbpaste`、Windows 11 `Get-Clipboard`/`Set-Clipboard`、Linux X11/Wayland）、无头控制台 `--headless --credential-file`、中继零明文存储、`SIGHUP` CA 根证书热重载，以及 `aih-server` 端 `BulkGate` 交互文本优先抢占、多 MB 分块断点复用、QUIC/TCP/Peer-Relay 传输与 WebUI `/ui/clipboard` 管理视图。详见 [R15 剪贴板闭环验收](./2026-12-09-clipboard-e2ee-r15.md) 与 [剪贴板 E2EE 图文指南](./clipboard-e2ee-guide.md)。

## 5. 运维诊断、基准测试与灾备回滚（2026-12-06 新增）

### 统一健康诊断（`aih doctor`）

一键检查主机资源、本地 Server、常驻服务、Network Fabric 身份库与出站网卡、FUSE/沙箱就绪度、插件信任策略与 SQLite 数据库完整性：

```bash
aih doctor [--home DIR] [--json] [--strict]
```

### 真实文件系统与网络基准（`aih bench`）

```bash
# 测量冷/热 stat、目录枚举、4KiB 读写/fsync、顺序吞吐、原子保存与多写者并发（含 SHA-256 校验）
aih bench fs --dir <path> --size-mb 2 --writers 4 --rounds 5 --json

# 测量两机之间 UDP RTT p50/p95/p99、丢包、jitter 与双向 TCP goodput
aih bench net --listen 0.0.0.0:21999 --proto both
aih bench net --target <peer-ip>:21999 --proto both --duration 10s --json
```

> **RemoteFS / Linux FUSE 性能与 QoS（2026-12-09 `R16`）**：Linux 原生挂载默认自动协商 `RFS1`/`RFS2` 零 base64 二进制读写、`<=64 KiB` `Open` 内联单 RTT 读、Watch 在线门控用户态元数据/目录/小文件缓存（保持内核 0-TTL 保护 `getcwd()` 与外部覆写 `EAGAIN` 防覆盖）、1 MiB 滑动窗口预读/顺序写聚合、独立文件并发写及 3 级交互优先 QoS（Control/Interactive 8:1 抢占 Bulk）；跨洋 ~290 ms RTT 编辑保存与大文件读写已超越官方 VS Code Remote-SSH 并贴近物理链路带宽极限，详见 [R16 性能闭环验收](./2026-12-09-performance-r16.md)。

### 生产插件强制签名策略

在服务端环境变量启用 `AIH_REQUIRE_SIGNED_PLUGINS=1` 后，`/v1/management/plugins/install` 与 `/install-upload` 会强制拒绝所有未签名或未受信任的插件包（返回 `plugin_signature_required`），仅放行由本机受信任 Ed25519 公钥（`aih plugin trust`）签名的插件包；已吊销密钥默认拒绝静默复用。

### 原子灾备快照与升级回滚

```bash
# 使用 SQLite VACUUM INTO + SHA-256 manifest 生成一致性灾备快照
aih backup snapshot --out /path/to/snapshot-dir --json
aih backup verify-snapshot --dir /path/to/snapshot-dir --json
aih backup restore-snapshot --dir /path/to/snapshot-dir --target-home <aih-home> --dry-run --json

# 停止使用目标目录的 Server 和其他写入进程后，执行恢复
aih backup restore-snapshot --dir /path/to/snapshot-dir --target-home <aih-home> --json

# 保留升级回滚点并在升级后回滚（--restore-data 回滚前会自动对旧库执行 PRAGMA quick_check）
aih install --keep-backup
aih install rollback --list
aih install rollback --id <tx-id> [--restore-data]
```

`--target` 与 `--target-home` 指定同一个目标目录。预演会校验快照并列出 `plannedFiles`，目标目录可以尚未创建。执行恢复会持有目标目录的写入锁，输出 `restoredFiles` 和保留原文件的 `preRestoreBackupDir`。若提示 `backup_core_writer_busy`，先确认使用该目录的 Server 已经停止，再执行恢复。

创建快照时，CLI 会在文件、清单和最终目录名都完成刷盘后返回成功。若提示 `durability unconfirmed`，输出目录已经可见，但最后一次刷盘失败。保留该目录，检查磁盘，使用 `aih backup verify-snapshot --dir <目录> --json` 核对现有内容。磁盘恢复正常后，可在新路径重新创建快照并核验。

多文件恢复途中断电后，若 Server 报 `backup_snapshot_restore_pending`，请保留目标目录、恢复前备份和最初使用的快照。用那份快照在同一目标上执行上面的预演，核对 `interruptedRestore: true`、原 `preRestoreBackupDir` 和计划文件，再执行实际恢复。CLI 会从已校验的源重新写入各文件，保留第一次备份。恢复成功后再启动 Server。若在线备份或 Server 启动时报告 `backup_snapshot_source_restored`，说明读取期间发生过完整恢复，重新运行该命令即可。[断电与并发恢复实测](./2026-12-07-snapshot-restore.md)

## 6. 常见问题

| 现象 | 先检查什么 |
|---|---|
| SSH 连不上 | 地址、端口、远端 SSH Server、跳板配置和主机密钥 |
| 工作区显示离线 | 本地 `aih workspace connect` 是否仍运行；再执行 `aih workspace ls --server aws` |
| Agent 看不到项目 | 工作区是否授权、路径是否选对、`aih remote target doctor` 是否通过 |
| Linux 运行 Docker 时工作区报 `invalid mount source root/device` | 使用包含 D11 修复的版本；不要关闭挂载安全检查。确认项目与私有状态目录位于同一受支持的本地文件系统（勿放 `tmpfs`） |
| Windows 工作区原子保存报权限/IO 错误 | 确认 `--root` 与 `--state-dir` 均已用 `icacls` 移除继承并仅授予当前用户完全控制权限 |
| `aih doctor` 提示 `storage.aih_db` warning | 若 live 数据库超过 64 MiB，`quick_check` 会有界超时并降级为可读 schema 探活；离线维护窗口可执行完整校验或 `aih backup snapshot` |
| 命令没有执行 | 是否用了 `--no-command`，或是否有待处理审批（`aih workspace approvals ls <ws-id>`） |
| IPv6 不通 | 先检查设备是否有全局 IPv6 地址和默认路由；仅启用 IPv6 协议栈不代表公网可达 |
| P2P 显示 Relay | 数据经过中继，不是直连；这是路径类型，不一定是故障 |

## 7. 仍在推进或受外部条件限制的能力

- 公网协调器 TCP/UDP 3478（受 AWS 安全组管理员权限限制）及多类型 NAT 公网打洞矩阵。
- WireGuard 实际对等握手、Cloudflare origin 公网字节验收。
- 生产主机开机自启服务注册（launchd/systemd/Windows SCM 注册代码与渲染已实现，真实生产开机注册需显式运维授权）。
- 24h / 48h 长期 soak 与掉电恢复实验。
- 跨公网原生 QUIC 多路径聚合与 Tailscale/WireGuard 同端点性能对照（受 `B06`/`H04` 外部条件限制；SSH/局域网承载下的 RemoteFS/FUSE/QoS/Fabric 多路径性能已于 2026-12-09 闭环验收，见 [R16 性能闭环验收](./2026-12-09-performance-r16.md)）。

详细完成情况见[原始需求核对表](./requirements-audit-2026-12-03.md)。
