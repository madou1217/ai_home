# 2026-12-28 原生业务真实尝试与未完成项

## 整体结论

**交接没有全部完成。指定的 2026-12-06 原件只有 W1–W9：W2 有历史限定验收，其余 8 包尚未完整闭环。原件未定义 W10–W12，不能把它们虚构为已完成或未完成的三个包。**

原件：`/Users/model/Downloads/AIH-remote-network-handoff-2026-12-06.md`，SHA256 `ff2235642a2803a51cf8524bef94057b55912fda38ad2cba5f793fd5b4ac408b`。本页承接 `2026-12-27-handoff-completion-audit.md` 和 `2026-12-28-native-business-continuation.md`，不以构建、部署或局部准入取代业务验收。

| 包 | 当前判定 | 仍缺的原包退出条件或证据 |
|---|---|---|
| W1 | 部分完成 | Mac↔AWS 真 FUSE 在途写入丢响应后的不重复写实证；本轮 AWS 连接探测没有建立可用会话 |
| W2 | 历史限定通过 | 保留 2026-12-08 五环境 18/18 的历史范围，不冒称当前 release 全平台复验或生产放行 |
| W3 | 部分完成 | Claude/OpenCode 完整远程 marker→编辑→批准的 Mac 命令→回读→正常退休；新尝试已进入提示符但首轮请求失败，尚未证明模型/工具成功 |
| W4 | 部分完成 | 指定 Mac mini↔Book 真公网 direct、三节点/不同 NAT、fallback/resume 的完整证据 |
| W5 | 未完成 | LAN 真路径、撤销/断链无直出、凭据保护及回收的原定边界 |
| W6 | 未完整签收 | AWS 同版 32 代互补及整包签收；已结清的限定容量路由预算/耗时评估不重复记为欠账 |
| W7 | 未完成 | 突破旧累计上限、迁移/恢复、旧版拒绝及三节点产品/运维接入 |
| W8 | 未完成 | 同条件性能对照、完整指标、三节点真实 24h/48h 与故障矩阵 |
| W9 | 未完成 | 固定 release 安全审查、制品/签名/证书、部署/迁移回滚/开机恢复及最终清理 |

## 本次真实推进与失败边界

1. **隔离 native-enabled Hub 实际启动成功。**只新增独立根目录、33443/33444 和 task-only profiles；没有重启共享 9527、Book 32443，也没有修改 W6 原任务。
2. **新 enrollment 与 Mac Connector 实际成功。**enroll 原进程 5579 wait0；connector 5580 报告 `structured-approved`，workspace `wc-cf695215dda02d5497`。这是本次真实准入，不是模型业务通过；没有重放前次失败 enrollment。
3. **独立 Gateway/Tunnel 与 Book stage 通过其限定范围。**Gateway model-ready 是目录读取结果，不是推理；Tunnel 实际分配 loopback 45233。Stage 的原 parent/transport/SSH 均收齐 wait0、EOF/close，四次实际 listener 检查及二进制校验通过，准确结论为 `STAGED_NOT_EXECUTED`。
4. **真正 Book native 启动失败。**原 SSH 工具 session18839 实际 exit1，未出现 `opencode>`，未发送模型 prompt、未读/改 marker、未批准命令。46B 私有输出包含可与源码对应的固定错误 `OpenCode --version probe: exit status 1`；其余原文未公开，也不据长度猜测内容。
5. **版本探针根因已做真实对照。**同一已安装 OpenCode 二进制、相同 argv/cwd 和干净环境，只改变 HOME：`HOME=/` 的原进程1799615 exit1，出现 EACCES/mkdir/`/.local`；本任务新私有 HOME 的原进程1799866 exit0。两者原始双 EOF/close 均收齐，SSH session53264 exit0。成功调用的16B输出未通过本次严格版本文本投影，因此只报告 exit0，不从这份投影声称具体版本值。
6. **最小源码修复。**`openCodeVersion` 使用 `os.MkdirTemp` 创建临时私有 HOME，保留干净环境、根 cwd、五秒超时和原版本校验，并在调用返回后清理此新目录；不使用真实账号 HOME，不绕过授权。官方 Linux CLI 构建成功。**修复后的 native/模型业务没有重新验收，W3 仍开放。**

