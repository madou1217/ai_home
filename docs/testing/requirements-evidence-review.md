# 需求管理执行与 Review 证据核对

本手册提炼自 2026-12-11 退役工作区的需求规格、Review 门禁、事件顺序和 checkpoint 校验方法，供后续真实验收复用。历史样本中手写的状态、逻辑回放和预期结果只作为设计参考。下列“已有实现”表示能在主线找到对应行为，完整业务验收仍需现场证据。

## 执行、验收、发布分别取证

| 记录 | 能证明的范围 | 还需要的证据 |
| --- | --- | --- |
| 文件存在、JSON 可解析、UTF-8 回读一致 | 交付物可读、字节未变 | 调度、实际执行、Review、提交 |
| 会话结束或完成标记 | 一轮执行结束 | 每个步骤的实际产出与完成时间 |
| Review 固定快照与批准记录 | 某一修订的确定版本得到审核 | 提交回执；源码主分支与远端包含该成果 |
| checkpoint SHA、tree 与提交事件 | 审核快照已保存，能定位对应字节 | 主线合入、远端提交和部署证据 |
| 重复提交返回同一 SHA、时间且事件数未增加 | 对同一需求、修订的提交幂等性 | 需要两次真实响应及前后事件，单次导出不足 |

不得用自行生成的 event ID、UUID、时间戳或固定结果补齐服务证据。账号显示名与 accountRef 分开记录；Provider 不支持独立 effort/tier 时按真实能力记录，不能强行填入固定模型或账号。

## 已有实现与可复用门禁

| 核对内容 | 主线落点 | 现场核对方式 |
| --- | --- | --- |
| 执行会话、轮次和步骤产出 | application/requirements/progress.go：executionEvidence | sessionId、turnId 非空，每步 done、outputSummary 非空、completedAt 有值 |
| 前置依赖和容量 | application/requirements/dependencies.go | 上游已审核提交；统计跨工作区 queued/running/waiting；手动、自动与继续都受容量约束 |
| 暂停、继续和取消 | application/requirements/execution_controls.go | 暂停停止进展；继续核对会话和实际分配；取消保留审计，并回到 idea 等待确认 |
| 陈旧轮次与重复进度 | application/requirements/progress.go；internal/runtime/requirementruntime/scheduler.go | 旧 session/turn 不得覆盖当前轮次，迟到完成不得把终态改回 running |
| 固定快照与批准 | application/requirements/review_snapshot.go；review.go | 先准备快照，再携带相同 commitSha 和 executionRevision 审核；步骤或待送达纠偏不完整时阻塞 |
| 提交与幂等 | application/requirements/review.go：Submit | 提交引用已批准快照；done 重复提交复用原记录，不再创建 submitted 事件 |
| 工作区基线 | application/requirements/workspace_baseline.go | 下一项执行前核对最近已验收 tree，发现漂移时阻塞，保留差异 |
| 持久事件顺序 | internal/adapters/requirementstore/event_order.go；event_page.go | 以全局 sequence 排序，按需求筛选后序号允许有间隔；不能以事件时间或状态等级推断严格线性顺序 |
| 实时快照与断线恢复 | web/src/features/requirements/requirement-snapshot-stream.ts | 核对真实 SSE 快照与恢复后的状态；当前鉴权传输会将 SSE data 暴露为 message，因此 message 与 snapshot 两种入口都需保留 |
| 阶段工作流 | application/requirements/stage_*.go；internal/runtime/requirementruntime/stage_evidence.go | 导出完整阶段运行，核对各轮次、实际身份、权限和候选交接；审计记录不能替代独立审核 |
| 源码交付 | application/requirements/publication.go；internal/runtime/chatruntime/checkpoints_publication.go | 发布事件、源码分支与 Git 回执均须对应同一工作区、需求、修订及已批准提交 |

