# Network Fabric P1 — 安装身份与认证通道

状态：基础实现，尚未接入生产业务；P0 迁移门禁仍开放。

## 目标和范围
每个安装持有独立 Ed25519 身份；Node ID 从公钥派生。节点信任不等于地址或传输插件身份。由授权的本机管理者明确批准设备公钥与服务范围，禁止自动配对。TLS 1.3 双向认证使用设备公钥 pin（不是 WebPKI），每次连接协商服务 ALPN，客户端必须等待服务端的已认证 ready byte。身份认证成功不表示已证明 LAN/P2P/DERP/出口路径；P0 Authorize 的路径证据不可从 TLS 成功伪造。路由层仍需独立实现。

## 模块与边界
- core/network/trust.go：信任记录校验、服务 ID、不可变复制。
- internal/adapters/networkidentity：专用 identity.db；本机私有目录 0700/文件 0600，SQLite 原子身份生成、CAS epoch 更新。损坏的 key fail closed。私钥当前为受文件权限保护的本地明文，不宣称硬件密钥库或静态加密；Windows 暂拒绝，待 ACL/DPAPI 适配。不得复制 identity.db 到其他安装。
- internal/runtime/networkfabric：IdentityStore 端口，Manager 拥有 TLS channel 生命周期，ApplyTrust 为本机管理操作，不暴露公网管理 API。Dial/Accept 消费已连接且归属明确的 transport；raw 由调用移交。TLS 1.3、双向证书签名与 pin 验证，服务 ALPN，握手后重查 epoch，禁用会话票据，默认 10 秒握手。撤销或更新授权以 CAS 持久化后关闭该 peer 所有本地已登记通道；远端观察断开。单个安装仅允许一个运行 Manager 管理信任，外部进程写库与跨节点撤销分发不是当前保障范围。

## 尚未实现
交互式配对与指纹确认 UI、生产 server 生命周期接入、持久化节点/服务/路径管理、自动发现及可信多协议 Adapter 选路、分布式撤销、Windows 密钥存储、证书轮换策略（目前启动生成 365 天证书）、限流和连接资源预算、除首个 TCP adapter 外的 P2–P6。禁止以本地双节点验证宣称跨设备 P2P 或生产完成。上线前必须定义单进程所有权、密钥备份/恢复策略、用户授权、路径准入、错误映射与服务接入。

## 验证
真实 Mac loopback TCP 两个独立数据库与真实 TLS 双向握手，14 个 PASS（身份独立/持久化、无信任/单向信任拒绝、双向认证、双向数据、服务/错误目标拒绝、撤销断开、持久化、重连拒绝、过期 epoch 拒绝）。日志 .test-artifacts/network-fabric-continue-20261130/mtls.log。新包无单元测试文件；go test 只计编译，go vet 通过。独立 reviewer 不可用，self_review/plan_check，未部署/未更改生产身份库。


## 路径基线（P1-E 初步实现，P2 首个适配器）
- core/network/path.go：Candidate 显式声明 source/target/service/path/transport/endpoint/预期 mode，配置不是观测证据。
- networkfabric.Registry：本机内存注册，按节点/服务列出候选；同 ID 冲突拒绝，移除只禁止新连接，不充当信任撤销。
- networkfabric.Dialer.DialPath：业务应走此策略入口，先核对本机/目标/服务/mode、信任和固定出口；固定出口尚无保障适配器时在打开 socket 前拒绝。只调用已登记的可信进程内 Transport；不会隐式尝试备用路径。
- networktransport.TCP：只拨号到已登记字面 IP/端口，不通过 HTTP 或环境代理；核验实际 remote socket endpoint。新增 tcp-endpoint mode，绝不等价于 direct-p2p/LAN/NAT 穿透或独立带宽。TLS 证明节点身份，实际 socket 证明 TCP endpoint，P0 Authorize 对两者与 path ID/服务/epoch/时效共同校验。其他传输证据由后续受信任适配器提供。
- 本轮实测 7 项：候选注册、ID 冲突拒绝、固定出口拒绝、禁止 TCP 替代 P2P、被拒策略产生零入站连接、经统一 Dial 发送真实数据、移除路径禁止新连接。path.log 与 mtls-race.log 均由 go run -race 实际运行，未检测到 race；仍非跨设备或生产验收。
- 未接生产服务、未实现路径生命周期持久化/自动发现、连接资源预算及分布式撤销。使用端必须 Close channel，管理接口必须统一由单 Manager 拥有；不得将低层认证 Dial/Accept 直接当作路由策略入口。


## 本机持久化、配对及所有权补充
- Darwin/Linux 身份目录使用 kernel flock 独占租约；Store 拒绝重复打开，Manager 在 Store 内进一步独占；先关闭 Manager，再释放 Store。仅约束合作进程，不防同 UID 恶意进程。Windows 仍 fail closed，未实现 ACL/DPAPI。
- BeginPair 将设备公钥登记为 pending；ConfirmPair 要求通过独立渠道核验完整 Node ID、明确 service scopes、CAS epoch 才批准。仅本机管理方法，未暴露 WebUI/HTTP/CLI；不能把网络声明的指纹当作独立确认。
- path_candidates 在私有 identity.db 内持久化；OpenRegistry 严格校验本机 source 与所有候选，先持久化再更新内存，冲突拒绝；单 Manager 下只创建一个持久化 Registry。移除只阻止新连接，不等价于撤销已建立会话。拨号结束再次核对候选；不声明实际 P2P。
- .test-artifacts/network-fabric-next-20261130/persistence.log：真实 SQLite、独立子进程、重启、实际 TCP mTLS，12 项 PASS，race detector 通过。无生产身份数据库修改。


## P2 SSH Adapter
- internal/adapters/networktransport/ssh.go 复用 sshremote.Dial/DialTCP；由可信本机 resolver 提供目标/跳板配置，路径数据库不存 SSH 密码或私钥。仅允许 final SSH host 字面 loopback listener，禁止 remote shell，真实 SSH forward 证据使用独立 ssh-forward mode，不宣称直连、独立带宽或指定出口。
- 新增 sshremote.Config.StrictHostKeyChecking：Fabric 所有 SSH hop 使用预先核验的 known_hosts，不自动接收/写入新 host key，不允许自定义回调绕开；其他现有 SSH 业务默认不变。
- 每条通道独占 SSH transport；底层 channel deadline 不支持时，以到期关闭该 SSH transport 实现 fail closed，超时后须重新连接。TLS 仍独立验证目标 AIH Node ID 与 service scope。
- .test-artifacts/network-fabric-next-20261130/ssh.log：真实临时 SSH server、真实 TCP direct-tcpip、真实嵌套 TLS 1.3、4 项 PASS，race detector 通过。首次临时探针编译错误已修正后重跑。未使用生产 SSH credentials，未执行 remote command。真实 Mac/Windows/AWS 及多跳验收仍待完成。


## 实验性 CLI 与受控真机验收入口
新增 aih network 子命令，默认不启动任何监听；用户显式启动前台 probe-listen，拒绝 wildcard，非 loopback 需要额外 --allow-non-loopback；只提供 fabric-probe 服务，最大 16 并发，TLS 握手与 32 字节挑战响应有时间预算。退出关闭监听与连接。所有配对/路径管理是本机离线操作；运行 listener 时独占 identity store，先停止再更改信任。没有公网管理 API、没有文件或命令执行接口、没有接管现有生产 Server。
- identity 输出公钥与 Node ID；pair-begin 登记 pending；pair-confirm 要求独立确认完整 Node ID、epoch、服务；revoke 依 CAS 撤销。
- path-add/path-remove 持久化 probe 的字面 IP TCP 候选；probe-dial 使用统一 DialPath 与真实随机挑战响应。仅 TCP CLI，SSH adapter 暂由 Go resolver 集成使用。输出 connectionAndProbeMs 是连接+握手+挑战总时长，不是 RTT。
- 整个 cmd/aih 构建成功，使用 .test-artifacts/network-fabric-next-20261130/aih 实际二进制、两个独立 OS 进程和各自临时 AIH_HOME_DIR，10 项 CLI PASS；证据 cli.log。没有替换系统 aih 或写生产身份库。Darwin/Linux 源码，Mac 真机验证；Windows 仍待安全存储适配。

