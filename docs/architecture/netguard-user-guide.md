# NetGuard 用户与运维手册（当前已验收范围）

本手册只描述**已在真机或隔离虚拟机中验证**的行为。未验收的平台或能力会明确标注为限制，而不是承诺。

## 1. 能力矩阵

| 平台 | 严格后端 | 外部 TCP | UDP/QUIC | DNS | 透明代理 | 状态 |
|---|---|---|---|---|---|---|
| Windows 10/11 | WFP 驱动（无驱动时回落 WinDivert） | 阻断 + 透明重定向（v4/v6） | fail-closed 阻断 | 仍可经 Dnscache 解析（限制） | 支持 | WFP 在 Win10 VM 验收 |
| macOS（CLI） | sandbox-exec | 阻断 | 阻断 | 阻断（含 mDNSResponder） | 代理参数/环境变量 | 真机验收 |
| macOS（GUI） | sandbox-exec（Chromium/Electron） | 阻断 | 阻断 | sandbox 规则覆盖 | Chromium 参数 | 部分真机验收 |
| Linux | cgroup v2 + nftables | 阻断 + 透明重定向 | 按 cgroup drop | DoH 桥（可配） | 支持 | colima 真机验收 |

## 2. Windows

### 2.1 安装（开发/测试签名）

1. 启用测试签名并重启：`bcdedit /set testsigning on`（Secure Boot 关闭）。
2. 构建驱动：`native/windows/aih-netguard-wfp/build.ps1`（需要 WDK 头文件与导入库，见 `README`）。
3. 签名：`sign.ps1`（测试证书 `CN=AIH NetGuard Test` 已导入 Root/TrustedPublisher）。
4. 每次升级**复制成新的文件名**并创建新的服务名，避免旧镜像被占用：
   ```powershell
   sc.exe create AihNetGuardR<stamp> binPath= C:\path\aih-ng-<stamp>.sys type= kernel start= demand error= normal
   sc.exe start AihNetGuardR<stamp>
   sc.exe qc AihNetGuardR<stamp>   # 确认 BINARY_PATH_NAME 指向本次文件
   ```
   驱动必须带 `IMAGE_DLLCHARACTERISTICS_FORCE_INTEGRITY`（链接 `/INTEGRITYCHECK`），否则
   `PsSetCreateProcessNotifyRoutineEx` 注册失败，`sc start` 报错误 5。

### 2.2 运行

- App Desk 严格启动会自动探测 WFP 设备；可用时后端为 `wfp` 并自动开启透明重定向。
- CLI 诊断：`aih-netguard.exe --root-pid <pid> --proxy-url http://127.0.0.1:<port> --duration 30s`
  - `AIH_NETGUARD_TRANSPARENT=1` 开启透明重定向（App Desk 自动设置）
  - `AIH_NETGUARD_DEBUG=1` 输出 redirect/owner 计数
  - `--status-file <path>` 写入启动状态 JSON（backend/dnsMode/protectedPids）

### 2.3 卸载 / 回滚

```powershell
sc.exe stop AihNetGuardR<stamp>
sc.exe delete AihNetGuardR<stamp>
bcdedit /set testsigning off   # 可回滚
```

驱动卸载若卡在 `STOP_PENDING`，冷重启后再删除服务与文件。

### 2.4 限制

- Shell/UWP 激活（`shell:AppsFolder`、`.lnk`）无法挂起，严格守卫在进程启动后挂载；直接 exe 与 Chromium 解析路径已用 `CREATE_SUSPENDED` 消除首连竞态。
- 系统 DNS 由 Dnscache（svchost）发出，按 PID 无法归属；当前仍可解析。真正的 DNS 严格化需要 NRPT 或 Network Extension。
- UDP/QUIC 一律 fail-closed（不重定向）；需要 UDP 的应用应走支持 UDP 的代理方案（未实现）。
- IPv6 透明重定向已用 `fe80::1` 目标验收；无全局 IPv6 路由的机器上无法进一步验证真实出口。

## 3. macOS

### 3.1 CLI

```bash
aih-netguard exec --proxy-url http://127.0.0.1:6152 -- <command> [args...]
```

- 代理必须是 loopback。
- 外部 IP、系统 DNS、QUIC 均被拒绝；loopback 与 Unix socket（MCP/AIH IPC）保留。
- 已用 `claude --version`、`codex --version`、`gemini --version` 验证可启动。

### 3.2 GUI

- Chromium/Electron 应用经 sandbox-exec + 独立 profile 启动；其余 GUI 应用当前不受支持。
- 单实例应用的第二实例可能被应用自身复用，需应用侧支持独立 profile。

### 3.3 限制

- 无法覆盖系统 helper、更新器、XPC 服务代发的请求。
- macOS 系统级 DNS 对 GUI 的完整覆盖仍需 Network Extension（需要签名 entitlement，未实现）。

## 4. Linux

### 4.1 依赖

- cgroup v2、`nftables`、免密 sudo（用于 `mkdir`/`nft`）。
- 严格实例必须先创建 cgroup，再启动进程（App Desk 会设置 `AIH_NETGUARD_TRANSPARENT=1`）。

### 4.2 行为

- 外部 TCP：nft nat OUTPUT 按 `socket cgroupv2` 重定向到实例 relay，再由 relay 走代理 CONNECT。
- 非目标进程不受影响（colima 真机：非目标连接超时、未被重定向）。
- 双实例不同代理已验证：A→198.18.1.113、B→198.18.1.114，无串流。
- DNS：默认策略下受管进程的 `getaddrinfo` 失败（cgroup 规则丢弃其 DNS 包；若宿主把解析交给 cgroup 外的 systemd-resolved，则可能仍可解析，需按环境验证）。`dns=doh_bridge` 时 UDP/TCP 53 重定向到本地 DoH 桥。

### 4.3 与容器/VPN 共存

- guard 的 nft 规则只匹配本实例 cgroup，并放在独立 table 中；Docker/Colima 的容器命名空间与端口映射不受影响（已验证 guard 活跃时 Docker 映射端口仍可连）。
- 容器内进程不属于宿主 cgroup，不受 guard 控制。
- VPN/Tailscale 等 tun 出口仍会先经过 nat OUTPUT 的 cgroup 重定向；未在真实 VPN 环境单独验收。

### 4.4 限制

- 容器/其他网络命名空间不在宿主 cgroup 范围。
- IPv6 透明重定向规则已安装，但未在具备全局 IPv6 的 Linux 主机上验收。

## 5. 审计与排障

- 实例台账：`<aiHome>/run/app-instances.json`（代理凭据不落盘）。
- Guard 日志：`<aiHome>/logs/app-guard/<instance>.log` 或 `early-<pid>.log`。
- API（需要 management key）：
  - `GET /v1/management/webui/apps/desk`：实例与代理健康
  - `GET .../desk/logs?id=`：日志尾部（64KB，路径校验）
  - `GET .../desk/audit`：实例/Guard/出口/DNS 证据（剥离代理凭据）
  - `POST .../desk/cleanup`：回收已退出实例的 guard/临时入口
  - `GET/PUT/DELETE .../profile`：LaunchProfile 查看/编辑/重置
- WebUI 显示 OFFLINE 时先检查 `managementKey` 是否为空（空 key 会让 `/v0/webui/*` 返回 503）。

## 6. 签名与发布

- 开发期：Windows 测试签名（testsigning）；macOS 使用本地 sandbox，无扩展签名。
- 生产：Windows 需要 EV 证书 + Microsoft attestation；macOS Network Extension 需要付费开发者签名。两者均未完成。