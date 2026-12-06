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

## 真实推理网关与文件末尾换行

同日使用另一份独立数据库和 Connector 目录，经 `/ui/ssh-hosts` 的正式终端入口运行已安装的 Codex 0.174.0 和 Claude Code 2.1.337。本轮用了已授权 AIH 网关的实际推理服务。隔离账号的上游连接只转发本次模型请求，固定真实账号并核对 `x-aih-server-account-ref`。供应商凭据留在原网关，生产注册和额度设置均无变更。下列证据位于 `.test-artifacts/r01-r18-resume-connector/real-upstream/`。

| 账号、模型和阶段 | 原生模型与权威盘实测 | 原始证据 |
|---|---|---|
| Claude #25 `deepseek-v4.1-flash`，原读回显 | 原生 `read_file` 和 `write_file` 完成。随机标记相同，源 23B，输出 22B，差异仅为末尾 LF。原生写入参数也是 22B。此回合没有可核验的最终 `DONE` | `claude-pre-eof-ui.json`、`claude-authority.json` |
| Codex #43 `gpt-5.5`，两次首选请求 | 默认网页搜索声明的 `tools[10].search_content_types` 被真实 Responses 网关拒绝，HTTP 400 `unsupported_feature`。只在隔离 Codex HOME 设置 `web_search = "disabled"` 后，同账号、模型和提示返回 404 `model_not_found`。`gpt-5.5` 来自网关全局模型清单，由本次实验手工设置在隔离账号，#43 的实际账号模型表中没有该项 | `codex-initial-error.json`、`authorized-targets.json` |
| Codex #43 `gpt-6.2-sol`，增加 EOF 信息后 | 从真实账号表确认该模型可用，再用正式页面选择。原生模型收到 `final_newline: LF`，调用读写工具并返回 `DONE`。4 次上游响应均为 #43 的真实 HTTP 200。权威盘输入与输出均为 27B，SHA-256 均为 `a7be72d185beabae6ce6084c562c2d88575ec3e0674cee11f76febc5ab77d8f2` | `codex-ui.json`、`real-model-authority-final.json` |
| Claude #25 `deepseek-v4.1-flash`，增加 EOF 信息后 | 8 次上游响应均为 #25 的真实 HTTP 200。原生会话读到了源文件的 `LF`，复读新文件时也取得 `none`。对目标的三次写入参数均为 26B，没有 LF。权威盘保留完整随机标记，源 27B、输出 26B，未通过字节一致验收。模型提出写额外探测文件后结束会话 | `claude-ui.json`、`real-model-authority-final.json` |

