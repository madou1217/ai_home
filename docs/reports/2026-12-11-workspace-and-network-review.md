# AI Home 工作区整理与当前网络能力复核

## 后续成果提炼与主线落点

用户进一步明确要求“取其精华，正向合并后再清理”。已从完整恢复包逐项复核来源及 Git/reflog，将真实事件、Review 和 checkpoint 核对方法提炼为只读审计工具与验收手册，主线实现提交 `b79d2d30fea522972360c67df64d0d15ec0d0a6a`。4 条完整需求记录及本地 Git tree 核对通过；61 条退役记录保留证据缺口。WSL 的 101 个恢复文件均已在历史主线提交中，不覆盖后续更新。完整来源去向、验证范围与保留项见 [成果提炼报告](./2026-12-11-archive-forward-integration.md)。此前的归档退役记录仅说明恢复保存与目录移除，成果正向整合以本次报告为准。


## 09:47 归档退役更新（后续用户请求）

用户随后要求安全清理所有刚建立的 `.archive`。2026-12-11 09:47 已删除 `/Users/model/projects/.archive/` 和 61 个兼容链接；49 个独立 Git 仓库的 233 个提交、42 个仓库的未提交内容，以及 WSL 资料，完整收敛为 930600 字节恢复包，Mac 证据目录与 Windows 报告目录各一份，SHA-256 均为 `0981b6f100c2cbc7613773b07c3cc58e2596b87623633c5e6f9c422c43c7c0e8`。逐文件内容/权限核验通过，Git fsck 全部通过。61 条需求和 163 个空闲聊天记录保留，历史工作目录路径已退役。活动 perf worktree 按用户要求保留。详情见 `.test-artifacts/archive-retirement-20261211/review.md`。

以下为本轮清理之前的审查快照，归档位置与兼容路径状态以上述更新为准。

时间：2026-12-11 09:36–09:38（Asia/Shanghai）。目标主机：`model@39.104.59.31:22007`，主仓库：`/Users/model/projects/feature/ai_home`。

## 结论

- Lumen 重复大文件传输修复已进入 `main` 和 `origin/main`，提交 `d598343bd14d0258981dc8eec956d45319ec6f07`。此次双端各六次采样均无活动传输、无待拉取请求，同步保持开启。
- 当前 P2P、独立多网络聚合、远程桌面低延迟仍未闭环。实际承载为 SSH；四条 lane 共用该路径；HTTP Server Relay 也经同一隧道承载。
- 61 个旧验收工作区已集中归档，完整保留 Git 历史、索引、暂存/未提交/未跟踪内容；2317 个文件 SHA-256 与权限核对一致。61 个旧路径保留兼容符号链接，61 条需求和 163 个空闲聊天的路径仍可访问。
- 正在被另一会话修改的 `perf/memory-20261210` worktree 按用户明确要求保留；没有删除该目录或分支。最终检查时该会话的 Node 版本调整已以 `d9f4df9564206eb0c6bebd7ff9de506ad5771e07` 进入 main。保留指示仍然有效。

## 提交与正向同步

| 项目 | 已核验 origin/main | 处理 |
| --- | --- | --- |
| AI Home | `d9f4df9564206eb0c6bebd7ff9de506ad5771e07`（本文提交前） | 包含 Lumen 修复及另一会话刚合入的 Node 版本调整；未回退历史 |
| cloudflared 插件 | `af47c0f41dea33f919c52ab0fea80cf40c4482f8` | 审查并推送原有连接证据修复；修正文档中“进程运行等于隧道可用”的旧说明 |
| WireGuard 插件 | `0c834a6c456bcf9270fbce15d1639f5f7f29d119` | 审查并推送两个已有修复：近期握手证据、平台依赖与 Darwin 接口解析 |
| Tailscale 插件 | `592e173577ec5736635af0e5adb1be2637c49daa` | 审查并推送原有对端路径证据修复；文档说明 legacy v1 单路径槽的限制 |

三套网络插件分别执行真实 JSON-RPC `describe`、只读 `status` 和 `shutdown`，退出码均为 0、响应 ID 一致。没有执行安装、登录、启动隧道或改路由。本轮新增代码仓库提交只有说明文档；源码修复为先前已有提交。三个插件的未跟踪 `SHA256SUMS` 属于现有发布产物，未误加入提交，文件保留。

独立的 DSH Gateway 和 CodeBuddyCN 签到插件保留，各自工作区及 main 状态正常；它们属于独立产品仓库。

## 工作区清理与保留