## 双设备验收操作
由设备本机管理员/所有者分别执行新版 aih network identity，交换 publicKey 并独立核验完整 nodeId；双方 pair-begin 对方公钥，pair-confirm 对方 nodeId 与独立验证值、pending epoch（新记录 1）及 fabric-probe scope。B 在明确批准的测试 IP/端口上启动 probe-listen，A path-add 指向 B 的地址后 probe-dial。非 loopback 必须显式允许且限制网络暴露，不使用 wildcard。测试完成停止前台 listener，清理测试路径并按需要撤销临时信任。必须记录两台真实设备、路径、版本、路由、握手及数据结果。TCP 仅证明指定 endpoint+mTLS，不宣称 WireGuard/Tailscale/P2P 直连；对应 Adapter 和底层独立证据仍需实现。


## Windows 身份存储适配（源码完成，真机待验）
- Windows 新建专用目录时指定当前用户/SYSTEM 的受保护 DACL，现有目录/数据库/锁文件及 SQLite sidecar 逐项校验所有者、ACL、reparse point 与普通文件硬链接数；不自动修复不安全既有目录。Windows 下的 Unix mode 位不是权限证明。
- Ed25519 私钥以当前用户 DPAPI (CRYPTPROTECT_UI_FORBIDDEN) 加密后写入 SQLite，使用带版本 envelope；不使用 machine scope，不接受明文或损坏 envelope。peer trust/path 数据仍由私有 ACL 保护，不宣称整个 DB 加密。Windows 管理员及同用户进程不属于此隔离边界。
- Windows 使用 LockFileEx 独占 owner.lock；Mac/Linux 保持 flock。目录所属进程唯一、Manager 独占不变。
- Windows amd64/arm64 Go 包交叉编译通过；Mac 真实持久化/配对/重启/双进程排斥 12 项 PASS，race detector 通过。日志 .test-artifacts/network-fabric-stage3-20261130/persistence.log。Windows DACL/DPAPI/锁的真实行为尚未验证，不能当作生产支持。必须在 Windows 普通用户与不同用户的独立目录验证后才部署。


## 有界生命周期与显式路径回退（P1-F / P4 基线）
- Manager 跟踪握手中的真实连接，最多 32 个 pending、256 个已认证连接；Close 拒绝新握手、关闭 pending/active sockets，等待握手退出后才释放 identity store 所有权；并发 Close 等待同一完成信号。这是运行核心生命周期，不等于生产 AIH Server 接入。
- DialAny 仅接受调用者明确枚举的 1–8 条已登记路径，全部核对同 source/target/service/allowed mode 后才连接。固定出口仍无支持 adapter，预先拒绝。20 秒总连接预算；仅 TCP 拨号阶段真实网络错误允许回退；TLS/身份/信任/服务/路径证据/SSH 认证/策略拒绝均立即失败。应用数据不重放，已建立通道断链后的业务恢复仍待实现。
- 每个 Dialer 维护最多 256 条基于完整 Candidate 的短期连接健康记录，60 秒有效；优先最近成功连接，再未知，再近期连接失败；已成功者按连接与认证总耗时排序。authenticated 仅表示连接和认证成功，不代表服务可达、网络 RTT 或吞吐量。拒绝前置策略不污染健康记录。无后台自动探测、无跨进程持久化，不能当作完整调度器。
- CLI probe-any <node-id> <path-id> <path-id>... 使用显式 TCP 路径集合、真实 32 字节认证挑战，输出选中路径及各次连接证据；认证后挑战失败不回退。没有新增隐式网络路径。
- 实际 Mac 隔离验证 11 项（selection.log，go run -race）：真实 TCP 拒绝后安全回退、健康观测/排序、全量预检、固定出口与 P2P-only 拒绝、第三节点身份失败不回退、32 个待握手连接后拒绝第 33 个、关闭中断握手、身份租约释放。SSH 4 项 race 回归（ssh-regression.log）；实际新 CLI 双进程故障切换 4 项（cli-failover.log）；完整 CLI build / Go Vet 通过。所有证据位于 .test-artifacts/network-fabric-stage3-20261130。


## P2 Tailscale / WireGuard 数据面（本轮源码及负例验收）
- Tailscale adapter 由可信本机 resolver 提供绝对 CLI 路径、指定 daemon Unix socket、已确认 peer ID；真实 status JSON 校验 Running、在线 peer 与目标 IP 一一对应。通过 tailscale nc 的 stdin/stdout 承载实际 TLS 通信，无 OS TCP fallback。mode tailscale-stream 仅表示 overlay 传输，不是 Direct/DERP 判定。用户态 daemon 无需新增代理端口。调用端持有 stream、关闭进程及 pipe，TLS 完成后才允许业务数据。当前 Darwin/Linux 实现；Windows Tailscale IPC 待适配。
- WireGuard adapter 由可信 resolver 指定 wg、真实接口名（Mac 实际 utunN）与 peer 公钥；wg allowed-ips 最长前缀映射，接口绑定（Darwin IP_BOUND_IF/IPV6_BOUND_IF、Linux SO_BINDTODEVICE）、实际 remote socket 及近期 peer 握手；前后检查 peer mapping。读取权限或接口绑定失败即拒绝，无 sudo、无路由修改。Windows 暂拒绝绑定。该证据不区分 native UDP 与 WG-over-SSH，不声称物理直连。
- CLI path-add-overlay / probe-overlay 明确注册 mode 和传输、使用本地提供的 binary/socket/interface/peer selector；仍由节点公钥 mTLS 与服务策略校验，不写入生产 plugin 配置。此处尚未连接 pluginhost 的自动发现/resolver，未在运行 AIH 中部署。
- Mac 主 daemon Running / 1 online peer，第二 socket status timeout，wg show interfaces 为空；真实 CLI/Go 包编译、Linux amd64 与 Windows amd64 adapter 交叉编译、go vet 通过。overlay-check.log 的 6 个 PASS 是真实 daemon peer 映射/系统接口负向检查，race detector 无报告。无真实已认证 overlay 数据交换，禁止把负例当成正向验收。继续需要第二台设备、受控 peer listener 与 WG 管理员启停。


## P4 周期性认证探测
- WatchProbes 仅探测用户明确列举的 1–8 条不可变候选路径（同节点、服务、允许模式）；每周期重验信任和全部候选，单路径预算 18 秒、5–600 秒间隔、1–1000 周期，不重叠。只有 TCP 建连不可达可继续观察；认证、路径证据、策略或应用挑战失败立即退出。取消/输出失败退出，无常驻后台服务。
- ProbeSample reachable 仅在实际 mTLS + 随机 32 字节应用挑战成功后报告，区别于连接账本 authenticated；unavailable 表示拨号失败，rejected 表示终止的安全或应用错误。记录总耗时，不宣称 RTT 或带宽。
- CLI probe-watch 支持明确批准的 TCP 路径并输出 JSON lines，非生产 Health Manager；Go API 允许可信 adapter，当前不自动加载 overlay 配置。真实两独立 CLI 进程、两周期、活/死路径、频率/未知路径拒绝及撤销，6 项 PASS（watch.log），完整 CLI build 与 Go Vet 通过。未修改生产网络。