历史样本中“取消后自动回 ready”与当前取消语义不同，应以当前实现为准。跨工作区公平轮询、指定退避参数、意图去重、业务 SLA 评分和设备通知模型属于设计参考：必须核对实际调度与业务实现后才能宣称实现或验收完成。当前调度器按工作区路径排序扫描，旧样本的公平轮询回放不足以证明它具备抗饥饿保证。

## 多会话编辑与旧版客户端

在同一设备的 `GET /v0/webui/requirements` 或 `watch` 快照中核对 `supportsVersionedEdits: true`。固定打开卡片时的设备、`id` 和 `updatedAt`，不要在保存前用新快照的时间替换旧草稿的版本。未执行的卡片多次改动后 `executionRevision` 仍可能相同，不可代替编辑版本。

- `PATCH /v0/webui/requirements/{id}` 在 JSON 中携带数值 `expectedUpdatedAt`，包括仅更新 `workflow`、步骤、确认排期、归档或进入 Review。普通需求的 `POST /{id}/refine` 同样传入 `expectedUpdatedAt`，模型调用前与写回时都要核对。`DELETE` 在查询参数中携带同名版本。管理路径 `/v1/management/webui/requirements` 规则一致。无版本的旧客户端需刷新页面或升级，不能回退到无条件写入。
- `PATCH /scheduler` 是整份调度配置替换，须确认同一设备快照的 `supportsVersionedScheduler: true`，并携带打开配置时的 `settings.updatedAt`（字段名 `updatedAt`，首次为显式数字 `0`）。开关也用所见版本。请以读取的完整设置为基础修改，`serviceTier` 可选，其他字段缺失或传 `null` 返回 422；自动选号必须显式传空字符串。无版本、旧版本返回 `409 requirements_scheduler_conflict`，不能用最新版本重放旧草稿。保留原输入，重新打开核对执行端、账号、模型及启用状态。同一版本并发保存只能成功一次，旧客户端须先更新。该配置只影响后续调度，不会重绑已有阶段。
- 手动 `POST /{id}/dispatch` 仅在同设备快照 `supportsVersionedDispatch: true` 时可用。从卡片或详情启动时，确认框固定本次设备、工作区、执行端和账号/模型（阶段卡逐阶段展示）。确认期间实时刷新不替换请求快照；切换设备则关闭确认框。发送所见卡片的 `expectedUpdatedAt`，普通卡还需 `expectedSettingsUpdatedAt`（该快照的 `settings.updatedAt`，未配置时先保存设置）；阶段卡使用其版本内的阶段账号。无需重传工作区，不允许借派发变更路径、类型或标签。调度配置缺失、已变化或工作区不一致返回 `409 requirements_conflict`。自动扫描仍核对自己的快照，继续原会话走原控制接口，不替代手动派发。回执丢失时只刷新核对，不重新启动。
- 卡片缺少版本或版本已过期时返回 `409 requirements_edit_conflict`，不得新增更新事件或清空原记录；已经删除的卡片可能返回 `404`。保留并复制未提交改动，重新打开后对照合并。切换设备、超时或回执丢失时先回原设备核对，不能盲目重试。
- 并发验收应使用隔离看板、关闭调度并核实没有运行账号。对同一版本的多次有效提交核对：仅一次成功，卡片版本递增，时间线仅增加该次事件；其他卡、阶段账号与执行历史不受影响。这个检查不证明不同 MCP 对话的进程或输出隔离。

## 人工验收与源码分支回执

