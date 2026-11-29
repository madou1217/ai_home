# WFP 透明重定向实现方案（per-PID，已在 Win10 VM 验收）

参考：`microsoft/Windows-driver-samples` → `network/trans/WFPSampler/sys/ClassifyFunctions_ProxyCallouts.cpp`。

## 关键契约

1. redirect 层 callout 必须用 `FwpsCalloutRegister1` + `FWPS_CALLOUT_CLASSIFY_FN1`，不能 Register0/classifyFn0。
2. 每次 classify 先 `FwpsQueryConnectionRedirectState`：
   - `REDIRECTED_BY_SELF` / `PREVIOUSLY_REDIRECTED_BY_SELF` → permit，避免重定向环。
3. `FwpsAcquireClassifyHandle0(classifyContext, ...)`（用 classifyFn1 的 `classifyContext`，不是 inFixedValues）。
4. `FwpsAcquireWritableLayerDataPointer0` 取 `FWPS_CONNECT_REQUEST0`。
5. `localRedirectContext` = 20 字节 `{UCHAR Address[16]; USHORT Port; USHORT Family}`；V4 放在 Address[12..16]（Go 端按网络字节序还原），V6 为完整 16 字节。用户态 `SIO_QUERY_WFP_CONNECTION_REDIRECT_CONTEXT` 读回原始目标。
6. `localRedirectHandle` = `FwpsRedirectHandleCreate0`；`localRedirectTargetPID` = 该实例 guard 进程 PID。
7. 地址改写：V4 在 local 为 ANY 时 remote 设为 127.0.0.1，否则用 local 地址；V6 一律改写为 `::1`（SOCKADDR_IN6）。remote port 用该实例对应 family 的 relay 端口。
8. 每个 guard 同时监听 `127.0.0.1` 与 `[::1]` 两个 relay 端口；驱动表项为 `{ClientPid, RelayPortV4, RelayPortV6, TargetPid}`，classify 按 family 选择端口。
8. `FwpsApplyModifiedLayerData0(handle, request, 0)`，再 permit。

## per-PID 映射与隔离

- 驱动维护 `ClientPid → {RelayPort, TargetPid}`（最多 256 项，`0x804` ADD / `0x805` DEL，按 ClientPid 覆盖）。
- classify 的判定顺序（**必须**）：
  1. 非受管 PID 且无表项 → permit（redirect 层过滤器是终止型且命中所有连接，否则会挡掉代理与系统流量）。
  2. 带 redirect records 且已由本句柄重定向 → permit。
  3. 受管 PID 但无表项 → block（fail closed）。
  4. 有表项 → 改写目标并 permit。
- redirect 仅用于 TCP：classify 先读 `IP_PROTOCOL`，非 6（UDP/QUIC）直接走 apply+permit，交给 ALE_AUTH_CONNECT 按受管 PID fail-closed 阻断；避免给 UDP 打上无效的 localRedirect。
- 受管 PID 集合按 owner（guard 进程 PID）分桶：`0x806` ADD_PIDS（先清同 owner 再写入）/ `0x807` DEL_PIDS。多个 guard 共享同一驱动时互不覆盖。
- 用户态 prune 掉退出的 PID 时，同步发送 DEL_REDIRECT，避免表项泄漏。
- 内核侧 `PsSetCreateProcessNotifyRoutineEx` 在进程退出时立即清理该 PID 的桶与 redirect 表项；PID 在通知回调完成前不会被复用，因此消除了用户态 250ms 窗口。
- 使用该 API 的驱动必须以 `/INTEGRITYCHECK` 链接（`IMAGE_DLLCHARACTERISTICS_FORCE_INTEGRITY`），否则注册返回 `STATUS_ACCESS_DENIED`，`sc start` 表现为错误 5。

## loopback 豁免（实测关键）

- `FWPM_CONDITION_FLAGS` + `IS_LOOPBACK` 在 AUTH/redirect 层不填充，permit 过滤器不命中；终止型 callout 在 loopback 上不被调用，WFP 会直接返回 **WSAEACCES 10013**。
- 正确做法：在 ALE_AUTH_CONNECT 加高权重（10）permit 过滤器，条件为 `FWPM_CONDITION_IP_REMOTE_ADDRESS` + `FWP_V4_ADDR_AND_MASK {0x7F000000, 0xFF000000}`；V6 用 `FWP_BYTE_ARRAY16_TYPE` ::1。
- redirect 层 classify 自身也先按 `FWPS_FIELD_ALE_CONNECT_REDIRECT_V*_IP_REMOTE_ADDRESS` 判断 loopback 并直接 permit。