## P2 LAN 显式接口传输
- LAN adapter 使用明确批准的本机非 loopback interface/source IP；检查源地址确实属于该接口、目标在该地址的实际前缀内，再绑定 OS socket 到接口及源地址，核对实际本地/远端地址。禁止普通 TCP fallback。lan-interface 只证明同前缀及接口约束，不证明物理 LAN 直连、不等于 P2P 或自动发现；仍要求 Fabric mTLS 与 service scope。
- Darwin/Linux 复用接口绑定实现，其他系统拒绝。CLI path-add-overlay ... lan / probe-lan <path-id> <interface> <source-ip> 提供显式操作；没有新增自动发现广播或生产 listener。
- 实际 Mac en1 /24 私有地址上的临时双节点独立身份与实际 TCP + mTLS challenge 通过，loopback、off-subnet、direct-p2p mode 负例也通过，4 项 PASS（lan-check.log，race）。此为本机地址上的真实通信，不是两台物理设备同 LAN 验收。完整 CLI build、聚焦 go vet / compile 通过。

## P1 AIH Server opt-in 生命周期与管理面
- AIH_NETWORK_FABRIC_ENABLED=1 显式启用；AIH_NETWORK_FABRIC_PROBE_LISTEN 可为空或字面 loopback IP:port。默认不打开 identity store、不监听、不挂路由。Server composition 独占 store/manager/registry/dialer，完成装配后启动 probe listener；关闭先取消请求、关闭监听、等待 handler 与 probe workers，再 close manager/store。不改变现有业务路由。
- /v1/management/network-fabric/{snapshot,pair-begin,pair-confirm,revoke,path-add,path-remove,probe}：复用 Management Key，拒绝 Client Key、非字面 loopback RemoteAddr/Host 及常见代理头；无 /v0 alias。必须确保反代不转发此前缀（loopback 本身不证明无代理）。管理面只授予 fabric-probe 服务，不接受远端 transport credentials 或任意 service 激活；path-add/probe 仅私有/loopback TCP 地址，拒绝公网与 link-local。8 并发管理请求，8 KiB JSON，20s 请求处理上下文。无私钥输出。
- 实际编译 aih-server 和 aih，使用两个独立临时 HOME/AIH_HOME_DIR 的真实 Server 进程测试 12 项 PASS：禁用、鉴权与代理拒绝、独立身份、lease、配对、路径、mTLS challenge、撤销、graceful close、重启、CLI 接管。日志 .test-artifacts/network-fabric-server-20261130/server-probe.log。修复 clipboard startup prune 的 vet 控制流误报（保留相同调用与 cancel 语义）。Go Vet 宿主及相关包通过。
- 未部署；尚无跨设备 listener、业务迁移、overlay 自动 resolver、生产 WebUI、分布式撤销及管理员隧道验收。旧 offline CLI 在 Server 独占时必须拒绝；使用管理接口进行在线操作。

## Fabric WebUI 本机管理
- 网络连接器工具页新增 FabricTopologyPanel，复用 SectionCard/InlineNote/AppButton，单独展示设备身份公钥、信任状态、epoch、已登记路径及 listener。按需读取；配置不代表在线。支持 pending 公钥登记、独立完整 Node ID 确认、撤销确认、私有 TCP 路径登记/删除/认证探测；仅授予 fabric-probe。
- 仅字面 loopback 页面和本机 scope 才调用管理 API，复用同源 Management Key，拒绝重定向、无 cookie/远端 profile 路由。scope 变化或卸载取消请求并清除陈旧状态；失败不继续使用旧拓扑。后端鉴权仍为权威。
- esbuild 隔离构建实际组件，真实 Chrome + 实际 aih-server 验证 6 项 PASS（ui-browser.log）：读取真实拓扑、配对确认界面、错误指纹禁用、正确指纹真实 API 持久化、无大块 Alert/粗左边框、远端 scope 清除。截图 fabric-topology-browser.png；组件 ESLint 通过。全项目 tsc 仍有其他模块已有诊断（web-typecheck.log），本轮未修复其他模块；无本轮组件诊断。未完整生产 WebUI build/deploy，组件页面与完整 app 路由验收仍有区别。


## P2 活动插件目录与显式 Overlay 绑定
- Fabric 复用 Server 中既有 pluginhost.Service，不启动第二插件宿主。GET connectors 只投影 active generation 中 network.connector 的 instance/contribution/generation，识别两个内置 adapter；不调用插件、不读配置秘密、不把目录当作运行或可达证明。
- path-add-overlay 要求活动代次、支持的贡献 ID 与实例、已明确授权 probe service 的 AIH node、literal Tailscale CGNAT/ULA 或私有 WG 目标。probe-connector 由本机管理员每次显式给出 socket/interface 与 peer selector；binary 从宿主 PATH 获取，禁止 HTTP 指定程序。持有当前 generation lease，探针前后重新核对活动代次；adapter 独立核查实际网络证据并执行 mTLS challenge。路径记录不存 selector/peer/插件代次，不能视为已永久绑定；插件切换期间旧探针可能已发送挑战，但不报告成功。无自动注册远端节点、无插件启动/签名变更。
- 实际独立 AIH Server 空插件根 6 项 PASS（connectors.log）：鉴权、空目录、缺失代次拒绝注册、registry 不变、拒绝探针、graceful close。完整 Server build 与 host vet 通过。尚无已签名活动实例正向及热切换验收，未读取生产插件秘密。自动实例配置 resolver、持续代次监控与 GUI 操作仍待实施。

## P3 LAN 签名发现基线
- 新增 discover-scan <interface> <private-ip> <seconds>（1–10 秒，最多 512 datagrams/128 candidates）及 discover-serve <interface> <private-ip:port> --announce-node；显式启动才向固定 IPv4 本地组播组发布新鲜签名公告。绑定真实私有 IPv4 网卡/源地址，TTL=1，接收验证入接口、目标组、同前缀源 IP 与公告 endpoint 一致、Ed25519 签名、完整 Node ID 及 15 秒 freshness。公告为公开身份信息，短窗口内可重放；不证明 liveness，不自动信任、不写 registry/identity、无远端命令。
- discover-serve 持有实际 probe listener，退出任一侧取消另一侧。只提供 fabric-probe；只在用户显式许可后公告，不在生产 Server 自动启用。
- 初次 Mac multicast 验收未收到候选（discovery.log）；实际 socket 诊断确认 en1 收发可用（multicast-diagnostic.log）；接收要求 FlagInterface + FlagDst 后重跑，7 项 PASS（discovery-retry.log），真实 en1 组播、独立身份/配对、从发现结果手工注册 LAN path，再完成实际 mTLS challenge。仍是本机双进程，不宣称跨物理设备或 NAT 穿透。完整 CLI build、相关 go vet/Linux amd64 包交叉编译通过。未启用生产广播。

## P5 Clipboard 首个真实业务切片：显式单条文本发送
- 新增 clipboardruntime/fabric_text.go，独立 ALPN/service clipboard-text，复用现有 Clipboard Service、BuildSyncPayload/VerifyAndDecodePayload、SHA256 与历史去重。只发送管理员明确选择的已物化、未删除 KindText item（UTF-8，最多 64 KiB），不自动读系统剪贴板、不发送管理密钥/图片/文件/完整历史，不提供远端读取、粘贴或命令执行接口。
- AIH_NETWORK_FABRIC_CLIPBOARD_LISTEN 为独立可选 literal loopback listener，依赖 Fabric enabled；默认关闭。接收最多 8 并发，握手和 I/O 有界，frame 上限 400 KiB；接收端根据已认证 peer 标记来源并使用现有 ingest；成功写入后才返回内容摘要 receipt。关闭 Fabric 等待 listener workers 后才关闭 Clipboard Runtime。失败不自动重试/切换路径；已进入存储阶段的 in-flight 请求可能提交，丢失 receipt 不表示未写入；手动重发使用历史去重。
- 本机管理 API：pair-confirm 可显式 clipboardText:true；已有节点 clipboard-authorize 要求完整独立确认 Node ID 与 CAS epoch；clipboard-path-add 仅 loopback TCP 且目标已授权；clipboard-send 需要 itemId/pathId/confirmSend:true。普通 probe scope、普通 client key、未启用服务均不能发送。现有 legacy sync/HTTP 历史 API 不变，收到记录进入既有历史数据库，并标记 syncedAtMs；不保证对现有已授权历史读取者的额外隔离。未启用自动全量同步或跨设备 listener。
- 3 个真实 AIH Server 独立临时 HOME/AIH_HOME_DIR，10 项 PASS（clipboard.log）：默认关闭、拒绝授权与 scope、独立指纹、明确确认和管理权限、真实 mTLS 数据 ingest/receipt、来源/摘要、去重、撤销、优雅退出。仅合成测试文本，未读取或修改用户真实剪贴板。完整 aih-server build、host/clipboardruntime vet 通过。WebUI 单条发送、非 loopback 部署、图片/文件/批量同步、分服务撤销仍待实施。