- 看板和实时快照的 `supportsAtomicReview: true` 表示服务支持以下核对。新版页面对普通卡的 `POST /{id}/review-snapshot` 和人工 `POST /{id}/submit` 都发送打开时的 `expectedUpdatedAt`（本窗口重新准备后使用刚返回的版本）及 `expectedRevision`。旧客户端可首次准备候选；替换普通候选必须提供版本，已有审核结论不能通过重新准备抹掉。阶段候选仍只来自固定 Do 出口。
- `submit` 同时核对 `expectedSnapshotSha`、快照说明 `message` 和 `reviewSummary`。通过既有证据门禁后，卡片完成与 `review.approved`、`submitted` 按序在同一事务写入。旧版中断在已批准状态的卡片只允许按原结论完成；已经完成时，原请求只读返回已有回执，说明或结论有冲突则返回 409，不按相同 SHA 直接报成功。
- `GET /{id}/publication` 只读核对 Git，`POST` 可带计划的 `expectedOperationId`，连同修订与完整 SHA 核对工作区和本次交付。Git 创建与数据库回执是两个步骤。断线或结果不明时只回原设备重新读取计划和看板，不自动重发。`existing: true` 且尚无数据库回执时，人工核对原操作后可同步，不创建另一分支。旧版提交和发布客户端仍须提供修订和完整 SHA，不能替代新版页面的设备和计划绑定。

## 真实验收需要保留的记录

1. 执行输入：业务目标、绑定工作区、修订、前置依赖和期望执行约束；缺字段保留未知状态，阻塞事项列明责任人及补齐条件。
2. 实际分配：Provider、accountRef、模型、能力支持的 effort/tier、sessionId、turnId，资源回退时分别保留默认配置、实际配置与原因。
3. 工作过程：服务返回的步骤事件、真实命令输出、退出码、输入/输出摘要及失败原因；暂停和重试必须保留前后身份。
4. Review 候选：commitSha、treeSha、基线和完整文件列表；差异范围只包含本需求及其必要依赖。截断清单要补全后审核。
5. 审核与提交：同一 executionRevision 的 review.snapshot → review.approved → submitted，批准和提交引用同一 SHA。
6. 幂等复核：仅对授权的验收需求重复同一提交，比较两次 commitSha、submittedAt 和 submitted 事件数量；不为复核历史记录重开已归档任务。
7. 正向交付：记录主线提交、远端 HEAD、变更来源与验证结果，确认没有剩余独有成果后清理临时 worktree。

## 核对阶段派发内容与账号

只读核对原生 `turn.submit` 与相同修订的 `stage-runs`。Do 的主需求正文和固定步骤区应各组装一次，步骤同时保留零基 `stepIndex`、稳定 ID、状态和已有产出；续跑还要核对本轮输入检查点、最新适用纠偏及同修订的已完成 Plan。历史说明、前置资料和方案可能合法引用相同文字，不要按全篇关键词次数判断是否重复派发。

原生执行账号由该阶段的配置指定，不能从描述中的账号编号推断，也不等于有权操作对应的业务账号。分别核对 `requested`、`resolved`、`observed` 和实际会话归属。只读重新渲染不改变已派发的指令或回执，也不能当成新运行的证据。

## 核对暂停原因与循环决策

阶段失败只展示与本次提交匹配的终态错误码所对应的固定提示，不展示原始错误对象。旧版 `map[...]` 失败摘要在看板、阶段详情和时间线（包括 `raw` 的消息文本）只做展示替换，不回写存储。`raw` 保留原事件及其顺序，不保证旧版诊断文本逐字返回。管理端超时、通知或工具事件队列已满，都不能证明进程停止或副作用已撤销；以原生回执和原有恢复门禁为准。

同一修订、同一会话的 Do 续跑也有不同的运行 ID。未完成步骤在新一轮首次明确报告前保留原状，派发时把已有产出标为历史进展。首次报告后，步骤的开始时间、阶段性产出和受阻原因只取本轮，不沿用其他轮次或没有归属的旧值。输入约束、未触及的步骤和已完成的贡献不重置。原始进展可在对应轮次的时间线核对。`reportStageRunId` 只区分未完成进展的归属，不是验收凭证。只有明确的 `AIH_STEP` 才能更新阶段步骤，计划项和工具活动不能解除阻塞，缺少 `outputSummary` 的完成报告不计为完成。同一页内重复出现的原话按各自的事件顺序处理，以持久游标而不是文字判重。旧版活跃轮次没有归属标识，升级前请先等它们静止。

