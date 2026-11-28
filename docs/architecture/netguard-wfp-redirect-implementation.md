# WFP 透明重定向实现方案（基于官方 sample）

参考：`microsoft/Windows-driver-samples` → `network/trans/WFPSampler/sys/ClassifyFunctions_ProxyCallouts.cpp`。

## 关键契约

1. redirect 层 callout 必须用 `FwpsCalloutRegister1` + `FWPS_CALLOUT_CLASSIFY_FN1`，不能 Register0/classifyFn0。
2. 每次 classify 先 `FwpsQueryConnectionRedirectState`：
   - `NOT_REDIRECTED` / `REDIRECTED_BY_OTHER` → 继续
   - `REDIRECTED_BY_SELF` → permit 放行
   - `PREVIOUSLY_REDIRECTED_BY_SELF` → 不再重定向
3. `FwpsAcquireClassifyHandle0(classifyContext, ...)`（用 classifyFn1 的 `classifyContext`，不是 inFixedValues）。
4. `FwpsAcquireWritableLayerDataPointer0` 取 `FWPS_CONNECT_REQUEST0`。
5. `localRedirectContext` 分配 **2 × SOCKADDR_STORAGE**：original remote + local，WFP 负责释放。
6. `localRedirectHandle` = `FwpsRedirectHandleCreate0` 的句柄；`localRedirectTargetPID` = 用户态 listener 进程 PID。
7. 地址改写：local 为 ANY 时 remote 设为 loopback；否则 remote 设为 local 地址；remote port 设为代理端口。
8. `portReservationToken` 必须由用户态先 `FwpsReservePort`/`FwpsCreatePortReservation` 提供，经 IOCTL 传入驱动。
9. `FwpsApplyModifiedLayerData0(handle, request, 0)`，再 permit。
10. 用户态代理 accept 后：
    - `SIO_QUERY_WFP_CONNECTION_REDIRECT_RECORDS` 取 records
    - `SIO_QUERY_WFP_CONNECTION_REDIRECT_CONTEXT` 取原始 remote/local
    - 与代理上游建立连接后，用 `SIO_SET_WFP_CONNECTION_REDIRECT_RECORDS` 把 records 设到代理 socket

## 当前驱动缺项

- 未调用 `FwpsQueryConnectionRedirectState`
- 未设置 `portReservationToken`
- `localRedirectContext` 结构错误（应为 2×SOCKADDR_STORAGE）
- 用户态未查询/设置 redirect records
- VM 加载 Register1 版本仍 `0xD1`，需先解决 callout 注册/IRQL 问题

## 验收步骤

1. VM 内加载驱动无 bugcheck
2. 用户态 listener 收到 accept
3. `SIO_QUERY_WFP_CONNECTION_REDIRECT_CONTEXT` 返回原始目标
4. 经代理 CONNECT 打开页面，代理日志出现目标
5. 代理断开时连接失败，无直连
6. 双实例不同代理出口 IP 不同