## P3 Server LAN 发现生命周期
- 显式 AIH_NETWORK_FABRIC_DISCOVERY_INTERFACE/IP 选择真实私有 IPv4 网卡，默认关闭；无匹配 probe listener 仅扫描，匹配时随 Server 生命周期签名公告；非 loopback probe 仅允许该配置地址，Clipboard 仍仅 loopback。管理 discover 固定四秒、单并发，排除自身；path-add-lan 需已授权节点，实际拨号绑定配置网卡并校验同前缀。发现不会自动注册/授权，公告状态仅表示请求启动而非可达。
- 三真实隔离 Server、实际 en1 组播、配对后 LAN mTLS、撤销、资源退出，8 PASS（server-lan.log）。完整 Server build/Go Vet 通过。仍是同一物理 Mac；不宣称跨设备，未部署生产。

## P4 Server 常驻健康管理
- 管理 health-start/stop、GET health；仅显式选定已登记、已授权私有/loopback TCP probe 路径，5–600 秒周期，最多 8 个记录（包括终止记录，需 stop 清除），无自动启动或恢复。单 worker 不重叠，信任 epoch/完整候选变化或非拨号失败停止；60 秒证据过期不显示，撤销后读取立即隐藏旧观测并取消任务。stop 等待 worker，Server shutdown 等待所有 worker。无后台 Overlay/LAN 自动重试或业务数据发送。
- 两个实际隔离 Server、两周期活/死路径、鉴权与重复启动拒绝、停止、撤销及删除、退出 8 PASS（server-health.log），完整 Server build/Go Vet 通过。信任变更检查在周期边界及结果读取时执行，未声称分布式即时撤销或持久化 health。

## Server LAN / Health / Clipboard WebUI 操作闭环
- FabricTopologyPanel 增加 FabricOperations，沿用本机管理鉴权与 scope，局域网发现仅显示签名候选、显式待配对、独立指纹确认；授权后手工登记 LAN 路径。TCP 监测需手工 start/stop，显示历史采样及时间，不宣称实时在线。
- Clipboard 独立授权、专用路径、按需读取本机文本历史并选择单条记录，确认弹窗展示目标 Node ID/endpoint/bytes，发送必须提交 nodeId/endpoint 与当前路径一致；服务端同时保持 mTLS 节点 pin。旧实验 API 仅传 pathId/itemId/confirmSend 不再足够。目标路径 ID 重用不能将确认转移到其他节点。现有 Clipboard 同步与系统粘贴不变，仍仅 loopback。
- 真实 Chrome + 两隔离实际 AIH Server：LAN 扫描、健康启动/采样/停止、发送前确认、合成文本实际入库、视觉约束及远端 scope 清理 9 PASS；新增错误目标拒绝 1 PASS，最终运行 exit 0（ui-browser-destination-bound.log）。首次功能通过但临时浏览器目录清理失败，第二次选择器尚未加载导致等待超时，调整测试清理和等待后复验通过，失败日志保留。组件 ESLint、隔离 esbuild、完整 Go Server build/vet PASS。全项目 tsc 仍为其他模块错误，无新增组件诊断；没有完整 WebUI 生产构建或部署。

## P3 自主协调及中继数据面（第一切片）
- 新增 fabric-relay 独立服务授权与 RelayTransport。协调节点与两端使用既有设备 mTLS，各端必须明确受协调器准入、信任协调器及业务对端。双方主动建立外层 TLS，由 coordinator 按已认证 source/target/service 精确配对 dial/accept；仅 fabric-probe，不能指定任意主机转发，业务字节通过内层独立 Fabric mTLS。协调器可见节点/服务/连接元数据与内层 TLS 握手，不获取业务明文；不声称隐藏流量元数据。
- 限制 32 个连接、16 个待配对、20 秒 rendezvous、120 秒会话时限；退出关闭监听并等待 workers。CLI relay-serve / relay-listen / path-add-relay / probe-relay；默认 loopback，明确 flag 才允许非 loopback listener；receiver 单次主动连接，不需入站监听。协调器 ID 每次显式指定且 TLS pin 校验；路径仍属 peer-relay，不等于直连或 NAT 穿透。未接入 Server 常驻 relay 或实际 AWS。
- 真实隔离 CLI 四身份（含未准入节点）、三进程数据面、实际双向 TLS challenge、授权拒绝与释放，共 9 PASS（relay-probe.log）；完整 CLI build 和 Go Vet 通过。无独立 reviewer，scoped self-review/plan-check。未部署、未推送。

## P3 QUIC UDP 数据面
- 采用 quic-go v0.66.0，Go module 依赖 crypto/net/sys/term/text 同步升级，未使用自研可靠 UDP。独立 QUIC TLS1.3 ALPN、双端节点公钥与 probe scope 校验，无 0-RTT；实际 QUIC stream 再承载 Fabric mTLS，确认内外身份一致。监听使用 UDP、地址验证 Retry、16 已认证工作槽及单流、握手/空闲/读写预算；默认 loopback，非 loopback 需显式 flag。当前只开放 fabric-probe。
- CLI quic-listen / path-add-quic / probe-quic；quic-endpoint 明确仅证明实际认证 UDP/QUIC 端点，不冒充 direct-p2p 或 NAT hole punching。首次实际 probe 因 policy mode 白名单遗漏拒绝（quic-probe.log），修复后实际 Mac en1 私有 IP、无同端口 TCP、正向认证挑战、非法模式、未授权源、错误设备 pin、撤销和退出 8 PASS（quic-probe-retry.log）。完整 CLI/Server build 及 core/network/Fabric/host/cmd vet 通过，尚未完成公网/跨物理设备、STUN、NAT、Server 常驻 QUIC 或依赖全仓回归。无独立 reviewer，self-review/plan-check；未部署、未推送。

## P3 自主 UDP 候选交换与同 Socket 打洞尝试
- fabric-rendezvous 单独节点准入与 mTLS 控制服务；TCP/UDP 共享显式 IPv4 数字端口。控制面按认证 source/target/service/role 匹配，向每端发一次性随机 32 字节 UDP token，由真实 UDP source 观测地址，互换候选。未认证 UDP 不发送任何响应；最多 32 控制连接/16 待匹配，观测及会合有界。该协议不是 RFC STUN，不声称 NAT 类型分类。
- 客户端指定 local IPv4，以同一个 UDP socket 向 coordinator 报告、向已匹配 peer 发送 5 次有界 punch datagram、再使用 quic.Transport.Dial/Listen。QUIC 双向证书 pin 与内层 Fabric mTLS service scope 均需通过；实际 QUIC remote endpoint 必须匹配候选，不自动接纳新地址，不自动回退。模式 quic-rendezvous 只表示经过候选交换和真实 peer UDP/QUIC，绝不等同跨公网直连或 NAT 成功。Coordinator 不转发数据面。
- CLI rendezvous-serve / rendezvous-listen / path-add-rendezvous / probe-rendezvous，默认 loopback，非 loopback 需明确 flag；仅 probe service，单次接收，未集成 Server 或生产业务。当前 IPv4、单候选与单 coordinator；公网 STUN/ICE、多 NAT 类型、对称 NAT/CGNAT、打洞失败后的 relay fallback 和持久 session 待验/实现。
- 真 Mac en1、实际三个进程（另有拒绝测试节点）9 PASS（rendezvous-probe.log）：无 UDP 反射、准入与错误 pin/模式拒绝、实际候选交换和同 socket QUIC challenge、资源释放/撤销。Relay 回归 9 PASS、QUIC 回归 8 PASS，完整 CLI/Server build 与 scoped vet 通过。仍是同一物理主机，未部署公网。独立 reviewer 不可用，self-review/plan-check；未 push。