`AIH_STEP` 受阻时逐步填写 `blockedReason`。看板和阶段详情区分步骤阻塞与调度器的暂停决定；摘要表示暂停时仍受阻的步骤（不一定在本次运行中首次报告），只取其中首条明确原因，没有原因时不从日志猜测。历史阶段只展示能由该次重新规划回执关联到的纠偏前步骤，原始回执、决定和步骤不回填。摘要不是验收证据，也不会授权续跑。新产生的 `loop.waiting` 事件同时保留决定和受阻摘要。

当已确认工具活动、没有结束或继续标记、且仍有 `blocked` 步骤时，按受阻暂停，不提示补发标记。无标记且没有阻塞记录，或标记重复、冲突时，仍需人工核对标记。无工具活动、重复回复、轮次上限等保护仍优先；以上情况均不自动派发。原会话继续后，用原运行 ID 和 Turn 查该轮 `loop.waiting` 事件，不用新一轮的步骤状态解释旧决定。旧版笼统的标记提示不会被改写。

自动续跑只从首个未完成步骤开始，该步必须为 `pending` 或 `running`。如果该步仍 `blocked`，即便收到唯一的继续标记也应看到 `loop.waiting`，不增加轮次、不跳到后续步骤、不创建新派发。已持久化但尚未执行的旧自动续跑决定也需重查，保留原决定和人工暂停入口。核对阻塞条件已解决后才由操作者继续原会话或重新规划。

在执行时间线选择「决策」和对应 Do，核对 `loop.waiting`、`loop.continue`、`loop.completed` 的运行 ID、修订与原始记录。续跑决定不证明已发起下一轮，完成决定也不是独立审核。旧版「决策」游标可能跳过这些事件，升级后须重新加载此筛选；全量原始审计游标不变。

## 阶段时间线写入超时

专属账号进程的原生阶段通知与普通共享连接分开处理。已接收的时间线事件按原顺序写入；等待会话和数据库锁共用 7 秒，事务另有 6 秒预算（包含 SQLite 的 5 秒忙等待）。写入前在事务内核对原账号、工作区、阶段、当前 Turn、Run、原生线程及原生轮次，不以最新一轮替代原始绑定。这里不改变原生请求、业务超时或工具调度，不自动重试写入或命令。

阶段从启动进入运行时，在同一事务内保留该轮已登记的原生标识、首字时间与用量，事件与会话使用同一份状态。中断仍必须提供原生标识和匹配的控制命令，不允许借用较新的标识。

遇到 `stage_projection_timeout`（写入超时）或 `stage_projection_busy`（数据库忙，不一定已超时），在原会话核对错误所标的阶段（`session` 会话锁、`database` 数据库锁、`begin` 开事务、`identity` 归属校验、`append` 追加、`commit` 提交）及总耗时。这些错误表示管理时间线写入未确认，**不是原生命令已停止或失败的证明**。保留工作区和未确认状态，核对原线程、在途操作及外部结果，不能直接重派。旧记录只显示 `context deadline exceeded` 时，不据此推定具体超时位置。

## 只读审计工具

历史 Do 已被新阶段接替、原状态为暂停或失败且有完整出口记录时，可按需请求 `GET /v0/webui/requirements/{id}/stage-runs/{runId}/tool-evidence`。工具统计只读查询数据库中指定提交到原生终态游标之间的事件，不遍历整张卡的时间线。它按原配置、续跑授权、原生绑定、提交、Turn 和 Run 核对归属；事件有缺口、窗口超过 32768 条或身份不符时不返回统计。当前阶段和有正式待核对或恢复记录的轮次不使用此入口。

