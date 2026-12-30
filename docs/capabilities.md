# AIH Server 支持范围

本文件由 `node scripts/build-docs-site.cjs` 从 [capabilities.json](capabilities.json) 生成。核对日期：2026-12-30；实现基线：`20614ff77214b1d034eb2f2d670f6479229104f8`。

本清单按 2026-12-30 的 main 实现编写（含 WebUI Cyber HUD 与自适应 CLI HUD）。公开 v1.0.0 发布于 2026-12-09，早于部分 main 修复。

## 核心能力

“实现提供”表示对应入口与实现已存在。使用前仍需完成自己的账号、模型、设备和任务验收。

| 能力 | 核对层级 | 入口 | 使用前提与限制 |
| --- | --- | --- | --- |
| Server 与连接 | 实现提供 | aih server / Server | 默认监听本机回环；远程管理需要可达入口、管理凭据与正确设备身份。 |
| 账号与模型 | 实现提供 | 账号管理 / 模型目录 | 登录方式、模型与额度依赖相应 Provider；目录登记不等于推理成功。 |
| 模型推理网关 | 实现提供 | aih codex / aih claude | 固定 Relay 经 Server；Native Direct 使用本地原生账号。跨协议能力需逐项确认。 |
| 会话与工作区 | 实现提供 | AI 会话 / SSH 开发机 / CLI | 会话恢复受客户端和运行模式约束；Connector 只开放显式目录，不自动启动模型。 |
| 用量与运行管理 | 实现提供 | 模型用量 / 设置 / aih usage | CLI 用量读取本机投影；客户端 key 的限流字段当前仅存储和展示，尚未强制执行。 |
| Server 插件管理 | 实现提供 | 插件管理 | 以已声明且宿主已接入的能力为准；安装完成不代表每项业务已经验收。 |

## 使用范围

- **发行包版本**（先核对版本）：公开 v1.0.0 早于部分 main 修复；各设备的 CLI、Server 和网页需要分别核对。
- **Provider 与模型**（按需实测）：登录方式、工具调用、上下文与跨协议适配依赖相应上游，未逐模型全覆盖。
- **客户端 key 配额**（尚未执行）：并发、RPM、TPM 与每日 token 字段当前用于存储和展示，不能作为强制配额保证。
- **会话与用量**（按数据来源判断）：恢复依赖运行模式；本机用量投影与远程 Server、上游账单分别判断。

## 实现来源

- **Server 与连接**：[cmd/aih/server_lifecycle.go](../cmd/aih/server_lifecycle.go)、[cmd/aih/server_profiles.go](../cmd/aih/server_profiles.go)、[web/src/pages/Servers.tsx](../web/src/pages/Servers.tsx)。本轮核对实现，未逐平台重验。
- **账号与模型**：[cmd/aih/account.go](../cmd/aih/account.go)、[application/accounts](../application/accounts)、[web/src/pages/Accounts.tsx](../web/src/pages/Accounts.tsx)。本轮核对实现，未逐平台重验。
- **模型推理网关**：[cmd/aih/run.go](../cmd/aih/run.go)、[cmd/aih/provider_command.go](../cmd/aih/provider_command.go)、[internal/transport/http/relaycore](../internal/transport/http/relaycore)。本轮核对实现，未逐平台重验。
- **会话与工作区**：[web/config/routes.ts](../web/config/routes.ts)、[cmd/aih/workspace.go](../cmd/aih/workspace.go)、[internal/transport/http/webuiworkspaceconnectorapi](../internal/transport/http/webuiworkspaceconnectorapi)。本轮核对实现，未逐平台重验。
- **用量与运行管理**：[cmd/aih/usage.go](../cmd/aih/usage.go)、[cmd/aih/client_keys.go](../cmd/aih/client_keys.go)、[cmd/aih/limits.go](../cmd/aih/limits.go)。本轮核对实现，未逐平台重验。
- **Server 插件管理**：[web/src/services/plugin-control-client.ts](../web/src/services/plugin-control-client.ts)、[web/src/hooks/use-device-operation-scope.ts](../web/src/hooks/use-device-operation-scope.ts)、[web/src/features/plugins/PluginWorkspace.tsx](../web/src/features/plugins/PluginWorkspace.tsx)。本轮核对实现，未逐平台重验。

核对方法见[验证说明](guides/verification.md)。本清单描述 CLI、AIH Server 与 Server 附带的 Web 工作台。