## P3 Server P2P 生命周期及 P4 优先路径回退
- Server opt-in P2P_ENABLED=1；独立 P2P_BIND_IP（默认 loopback）及 QUIC/RELAY/RENDEZVOUS_LISTEN；同身份库，随生命周期关闭；管理面 loopback-only。仅 probe 服务；4 个有界操作槽；单次主动接收。
- ProbePreferred 预验候选同目标/service/适配器、协调器 scope 与信任代次；仅非 early QUIC 拨号阶段 IdleTimeoutError/HandshakeTimeoutError 且父 ctx 未取消时回退；TLS/身份/权限/应用失败终止，不重放。P2P_BIND_IP 不强制普通 QUIC/Relay 出站路由。会合控制面失败不自动回退。
- 四真实隔离 Server，13 PASS，实际 UDP blackhole 触发 relay、错误身份不回退、撤销、关闭。第一次遗漏 IdleTimeoutError 已修复。证据 .test-artifacts/network-p2p-server-20261130/server-p2p-retry.log；build/vet PASS。仍同物理 Mac；独立 reviewer 不可用，self-review/plan-check；未部署/推送。

## P3/P4 常驻 Relay 主动接收
- 本机管理 p2p-receiver-start/stop；明确指定 source、coordinator、endpoint、receiver ID，单 Server 最多 2 条接收任务，重复源/协调器拒绝。运行期不持久化、不自动恢复、不扩大服务权限；仍只 fabric-probe。每次重验双方 trust epoch，1s 周期监测撤销、取消当前通道，停止/Server shutdown 等待 worker 释放。
- 协调器仅在已认证 accept 等待期结束且仍未匹配、双方仍获授权时返回 idle code 2；匹配与超时竞争由 hub 锁决定。客户端仅成功或已认证 idle 时续接，1s 间隔；其他错误终止，不将 EOF/身份或权限错误当网络重连信号。停止后协调器可能保留未匹配旧登记直到等待窗口结束；不宣称即时远端注销。非通用业务连接池。
- 四个实际 Server 12 PASS（server-receiver.log），连续三次真实 relay probe（包含 20s 空闲续约）、重复/禁用/鉴权拒绝、撤销、stop、shutdown。build/vet PASS，无独立 reviewer，self-review/plan-check。未部署生产。

## P5 Clipboard 自主 Relay 业务传输
- Relay wire service allowlist 增加 clipboard-text；coordinator 只凭 fabric-relay 准入并按 source/target/service 匹配，不持有内层业务权限。rendezvous 仍 probe-only。端点独立 inner mTLS service scope。复用单条文本 frame/receipt、64KiB 上限、既有历史去重，不自动同步/粘贴/重放。clipboard-relay-path-add 及 clipboard-send 明确目标/endpoint/coordinator；DialPathPinned 核对完整已确认候选，拨号后继续核对 registry。Receiver 显式 service，信任 epoch 与空闲续约规则不变；默认 probe。
- 三隔离 Server 8 PASS（clipboard-relay.log）；真实 Mac 与 AWS ARM64 两主机、三个 Server、二进制 SHA256、经既有 SSH local forward 的 opaque Relay 发送合成文本，真实接收历史来源/内容、重发去重、协调器无 Clipboard scope、停止、远端清理 7 PASS（clipboard-cross.log，send-to-receipt 2215ms 单次，非 RTT），exit 0。CLI/Server 业务仅使用隔离身份和合成数据，未触碰生产剪贴板。完整 Mac/Linux ARM64 Server build 与 scoped vet PASS；无独立 reviewer，self-review/plan-check。公网直连、其他业务、WebUI relay 操作仍开放。

## P5 Clipboard 专用 QUIC 业务数据面
- AIH_NETWORK_FABRIC_CLIPBOARD_QUIC_LISTEN 独立 opt-in，要求 P2P enable 及既有 clipboard listener，绑定同一明确 P2P_BIND_IP；默认关闭。复用 QUIC 外层节点公钥/服务校验、专用 clipboard ALPN、内层 Fabric mTLS/相同 peer 校验。仅显式文本服务，与 probe listener 协议隔离；无自动重放、无协调器/relay 自动切换。发送 path pin 保留，clipboard-quic-path-add 及原 clipboard-send 管理接口。
- 真实 Mac 两 Server 8 PASS（clipboard-quic.log），实际 en1 UDP、明确授权/确认、文本入库/去重、probe ALPN 隔离、撤销、退出；原 Relay 业务回归 8 PASS（clipboard-relay-regression.log）；Mac 完整 Server build/scoped vet PASS。未公网 QUIC 或跨物理 QUIC 验收，未完整 UI 接入。无独立 reviewer，self-review/plan-check；未部署/推送。

## P4/P5 Clipboard bounded bulk, two-path scheduling and chunk resume
- 独立 clipboard-bulk 服务授权（不从 probe/text scope 继承），仅 TCP/QUIC，明确启用 AIH_NETWORK_FABRIC_BULK_TCP_LISTEN / BULK_QUIC_LISTEN，绑定 P2P_BIND_IP，要求 P2P 与 Clipboard 已启用；管理路径限定 private/loopback IPv4。独立 QUIC ALPN 及 inner Fabric mTLS；不开放 arbitrary relay bulk 或自动粘贴。管理 clipboard-bulk-authorize / clipboard-bulk-path-add / clipboard-bulk-send；每个 pathId/endpoint/target 明确确认及 DialPathPinned，最多一 TCP 和一 QUIC lane，单 Server 一个出站 bulk，512KiB 固定块，按 lane 分配，不自动换路。
- 首个 bounded memory slice：32MiB 文件内容/最多32个文件、8MiB image；独立 manifest + raw bytes，复用现有 Clipboard 文件 portable content identity (BLAKE3 + SHA256)、history ingest/物化和 image ingestion，不直接复用 legacy AES-GCM sync-key transfer receiver。源文件必须普通文件且内容匹配既有历史身份；接收端限制 portable filename、大小、图片格式/像素、逐块及全包 SHA256，按已认证 peer+epoch+digest 隔离，完整验证后才入库。现有图片近重复规则仍适用；非通用文件系统复制。每接收 Server 最多2个 partial jobs，最多32个完成记录，2分钟有效窗口，15秒回收；内存缓存不持久化、不保证进程重启或窗口过期续传。失败不自动重放；显式重发同包时，认证 preflight 对已验证块返回 receipt，仅发送缺失块。完成记录只表示历史 ingest 成功，不证明用户之后未删除内容。
- BulkGate 优先保护显式 Fabric clipboard-send，新 bulk 分块在发送前等待；已有分块不中断，非 OS QoS/带宽整形，不覆盖 legacy sync 或其他业务。双方在同物理 Mac；两种传输协议并行不代表独立物理瓶颈或 WAN 加速。
- 真实两个 Server：初始 bulk.log 11 PASS，resume-regression 11 PASS，最终 bulk-resume.log 17 PASS（12MiB+17 随机文件，25 blocks TCP13/QUIC12，真实落盘 SHA256；PNG；真实无响应 UDP 路径造成8MiB+9文件失败，显式重发17块中复用9，实际仅发送4194304 payload bytes，完整文件 SHA256；真实阻塞 text 请求期间新 bulk 暂停，释放后完成；授权/确认/重复/源文件变化/撤销/退出）。全 Server build/scoped vet PASS。第一次完整编译遇并行 PluginControl 缺失 helper，原会话补齐后重新编译成功，未修改该模块。独立 reviewer 不可用，self-review/plan-check。无生产部署、无公网或跨设备 bulk 验收。