`evidence` 包含需求、阶段运行、修订、Turn 和游标，以及未确认的结束回执数 `unknownCount`、首条原生序号 `firstUnknownSeq`（无则为 0）、是否有未结束工具 `pending`、原始终态本身是否未知 `terminalUnknown`。不返回命令、工具输出或账号。旧时间线的 `tool.completed` 不是成功凭证；数量为零也不代表所有调用成功、可重试或可验收。核对不改写历史，不推断后续会话策略，不授权继续或恢复。新版「决策」筛选包含 `tool.outcome_unknown` 和 `tool.cancelled`，不补造旧事件。

当历史 Do 为 `failed`、管理端记录 `turn.failed` 且 `terminalUnknown=true`、原模型观测存在时，可能附带 `shellComparison`，用于识别**整条未进入管理时间线**的命令。`nativeCompleted` 为该原生轮次的 `item_completed/CommandExecution` 条数（包括失败），`missing` 为其中在原提交到终态游标内连一条同 ID 的 shell 开始、更新或完成事件都没有的条数，`missingAfterTerminal` 为缺失项中原生记录时间严格晚于管理端终态的条数。时间只比较回执时间，不推断命令何时执行。仅有开始或结果未知的命令不重复计入缺失。`unknownCount=0` 仍可能存在整条缺失。

比较在数据库读取结束后进行，使用同一原始账号目录、工作区和线程，须有明确的 `task_started`、同轮上下文和 `task_complete`，且均在阶段创建至该次记录最后更新时间内。上下文压缩可重复声明模型，每次均须与派发及既有观测一致。仅核对有完整绑定的命令结束记录；同一提交有多次原生绑定、没有可核对的命令、原生记录不能覆盖时间线的全部 shell、超出下述读取限制或身份冲突时省略 `shellComparison`，不能按零缺失处理。不会输出原生命令标识、输入或输出，不涉及其他工具种类，不修改失败结论，也不补发任何请求。

仅在原阶段缺少 `observed.model` 时，`tool-evidence` 可附带 `modelCheck`。为排除同轮重复或冲突的记录，此项核对会顺序读取原线程的原生文件快照（文件最多 32 MiB，单行扫描缓冲上限 1 MiB，接口总预算 5 秒），并校验原派发账号的受管目录、线程及轮次、工作区、起止时间窗口和唯一 `turn_context`。`matched` 表示原记录中的模型及推理强度与派发一致；`mismatch` 表示找到对应轮次但模型或强度不符；`unavailable` 表示无法充分核对（包括文件不可读、发生变化或超出读取预算）。不返回账号、模型值、文件路径、原始内容；不以线程默认模型或后续对话替代。该诊断不会补录原始身份、消除工具结果未知、改变审计结果或重新授权操作。

当前 Do 或 Review 已完成时，在「阶段执行与模型证据」点击「核对执行证据」，只读请求 `GET /v0/webui/requirements/{id}/stage-runs/evidence`。核对对象是当前修订及其保留的步骤，不随下方历史轮次选择变化。成功仍返回 `stageIdentitiesVerified` 和当前修订，只说明记录一致，不是审核通过、会话隔离验收或发布许可。

`inspection` 将核对结果绑定到需求、更新时间、修订、当前运行、轮次及对应候选 SHA。阶段链通过但步骤来源核对失败时仍返回 409，保留首错，另在 `inspection.stepIssues` 按步骤列出每步首个问题（`stepIndex` 从 0 开始，超过 32 项标记 `truncated`）。能定位到原 Do 的身份字段时附 `stageRunId` 和字段名，不返回身份值；可点开原轮次，另行查阅工具回执。无可靠归属时不猜测。旧服务没有绑定信息、读失败或切换设备时不能当作核对通过。操作门禁仍在首错处停止。

409 时核对提示中的步骤和原轮次；仍可纠偏的卡片从首个证据不全的步骤或更早处重新规划，不能用后续轮次补写旧身份。已完成或归档的卡片不能直接重新规划。既有发布回执仍可原样查询；历史审计失败不自动重开、重签或撤回交付。

