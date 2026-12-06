# Connector Agent 终端的账号与工作区绑定验收

2026-12-07，北京时间。SSH 开发机页面的「本地工作区」已经可以按当前 Server、Connector、Claude 或 Codex 账号及模型打开终端。Provider 在 Server 端运行，文件工具通过所选工作区的 MCP 授权访问 Connector。Linux 上的原生 FUSE 入口仍是 `aih workspace native`，Web 终端收到原生挂载请求时返回 HTTP 409。

## 实测条件

在 macOS 上创建独立的 AIH 数据库、用户目录和 loopback Server。两个普通目录分别用真实 `aih workspace connect --no-command --approval all` 登记，第三个目录用于切换能力。三个一次性账号接入本地模型目录，Claude、Codex、tmux、Chrome 和 MCP 子进程使用本机安装的可执行文件。测试读取了实际目录中的标记文件，模型推理和计费未覆盖。

隔离源码基点为 `5f19b9d1ef8cb084f1b9506bb03da3d4952c88b7`，另加本次提交的文件。最终 `go build -trimpath` 产物 SHA-256 为 Server `09ee6b9ec420c9812c133b7aca72d26e3d72d8a8dddacb2fc492f7a4a309cd68`、CLI `c71170b816cd5abf8929e3d788a0a7834f6c48c97b679aa5133f64d33a9d4346`。8 个相关 Go 包的既有测试、Go vet、Windows amd64 的两个终端包编译、TypeScript 检查与生产 Web 构建均通过。源码直编的 CLI 可以用 `workspace ls` 列出两个目录。它在 macOS 上调用 `workspace native` 会提示需要 Linux FUSE。

## 结果与原始证据

表中路径均位于主仓的 `.test-artifacts/r01-r18-resume-connector/`。

| 场景 | 实际结果 | 证据文件 |
|---|---|---|
| 桌面页面 | 1440px 从「SSH 开发机 → 本地工作区」选 Codex、#1、`gpt-5.5`。浏览器提交持久账号 ref，收到 HTTP 200。回执的账号、模型、Agent、工作区和 Connector 逐项匹配 | `browser-desktop.json`、`workspace-picker-desktop.png` |
| 窄屏页面 | 390px 从同一正式路由选 Claude、#2、`claude-sonnet-4-6`，五项回执相符。远程连接、项目工作空间、执行目标和本地工作区均可切换。两面板宽度 358px，选择器落在 57–377px，页面滚动宽度 390px | `browser-mobile.json`、`workspace-targets-mobile.png`、`workspace-picker-mobile.png` |
| 两份目录和两种 Provider | Claude、Codex 子进程携带各自的账号、模型、会话标识和推理 client key。专属 tmux 和 Provider 均未见隔离环境的管理 key 或额外哨兵。两个工作区各返回其自身的标记，使用 A 的工具授权读取 B 返回 401 | `terminal-real.json` |
| 路由与兼容 | 新版使用带 `serverId`、`connectorId` 的 `POST .../agent-terminal/bridge`。canonical 与 v0 均成功。旧 v0 终端入口把同 Provider 下的数字账号别名解析成相同的持久 ref，返回同一终端。原基线 `4be6933ff` 的新路由真实返回 404 | `route-final.json`、`legacy-server.json` |
| 明确拒绝 | native、显式关闭 MCP、账号 MCP 策略禁用、AGY 各返回 409。错误的 Server 或 Connector 返回 409，跨 Provider 账号和无效模型返回 422，未授权返回 401。负向调用未创建工具授权或会话 | `terminal-real.json`、`lifecycle-real.json` |
| 重复与并发 | 同一选择的四个并行请求均为 200，只创建一个终端、一个会话。切换账号、模型或工作区得到独立会话。显式 fresh 建立的会话不替代默认会话。桥接准备失败返回 503，6 份原有会话授权和上下文数量保持一致，原会话读取返回 200 | `terminal-real.json` |
| Server 重启 | Claude 原进程 PID 58685 保留，PTY ID 更新，会话 ID、工具授权数量以及实际工作区读取保持一致。终止另一份 fresh 进程，记录变为 exited，再打开默认会话时旧进程相关资源已收回 | `lifecycle-real.json`、`final-server.json` |
| 到期和能力变化 | 对隔离库中的单条工具授权和单条会话记录分别设置过去的截止时刻，宿主时钟保持原值。两次均收回旧 grant、上下文和 tmux，替换后与同目录其他账号均可读取。相同工作区和 Connector 以 `--no-command` 重连后，工具由 9 项降至 5 项，旧会话停止 | `lifecycle-real.json` |
| 离线、撤销与停止 | 对已离线或撤销的登记再次打开返回相应的 409。正常停止接口返回 200，专属进程、工具授权和上下文均清理。同工作区的其他会话继续读取，返回 200 | `lifecycle-real.json` |
| MCP 协议 | 真实 stdio 完成 initialize、tools/list 和 tools/call，取得目录文件。显式零能力上下文的工具列表为 `[]`。Connector 专属共享 daemon 的子进程环境未见管理、推理或上游凭据及测试哨兵 | `mcp-stdio.json`、`mcp-daemon.json` |

## 复验方法

1. 使用独立 AIH_HOME、临时回环端口和单独的浏览器配置。构建 `./cmd/aih-server` 与 `./cmd/aih`。使用 Node 22 在 `web/` 执行 `max setup`、`tsc --noEmit` 和 `npm run build`，通过 Server 的 `--web-dir` 提供产物。
2. 在该 Server 登记两个目录并分别写入不同的 `marker.txt`。为一次性 Claude 与 Codex 账号设置可用模型。在 `/ui/ssh-hosts` 逐项选择账号与模型，将推理网关、目录和观察用上游全部留在本地。
3. 对照网络回执、`remote-execution/sessions` 和每个会话的 tmux pane。用应用生成的 MCP 上下文执行 `tools/list` 与 `read_file`。为同一登记分别使用带和不带 `--no-command` 的 Connector 重连，观察工具清单与会话生命周期。
4. 在测试库中仅更改一份会话或工具授权的截止时刻，分别重开原选择和同一工作区的其他会话。以旧进程结束、旧上下文移除、兄弟会话仍可实际工作为验收结果。

收尾时通过原接口结束所有 9 个活跃终端，并撤销剩余的两个工作区。实验过程中共登记 17 行会话，结束时专属 tmux、有效工具授权和上下文文件均为零。清理前的 10 份授权含早期比对产生的 1 份旧式授权，应以撤销后的持久记录为准。私有 Server、连接器、Chrome、共享 daemon 和模型目录观察端均已退出，3 个专用端口已释放。见 `cleanup.json`。
