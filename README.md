<p align="center"><img src="site/assets/symbol.svg" width="68" height="68" alt="AI Home 标识" /></p>

<h1 align="center">AI Home</h1>

<p align="center">管理 AI 账号与模型，连接你的设备，继续手上的工作。</p>

<p align="center"><a href="https://madou1217.github.io/ai_home/">产品与交互指南</a> · <a href="docs/guides/quick-start.md">开始使用</a> · <a href="docs/capabilities.md">能力与验收范围</a> · <a href="docs/README.md">文档目录</a></p>

![AI Home 能力结构示意：账号与模型、工作区、插件与跨设备内容](site/assets/overview.svg)

AI Home（命令 `aih`）提供 Go CLI、AIH Server 与 Web 工作台。你可以管理已配置的账号和模型，从 CLI 或网页进入任务，通过插件管理远程桌面及网络工具，使用 Lumen 按需取回另一台设备上的内容。

本文按 **2026-12-12 的 main 源码与已部署双端的验收记录**重写。公开下载的最新发行版仍为 **2026-12-09 的 v1.0.0**，不包含其后的全部修复。请先核对[版本与安装](docs/guides/quick-start.md)，再使用本文步骤。图示是业务结构示意，页面中的流程演示不连接你的设备。

## 从一项具体工作开始

| 想做什么 | 入口 | 使用说明 |
| --- | --- | --- |
| 管理账号、检查模型与额度 | 账号管理 / 模型目录 | [账号与推理](docs/guides/accounts.md) |
| 从 CLI 使用账号池或指定账号 | `aih codex` / `aih claude` | [三种运行方式](docs/guides/accounts.md) |
| 进入网页任务或远程项目 | AI 会话 / SSH 开发机 | [会话与工作区](docs/guides/workspaces.md) |
| 在 Mac 上查看 Windows 桌面 | 开发工具 → 插件与资源 → 远程桌面 → 功能 | [安装、配对、串流](docs/guides/desktop.md) |
| 取回另一台设备上的文件 | 剪贴板 Lumen | [按需传输与取消](docs/guides/lumen.md) |
| 安装应用、配置隧道、读授权回执 | 开发工具 → 插件与资源 | [插件业务操作](docs/guides/plugins.md) |
| 写 Markdown 或使用 Lingua 翻译 | 灵感工坊 / 独立客户端 | [写作与翻译](docs/guides/writing.md) |

## 已安装后，先检查这几项

```sh
aih --help
aih server status
aih ls
aih codex models --json
```

本机默认入口为 `http://127.0.0.1:9527/ui/`。首次配置、管理密钥和源码构建见[开始使用](docs/guides/quick-start.md)。已有服务正在运行时，先查看状态与任务，再决定是否重启。

Codex 的三种方式含义不同；以下编号 `1` 需要替换成你实际拥有的账号：

```sh
aih codex          # Gateway 账号池
aih codex relay 1  # 经所选 Server，固定账号
aih codex 1        # Native Direct，使用本地原生账号
```

账号池和固定 Relay 需要可用的 Server、推理凭据及模型。Native Direct 使用本地账号；固定 Relay 的数字编号由目标 Server 解析。完整参数以当前二进制的 `aih --help`、`aih codex --help` 和 `aih man` 为准。

## 跨设备功能验证到了哪里

2026-12-12 在 Windows 与 Mac 之间，对 QUIC P2P、Tailscale、WireGuard、Rendezvous、SSH 隧道、Fabric 中继、Server Relay 分别强制选路，双向传输随机 256 KiB 文件，核对大小、SHA-256 和发送端实际路径，**14/14 通过**。强制不可用路径的失败验收没有落地文件或新增成功回执。

Windows Apollo → Mac Moonlight 已观察到原生 QUIC P2P 实流。09 时段的画面统计为 1280×720、HEVC、约 30 FPS，观察时网络与抖动丢帧均为 0.00%，平均网络延迟采样为 11 / 15 / 20 ms。这些是短时网络统计，不能作为输入到显示的延迟或长期保证。详细上下文与计数口径见[验收说明](docs/guides/verification.md)。

以下条件仍未完成，必须单独验收：

- **LAN 直连**：本轮两端处于不同私网，缺少双向路由。
- **独立多出口聚合**：当前四条连接对应一个物理接口，`aggregationActive=false`；需要第二条真实出口。
- **精确输入到显示延迟**：已有实流与网络、解码统计，尚无完整精确测量。
- **其他平台组合与长期稳定性**：本轮双机结果不能覆盖反向串流、所有 NAT、所有编码器或 24/48 小时稳定性。

## 文档与贡献

当前使用说明从[文档目录](docs/README.md)进入；[能力清单](docs/capabilities.json)是网站与支持矩阵的数据来源。[文档维护方法](docs/remote/documentation-process.md)说明如何更新证据、重建网站和核对实际流程。

历史设计、计划和报告保留供追溯，其日期与范围具有约束力。[历史资料索引](docs/history.md)不作为当前版本的功能承诺。本文、产品页和当前使用指南已经重写；旧首页插画与动画不再用于当前页面。