## P4/P5 持久化分块续传
- 接收端独立 network-fabric/clipboard-bulk.db，复用 Fabric identity 目录独占租约，0600 文件/私有目录，拒绝非普通文件和宽松权限；SQLite FULL synchronous、单连接、事务写入、外键级联、secure_delete、max_page_count=32768。每个已确认块写入持久事务后再返回 receipt；以认证 peer+epoch+digest+index 隔离、重验长度和块哈希。最终全包仍在32MiB边界内重组并验证，再入现有历史；不允许单纯凭客户端声明标记完成。
- 最多2个未完成包及32个完成回执，15分钟窗口，15秒定时清理及启动/访问时清理。完成后仅保留块哈希，不保留有效载荷。服务关闭后不清空未完成状态，重新启动可恢复；只有接收服务运行时执行过期清理，关闭期间不保证准时擦除。数据库内容在本机为明文，依赖宿主文件权限/磁盘保护，secure_delete 不等于物理介质不可恢复。历史库和续传库非跨库原子事务，异常时重新确认并依靠原有历史去重。不宣称断电测试、持久化密钥加密或超过32MiB文件支持。
- 真实双 Server 正常停止重启23 PASS（restart.log）；启用 secure_delete 后实际 SIGKILL 隔离接收 Server 再启动23 PASS（crash.log）：9个确认块留存，17块总计、重用9块、实际补传4194304字节，最终物化文件SHA256一致；完成回执跨重启零载荷重发；图片/权限/QoS/原路径回归通过。完整 Server build/scoped vet PASS，未生产部署/推送；独立 reviewer 不可用，self-review/plan-check。

## P4/P5 发送端磁盘流式分块
- 文件内容通过 128KiB 复制缓冲写入 Fabric 私有目录内 0600 临时 spool，写入载荷前 unlink，文件描述符关闭或进程退出释放，不留下正常可见明文临时文件；非加密磁盘擦除保障。先获取并校验普通文件句柄、固定 manifest、逐文件流式 BLAKE3 与原历史 package identity 一致，且整体 SHA256 在写入时计算；内容改变/长度不一致则拒绝拨号。每条 lane 用独立 512KiB 缓冲及 ReadAt 读取同一固定快照。保持现有 wire format、持久续传及 QoS；图片仍有8MiB有界内存，接收端最终重组仍为32MiB有界内存。适用于当前 Darwin/Linux Fabric 独占目录，不声称 Windows 或超过32MiB。
- 实际双 Server 25 PASS（stream.log）：32MiB真实随机文件65块（TCP33/QUIC32），物化 SHA256 一致；多文件名及实际内容一致；发送活跃时无命名 spool 文件；真实 UDP 故障和隔离 Server SIGKILL 重启后仍复用9/17块，仅补发4194304字节，文本优先、图片、撤销及关闭回归通过。完整 Server build/scoped vet PASS；同一物理 Mac，未生产部署、未推送；独立 reviewer 不可用，self-review/plan-check。

## P4/P5 接收端磁盘流式物化
- SQLite 顺序读取单块、逐块校验、整包 SHA256 流式写入先 unlink 的私有 spool，完成整包验证后才解析 manifest。文件走新 IngestFileStream/MaterializeStream，不再构造整包 []byte 或 FilePayload；图片仍在8MiB边界内。文件成员精确长度、portable filename、BLAKE3，128KiB复制缓冲，私有暂存目录内 O_EXCL 写入及文件 Sync，内容身份由本地计算，目录 rename 后校验已有/发布的文件集合及哈希，最后写历史。旧 archive/MaterializeFiles 路径不改。已有目标符号链接、冲突内容、不同成员名称/集合均拒绝，不覆盖原内容。相同内容不同文件名在旧身份算法下可能冲突，需要明确处理，不自动重命名。
- 仍限制32MiB、最多32成员。磁盘明文依赖本地权限，暂存目录在正常成功/失败时清理；若在最终物化期间强制退出，命名 stage 或已发布未入库目录可能遗留，暂未实现启动清扫/跨库原子提交或断电验证。旧服务与本地同权限进程不属于不可信远程威胁边界。
- 真实双 Server：stream-in.log 25 PASS；stream-in-conflict.log 29业务检查通过但测试 Provider 子进程写入导致临时目录清理失败，退出1；隔离进程组清理后 stream-in-final.log 29 PASS，exit0。32MiB 65块 TCP33/QUIC32，真实文件/多成员校验，符号链接/本地冲突拒绝、无历史记录、正常失败清理、显式重试缺块复用，SIGKILL重启续传与优先级、图片、撤销回归。完整 Server build/scoped vet PASS。无独立 reviewer，self-review/plan-check；未生产部署/推送。

## P4/P5 有界容量扩张
- AIH_NETWORK_FABRIC_BULK_MAX_MIB 32..128，默认32，P2P 与 clipboard opt-in，sender/receiver 各自限制，snapshot.p2p.bulkMaxBytes 显示实际值。图片仍8MiB。SQLite 4096-byte page，max_page_count 对应 2*maxBytes+64MiB（128..320MiB），启动验证实际页大小/页数/上限，不静默抬高配额。现有超额 DB 拒绝降级启动，未实现自动收缩/VACUUM；journal、spool、物化历史额外占用磁盘，非整机磁盘限额。仍最多2 partial jobs、15分钟窗口、55秒管理请求预算。
- 实际两 Server 128MiB 随机文件257块，TCP129/QUIC128，物化SHA256一致，单次2.692s（同机，非 WAN 性能）。超上限1字节拒绝；正常32MiB默认与全量续传/图片/QoS/冲突回归；真实大包产生超默认物理页数后降级拒绝、129配置拒绝，恢复128可用原身份。证据 .test-artifacts/network-bulk-capacity-20261130/{capacity,default,downgrade}.log，均 exit0，完整 Server build/vet PASS；无独立 reviewer，self-review/plan-check。未部署/推送。

## P4 自适应 bulk 分块调度
- clipboard-bulk-send 可显式 bulkSchedule=adaptive，默认 fixed 保持原按 lane 步进分配。各 lane 首块保留，后续在已认证 receipt 后领取下一个未分配索引；不重复分配，不自动换路，不自动重放，任意失败仍终止本次操作。pathStats 分别统计确认块、实际 payload bytes、复用块与完整分块操作累计毫秒（含握手/应用确认，非 RTT 或物理链路速率）。
- 实际两 Server 14 PASS，opaque TCP 转发器仅延迟加密字节，16MiB+17随机文件33块，慢TCP1/QUIC32，实际落盘SHA256一致；默认分配、统计、复用、真实UDP失败终止、显式重试、撤销、退出均通过。证据 .test-artifacts/network-bulk-adaptive-20261130/adaptive.log，exit0，build/vet PASS。同物理Mac，不宣称WAN加速。未部署/推送，无独立 reviewer，self-review/plan-check。

## P4 bulk 安全故障重分配
- 显式 bulkSchedule=adaptive-failover，fixed/adaptive 语义不变。每 lane 初始保留一个索引，完成 receipt 后领取未分配索引。仅 DialPathPinned 尚未返回业务 Channel 且 Fabric typed pathUnavailable 时退役该 lane，并记录其未发索引；双 lane 最多一次重分配，剩余 lane 先完成未分配任务再处理该索引。任何后续错误、两 lane 不可达、父上下文取消或认证/权限/证据/协议/内容错误终止，不重放已开始业务操作。全路径候选集合及目标 trust epoch 在每块前重新核对，Channel epoch 再校验。统计 reassignedChunks 与 pathStats.unavailable，不代表实时链路带宽或 NAT 状态。
- 真实三 Server（同 Mac）：failover.log 11 PASS，实际 UDP blackhole 与 TCP connection refused 各17块完整单存活通道、重分配1块，SHA256一致；双故障、QUIC ALPN错误、真实错误peer key、撤销拒绝，健康无重分配，关闭。adaptive-regression.log 14 PASS，原模式不自动重分配。完整 Server build/scoped vet PASS，均 exit0。未公网/生产部署/推送；无独立 reviewer，self-review/plan-check。

