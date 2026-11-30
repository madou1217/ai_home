# Network Fabric P0 实施计划

关联规格：../specs/2026-11-30-network-fabric-p0.md。审计基线 edfc576e；共享工作区存在并行开发。Owner：Network Fabric 专项。不要修改无关文件、重启生产、推送或切换主分支。

| ID | 路径与范围 | 验收 |
|---|---|---|
| P0-A | 本规格、计划、architecture/network-fabric-acceptance.md | 需求与 ADR 可追踪 |
| P0-B | core/network | NodeID、trust/epoch、路径及准入纯策略；真实调用编译；握手/存储仍 P1 |
| P0-C | internal/runtime/clipboardruntime/sync.go、transfer_send.go | 备用地址不得接收管理凭据；禁止重定向，TLS/loopback；原始同步回归，受信任服务器模式明确 |
| P0-D | internal/adapters/workspaceconnector/client.go、workspaceconnectorapi/client.go | 公网明文拒绝，WSS/本地 SSH 隧道兼容；认证前禁止跳转 |
| P0-E | internal/adapters/pluginartifact、internal/runtime/pluginhost/control_preparer.go、三个独立插件 connector.py | 新制品可信签名、启用门禁，路径证据不夸大；旧实例及其他入口迁移另验 |
| P0-F | architecture/network-fabric-acceptance.md | 聚焦现有测试，真实隔离探针，diff，独立评审/交付门禁 |

实施先检查目标路径无 peer 修改，精确修改，gofmt、聚焦 go test/go vet、Python 语法、真实 HTTP/插件状态探测。遵守 AGENTS.md 不新增测试用例；临时探针与日志仅 .test-artifacts。提交必须明确 pathspec，核对 staged diff 和 HEAD。独立评审缺失须记录；禁止清除其他会话修改。

迁移：旧备用 Endpoint 配置保留但不发送；非 loopback 明文 profile 需迁移 WSS/HTTPS 或本机已认证转发。无通用不安全开关。现有旧插件不自动停用，签名替换需另验。生产服务不重启，不部署。代码级回滚需单独评估安全风险，不回滚其他 Agent。

后续：P1 设备密钥与信任存储、实际身份握手、path registry；P2 SSH/LAN/Overlay/FRPC 数据面；P3 自主协调/打洞/relay；P4 质量测量、带宽/QoS、多路径；P5 Clipboard/PTY/RemoteFS/Proxy 等迁移；P6 跨平台故障、性能与长期验收。禁止把阶段局部成功冒充全量完成。
