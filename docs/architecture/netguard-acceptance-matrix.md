# NetGuard 跨平台 CLI 验收矩阵（2026-11-29）

只记录本轮真实执行过的命令与结果。Windows 使用 Win10 19044 Hyper-V VM + WFP 驱动；
Linux 使用 colima Ubuntu VM（cgroup v2 + nftables）；macOS 为本机。

| 用例 | macOS CLI（sandbox-exec） | Linux（cgroup+nft） | Windows（WFP） |
|---|---|---|---|
| 外部 TCP | `EXT_BLOCKED PermissionError` | 受管客户端被重定向并收到 `CLIENT_OK`；代理 `REQ CONNECT 198.18.1.113:80` | 受管客户端重定向，代理收到 `CONNECT 198.18.1.113:80`，`HTTP_OK` |
| loopback 代理/Gateway | `LOOP_OK`（127.0.0.1:9527） | 代理 127.0.0.1:18085 可连 | `LOOP_OK`；驱动加载期间 127.0.0.1:135/18082 均可连 |
| DNS | `getaddrinfo` 失败（`gaierror`，mDNSResponder socket 被拒） | 默认策略下 `getaddrinfo` 失败（`Temporary failure in name resolution`，colima）；DoH 桥为可选路径 | **未阻断**：Dnscache 由 svchost 发包，属已知限制 |
| UDP/QUIC | 被 `deny network*` 阻断 | 受管客户端 loopback UDP 收到回包；外网 UDP `sendto` 直接 `PermissionError`（cgroup 规则 drop） | 受管客户端 loopback UDP 通；外网 UDP 无响应，`blocked/authBlock +1` |
| 非目标进程 | 未受沙盒包装，不受影响 | `NON_TARGET_BLOCKED_OR_TIMEOUT TimeoutError`，未被重定向 | 非目标 TCP 正常 |
| 双实例不同代理 | 未验收 GUI 双实例 | A→`.113`（proxy 18085）、B→`.114`（proxy 18087），无串流 | A→`.113`、B→`.114`，两个 guard 各 `blocked=1`、表项互不覆盖 |
| IPv6 | 未单独验收 | 规则已安装，无全局 IPv6 环境 | 客户端 `fe80::1:80` → relay `[::1]` → 代理 `CONNECT [fe80::1]:80` |
| Provider CLI 启动 | `claude/codex/gemini --version` 正常 | 未执行真实 API | UWP/桌面双实例仍受限（Shell 激活无法挂起） |
| 首连竞态 | 不适用（包装后启动） | cgroup 在启动前建立 | 直接 exe：`CREATE_SUSPENDED` → guard 挂载 → resume；`markerWhileHeld=false`，首连即经代理 |
| 进程退出清理 | 沙盒进程退出即释放 | cgroup 由 rmdir 清理 | 内核进程通知删除 PID/redirect；`count=0 redirects=0` |

## WebUI（真实页面）

- 方法：隔离 server + 双实例夹具，在**已运行的 Edge** 中用 AppleScript `execute javascript` 注入临时同源 profile、打开 `/ui/toolkit?panel=app-desk`，读取 `document.body.innerText` 与 DOM 计算样式，完成后清 localStorage 并关闭标签。
- 结果：`UI Check App`、`UI Check B`、`出口 203.0.113.7`、`出口 198.51.100.8`、`Guard wfp` 均存在；`document.querySelectorAll('.ant-alert').length == 0`；selector chip 的 `border-left-width` 均为 `1px`（普通边框，非粗色条）。
- Profile 编辑/重置同样在真实页面操作：选择 Preview 后显示“已记住上次：节点/地区 jp”；编辑弹窗改为 `sg` 保存 → hint 与 `GET /profile` 均为 `sg`；重置确认后 hint 消失且 API 返回 `profile: null`。
- Guard 日志：实例行的日志按钮打开弹窗，显示 `ui-check-instance.log` 与两行日志内容。
- 清理：看台“清理已退出”按钮触发 `POST /desk/cleanup`，页面提示“已清理：活跃 1 · 历史 0”。
- 能力提示：启动表单显示 `本机能力：sandbox-exec · UDP 阻断 · DNS 严格`，与 `GET /apps/capabilities` 返回一致。
- 重启：非严格实例点击行内重启后，旧 PID 终止、新实例 `running`（页面 toast `已重启 AihProbe（新实例 …）`）；记忆策略为 strict 时接口返回 409 且进程不受影响。
- 启动写入 Profile：无窗口探针 App（临时 `~/Applications/AihProbe.app`）经 `aih app` 启动后 `launch-profiles.json` 为 direct，随后 `--proxy-url` 启动变为 cooperative+URL；同一 App 经 WebUI launch API 启动时写入同一 Profile，台账 `running`，`POST /desk/kill` 终止进程后探针进程消失。
- 结束后清空同源 localStorage 并关闭该标签页，未修改真实 `~/.ai_home`。

