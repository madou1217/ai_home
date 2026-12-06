# R01 / J03 · 从 SSH 主机页面选择并复核执行目标

2026-12-07 在 Mac mini M4 的 Chrome、原生 `aih` CLI 和 Go Server 上验证了提交 `55732c0c781968013864c6a38e120b6066fbcd17` 的目标选择与预检。隔离 Server 接入真实 APFS 工作目录，Connector 以 `--no-command` 注册。目录使用一份脱敏的账号记录和 67 个模型条目。所选账号没有凭据，实测停在账号预检，未发起模型推理。

| 操作 | 实际结果 |
|---|---|
| 从 WebUI 的「SSH 主机 → 执行目标」搜索首屏以外的模型 | 首屏 50 项。输入目标 ID 和 Harness 名后仅余 1 项。WebUI、目录 API、CLI 解析与预检使用相同目标 ID。 |
| 保存目标，刷新页面并执行预检 | 自动恢复 Server、Workspace、Harness、Provider、账号和模型。Connector 在线检查通过，账号健康返回 `account_credential_missing`。 |
| 使用已登记的 SSH 工作区，保留其 Workspace ID 后修改远端根目录 | 目标 ID 保持相同，位置绑定值发生变化。旧选择在刷新选项、修改筛选和整页重载后均返回 `target_workspace_changed`；主动重新选择后可继续预检。CLI 提交旧绑定同样失败，退出码 1。 |
| 停止再启动本轮隔离 Connector | 离线状态可见，原选择得到保留，重连后的在线检查恢复。 |
| 预检只走通首跳的 SSH 路径 | 跳板 TCP 可达、最终目标未经认证时显示未验证。输入不存在的模型，服务端返回 HTTP 422 和 `target_model_not_found`。 |
| 用新 UI 和 CLI 连接旧 Server `4be6933ff` | 旧端拒绝搜索参数，客户端以旧契约读取完整目录并在本地筛选。只在当前页面使用该选择。旧端上报的 TCP 可达在客户端显示 SSH 认证未验证。 |

Chrome 记录了选择、恢复、清除和重新选择，页面实测大块告警卡片和粗左侧状态条均为 0。构建检查包含 Web TypeScript、相关源码 ESLint、生产 Web 构建、Go CLI/Server 构建和目标包 vet。AGY 原交接会话完成只读复审。全平台 Harness 运行、SSH 目标的完整认证以及每种组合的真实推理须分别验收。

本机证据位于 `.test-artifacts/r01-r18-resume-targets/`。截图为 `target-selection.png`，`target-binding-browser.json` 与 `target-binding-cli.json` 记录新端复验，`legacy-binding-*.json` 记录旧端兼容。`target-api.json` 记录独立 API 回执，`web-build.log` 保留生产构建结果。线上 CI 按提交记录，[Provider 契约](https://github.com/madou1217/ai_home/actions/runs/47675474436)、[Go 跨平台工作流](https://github.com/madou1217/ai_home/actions/runs/47675474385) 和 [Web 构建](https://github.com/madou1217/ai_home/actions/runs/47675474425) 可分别复核。
