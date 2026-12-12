# 账号与模型推理

在「账号管理」维护所选 Server 的账号，在「模型目录」查看和刷新可用模型。登录、额度与模型读取依赖对应 Provider 的实现和上游服务。

![三种推理方式的路径示意](../../site/assets/gateway-flow.svg)

## 先检查账号与模型

1. 确认当前选择的 Server。
2. 在「账号管理」登录或添加账号，查看状态与失败原因。
3. 在「模型目录」刷新模型，选择真实可用的模型名。
4. 发送短请求，确认完整回复与用量记录；刷新成功不能替代这一步。

```sh
aih ls
aih codex models --json
aih claude models --json
```

## 选择运行方式

| 方式 | 示例 | 账号从哪里来 | 请求经过哪里 |
| --- | --- | --- | --- |
| Gateway 账号池 | `aih codex` | 所选 Server 的可用账号池 | AIH Server → 上游 |
| 固定账号 Relay | `aih codex relay 1` | 所选 Server 的账号 1 | AIH Server → 指定账号上游 |
| Native Direct | `aih codex 1` | 本地 AIH 的账号 1 | 原生客户端 → 上游 |

编号 `1` 是语法示例，需替换为实际账号。固定 Relay 不会在失败后换成另一账号。Native Direct 的本地账号与远程 Server 的同名编号不是一回事。

Codex 与 Claude 的网关方式需要目标 Server 的普通推理凭据；账号管理和固定 Relay 数字别名解析需要管理凭据。已配置的客户端通常从现有配置读取，不要把密钥写进分享的命令。

## 跨 Provider 使用

当前 CLI 提供 `aih codex relay <provider> <account_id>` 等语法，Server 使用适配器转换协议。请使用该目标账号实际可用的模型；客户端存在的功能、工具、上下文长度和推理参数不保证在另一协议上完全等价。逐模型发送真实任务后再确认适用范围。

查看当前二进制的准确语法：

```sh
aih codex --help
aih claude --help
aih man
```

## MCP 与会话

`aih mcp --help` 查看原生 MCP 管理与投影操作；具体 Provider 是否提供该资源，以目录诊断为准。启用 MCP 只说明工具配置可见，仍需在实际客户端里调用并核对结果。

`aih resume` 选择历史会话，`aih ss` 进入活跃持久会话。恢复语义依赖原生客户端和运行模式。正在运行的进程、历史会话和网页 Chat 的生命周期不同，见[会话与工作区](workspaces.md)。

本页核对 CLI 帮助与当前实现，没有在本轮逐一重测所有 Provider、模型和登录平台。