| 类别 | 数量 | 结果 |
| --- | --- | --- |
| `ai_home-requirements-batch-01..20` | 20 | 原状移动到统一归档 |
| `ai_home-business-requirements-01..20` | 20 | 原状移动到统一归档 |
| `ai_home-local-acceptance-01..20` | 20 | 原状移动到统一归档；包括 11 个空目录和一个没有 .git 的证据目录 |
| `ai_home-requirements-closure-demo` | 1 | 原状移动到统一归档 |
| WSL 恢复资料目录 | 1 | 确认恢复提交已在 main，101 个恢复源码文件匹配既有压缩包后归档 |
| `perf/memory-20261210` | 1 | 用户确认另一会话仍在修改，保留 worktree、分支和证据 |

统一归档：`/Users/model/projects/.archive/ai-home-20261211/`。

- `workspaces/`：61 个旧验收工作区，含 49 个独立小型 Git 仓库、1 个无 Git 的非空目录、11 个空目录；不是主产品 worktree。
- `manifest.json`：逐目录原始路径、归档路径、Git HEAD、未提交状态与文件清单摘要。
- `wsl-recovery/`：保留恢复 bundle、patch、压缩包、源文件及原始日志；恢复提交 `5a157bb8381f9351e9adc97fc3c45881591ce21f` 可从 main 到达。

检查了进程工作目录、进程参数、活动运行列表与数据库状态，归档对象没有运行中任务或进程占用。相关需求为 41 条 archived、20 条 done，163 个关联聊天均 idle，活动运行列表为空。归档后逐一确认所有旧路径、需求路径和聊天路径有效。没有重写历史聊天内容或修改数据库。

旧名称仍可能出现在 `ls ~/projects/` 中：它们现在是兼容符号链接，实际目录集中在归档位置。暂不删除这些链接，以保留历史聊天和需求的工作区入口。

清理前的安全检查曾发现 perf worktree 刚新增未提交改动，随即中止删除；此时尚未移动文件。随后用户明确要求保留。其源码、忽略文件和原验证证据均留在原位。

另外审查了 14 个不完全可从 main 到达的历史远端跟踪引用，包括旧 PR、AWS Linux/Windows UI 快照；它们没有对应的额外本地 worktree。部分已有 squash 合并记录，部分存在冲突或仍有差异。没有把历史快照强行并入当前主线，也没有删除这些引用。详情见证据目录中的 `remote-reference-review.json`、`remote-reference-scopes.json` 和 `remote-reference-merge-simulation.json`。本轮的分支清理结论不包含“所有历史远端引用均已合并”。

## 当前用户环境的网络验收

| 能力 | 现场证据 | 结论 |
| --- | --- | --- |
| SSH 兜底同步 | 双端开启同步；四条 lane；双端各六次对端 /readyz 均 HTTP 200 | 当前可用 |
| 重复传输停止 | 双端六次 `inFlight=null`、请求数 0 | 当前通过；未重新传输用户已删除的原 ZIP |
| QUIC P2P | 双端 unavailable；NAT 打洞未就绪或 NAT 阻隔 | 未闭环 |
| LAN 直连 | 双端跨网段不可达 | 当前无可用直连 |
| Tailscale | Windows 在线，Mac NeedsLogin / logged_out | 双端链路未建立 |
| WireGuard | Mac 有工具但无活跃隧道，Windows 未安装 | 双端链路未建立 |
| 多网络聚合 | 仅 SSH 承载；Server Relay 复用该隧道；Lumen 无独立 Fabric Relay | 未证明两条独立网络同时承载、增益或故障切换 |
| 低延迟 | Mac activeRttMs 57–334ms，Windows 12–297ms；对端 /readyz 18.7–705.6ms / 19–403ms | 拥塞缓解，但仍有数百毫秒抖动；不是串流端到端延迟 |
| 远程桌面 | 双端 disconnected、activeLanes=0、bridgeHealthy=false | 未有当前版本串流会话成功证据；断开本身不等于复现连接错误 |

Mac 的远程桌面配置有一个启用的 Aliyun 中继条目；当前没有连接，不构成该中继承载成功或多网络聚合的证据。不能把它与 Lumen 独立 Fabric Relay 混为一项。

后续闭环条件：可用的端到端直接路径或明确的中继路径；至少两条独立网络的数据面计数与断一路后的连续性；实际 Apollo/Moonlight 会话的帧率、丢包、RTT、输入到画面延迟和持续稳定性记录。当前只读复核没有更改网络配置或发起桌面串流。

## 审查与证据

本次采用 self_review：核对源提交、差异范围、路径与运行状态；用户已授权提交、正向合并及安全清理，并在发现并行修改后明确要求保留 active worktree。没有丢弃提交、强制推送、硬重置或删除活动分支。

详细证据：主仓库 `.test-artifacts/consolidation-20261211/`。包含完整归档前后清单、插件差异和真实协议检查、远端提交核验、历史引用审查、双端 API 采样。原始 Lumen 修复证据在 `.test-artifacts/lumen-repeat-transfer-20261211/`。
