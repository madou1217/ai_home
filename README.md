<p align="center"><img src="site/assets/mark.png" width="80" height="80" alt="AI Home 原始 Logo" /></p>

<h1 align="center">AI Home</h1>

<p align="center">以 AIH Server 为中心，管理账号、调用模型、继续任务。</p>

<p align="center"><a href="https://madou1217.github.io/ai_home/">产品与使用指南</a> · <a href="docs/guides/quick-start.md">开始使用</a> · <a href="docs/capabilities.md">支持范围</a> · <a href="docs/README.md">文档目录</a></p>

![AIH Server 核心能力：账号、模型网关、会话、工作区与管理](site/assets/overview.svg)

AI Home 由命令行 `aih`、AIH Server 和 Server 附带的 Web 工作台组成。Server 统一管理已配置的 AI 账号、模型与推理请求；CLI 和网页提供任务入口、会话恢复、项目工作区及运行管理。

正式文档围绕 AIH Server 核心能力编写。内容基于 **2026-12-12 的 main 实现**；当天核对的最新公开发行包是 **2026-12-09 的 v1.0.0**，早于部分 main 修复。安装与升级请先核对[版本范围](docs/guides/quick-start.md)。

## 核心能力

| 需要完成的工作 | 入口 | 使用说明 |
| --- | --- | --- |
| 启动 Server、添加和选择 Server | `aih server` / Server | [Server 与连接](docs/guides/server.md) |
| 管理账号、登录状态和模型 | 账号管理 / 模型目录 | [账号与推理](docs/guides/accounts.md) |
| 通过账号池或指定账号调用模型 | `aih codex` / `aih claude` | [三种运行方式](docs/guides/accounts.md) |
| 进入网页任务、恢复 CLI 会话 | AI 会话 / `aih resume` / `aih ss` | [会话与工作区](docs/guides/workspaces.md) |
| 连接远程项目或限定目录 | SSH 开发机 / Workspace Connector | [工作区范围](docs/guides/workspaces.md) |
| 查看用量、管理客户端凭据和服务状态 | 模型用量 / 设置 / CLI | [运行管理](docs/guides/operations.md) |
| 管理 Server 的插件和运行实例 | 开发工具 → 插件与资源 | [插件管理](docs/guides/plugins.md) |

各项能力的前提与来源见[支持清单](docs/capabilities.md)。模型、登录方式及客户端功能依赖相应 Provider，完整目录不代表逐模型验收通过。

## 开始使用

已安装后，先检查并启动 Server：

```sh
aih --help
aih server status
aih server start
```

打开 `http://127.0.0.1:9527/ui/`，完成本机 Server 配置，在「账号管理」登录或添加账号，再到「模型目录」刷新可用模型。发起一个短请求，核对实际回复。

```sh
aih ls
aih codex models --json
aih codex
```

已有服务和任务时先查看状态。首次配置、源码构建和版本差异见[开始使用](docs/guides/quick-start.md)。

## 选择正确的运行方式

| 方式 | 示例 | 账号来源与请求路径 |
| --- | --- | --- |
| Gateway 账号池 | `aih codex` | 所选 Server 的账号池，经 Server 访问上游 |
| 固定账号 Relay | `aih codex relay 1` | 所选 Server 的账号 1，经 Server 访问上游 |
| Native Direct | `aih codex 1` | 本地原生账号 1，由原生客户端访问上游 |

编号 `1` 需替换为实际账号。固定 Relay 失败不会自动换到另一账号；Native Direct 的本地编号与远程 Server 编号分别解析。详见[账号与推理](docs/guides/accounts.md)。

## 使用与维护

[文档目录](docs/README.md)提供当前使用步骤；[支持清单](docs/capabilities.json)是网站与能力表的数据来源。[验证说明](docs/guides/verification.md)记录核对方法、发行包边界和未覆盖范围。

GitHub Pages 的流程支持播放、暂停、单步、重置和失败场景；它解释真实实现的处理顺序，设备状态和任务结果需在自己的 Server 中核对。文档维护遵循[维护方法](docs/remote/documentation-process.md)。