阶段结束、继续、循环结算、审核交接和首次发布都不能仅凭预期配置放行。当前修订核对 Plan、Do、Review 各自的原生身份、权限和独立的会话/轮次/线程；已保留的产出按原 Do 的派发校验，不能拿当前账号去证明历史轮次。纠偏仅检查需要保留的前缀，原来暂停的贡献和此后更新产出的 `step.progress` 都要核对。服务按持久顺序只读提取步骤及其执行窗口，不以最近一页时间线代替。检查不替代下面的全量离线审计。

`scripts/requirements-evidence-audit.js` 接收从现有服务导出的普通或阶段需求快照、原始事件页及阶段运行记录。工具不连接服务、不读取凭据、不修改卡片、不生成事件。只使用可信服务导出，原始文件含执行内容和账号标识，应限制文件权限，不得提交或公开。

快照是 `GET /v0/webui/requirements` 的原始 JSON 响应，也可直接提供其中的 `snapshot`。按以下顺序取得同一版本的证据：

1. 对每张卡读取 `GET /v0/webui/requirements/{id}/events?view=raw&scope=all&stage=all&limit=500`。在响应上增加 `requirementId`，每个 ID 在 `pages` 中只出现一次。
2. `page.hasMore` 为真时保持原筛选，增加 `&before=<上一页的 page.nextCursor>`；每次把该次请求的 `before` 和完整响应放入 `older`，按请求顺序追加，直到末页。不要改写游标、拼接 `events` 或手改 `hasMore`。
3. 阶段卡另取 `GET /v0/webui/requirements/{id}/stage-runs` 的 `runs`，按原序保留全部修订、暂停及重试。普通需求不需要 `runs`，单页不需要 `older`。
4. 回读需求，确认导出过程中修订、状态和候选未变；变化时重新采集。下面仅表示文件结构，尖括号占位符应换成真实值或完整对象：

~~~json
{
  "pages": [
    {
      "requirementId": "<真实需求 ID>",
      "events": ["<首页事件对象>"],
      "page": "<首页完整 page 对象>",
      "older": [
        {"before": "<前页 nextCursor>", "events": ["<续页事件对象>"], "page": "<续页完整 page 对象>"}
      ],
      "runs": ["<阶段运行对象>"]
    }
  ]
}
~~~

审计核对首页和各续页的筛选、游标锚点、事件归属、唯一性及跨页倒序。游标不是签名，不能证明导出未经篡改。只有首页而缺续页、阶段卡没有运行列表、步骤缺原始完成事件，都不能报通过。

所有导出与报告保存在 .test-artifacts/ 下。示例命令中的 ID、路径须替换为实际导出对象：

~~~sh
node scripts/requirements-evidence-audit.js \
  --snapshot .test-artifacts/<任务>/requirements-live.json \
  --events .test-artifacts/<任务>/events-live.json \
  --id <真实需求ID> \
  --verify-checkpoints --require-publication \
  --output .test-artifacts/<任务>/evidence-audit.json
~~~

`--id` 可重复；`--workspace-prefix` 按路径字符串前缀筛选历史批次。按验收目的选择以下开关：

- 默认核对执行身份、步骤完成与后续产出更新、保留步骤的纠偏链、Loop 完成凭证、固定候选、批准和提交事件。长产出只核事件保留的预览。阶段卡还核对 Plan → Do → Review 及其重试、交接边界与独立身份；沿用旧步骤时按当时 Do 的配置验证实际身份，不能拿当前账号补齐历史记录。
- `--require-publication` 要求提交后有源码交付记录。即使未启用此开关，已有发布回执也需与工作区、修订、候选、引用和真实发布事件一致。`publication: recorded` 只表示导出记录相符。
- `--verify-checkpoints` 另核对本机 Git 根目录、提交类型、tree、父版本和完整变更清单。已有发布记录时同时核对直接源码分支、回执引用、附注标签及正文，成功才报告 `publication: verified`。路径退役、对象缺失时报告缺口，不从远端恢复。省略时 `checkpointObject` 为 `not_checked`。