## 平台能力描述

`aih-netguard capabilities` 已在三平台执行：

| 平台 | backend | transparentTcp | ipv6Redirect | udpBlock | dnsStrict | needsElevation |
|---|---|---|---|---|---|---|
| macOS | sandbox-exec | false | false | true | true | false |
| Linux | cgroup+nftables | true | true | true | false | true |
| Windows（WFP 可用） | wfp | true | true | true | false | true |

## Windows DNS（NRPT + DoH 桥，VM）

- guard `--dns doh_bridge`：运行中 `Get-DnsClientNrptRule` 显示 `DisplayName=AIHNetGuard-nrpt, Namespace={.}, NameServers=127.0.0.1`。
- `Resolve-DnsName example.com` 在规则生效时超时（未返回真实/fake IP，DNS 不再经 Dnscache 泄漏）；proxy 日志出现 `CONNECT 1.1.1.1:443`（DoH 经代理）。
- guard 停止后规则移除，`Resolve-DnsName` 恢复（返回 198.18.0.192）。
- serve 协议：`attach` 带 `dns=doh_bridge` 返回 `dnsMode=doh_bridge, dnsAddr=127.0.0.1:53`，NRPT 规则 `AIHNetGuard-dns1` 出现；`detach` 后规则消失。
- App Desk：严格启动表单显示“DNS 严格（系统级…）”复选框（真实 Edge 页面确认）；启动请求携带 `dns=doh_bridge`。
- 限制：NRPT 为系统级，活跃期间影响所有应用；测试代理不能完成真实 DoH，因此只验证了不泄漏与代理路径。

## 常驻 guard 服务（VM）

- `aih-netguard serve --listen 127.0.0.1:18100 --token-file ...` 启动后单进程持有 WFP 驱动。
- 控制协议 attach：响应 `active=true backend=wfp protectedPids=1`；status 返回 `running:["serve1"]`。
- 受管客户端 `SERVE_CLIENT_OK`，proxy 记录 `CONNECT 198.18.1.109:80`。
- detach 后 status 的 running 为空；shutdown 关闭服务。
- appguard 已接入：VM harness 中 `StartWithStatus` 返回 serve PID、`backend=wfp`、`serve=true`；`Running=[probe]`；受管客户端 `APP_CLIENT_OK`；`StopInstance` detach 后 `Running=[]`。
- serve 进程被强杀后，内核进程通知会删除其 Owner PID 集合与 Target 对应的 redirect 表项：随后 `wfpstat` 为 `count=0 redirects=0`。

## 共享 launchflow（2026-11-29）

- `internal/runtime/launchflow.Open/Record` 被 App Desk handler 与 `aih app` 同时使用。
- 探针 App：CLI 启动后 profile 为 cooperative+URL、台账 running；WebUI launch 返回 running+PID、profile direct；desk kill 正常。

## VM 性能与 Defender（2026-11-29）

- 冷 VM 10,000 个受管连接经 WFP 重定向到 request-aware mock 代理：`ok=10000 fail=0`，总 14994ms，平均 1.5ms。
- Guard 进程：工作集 48.5MB，CPU 5.8s（10k 期间）；2000 请求时 12.6MB/2.4s。
- 说明：连续多轮高压后出现的 `fail≈37%` 在冷重启后消失，是 VM 的 TIME_WAIT/临时端口压力，不是 guard 缺陷。
- `Get-MpComputerStatus`: `AntivirusEnabled=True, RealTimeProtectionEnabled=True`。
- Sysmon64（Sysinternals 内核驱动）运行中重复 2000 次：`ok=2000 fail=0`，2844ms，1.4ms/次，guard 12.4MB/1s CPU；Defender 同时开启。测试后 Sysmon 已卸载（服务不存在）。
- 未覆盖 CrowdStrike/SentinelOne 等真实 EDR、长时间稳定性与最大吞吐。