## P5 独立 bulk 长任务
- 本机 bearer 管理 clipboard-bulk-job-start/status/cancel（POST）、clipboard-bulk-jobs（GET）。明确确认 item/target/完整候选/schedule，受理时固定 item SHA 与 peer trust epoch；202 返回 UUID。任务由 Fabric runtime ctx 管理、15分钟预算，不依赖 HTTP 生命周期；与旧同步发送共用单出站槽，无自动队列或重放。最多32条内存任务记录，满时淘汰最早已结束记录；Server 重启不恢复任务。取消仅标记 cancel-requested 并取消 ctx；worker退出后 cancelled/failed/timed-out 表示 receipt_not_confirmed，不能证明接收端未提交；成功回执优先于竞态取消。进度只计已认证回执，完成结果不可由取消改写。关闭与准入共用 runtime mutex，加入 p.wg，先取消再等待，保留接收端既有持久分块。
- 同物理Mac两真实Server 16 PASS（jobs.log，exit0）：实际延迟TCP 28MiB文件57块用时62.65秒，超过旧55秒同步预算、物化SHA256一致；202、进度、共享容量、取消续传、记录、关闭/重启不重放及显式恢复。完整Server build/scoped vet PASS。仍128MiB上限，未GB/跨设备长任务验收；独立reviewer不可用，self-review/plan-check。未部署/推送。

## P5 大容量 bulk 磁盘准入
- AIH_NETWORK_FABRIC_BULK_MIN_FREE_MIB 64..1048576，默认64MiB，P2P/clipboard显式启用；snapshot.p2p.bulkMinFreeBytes 显示实际阈值。darwin/linux Statfs 可用块、Windows GetDiskFreeSpaceEx，其他平台拒绝；平台适配器仅Mac实测，Linux ARM64/Windows AMD64交叉编译。发送固定快照前检查包大小+余量，接收缺块preflight及store前按4倍包长+余量保守检查，最终重组前3倍包长+余量，文件物化前目标目录另查文件大小+余量。复用已有回执无需写入载荷。该检查不是空间预留、跨任务磁盘锁或全盘配额；并发写入/外部磁盘配额/存储错误仍可能导致失败。历史图片沿用既有入库逻辑。
- 真实隔离Server 11 PASS（space.log）：实际文件系统阈值提高至1TiB，发送/接收两端分别拒绝，数据库无新增块；同步和长任务一致；恢复64MiB后17块物化SHA256一致；63MiB非法配置拒绝，关闭。128MiB全量回归31 PASS（capacity-regression.log），含持久续传、图片、QoS、冲突拒绝，均exit0。完整Server build/vet PASS；未填满磁盘，未测试实际ENOSPC/并发磁盘耗尽，仍128MiB容量限制。未部署/推送；无独立reviewer，self-review/plan-check。

## P5 1GiB 容量与最终回执预算
- AIH_NETWORK_FABRIC_BULK_MAX_MIB 32..1024、默认32；同步发送仍最多128MiB，超过使用已明确授权的独立长任务。保持512KiB wire chunk、15分钟任务和续传窗口、磁盘余量检查。最大DB逻辑页配额2112MiB（2*1024+64），额外journal/spool/materialization不在该配额内。
- authenticated bulk payload/header仍10秒I/O限制，读取并验证块后store/finalize独立90秒context与回执deadline；发送端完整写入块后90秒读回执。QUIC仅bulk增加keepalive及120秒认证后服务预算，原握手/probe/text预算不扩张。Channel.Done在本地撤销/关闭时取消context-aware接收工作；不承诺已提交历史的事务回滚或远端断线即时感知。未实际施加超过10秒的最终物化延迟，不宣称90秒极限已实测。
- 首次1GiB fixed测试5块失败，定位接收watcher cancel变量被后续finalize同名变量覆盖，阻塞4个TCP接收槽；修正独立取消函数。修复后fixed两次真实QUIC拨号阶段失败（一次总1526块，另一次1191块，后者typed network_transport_unavailable），底层原因仍未定位，不放宽认证失败重试。使用既有adaptive-failover完成同物理Mac双Server真实非稀疏随机1GiB，2049块TCP1516/QUIC533，未触发重分配，16.55秒（应用端到端单次、非WAN性能），物化SHA256一致；全2049块完成回执复用零载荷、数据库有效载荷清空、权限/超限/同步接口限制/退出均通过。gib-adaptive.log 15 PASS、capacity-regression.log 31 PASS，均exit0，build/vet PASS。失败证据gib.log/gib-diagnostic*.log/gib-retry.log；未生产部署或推送，未跨设备1GiB、未实际GB级断电验收；无独立reviewer，self-review/plan-check。

## P4/P5 QUIC 任务级连接池与认证 Stream 复用
- clipboard-bulk-path-add 显式 transport=quic-mux（mode=QUICEndpoint），同一既有 bulk QUIC 监听端口独立协商 aih-fabric-quic-clipboard-bulk-mux/1 ALPN。旧 quic 保留原 ALPN、逐分块连接和行为，旧 Server 不支持 mux 时不自动降级。每次同步或独立长任务持有独立 pool，按完整 Candidate/信任 epoch 绑定，最多2个外层连接、每个连接最多4096条顺序业务 stream，每lane同一时刻1条；当前管理限制仍最多1 TCP+1 QUIC（quic/quic-mux互斥）。无跨任务连接共享、自动重连或应用重放。每个 stream 仍通过独立内层 mTLS、registry pin、peer/service/epoch 和外层证书身份一致性检查。外层连接实际 RemoteAddr 必须匹配已注册 endpoint。退出/失败/取消关闭pool，接收端最多16个外层连接、30秒等待下条stream预算，主动关闭stream不关闭整个健康外层连接。收到业务回执后仅正常EOF或该stream远端零错误码reset允许进入下一条，其他错误终止外层连接。撤销会取消活跃内层通道；空闲外层连接最迟在下一次授权检查或30秒空闲等待结束关闭，不宣称瞬时全局撤销。muxConnections/muxStreams 统计真实打开的外层连接/stream，非确认分块数；新任务重新建连，不跨任务复用。
- 同物理Mac真实双Server固定调度1GiB非稀疏随机文件两轮成功，2049块 TCP1025/QUIC-MUX1024；每任务实际1个外层QUIC连接、1024个独立mTLS stream，SHA256一致，重发全回执复用零文件载荷，最终23.104秒（初次24.521秒），非WAN性能或吞吐提升证明。mux-gib.log/mux-gib-final.log 各17 PASS；旧128MiB回归31 PASS、旧故障切换11 PASS；新mux-failover.log 11 PASS（UDP不可达/TCP拒绝/双故障/ALPN/错误peer/撤销/健康/关闭）。均exit0，完整Server build/scoped vet PASS。没有定位原逐块QUIC拨号失败底层原因；未跨物理设备GB验收，未验证多任务长期运行或活跃复用连接被撤销的专项竞态；独立reviewer不可用，self-review/plan-check。未生产部署/推送。

