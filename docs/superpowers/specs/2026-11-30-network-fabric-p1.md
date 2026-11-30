# Network Fabric P1 — 安装身份与认证通道

状态：基础实现，尚未接入生产业务；P0 迁移门禁仍开放。

## 目标和范围
每个安装持有独立 Ed25519 身份；Node ID 从公钥派生。节点信任不等于地址或传输插件身份。由授权的本机管理者明确批准设备公钥与服务范围，禁止自动配对。TLS 1.3 双向认证使用设备公钥 pin（不是 WebPKI），每次连接协商服务 ALPN，客户端必须等待服务端的已认证 ready byte。身份认证成功不表示已证明 LAN/P2P/DERP/出口路径；P0 Authorize 的路径证据不可从 TLS 成功伪造。路由层仍需独立实现。

## 模块与边界
- core/network/trust.go：信任记录校验、服务 ID、不可变复制。
- internal/adapters/networkidentity：专用 identity.db；本机私有目录 0700/文件 0600，SQLite 原子身份生成、CAS epoch 更新。损坏的 key fail closed。私钥当前为受文件权限保护的本地明文，不宣称硬件密钥库或静态加密；Windows 暂拒绝，待 ACL/DPAPI 适配。不得复制 identity.db 到其他安装。
- internal/runtime/networkfabric：IdentityStore 端口，Manager 拥有 TLS channel 生命周期，ApplyTrust 为本机管理操作，不暴露公网管理 API。Dial/Accept 消费已连接且归属明确的 transport；raw 由调用移交。TLS 1.3、双向证书签名与 pin 验证，服务 ALPN，握手后重查 epoch，禁用会话票据，默认 10 秒握手。撤销或更新授权以 CAS 持久化后关闭该 peer 所有本地已登记通道；远端观察断开。单个安装仅允许一个运行 Manager 管理信任，外部进程写库与跨节点撤销分发不是当前保障范围。

## 尚未实现
交互式配对与指纹确认 UI、生产 server 生命周期接入、节点/服务/路径注册管理、可信 Adapter 选路及路径证据、分布式撤销、Windows 密钥存储、证书轮换策略（目前启动生成 365 天证书）、限流和连接资源预算、P2–P6。禁止以本地双节点验证宣称跨设备 P2P 或生产完成。上线前必须定义单进程所有权、密钥备份/恢复策略、用户授权、路径准入、错误映射与服务接入。

## 验证
真实 Mac loopback TCP 两个独立数据库与真实 TLS 双向握手，14 个 PASS（身份独立/持久化、无信任/单向信任拒绝、双向认证、双向数据、服务/错误目标拒绝、撤销断开、持久化、重连拒绝、过期 epoch 拒绝）。日志 .test-artifacts/network-fabric-continue-20261130/mtls.log。新包无单元测试文件；go test 只计编译，go vet 通过。独立 reviewer 不可用，self_review/plan_check，未部署/未更改生产身份库。