独立 Review 尚在排队或执行时，`stage_review_pending` 表示还没有结论；`stage_changes_requested` 表示已要求修改，须查看该轮反馈后纠偏。两种情况都不通过交付审计。即使未通过，仍核对当前候选、阶段归属和已有的执行记录。`stage_approval_missing` 表示无法确认独立通过且不能归入以上两种状态。独立通过与人工批准分开；缺少人工批准或提交仍报缺口，`review_timestamp_order_invalid` 仅表示已记录的正时间戳有逆序。

核对多账号并行任务时，同一批导出应包含所有相关卡片及其完整阶段历史。`--id` 和 `--workspace-prefix` 不缩小归属冲突比对范围。跨卡借用阶段会话、复用运行 ID 或轮次、不同会话共用原生线程时，冲突双方均标记 `stage_owner_conflict`，报告不披露对方的标识或内容。普通卡片仅用当前分配与阶段记录比对；未导出的记录不在核对范围内。

同一账号执行多个会话本身不是冲突。新阶段的 sessionId 必须来自该 run；只有同卡、同修订、同阶段、同配置的有效暂停续接或自动 Loop 续跑才可继承，续跑必须使用新轮次。暂停续接按记录的修订、指导和请求标识复算控制回执摘要；原始空白被裁剪或包含未留存的额外请求字段时，不能还原的摘要按证据缺口处理。核对历史账号时使用当次请求、解析、原生观测；启动前即受阻的记录不推定执行身份。

阶段卡每次跨修订都核对原运行末尾的 `stage.replan`、唯一控制回执与对应的 `interventions`，即使从首步重做也不跳过。按原请求的步骤、指导、请求标识和修订复算摘要；改配时按新三阶段配置复算，再与实际派发逐项核对。只有未改配（含已核实的失败交接）才向前沿用同阶段配置；遇到换号即切断继承。启动前失败的旧阶段仍须有完整的派发配置；没有实际轮次的 Do 只能交接原输入快照，不能提供自己的出口。较早配置因多次改配且未实际派发而无法还原、请求含未留存的字段或指导原始空白丢失时，报 `stage_replan_unverified`，不猜测当时账号。摘要核对不等于签名或用户授权证明。

每次只核对当时决定保留的步骤前缀。即使后续修订已重做这些步骤，仍须核对当时的完成事件、完成时间、输出预览和实际 Do 的身份与执行窗口。`stage_replan_prefix_mismatch` 或定位到 `interventions[i].previousSteps[j]` 的身份/来源缺口表示历史交接证据不完整；不把早期产出当成后来重做的成果，也不阻止从首步重新规划。没有跨修订保留的废弃产出不需要补证。

`stage_replan_pending` 表示尚无后续 Do 接收指导，不是回执损坏，也不放行。首次实际 Do 的 `turn.started` 才能证明投递，同一轮可接收多条尚未投递的指导；核对接收数量和各自的 `appliedAt`。已接收但缺少对应记录或数量、时间不符时，报 `stage_replan_delivery_invalid`。投递不代表已落实，须另核对步骤产出和独立审核。

`stage.outcome_unknown` 截止原轮次的执行记录，不等于成功、已停止或可重试。仍待核对的结果一律报 `stage_outcome_unconfirmed`。Do 的迟到失败回执经正式接口核对后，原轮次应保留 `unconfirmed`，状态为 `failed`，紧接 `stage.replan`，不另造 `stage.failed`。审计核对线程与未推进的游标、失败凭证、明确的实际档位、外部影响确认、从首步纠偏的请求摘要和下一修订 Plan 交接；相同原生终态事件、运行或失败轮次不能用于多次交接。恢复时对照相邻修订已派发的同阶段配置，不限制普通纠偏换号。全新领取从 `generation=1` 开始，只有续接、独立审核重试和自动续跑递增；同修订因新基线重新领取 Plan 时不能拿 `attempt` 当作 `generation`。