`web_search` 属于 Codex 自身的网页搜索设置，本轮保留了 `aih_remote` MCP、账号绑定及逐次文件操作确认。实际推理请求没有改写提示或删除工具字段。[Codex 配置参考](https://learn.chatgpt.com/docs/config-file/config-reference)

Connector 的 `read_file` 以行号展示文本，旧版会移除分行产生的最后一个空项。除版本哈希外，带 LF 与不带 LF 的同文返回相同的行内容。改动保留原 MCP 第一个文本块，当所展示范围到达文件末行、传输未截断且收到的字节数匹配文件大小时，追加 `final_newline` 文本块以标明 `LF`、`CRLF`、`CR` 或 `none`。`write_file` 原样写入调用者传入的字符串。通过真实 MCP stdio 与权威盘验证了四种结尾、空文件、末尾空行、到达和未达 EOF 的区间、二进制文件、超长错误以及显式 CRLF 写入。见 `eof-stdio-authority.json`。

验收后 6 条终端记录均已停止，工具授权与上下文为零。3 个旧页签的会话键还对应停留在隔离用户 HOME 的本地 bash。已逐一核对并关闭这 3 个自有进程，最终专属 tmux 和测试监听均为零。该现象单独进入终端恢复流程复核。见 `cleanup.json`。

## 受管终端关闭与恢复

WebTerminal 保存的 Connector 页签带有 `connector-ai:` 前缀。原版在恢复页签时可能用此键重新打开默认 shell，「重启当前终端」也会关闭会话再启动 shell。本轮将这两处改为接回原会话。Server 为该命名空间保留内部受信启动路径，浏览器重新接入时核对执行记录、Connector 登记、在线能力、工具授权及有效期。对跨 Server 重启仍存在的 tmux，还会检查原始 pane 启动命令中是否有本会话的 MCP 上下文。显式关闭 Connector 页签时一并回收这次执行的工具授权和上下文。

在独立的本机 Server、Connector 目录及浏览器用户配置中，从 `/ui/ssh-hosts` 正式界面启动原生 Codex 和 Claude。本轮只操作页面和进程，未向模型发送任务。首轮 Chrome 的请求、执行台账与 tmux 状态保存于 `.test-artifacts/r01-r18-resume-connector/lifecycle-reopen/`。最终构建把 WebTerminal 的输出订阅放在接入原进程的同一临界区，用 WebKit 的两个独立页面复验，原始请求和截图在该目录的 `final/`。

| 用户操作 | 界面和权威状态 | 证据 |
| --- | --- | --- |
| 关闭 Chrome 页面，再打开「恢复 Web Terminal」 | 接入返回 200，沿用原终端 ID。Codex pane PID 14843、单条执行记录、单份工作区授权均保持一致 | `visit-active.json`、`physical-while-browser-closed.json` |
| 页面关闭期间重启隔离 Server，再接回原页签 | 接入返回 200。Web PTY 客户端从 `644989f67cb0888c8a2280ae` 变为 `3e77182bcc87f4a2c4c13de9`，台账更新到新 ID。Codex pane PID 仍为 14843 | `visit-server-restart.json`、`physical-after-server-restore.json` |
| 在工作区列表点「停止」，随后关闭页面、重访并点「重新连接当前会话」 | 停止返回 200，原页及重访均显示「已结束」。重访与手动重连各收到一次 `terminal_not_found` 404，浏览器没有发起 shell open。独立读取为 stopped，授权、上下文、tmux 均为零 | `stop.json`、`visit-ended.json`、`physical-ended-after-visit.json` |
| 两个页面接入同一运行会话，同时在 A 页点「重新连接」、B 页点「停止」 | 浏览器实际请求重叠约 24 ms。A 页本次接入先返回 200，B 页停止返回 200。两页都观察到退出，随后分别接入一次并得到 404，最终均显示「已结束」。独立读取确认只余一条 stopped 记录 | `final/race-reconnect.json`、`final/race-stop.json`、`final/physical-after-dual-page-stop.json` |
| 同工作区打开 Claude 和 Codex，分别关闭页签 | Claude 先关闭，只有其进程与授权消失。旁边的 Codex 保持已连接、单份授权和同一进程，随后关闭也完整回收 | `close-managed-claude.json`、`physical-sibling-retained.json`、`physical-sibling-closed.json` |
| 页面关闭时用正式 CLI 撤销本次登记，再访问旧页签 | 撤销前有一个有效授权与原生进程。重访显示「已结束」，台账转为 stopped，进程、授权和上下文均已回收 | `revoke.json`、`visit-ended-revoked.json`、`physical-after-revocation.json` |
| 在 WebTerminal 新建、重启、关闭普通 Shell | 普通 shell 的两次 open 均为 200。重启生成新终端 ID，两个关闭请求都成功 | `plain.json` |

最终构建也完成了 Server 重启、双 Provider 独立关闭、登记撤销和普通 shell 重启。重启后物理 pane PID 31937 保持一致，重新接入更新了台账中的 Web PTY 客户端 ID。普通 shell 重启仍产生两个不同的终端 ID。首轮与最终轮分别有四条 Connector 执行记录，均已进入 stopped，专属工作区授权、上下文、Connector socket、普通 shell 和测试监听均已清零。服务端构建、Web 生产构建、TypeScript 检查及现有 WebTerminal、SSH 路由、远程会话包检查通过。见 `final/physical-after-server-restore.json`、`final/plain.json`、`final/cleanup.json`、`final/go-regression.log`、`final/host-regression.log` 和 `web-build.log`。

## 关闭后的 Codex 后端进程

前两轮的清理记录核对了 tmux、工具授权、上下文和验收服务端口。随后按专属工作目录和启动参数逐一检查，发现六个已停止会话仍各自留下一个官方 `codex app-server`。它们的父 PID 已变为 1，各自监听不同的回环端口。逐个核对启动时间、目录、会话专属 MCP 上下文和台账后，向这六个本轮进程发送 TERM，六个 PID 和监听均已消失。见 `.test-artifacts/r01-r18-resume-connector/provider-child-lifecycle/baseline-and-scoped-cleanup.json`。

Connector 的 Codex TUI 使用本机会话代理。此前代理会为这些携带独立 MCP 上下文的会话申请共享后端，关闭终端时后端可能存活。现在启动器对有 Connector 执行 ID 的会话使用代理已有的单连接 stdio 模式。下表记录同一候选 CLI 在隔离 macOS 用户目录中的实际结果。证据均位于 `provider-child-lifecycle/`。

| 操作 | 实际进程与结果 | 证据 |
| --- | --- | --- |
| WebKit 从「SSH 开发机 → 本地工作区」启动 Codex，再点「停止」 | 原生后端 PID 38571 使用 stdio，持有该会话的 MCP 上下文。停止返回 200，页面显示「已结束」，进程退出，工具授权从 1 减至 0 | `active-before-stop.json`、`stop.json`、`after-stop.json` |
| 在同一工作区再次启动 Codex，再关闭 WebTerminal 页签 | 新后端 PID 39401 使用 stdio，关闭返回 200，台账变为 stopped，后端退出，工具授权从 1 减至 0。两个 stdio 后端均未监听 TCP 端口 | `active-before-close.json`、`close.json`、`after-close.json` |
| 在另一个普通目录同时打开两个 Codex 交互终端 | 第一个终端取得 PID 43026 的回环 WebSocket 后端，第二个复用同一 PID 和端口 52803。活动租约从 1 增至 2，两个终端关闭后该进程退出 | `ordinary-pool.json` |

复验时用隔离的 `AIH_HOME_DIR` 启动 Server 和 `aih workspace connect`，让本轮 CLI 包装器调用本机安装的官方 Codex。打开页面后按工作目录和 `connector-tools-<会话 ID>.json` 锁定后端 PID，用 `lsof` 核对监听，再在页面停止执行或关闭页签。普通终端对照使用同一包装器、同一普通目录和本机网关配置。这轮只验证启动与退出，未发送模型请求。CLI 构建与三个相关 Go 包的既有检查通过，见 `build-cli.log`、`go-regression.log`。
