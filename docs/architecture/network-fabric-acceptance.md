# Network Fabric P0 验收台账

状态：源码基线已实现，部分隔离验收通过；P0 生产交付门禁仍开放。基线 edfc576e，验证环境 Mac（2026-11-30）。

| 门禁 | 期望 | 状态 |
|---|---|---|
| A01 | 原始需求与 ADR/计划 | 文档落地，含 5 个 ADR |
| B01 | NodeID 派生、信任、epoch、service/path/egress 拒绝 | 纯策略源码落地；生成真实 Ed25519 key，允许授权及撤销拒绝通过；其他字段组合未在本轮 Mac 探针中逐项覆盖 |
| B02 | 真实设备握手、密钥安全存储、撤销所有活跃连接 | 未实现；P1 依赖，不能当生产准入 |
| C01 | 未验证备用地址零凭据 | 代码门禁；真实隔离 HTTP 验证通过 |
| C02 | 307/308 不重放 key 或 bearer | 真实 307 探针通过；308 由同一全重定向拒绝策略覆盖，未单独实测 |
| C03 | 服务器同步加密与密钥归属 | 受信任服务器模式；独立端到端密钥交换未实现 |
| D01 | 公网 HTTP/WS 拒绝且不发送凭据 | 真实隔离探针验证通过；Workspace enrollment 和连接 URL 拒绝非 loopback 明文，HTTP redirect 拒绝 |
| D02 | WSS/受管隧道与实际远程工作区回归 | 待验 |
| E01 | 网络插件可信签名、启用拒绝未签名 | 临时实际制品验签：无签名/不受信任发布者拒绝、受信任签名接受；显式启用门禁已写入，未执行真实启用 |
| E02 | Tailscale 多 peer 不汇总直连 | 真实 tailscale status：Backend Running、1 个 online peer、mode unknown；本轮未覆盖多在线 peer |
| E03 | WG 接口无近期握手不宣称隧道 | Python 语法通过；Mac 未安装 wg，实测 unavailable；真实握手待验 |
| E04 | Cloudflare PID 不宣称 edge 可达 | Python 语法通过；实际已安装但未运行；临时真实 sleep 进程 PID 拒绝通过；真实 edge/origin 待验 |
| E05 | 旧已启用插件、所有恢复/安装入口一致 | 待迁移、审查 |
| F01 | 主仓库聚焦测试、真实隔离负例、独立评审 | 6 个 Go 包聚焦 go test 成功；同范围 go vet 成功；隔离探针 17 项 PASS；3 插件语法通过。独立 reviewer 不可用，仅自审 |
| F02 | 三插件签名发布、生产跨设备验收 | 未发布/未部署 |

不得将 go test 无测试文件的包计为测试用例通过。无 Windows/AWS 实机、无签名发布、无生产重启时明确标记未验。历史证据只作追溯。


## 实际证据与复核
- `go test ./core/network ./internal/adapters/pluginartifact ./internal/adapters/workspaceconnector ./internal/adapters/workspaceconnectorapi ./internal/runtime/clipboardruntime ./internal/runtime/pluginhost`：退出 0。无测试文件的包只计编译。
- 同一范围 `go vet`：退出 0。
- `.test-artifacts/network-fabric-p0-20261130/probe-final.log`：退出 0，17 个 PASS；实际 SQLite + AIH HTTP Handler 传输 17 MiB、9 chunks、4 lanes；备用 HTTP 地址 0 请求。首次签名探针误将本地化错误文本当错误码，改为读取结构化 Code 后重新执行成功。
- `.test-artifacts/network-fabric-p0-20261130/plugin-observation.log`：真实只读状态，3 个 Python 源码语法通过；无关实际进程 PID 拒绝。未使用生产凭据进行写入，不修改系统网络。
- 复核：当前任务无独立 reviewer 工具可用；按 AGENTS.md 走 self_review / plan_check，逐路径核对 diff、依赖、实际探针及未完成门禁。记录此降级，仅提交本任务独立源码/文档，不发布或启用生产制品，不改变其他会话修改。
- 迁移提醒：旧 Clipboard transferEndpoints 保留但不使用；旧非 loopback 明文 profile 须迁移到 TLS 或明确本机转发；已有运行网络插件不自动停用。现有生产签名记录不等于恢复时实时重验信任。