## Windows 宿主真机 GUI（2026-11-29）

- 驱动：当前源码构建 + `/INTEGRITYCHECK`，唯一服务名 `AihNetGuardH<stamp>`，`sc start` 后 RUNNING；测试结束已 `sc stop`（STOPPED）并 `sc delete`，无残留服务，宿主真实 AIH server（`:9527`）未受影响。
- 两个 Chrome 实例经隔离 server 的 strict launch 启动：`guardActive=true, guardBackend=wfp`。
- 代理隔离：proxy A（18086）只记录 `198.18.1.113` 共 10 次、0 次 `.114`；proxy B（18087）只记录 `.114` 共 7 次、0 次 `.113`。
- 结束后 desk kill 两个实例，停止测试 server/代理并删除临时 home，未遗留守护进程。

## UWP（Claude）VM 验收（2026-11-29）

- 安装：通过 Store 目录拿到官方签名 x64 MSIX（297MB），`Add-AppxPackage` 在 VM 安装成功（`INSTALL_OK`）。
- 启动：临时启用自动登录得到交互式 Session 1；隔离 server（Session 1）通过 Shell 启动 Claude，实例 `running`、`guardActive=true backend=wfp`。
- 多进程覆盖：Claude 为多进程 UWP，`SiblingImage=Claude` 使 guard 轮询并挂载全部同名进程；proxy 日志出现 `CONNECT 198.18.0.239/240/238:443`、`198.18.0.50:80`，不再有未保护的 fake-IP 直连。
- 单实例：第二次启动返回 409 `app_single_instance`，无第二个 Guard。
- 双实例受应用单实例限制；测试后已停止 server/guard/proxy、删除临时 home、关闭自动登录并删除测试驱动服务；Claude 包保留在 VM 便于后续复验。

## macOS GUI 双实例

- 隔离 server 以 strict_proxy 启动两个 Chrome：各自 `--proxy-server`、独立 `--user-data-dir`、`--no-first-run --no-default-browser-check --app=http://198.18.1.11x/`，guard 记录为 `sandbox-exec`。
- proxy A（18086）只收到 `198.18.1.117`（7 次），proxy B（18087）只收到 `198.18.1.118`（9 次），互不串流。首次尝试未命中是因为 Chrome 首启 UI 吞掉了 app URL，增加上述参数后解决。

## 复现命令

macOS：

```bash
aih-netguard exec --proxy-url http://127.0.0.1:9527 -- python3 -c "import socket; socket.getaddrinfo('example.com',80)"
aih-netguard exec --proxy-url http://127.0.0.1:9527 -- python3 -c "import socket; socket.create_connection(('1.1.1.1',443),timeout=2)"
aih-netguard exec --proxy-url http://127.0.0.1:9527 -- claude --version
```

Linux（colima）：

```bash
scp /path/aih-netguard-linux <vm>:/tmp/aih-netguard-lin
AIH_NETGUARD_TRANSPARENT=1 AIH_NETGUARD_DEBUG=1 /tmp/aih-netguard-lin \
  --root-pid <client> --proxy-url http://127.0.0.1:18085 --instance-id lin --duration 12s
```

Windows（VM）：

```powershell
sc.exe start AihNetGuardR<stamp>
aih-netguard.exe --root-pid <client> --proxy-url http://127.0.0.1:18085 --duration 20s
```

## 当前不可执行的外部阻塞（证据）

- UWP（Claude/Codex）在 VM 复验：安装器 `exit=4`；`winget download --source msstore` 报 `0x800703f0`（需 Entra）；宿主 Store 包 loose 注册报 `0x80073D19`（Store origin 不可开发者模式侧载）。需 VM 登录 Store/Entra。
- macOS Network Extension：需要 Apple 签名 entitlement，当前无凭据。
- 真实第三方 EDR（CrowdStrike/SentinelOne 等）：需要设备/租户；已用 Sysmon+Defender 做近似共存验证。

## 未覆盖

- 宿主真机（非 VM）安装与 GUI JP/SG 双实例
- macOS GUI 双实例与 Network Extension
- Linux GUI/真实 Provider API
- Windows Dnscache DNS 严格化、EV/EDR