期间两个验收辅助缺陷也按原件保留并纠正：Gateway-v5 的启动 heredoc 占用了交互 stdin，导致其安全退役；新 v6 使用真实 TTY。Stage 的 Python executable 比较误把 macOS Framework launcher 当实际进程路径，修订后绑定确切 Framework executable 并实际通过 stage。没有改写旧失败回执或伪造时间。

## 本次临时进程已收尾，不等于删除数据

2026-12-28 18:28 前后，按原 owner 控制链完成本次临时资源退役。不是按 PID 猜测、批量 kill 或重启旧任务。

| 资源 | 原始收尾结果 |
|---|---|
| Mac Connector | 原 connector exit130，owner 工具 session19926 exit0；原件为 `TERMINAL_COLLECTED`，errors 空 |
| Tunnel-v6 | 原 SSH9755 与 observer9757 wait0/双EOF；退休观察为 `NO_LISTENER_OBSERVED`；外层 session90723 exit0 |
| Gateway-v6 | task-only key 的 disable 已确认，server wait0/EOF/close；外层 session88849 exit0 |
| 隔离 Hub | 原 server/SSH/owner 收集后为 `RETIRED`、errors 空；外层 session89311 exit0 |
| Book stage | session12054 exit0；限定部署成功，不是运行模型 |
| Book native | session18839 exit1；失败被保留，不标绿 |

这里只报告本次有原始句柄的资源。W6 原任务没有被停止或重放；其最后已验原件仍为23批、68534轮、479738条事件，并不据此推断当前活性、完整容量或 W6 已完成。

## 清理与后续条件

本轮 `.test-artifacts/` 证据/缓存删除 **0**。18:33 左右重新核对，整个目录的分配量约 **7.0G**。此前九处约971.57MiB的历史候选中，七处现在已不存在；其删除者和删除时间没有本次证据，不能记为本轮清理成果。仍存在的两处为 `network-review-1217/host/.npm/_cacache`（269.27MiB）和 `network-review-1217/__pycache__`（24KiB），合计约 **269.29MiB**。这仅是九个既有候选的复查，不是对整个目录剩余内容的可删除认证。两处仍需原 owner 释放、依赖检查、删除前身份/占用复核，以及用户要求的完整闭环条件。没有把“未看到进程占用”当作 owner 释放。

继续验收需要：修复后的真实 OpenCode/Claude 业务回路；当前有效的授权 AWS 连接；自然老化所涉三条测试消息的精确永久退役确认；真实24/48小时及其余各包退出证据。不能用旧票重放、模拟 APPROVE 或压缩时间替代。

## 证据位置与可验证范围

以下为本机 ignored 证据，不作为 Git 已包含原件的声称：

- `.test-artifacts/w3-native-business-continuation-20261228/private-native-hub-v2/`
- 同目录 `mac-native-connector-v4/`、`private-gateway-v6/`、`inference-tunnel-v6/`
- 同目录 `book-native-stage-v10/result-independent-review.json` 及原 parent/transport receipts
- 同目录 `book-native-business-af3b2963/main-result.json`
- 同目录 `opencode-version-home-probe/`
- `.test-artifacts/w6-book-capacity-safe-parent-20261227/accepted-original-batches-20261228-through23.json`

未新增测试用例；真实 CLI/二进制调用、源码审查、构建、推送和业务通过分别报告，互不替代。


## 19:30–20:04 增量：首轮失败、原进程退休与原 Book 任务进度

这是后续全新 attempt 的增量，不改写上文 18:28 那轮的旧失败或退休结果；**总交接仍是8包未完整闭环**。

### OpenCode 已越过版本探针，但业务没有通过