## P5 Clipboard bulk 自主 Relay
- 新增 AIH_NETWORK_FABRIC_BULK_RELAY_ENABLED=1，要求 Fabric/P2P/Clipboard 已开启，默认关闭；可独立打开持久分块库而无需新增文件 TCP/UDP listener。既有显式 Relay coordinator 的业务 allowlist 增加 clipboard-bulk，仅按认证节点/目标/服务匹配并转发 opaque inner TLS，不赋予协调器 clipboard 权限。端点仍需独立 bulk scope、明确 receiver 与可信 coordinator。bulk 路径 relay 使用 private/loopback IPv4、显式 coordinatorNodeId；每次发送再次确认 coordinator，任务内固定其 trust epoch，候选/业务目标 epoch 仍按原逻辑检查。当前注册路径未持久化 coordinator ID，发送时明确提供；非 Relay lane 不接受 coordinator 参数。支持 Relay 与 TCP/QUIC-MUX 中另一模式混合，最多2 lanes。
- 每块单独 Relay 会合及 inner mTLS，接收端成功后重新注册（1秒间隔），20秒 idle 续约，120秒 relay bridge 上限；任意未分类错误终止，不扩大自动重放。复用持久化分块与完整回执，尚未连接复用或跨公网大文件验收。四个同Mac隔离Server，3MiB+17随机文件7块单Relay 9.543秒、实际落盘SHA256一致；重复零载荷；混合Relay4/QUIC-MUX3及完整SHA256；拒绝缺scope/错误coordinator、协调器无业务scope、撤销、停止/退出共11 PASS，旧文本Relay回归8 PASS。完整Mac Server build/vet及Linux ARM64 Server cross-build PASS。证据 .test-artifacts/network-bulk-relay-20261130/{relay,text-regression}.log。无独立reviewer，self-review/plan-check，未生产部署/推送。

## P5 Relay 任务级顺序分块会话复用
- 显式 transport=relay-session 与 receiver service=clipboard-bulk-session；复用既有 BULK_RELAY_ENABLED 开关。新 wire label 与旧逐块 relay 分离，仅映射到 clipboard-bulk 信任 scope，不授权任意服务或目的地址。协调器仅匹配 source/target/wire-label，转发内层 mTLS；仅新 label bridge 期限15分钟，旧120秒不变。
- 每任务每 Relay lane 一个已认证端到端 Channel，顺序 op=1+原分块协议，每块原有持久化 preflight/receipt，op=0/ack=0 显式结束。每块重新检查候选集合、目标信任 epoch；接收端每操作前后检查 receiver 固定 source/coordinator epoch，活跃本地信任撤销关闭 Channel。最多4096块、90秒等待操作、15分钟会话；失败终止，不自动重连/重放，不跨任务共享，不支持同连接并行 stream 或全局连接池。relaySessions 计至少确认一块的会话，relaySessionChunks 计确认块。任务失败后 receiver 可进入 rejected，需显式停止/重新启动并确认重试；不承诺断线回滚已入库数据。
- 同物理Mac四Server真实32MiB随机文件65块/1会话、0.552秒、SHA256一致；零载荷重发、混合Relay Session33/QUIC-MUX32、权限与撤销、停止及退出11 PASS；旧bulk Relay11 PASS、文本Relay8 PASS，均exit0。Mac完整Server build/vet、Linux ARM64 Server cross-build PASS。证据 .test-artifacts/network-bulk-relay-session-20261130/{session,legacy,text-regression}.log。未生产部署/推送；独立reviewer不可用，self-review/plan-check。尚未独立验证活跃会话撤销竞态、15分钟边界及跨主机GB级。

## P5 TCP 任务级分块会话复用
- 显式 transport=tcp-session、独立 AIH_NETWORK_FABRIC_BULK_TCP_SESSION_LISTEN，默认无监听，严格 P2P_BIND_IP，复用既有 clipboard-bulk scope/mTLS、接收数据库及 relay-session 顺序分块协议（4096块、90秒操作间空闲、15分钟生命周期）。旧 TCP listener 与逐块模式保留；错误协议不自动降级。TCP endpoint adapter 仅为 bulk 允许新 selector，真实 socket endpoint evidence，仍不宣称 LAN 或 P2P。新 tcpSessions/tcpSessionChunks 计确认会话/块。每块及会话结束前重新核对原路径/信任代次；本地撤销关闭 channel；不自动重连/重放，不跨任务复用或并发 stream。初始 TCP dial unavailable 仍遵守显式 adaptive-failover 分类；建立 channel 后错误终止。每专用 TCP listener 最多4个 worker，非跨监听器全局额度。
- 同物理 Mac 两 Server：active.log 15 PASS（真实延迟 TCP 转发器、长任务活跃进度/取消/重新确认恢复、活跃接收信任撤销导致失败而未发布不完整文件、退出）；capacity.log 32 PASS（128MiB随机文件257块 TCP Session129/QUIC-MUX128，1 TCP会话+1外层QUIC，2.952秒，落盘SHA256一致；SIGKILL续传9/17、图片/QoS/权限/冲突/默认接口回归）。均 exit0，完整 Server build/vet PASS。未生产部署/推送，无独立reviewer，self-review/plan-check。未宣称跨设备TCP Session、活跃Relay撤销或通用overlay已验证；已发布内容不因撤销而回滚。

## P5 嵌套认证 Channel 撤销与关闭锁修复
- 活跃跨主机 Relay Session source 撤销首次触发管理 HTTP 60秒超时（cross16.log）：Manager 持注册锁执行内层 Channel.abort，raw 是同 Manager 外层 Channel，其 Close 重入注册锁。修复为锁内 detach/closed/Done 标记、锁外实际 raw.Close；协调器撤销传播至直接或传递依赖的内层 Channel。Manager.Close 同样在锁外关闭 pending raw，等待 in-flight handshakes 及 transportClosures 后释放身份租约。不承诺撤销可回滚已入库的内容。
- 修复后本机实际慢速 Relay 上协调器活跃撤销 9 PASS：管理调用正常返回、依赖内层通道终止、未发布不完整文件、接收任务回收；Relay Session 回归11 PASS、TCP Session 活跃取消/撤销回归15 PASS，均exit0，完整Mac build/vet及Linux ARM64 cross-build PASS。AWS 源设备活跃撤销复验单独记录，不能由本机通过推定。
- TCP Session + QUIC-MUX 修复前另有同Mac固定1GiB实测18 PASS，2049块、1 TCP会话承载1025块、1外层QUIC承载1024独立stream、20.873秒、SHA256一致、零载荷重发。证据 .test-artifacts/network-bulk-tcp-session-20261130/{gib,coordinator-revoke,relay-regression,active-regression,cross16}.log。无独立reviewer，self-review/plan-check；未部署/推送。

## P5 跨任务 QUIC 空闲连接缓存
- 新显式 transport=quic-mux-shared，复用既有 bulk QUIC ALPN/listener；旧 quic-mux 保持任务级释放。每runtime最多1个空闲外层连接，任务独占借用，按完整Candidate（source/target/service/path/transport/endpoint/mode）及本地trust epoch匹配，只在新明确确认任务首次拨号借用；每stream依然独立内层mTLS。任务成功且context有效才归还，任务失败/取消丢弃；无自动重连、重放、跨业务或并行任务共享，仍单出站槽。缓存借用前及每秒检查路径、授权、epoch、真实remote endpoint及连接状态。20秒空闲回收、10分钟最大复用年龄（非活跃连接强制截止）、接收端30分钟外层生命周期、30秒stream空闲预算且每秒检查外层信任。4096 stream上限，缓存归还/借用保留下一最大文件2049块容量，避免在大任务中途因复用累积流数耗尽。snapshot.p2p.bulkQUICCache 仅空闲数及配置预算；muxConnections/muxReusedConnections/muxStreams 为单任务统计，非全局在线状态。关闭时缓存释放；不主动拨号预热。
- 同物理Mac两真实Server：shared-retry.log 15 PASS，两个不同8MiB+17随机文件分别独立确认、SHA256一致，第一任务1新连接，第二0新/1复用，随后同步重复0新/1复用且零payload；拒绝未确认、20秒回收、新任务重建、旧quic-mux隔离、路径删除回收及重新注册、远端空闲撤销导致缓存关闭/后续任务失败、退出。legacy.log 32 PASS，128MiB TCP Session+QUIC-MUX及真实中断续传、图片/QoS/冲突/权限回归，均exit0。首次shared.log脚本缩进错误，修正后完整通过。完整Server build/scoped vet PASS。尚未单独测试共享连接活跃撤销/取消竞态、10/30分钟极限、跨主机、跨业务及并发流；独立reviewer不可用，self-review/plan-check，未生产部署/推送。