## redirect records 的取舍

- `SIO_QUERY_WFP_CONNECTION_REDIRECT_RECORDS` 仍可用于诊断，但 **不要** `SIO_SET_...` 到代理/relay 的出站 socket：带 records 连接 loopback 代理会被 WFP 拒绝（10013）。
- per-PID 语义下代理进程本身不受管，AUTH/permit 过滤器已放行，无需借用 records 身份。

## App Desk 集成

- `appguard` 在 Windows 先探测 `netguard.WFPDeviceAvailable()`：可用则后端 `wfp`，否则回落到 WinDivert。
- 后端为 `wfp` 时 `appguard.Start` 自动注入 `AIH_NETGUARD_TRANSPARENT=1`，桌面应用无需支持 `--proxy-server` 也能被该实例的代理接管。
- CLI 直接运行 `aih-netguard` 仍默认阻断模式，透明重定向需显式 `AIH_NETGUARD_TRANSPARENT=1`，便于诊断与回退。

## 每实例审计计数

- 驱动维护 `{Owner=guard PID, Blocked, Redirected}` 表：AUTH 阻断时按被阻断 PID 反查 redirect 表项得到 owner；重定向成功时直接用 target PID 记账。
- `GET_STATUS` 可带 4 字节 owner 输入；guard 查询自己的行，`GuardStatus.Blocked` 不再被其它实例污染。无输入时返回全局计数。
- owner 进程退出由进程通知回调删除其行；VM 双实例 UDP 阻断验证：A=1、B=1、全局=4、`ownerMisses=0`。

## 启动竞态（suspended）

- `applaunch.ProxyOptions.HoldFor` 仅在 Windows 直接 `CreateProcess` 路径生效（普通 exe、以及 shell 条目解析出的 Chromium exe）。
- 流程：`CREATE_SUSPENDED` → `HoldFor(pid)`（App Desk 在此启动 guard 并挂 PID/redirect）→ `NtResumeProcess`。进程的首条指令在 guard 生效之后才执行。
- Shell/UWP 激活（`cmd /c start` / AppsFolder）无法 suspend，仍走启动后扫描挂载；这是明确边界。
- VM harness 证据：`markerBefore=false markerWhileHeld=false`（挂起 2.5s 期间子进程未写标记）→ resume 后 `CHILD_RESULT=HTTP_OK`，代理日志 `REQ CONNECT 198.18.1.113:80`；harness 强杀 guard 后内核通知把 `count/redirects` 清回 0。

## 验收证据（Win10 19044 Hyper-V VM，2026-11-29）

1. 单实例：受保护客户端 `HTTP_OK`，mock proxy 记录 `REQ CONNECT 198.18.1.113:80`。
2. 双实例：client A → `CONNECT 198.18.1.113:80`（proxy A 18081），client B → `CONNECT 198.18.1.114:80`（proxy B 18083）；两端客户端均 `OK`，没有串流。
3. 生命周期：每个 guard `redirects=1→2`（含子进程），退出后 `count=0 redirects=0`；重复运行不累积。
4. loopback：驱动加载期间 `TcpClient 127.0.0.1:135/18082` 成功；外部连接不受影响。
5. UDP：受保护客户端 loopback UDP 收到回包；外网 UDP `UDP_EXT_SENT` 后无响应，`blocked +1`、`authBlock +1`、`lastPid=客户端`。
6. IPv6：客户端连 `fe80::1:80` 在 8ms 内连到 `[::1]` relay，代理日志 `REQ CONNECT [fe80::1]:80`；IPv4 双实例目标仍为 198.18.1.113/114，无字节序回退。
7. 内核清理：探针 `ADD_PIDS(owner=self,pid=self)+ADD_REDIRECT(self)` 后退出，无任何用户态 DEL，2s 后 `count=0 redirects=0`。

## 仍待完成

- 宿主机（非 VM）部署与 GUI 真机验收。
- PID 复用窗口已由内核进程退出通知关闭；用户态 create-time 校验仍保留作双保险。
- 常驻控制服务与驱动生命周期（当前每 guard 直接持有设备）。
