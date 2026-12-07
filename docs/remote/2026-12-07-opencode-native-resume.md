# R07 · OpenCode 2.4.2 原生会话恢复与命令审批

2026-12-07，macOS 上的 OpenCode 2.4.2（`/Users/model/.nvm/versions/node/v22.21.0/bin/opencode`）在三个独立 `opencode serve` 进程间完成了权限拒绝预检、文件读取审批、跨进程恢复以及原生 `shell` 命令的批准与拒绝实测。本轮全部 9 次上游模型请求均固定路由至本机 AIH Server 的 Claude #25（`acct_2201899337de7bbcdd9e`）及 `deepseek-v4.1-flash`，全部返回 HTTP 200，零回落。

## 盘点与运行配置

只读检查登记主机确认，AWS 与 `Linux - desired.cn:22008` 均未安装 `opencode` 二进制或配置档案，本轮在 Local Mac 的独立临时工作区及私有 `HOME`/`XDG_*` 目录执行（`installation-and-authority.json`）。任务专属回环转发器校验一次性本地密钥、固定账号头 `X-Account-Ref: acct_2201899337de7bbcdd9e`、连续性标识 `X-AIH-Chat-Continuity: r07-open-fe0c61b53ed7aaff` 及 `X-AIH-Chat-Continuity-Mode: deepseek-unsigned`，随后转发至运行中的 AIH Server 并记录每个请求的 `X-AIH-Server-Account-Ref` 和请求 ID。

## 三进程生命周期与权限门禁

| 阶段与进程 | 权限策略与操作 | 原生回执与模型结果 |
| --- | --- | --- |
| 进程 1（PID `8648`，预检负例） | 默认拒绝所有未匹配规则，允许规则指向绝对通配符。模型两次尝试 `read`（相对路径与绝对路径 `palette.txt`）。 | 两次原生工具调用均返回 `permission.rejected`（`Permission denied: read`），模型未读到文件内容。进程收到 SIGTERM 后退出 143（`preflight-read-denied.json`、`process-one.json`）。 |
| 进程 2（PID `10253`，首轮审批） | 改为 `deny *`、`ask read *`、`ask shell *`。新建原生会话 `ses_db191b8c3ffe3eMk9rRQjF4f4u`，要求读取 `palette.txt`（`frost-bab8cbe849d7`，SHA-256 `3ed66a0ba7ec...`）。 | 暂停在待审批请求 `per_24e6e4d2e001002yloSmprpakh`（`action=read`、`resources=["palette.txt"]`、`toolu_3df22185955f40d2b42ef8c8`）。调用 `/permission/.../reply` 回复 `once` 返回 HTTP 204，工具完成读取，模型精确回复 `` `frost-bab8cbe849d7` ``（4 条消息，`publicMessagesSHA256` 为 `922cfba9...`）。进程收到 SIGTERM 后退出 143，退出时 `next.txt` 尚不存在（`before-restart.json`、`process-two.json`）。 |
| 进程 3（PID `29292`，跨进程恢复与审批） | 核实 PID `10253` 已退出后新建 `work/next.txt`（`amber-ea45b74b7136`，SHA-256 `eabcec51428b...`）。新进程打开同一会话，发送前核对 4 条历史消息 ID 与停机前完全一致。续聊要求只读 `next.txt` 并执行一次 `pwd`。 | 依次暂停在 `per_25067e90100104UMSQxeVT06WP`（`read next.txt`、`toolu_d1c3702a5f784de8ad033049`）与 `per_25067f2840014ooKTKyVzbRnGC`（`shell pwd`、`toolu_15ed2a21cb03416f9a0d1a41`）。两次分别回复 `once`（HTTP 204）后，读取返回 `amber-ea45b74b7136`，`pwd` 返回任务工作目录。模型在未重读 `palette.txt` 的前提下同时准确答出新色号 `amber-ea45b74b7136`、首轮色号 `frost-bab8cbe849d7` 和工作目录（9 条消息，`outcome=succeeded`）。 |
| 进程 3（同会话命令拒绝） | 在同一已恢复会话再次要求通过原生 `shell` 执行 `pwd`。 | 先前的 `once` 批准未自动放行后续调用，会话再次暂停在 `per_25068b94600165t72NLjEkeUkB`（`action=shell`、`resources=["pwd"]`、`toolu_005c64d7a2604e4b98e56263`）。回复 `reject`（HTTP 204）后，原生工具回执为 `error`（`type=aborted`、`The user declined this tool call`），未执行命令。随后进程正常停止（退出 143），无残留子进程。 |

## 范围边界与可复核证据

- **上游与路由校验：** `inference.jsonl` 记录全部 9 次 `/v1/messages` POST（预检 3 次、首轮 2 次、恢复 3 次、拒绝 1 次），全部为 HTTP 200，`served=acct_2201899337de7bbcdd9e`、`scopeMatches=true`。
- **边界：** 本轮覆盖 macOS 本机 OpenCode 2.4.2 独立工作区、`deepseek-v4.1-flash` 与单次批准/拒绝门禁。Linux 远端 FUSE 挂载内的 OpenCode 跨机写入、自动压缩及跨设备协作 ACK 仍待远端部署 OpenCode 后单独验收。
- **证据目录：** `.test-artifacts/r01-r18-opencode-resume/`，包含 `installation-and-authority.json`、`actual-bindings.json`、`process-one.json`、`process-two.json`、`process-three.json`、`preflight-read-denied.json`、`native-create.json`、`first-pending-read.json`、`first-read-once.json`、`first-checkpoint.json`、`before-restart.json`、`next-created.json`、`after-restart-before-prompt.json`、`resumed-pending-read.json`、`resumed-read-once.json`、`resumed-pending-shell.json`、`resumed-shell-once.json`、`resumed-checkpoint.json`、`resumed-pending-shell-reject.json`、`resumed-shell-reject.json`、`resumed-after-reject.json` 和 `inference.jsonl`。临时运行目录已清理。