`--verify-checkpoints` 对已记录的失败交接单独输出 `recoveryObjects`，按 `runIndex` 核对原会话的直接 Git 引用、提交树和父提交。它不重查原生工具或外部影响，也不替代新修订的 `checkpointObject`、独立审核、验收或源码发布。即使交接快照核对成功，尚在实现中的需求仍会报告缺口。

当前阶段、父阶段、出口轮次、控制回执、子代理父线程及各页事件不得引用其他卡的阶段记录。运行、观测、工具和步骤事件必须关联对应轮次并位于该阶段的执行窗口内。这是离线记录核对，不是运行时权限控制或 MCP 对话隔离验收。

退出码 0 表示所选记录的一致性核对通过；1 表示存在证据缺口；2 表示输入或执行错误。空筛选、需求/事件页 ID 重复均为输入错误。报告保存输入文件 SHA-256，输出字段只列需求 ID、状态和缺口，不转存账号与交付物正文。

`stage_step_identity_unverified` 的 `field` 会定位保留产出的步骤和运行记录。例如 `steps[0] (runs[3].observed.model)` 表示第一步原始贡献者的模型观测缺失或不符，须按该运行的修订、阶段和尝试次数核对。只报告字段名，不展示身份值。单独找回的原生记录不改变已导出证据的结论。

报告版本为 `schemaVersion: 2`。`issues` 中的步骤、阶段下标均从 0 开始。Git 对象核对通过不消除执行证据缺口；本地源码发布不等于主线合入、推送、部署或客户端验收。单次读取不能证明幂等，`repeatedSubmission` 始终为 `not_observed`。

## 设计参考的保留与后续采用条件

| 历史成果 | 保留的有效方法 | 后续落地条件 |
| --- | --- | --- |
| business-01、03 | 缺少设备唯一标识、渠道、影响范围、截止时间时阻塞澄清；评分记录来源 | 明确产品业务范围，补齐输入，实测业务链路 |
| business-02、05 | 去重保留来源与责任人；依赖图保留上游阻塞原因 | 核对当前实体模型与依赖提交门禁 |
| business-04、18；local-09 | 工作区隔离、路径检查、固定 tree 与文件范围核对 | 使用真实绑定及 Git 对象；路径样例不能替代服务安全验收 |
| business-06、07、09、14、15 | 全局容量、健康工作区进展、有限重试、陈旧会话围栏和并发领取单赢家 | 在实际调度器上取得过程及失败恢复证据 |
| business-08、13；local-01、02 | 执行身份完整、暂停继续保留身份、回退可追溯 | 从真实运行上下文取值，移除旧脚本的私人账号硬编码 |
| business-11、12；local-03、04 | 事件持久排序、断线补快照、优先级顺序可解释 | 使用服务事件，允许暂停/重试回环及全局 sequence 间隔 |
| business-16、17、19、20；local-07、08 | 缺差异或验证时退回 Review；未完成 Todo 不放行；单独核对幂等 | 以上手册与只读审计已提炼；幂等行为仍需两次真实响应 |
| local-05、06；batch-01..20；closure-demo | 类型与 null 区分、UTF-8 回读、哈希和文件格式检查 | 应用到实际交付物，不将演示文件和自造事件并入运行时 |
| WSL 恢复源码 | 已合入提交 5a157bb8381f9351e9adc97fc3c45881591ce21f | 保留后续主线演进，无需再覆盖旧文件 |

来源与逐目录处理结论见 docs/reports/2026-12-11-archive-forward-integration.md。历史原始文件和独立 Git 数据保存在恢复包中供追溯。