- 新 attempt `4f1b78e5-5e4d-49fa-9b9f-84f56e41cc63` 实际进入 `opencode>`；随后发送本次全新文件阶段 prompt，未把 Mac marker 内容放进提示词、未自动发送 `APPROVE`。原 SSH 工具 session97817 实际 exit1；低敏投影为 JSON-RPC `-32603`、`service=session`、`errorName=provider.invalid-request`、`status=400`。没有模型/工具成功证明。
- 私有 GW 的两条客户端请求结果为 `/v1/chat/completions`、HTTP400；主9527对应时间的结果为所选 provider `codebuddy`、`/v1/responses`、HTTP400。这只能把问题缩到**主网关 CodeBuddy 处理链**。主日志的 `source/signalId/httpStatus/errorType/errorCode` 没有足够 provenance，不能断言官方上游具体拒绝了哪个参数。`transport=sync`来自返回类型，也不能据此断言出站 `stream=false`。
- 私有账号的 `provider_id=codex` 只是这一层的适配器包装，不等于最终模型来自 Codex。当前源码能够解释 Chat→Canonical→Responses→家族 Chat 的路径，但双重转换本身不是已证根因。主进程当次本机版本可绑定到PID52143、启动17:26:42、相同txt/disk inode，build的revision为`4877e910bd9d66dadeeee04ef2e1166c8fa2fdbf`且`vcs.modified=true`；不冒称当前HEAD精确复现其构建树。
- 20:02，按最终源码独审和一个新purpose permit，只做了一次**无工具、全新prompt**的真实Chat诊断：同一`gpt-5.4`返回HTTP404、`model_not_found`。客户端按止损门槛停止，**没有发送第二个Responses诊断请求**，没有重放旧业务或换模型求绿。20:04的另一次已认证只读`GET /v1/models`仍为200并列出该模型；这是目录与实际入口的差异，不是模型成功，也不授权绕过404。

### 本轮临时资源正常退休，证据不删除

本轮消费者结束后，按原owner控制链退休；原工具session67469/33912/9346/77773均真实收齐exit0。不是按猜测PID批量kill，也没有重启共享9527或Book32443。

| 本轮资源 | 原始收尾证据 |
|---|---|
| Mac Connector v5 | 原connect exit130、双EOF，`TERMINAL_COLLECTED`、errors空、全部原句柄已收取 |
| Tunnel v7 | 原SSH54366与observer54389均wait0、双EOF/close；原退休快照端口38877为`NO_LISTENER_OBSERVED`；外层owner wait0 |
| Gateway v7 | task-only key `disable_confirmed=true`，server wait0、双EOF/close/thread-join；外层owner wait0 |
| Hub v3 | `RETIRED`、complete=true，本机/远端claim释放，原server/SSH/profile及parent收齐；errors空 |

Tunnel/Gateway及Hub的独立收尾审查分别为`PASS_RUNTIME_RETIREMENT_ONLY`、`PASS_NORMAL_RUNTIME_RETIREMENT_ONLY`。这关闭的是本轮运行资源，不关闭W3真业务、生产或清理门禁。

### W6：保留原任务，签收量与活态采样分开

- batch24/25的原件语义及收取传输均已有独审PASS，汇总为**25批、74,534轮、521,738条事件、74,534个跨批唯一ID**；新汇总索引`accepted-original-batches-20261228-through25.json`保留through23的前置哈希。不是数据库容量或原native完整wait通过。
- 19:50:29，使用相同已审只读observer、**新request/permit**实际采样：原boot、supervisor743374/controller743376/batch26的start身份均匹配，采样时live；handle自报pending completed2704（18:50为113），当时supervisor-final不存在。原SSH67645实际wait0、双EOF及close无错误；独审为`PASS_FIXED_READONLY_STATUS_AND_FINALIZATION_ONLY`。
- 不把索引整理时间当采样时间，不把handle自报行数或进度当完成回执；不读取active DB，不重启、重放、发信号或动原锁。W6整包仍开放。

本阶段没有新增测试用例、改写同伴代码、删除测试证据或移除worktree。忽略目录里的原件仍仅在本机，Git提交不会携带它们：

- `.test-artifacts/w3-native-business-continuation-20261228/book-native-business-4f1b78e5/`
- 同基目录`closure-1950/`、`private-native-hub-v3/runtime-retirement-review.laplace.json`
- `.test-artifacts/w3-upstream-protocol-diagnostic-20261228/`
- `.test-artifacts/w6-book-readonly-refresh-20261228-night/3373aa39-8a64-4d89-b161-f5293907e070/`
- `.test-artifacts/w6-book-capacity-safe-parent-20261227/accepted-original-batches-20261228-through25.json`


## 20:24–20:35 增量：退役模型止损、当前模型实证及 batch26 签收

用户已明确旧 `gpt-5.4` 下架。后续不再将它作为验收目标、不再发该模型请求，也不把历史 400/404 解释为本轮必须修好的产品缺陷。旧失败和已消费请求保持原样。**这次更换验收模型不等于修复旧模型，亦不改变原交接仍有8包未完整闭环的结论。**

### 当前授权模型：目录候选与实际推理分开核验

- 20:29:26，使用新的 request `117f4402-271e-42d0-ac39-274463c55327` 和单次 purpose permit，先读已认证实时目录，再仅发送一次全新 nonce 的 `/v1/responses` 请求；没有 tools、重试、旧 prompt 重放、provider override、配置变更或远程命令。
- 本次选择 `gpt-6.1-sol`；实测 HTTP200、6.745秒、typed `response.completed`、`status=completed`、回传 model 精确匹配、全新 nonce 原文精确匹配、响应 EOF。原工具 session32080 真实收齐 exit0。未把目录“列出模型”当可用证明，也不把 SSE `[DONE]` 缺失误当 typed completion 失败。
- 独立核验原私有响应、source/permit/dispatch及 main 收尾回执，结论为 `RESULT_CURRENT_MODEL_PREFLIGHT_ONLY / PASS`；这只是当前模型推理预检，不是 OpenCode、Claude 或完整 W3 的业务通过。
- 精确 trace `req-ef99b649bd796727` 的主网关既有账本另经只读核验，唯一对应 `provider=codex`、账号 `acct_4a833dc13a62526ef5ab`、同一模型和 Responses endpoint、HTTP200/stream、18个 output tokens。该账号是本次实际路由，不强制或保证后续仍选同一账号；私有 GW 的包装名称不能替代最终路由证据。
- 统一 fresh plan v4 及 current-model admission binding 已保存，后续 Gateway/Tunnel/Stage/Hub/Connector 使用全新 namespace、请求及审批。当前只进入源码派生/独立审查，不复活旧 runtime、票据或 READY/PID 状态；每次启动仍需新许可，真实命令 APPROVE 仍必须来自当次用户决定。

### W6：只读收取并签收 batch26 原件

- 新 request `47b5d2e4-7603-4310-8b5e-00f736b50d76` 在独立 SOURCE_ONLY 审查和主控新许可后，实际只读收取原 batch26 的五件原件。原工具 session39448 真实 exit0；原 SSH85786 wait0、双 EOF、same-FD seals、close_errors空及本次 local claim release 已由独立运输审查签收。
- 全量原件及 gzip CRC/ISIZE/每轮七事件状态机另经独立语义审查；本批 A/C generations9004..12003，3000轮、21000条事件，与前25批原日志重建的唯一 ID 集无交集。
- 汇总现为 **26批、77,534轮、542,738条事件、77,534个跨批唯一逻辑ID**。这不是 archive DB 容量、原 native 外部 wait、supervisor终态、生产或全 W6 通过。
- 最新已审活态采样仍是 **20:07:42**：当时原 supervisor/controller身份匹配且live，handle自报进入 batch27、completed299/3000；没有 supervisor-final。这是当时元数据，不是现在仍live的保证，也不能替代 batch26 的原件签收。

本阶段未新增测试用例、未改写同伴源码、未删除测试产物、未移除 worktree、未重启或重放原 W6；未把模型预检或日志批次局部 PASS 升格为完整交接完成。

证据（均为忽略目录中的本机原件，不随文档 Git 提交上传）：

- `.test-artifacts/w3-current-model-preflight-20261228/attempt-117f4402-271e-42d0-ac39-274463c55327/`
- 同基目录 `actual-preflight-trace-account-receipt.dirac.json`、`current-model-admission-binding.json`
- `.test-artifacts/w3-native-business-continuation-20261228/next-native-pipeline-plan-v4.json`
- `.test-artifacts/w6-book-capacity-safe-parent-20261227/batch26-collection/`
- 同基目录 `accepted-original-batches-20261228-through26.json`（SHA256 `cb23aa045930f83851c604f2cd11ec8260bb9620daae46b3687ae29676153490`）
- `.test-artifacts/w6-book-readonly-refresh-20261228-night/0de82af1-8f1f-44f4-bc4a-0971f17068ae/`
