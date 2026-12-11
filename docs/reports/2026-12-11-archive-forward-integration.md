# 退役工作区成果提炼与正向合入

复核时间：2026-12-11 11:29（Asia/Shanghai）。操作对象：远端 `/Users/model/projects/feature/ai_home`。用户要求先审查、提炼有效成果并正向合入 main，再安全清理；此前指定保留的活动 perf worktree 继续保留。

## 主线成果

已将可复用方法写入主线提交 `b79d2d30fea522972360c67df64d0d15ec0d0a6a`：

- `scripts/requirements-evidence-audit.js`：读取真实服务导出的需求快照和事件，生成执行、Review、提交的证据缺口报告。
- `scripts/lib/requirements-evidence.js`：独立校验模块，核对实际执行身份、步骤产出、候选快照、文件范围、批准及提交 SHA、持久事件顺序。
- `docs/testing/requirements-evidence-review.md`：将旧样本的有效规则整理为现有源码对应关系、真实验收步骤和设计参考的后续采用条件。

本次为向前新增提交，没有恢复旧版本覆盖当前实现。独立演示仓库的整段历史不适合直接合并产品；有效方法已经提炼为主线代码和维护手册，原始文件及其 Git 历史另有完整恢复凭据。

## 来源和比较结果

- 61 个退役工作区：49 个独立 Git 仓库、1 个无 Git 的非空目录、11 个空目录。不是主产品的 61 个关联 worktree。
- 审查 280 个非 Git、非 Python 缓存文件，其中 19 个本地验证脚本；历史 refs 可达 233 个提交，补查 reflog 后共 235 个。额外 2 个 reflog-only 提交位于 local-05，仍是 JSON 契约与验收材料，原内容已在恢复包中。
- 历史 Git 中 47 个已记录提交 SHA 均能解析为 tree。local-07 和 local-09 有 Git 但没有提交回执；另外 12 个目录没有 Git。这些状态不会被默认补齐。
- WSL 101 个恢复文件全部匹配已进入 main 的 `5a157bb8381f9351e9adc97fc3c45881591ce21f`。其中当前主线 38 个文件仍相同、63 个文件已有后续更新；保留主线演进。
- 自造状态事件、硬编码账号、演示专用 JSON schema 和仅填写 sameSha 的通过声明不作为产品实现或实测结论。类型/null、严格回读和哈希方法整理入手册。
- 旧取消回 ready、只接受 SSE snapshot、固定状态单向递增等规则与当前行为冲突，按当前源码修正。当前取消回 idea；鉴权 SSE 同时支持 message 与 snapshot；暂停、重试可以回环；事件 sequence 为全局编号，按需求过滤后允许间隔。
- 公平轮询、具体重试策略、意图去重、业务 SLA/设备通知模型仅有设计或本地回放，未将它们写成已经实现。原始设计仍可从恢复包读取。

## 真实验证

从正在运行的服务只读导出 101 条需求快照，并获取涉及本轮记录的完整原始事件页：

| 检查 | 结果及可证明范围 |
| --- | --- |
| 4 条完整普通需求记录 | 审计退出 0，执行/快照/批准/提交记录及顺序一致；本地 Git 候选 tree 核对通过 |
| 61 条退役记录 | 审计退出 1，61 条均报告证据缺口；历史缺修订、固定候选、逐步产出等字段，不因 done/archived 默认通过 |
| 不存在的需求选择 | 退出 2；空选择不生成通过结论 |
| 脚本语法与 Git 差异 | Node --check、CLI help、git diff --check 均通过 |
| 原有服务状态 | readyz HTTP 200、ready=true；需求接口和 Chat 运行接口 HTTP 200；无活动 Chat run |
| Lumen | 同步开启、当前承载 SSH；没有活动传输。没有重启服务或重新传输用户文件 |

工具只核对记录一致性；没有重新执行业务任务或修改历史需求。单次只读导出不证明重复提交幂等，字段 repeatedSubmission 保留 not_observed。阶段工作流明确报告未覆盖；未启用本地对象核对时也不会声称对象已验证。没有新增测试用例。

## 每个工作区的去向

表中“手册”指 `docs/testing/requirements-evidence-review.md`；“工具”指上述两个 JS 文件。排除或仅供参考的原始内容全部保留在恢复包，不丢弃。

| 来源目录 | 文件数 | 有效内容与主线落点 | 边界 |
| --- | ---: | --- | --- |
| `ai_home-business-requirements-01` | 4 | 缺字段阻塞澄清与输入来源核对 → 手册 | 设备、通知、协议业务规则保留为设计参考 |
| `ai_home-business-requirements-02` | 4 | 原始来源、责任人与审计引用 → 手册 | 未接入产品的意图相似度与合并决策不作为运行逻辑 |
| `ai_home-business-requirements-03` | 4 | 评分来源和缺失字段的临时性标记 → 手册 | 样本分数、SLA 参数不硬编码到当前调度器 |
| `ai_home-business-requirements-04` | 4 | 绑定、路径边界和 Git 根核对 → 手册 | 本地门禁回放不代表服务安全验收 |
| `ai_home-business-requirements-05` | 4 | 已审核上游提交与下游阻塞规则 → 手册 | 样本家居依赖图保留为设计参考 |
| `ai_home-business-requirements-06` | 4 | 跨工作区容量检查与等待证据 → 手册 | 样本事件不代表真实调度器实测 |
| `ai_home-business-requirements-07` | 4 | 健康工作区持续进展的验收要求 → 手册 | 当前路径排序不具备样本宣称的公平轮询保证 |
| `ai_home-business-requirements-08` | 4 | 实际分配与期望约束分别记录 → 手册 | 不合入私人账号硬编码或样本违规事件 |
| `ai_home-business-requirements-09` | 4 | 有限重试、最后错误及释放容量要求 → 手册 | 样本重试间隔和虚拟时间不视为产品配置 |
| `ai_home-business-requirements-10` | 4 | 当前取消保留会话与产物的语义 → 手册 | 旧的取消自动回 ready 声明不采用，当前回 idea |
| `ai_home-business-requirements-11` | 4 | 实时记录和事件命名核对 → 手册 | 保留当前鉴权传输兼容 message 的行为 |
| `ai_home-business-requirements-12` | 4 | 补快照、恢复顺序和去重核对要求 → 手册 | 样本 revision 与恢复事件不视为现场记录 |
| `ai_home-business-requirements-13` | 4 | 原会话与实际执行身份核对要求 → 手册 | 结果型布尔声明缺过程证据，不判定已验收 |
| `ai_home-business-requirements-14` | 4 | session/turn 围栏与恢复审计 → 手册 | 样本 requeue 事件不替代真实 runtime 事件 |
| `ai_home-business-requirements-15` | 4 | 自动/手动同需求单赢家的验证要求 → 手册 | one winner 声明缺实际过程，不判定已验收 |
| `ai_home-business-requirements-16` | 4 | 缺差异/验证/事件就退回审核 → 手册与工具 | 保留未知 Todo 和失败证据，不能填默认通过 |
| `ai_home-business-requirements-17` | 4 | executionEvidence 与 requireReviewable 对应 → 手册与工具 | 409 结果声明不能替代真实请求响应 |
| `ai_home-business-requirements-18` | 4 | 固定 tree、文件列表及工作区 Git 根核对 → 手册与工具 | 历史样本 tree 与提交时间分开取证 |
| `ai_home-business-requirements-19` | 4 | 证据限制与真实重复提交验收方法 → 手册与工具 | 不从 sameSha 布尔字段推断实际重复提交成功 |
| `ai_home-business-requirements-20` | 4 | 分维度缺口报告与输入摘要 → 手册与工具 | 旧汇总快照与后续改写分别保留，不套用当前状态 |
| `ai_home-local-acceptance-01` | 8 | 执行身份与步骤产出核对 → 手册与工具 | 原始脚本和运行证据保留为历史资料 |
| `ai_home-local-acceptance-02` | 29 | 必填字段和路径/身份核对；移除私人账号约束 → 手册与工具 | 原始脚本和运行证据保留为历史资料 |
| `ai_home-local-acceptance-03` | 12 | 服务排序可解释性要求 → 手册 | 原始脚本和运行证据保留为历史资料 |
| `ai_home-local-acceptance-04` | 18 | 真实 sequence 校验；不采用自造事件或固定状态等级 → 手册与工具 | 原始脚本和运行证据保留为历史资料 |
| `ai_home-local-acceptance-05` | 24 | 类型/null/字段路径错误方法；不合入演示专用 schema → 手册 | 原始脚本和运行证据保留为历史资料 |
| `ai_home-local-acceptance-06` | 18 | 原始字节哈希与严格编码核对 → 手册 | 原始脚本和运行证据保留为历史资料 |
| `ai_home-local-acceptance-07` | 23 | 失败原因与前后上下文核对；样本未提交状态如实保留 → 手册 | 原始脚本和运行证据保留为历史资料 |
| `ai_home-local-acceptance-08` | 19 | 未完成项阻断方法；无 Git 数据，原文件仍在恢复包 → 手册与工具 | 原始脚本和运行证据保留为历史资料 |
| `ai_home-local-acceptance-09` | 11 | 文件范围与 checkpoint 核对；未提交文件仍在恢复包 → 手册与工具 | 原始脚本和运行证据保留为历史资料 |
| `ai_home-local-acceptance-10` | 0 | 无源码或交付物，保留清单记录 → 手册 | 无需主线改动 |
| `ai_home-local-acceptance-11` | 0 | 无源码或交付物，保留清单记录 → 手册 | 无需主线改动 |
| `ai_home-local-acceptance-12` | 0 | 无源码或交付物，保留清单记录 → 手册 | 无需主线改动 |
| `ai_home-local-acceptance-13` | 0 | 无源码或交付物，保留清单记录 → 手册 | 无需主线改动 |
| `ai_home-local-acceptance-14` | 0 | 无源码或交付物，保留清单记录 → 手册 | 无需主线改动 |
| `ai_home-local-acceptance-15` | 0 | 无源码或交付物，保留清单记录 → 手册 | 无需主线改动 |
| `ai_home-local-acceptance-16` | 0 | 无源码或交付物，保留清单记录 → 手册 | 无需主线改动 |
| `ai_home-local-acceptance-17` | 0 | 无源码或交付物，保留清单记录 → 手册 | 无需主线改动 |
| `ai_home-local-acceptance-18` | 0 | 无源码或交付物，保留清单记录 → 手册 | 无需主线改动 |
| `ai_home-local-acceptance-19` | 0 | 无源码或交付物，保留清单记录 → 手册 | 无需主线改动 |
| `ai_home-local-acceptance-20` | 0 | 无源码或交付物，保留清单记录 → 手册 | 无需主线改动 |
| `ai_home-requirements-batch-01` | 2 | 格式、文件回读和提交交接 → 手册 | 单次样本与历史记录保留在恢复包 |
| `ai_home-requirements-batch-02` | 2 | 格式、文件回读和提交交接 → 手册 | 单次样本与历史记录保留在恢复包 |
| `ai_home-requirements-batch-03` | 2 | 格式、文件回读和提交交接 → 手册 | 单次样本与历史记录保留在恢复包 |
| `ai_home-requirements-batch-04` | 2 | 格式、文件回读和提交交接 → 手册 | 单次样本与历史记录保留在恢复包 |
| `ai_home-requirements-batch-05` | 3 | 格式、文件回读和提交交接 → 手册 | 单次样本与历史记录保留在恢复包 |
| `ai_home-requirements-batch-06` | 2 | 格式、文件回读和提交交接 → 手册 | 单次样本与历史记录保留在恢复包 |
| `ai_home-requirements-batch-07` | 2 | 格式、文件回读和提交交接 → 手册 | 单次样本与历史记录保留在恢复包 |
| `ai_home-requirements-batch-08` | 2 | 格式、文件回读和提交交接 → 手册 | 单次样本与历史记录保留在恢复包 |
| `ai_home-requirements-batch-09` | 2 | 格式、文件回读和提交交接 → 手册 | 单次样本与历史记录保留在恢复包 |
| `ai_home-requirements-batch-10` | 2 | 格式、文件回读和提交交接 → 手册 | 单次样本与历史记录保留在恢复包 |
| `ai_home-requirements-batch-11` | 3 | 格式、文件回读和提交交接 → 手册 | 单次样本与历史记录保留在恢复包 |
| `ai_home-requirements-batch-12` | 2 | 格式、文件回读和提交交接 → 手册 | 单次样本与历史记录保留在恢复包 |
| `ai_home-requirements-batch-13` | 2 | 真实事件来源、重新排期与历史边界 → 手册 | 单次样本与历史记录保留在恢复包 |
| `ai_home-requirements-batch-14` | 2 | 真实事件来源、重新排期与历史边界 → 手册 | 单次样本与历史记录保留在恢复包 |
| `ai_home-requirements-batch-15` | 2 | Review 门禁与幂等交接 → 手册 | 单次样本与历史记录保留在恢复包 |
| `ai_home-requirements-batch-16` | 2 | Review 门禁与幂等交接 → 手册 | 单次样本与历史记录保留在恢复包 |
| `ai_home-requirements-batch-17` | 3 | 暂停与继续的进展和身份核对 → 手册 | 单次样本与历史记录保留在恢复包 |
| `ai_home-requirements-batch-18` | 3 | 暂停与继续的进展和身份核对 → 手册 | 单次样本与历史记录保留在恢复包 |
| `ai_home-requirements-batch-19` | 2 | 失败恢复的真实/模拟证据区分 → 手册 | 单次样本与历史记录保留在恢复包 |
| `ai_home-requirements-batch-20` | 2 | 默认/实际分配、回退和提交交接 → 手册 | 单次样本与历史记录保留在恢复包 |
| `ai_home-requirements-closure-demo` | 2 | 调度→执行→Review→提交的交接 → 手册 | 历史 ID/账号/路径不硬编码到主线 |

## 清理与保留

此前已退役的 `/Users/model/projects/.archive/ai-home-20261211` 和 61 个兼容入口继续保持移除；本轮从完整恢复包补做了正向整合。审查时只在临时目录展开 `.git` 对象用于只读核对，随步骤自动删除，没有重建持久源码副本或新增 worktree。

恢复包仍保留：

- Mac：`.test-artifacts/archive-retirement-20261211/ai-home-retired-workspaces-20261211.tar.xz`
- Windows：`C:/Users/madou/.codex/reports/archive-retirement-20261211/ai-home-retired-workspaces-20261211.tar.xz`
- 930600 字节，SHA-256：`0981b6f100c2cbc7613773b07c3cc58e2596b87623633c5e6f9c422c43c7c0e8`。

保留 `/private/var/folders/nj/0mx5gymd41x8f64xcfm635440000gn/T/aih-memory-opt-20261210-7u_uuybn` 及 `perf/memory-20261210`；未修改该 worktree。61 条历史需求与关联聊天不删除、不重写。三个独立网络插件和其它独立产品仓库沿用前轮审查结论，本轮没有改动。

14 个历史远端跟踪引用仍保留，含旧 PR 与 Linux/Windows UI 快照；这次恢复包提炼不包含它们的源码整合。不能将本次交付表述为“所有历史引用都已合并或清理”。

P2P、两条独立网络聚合和远程桌面低延迟仍需用户环境的真实链路与串流验收；本轮不因审计工具合入而变更该结论。

## 审查与交付证据

本轮执行 self_review。用户已明确授权提炼、提交、正向合并和安全清理；活动 perf worktree 的保留指示继续有效。提交只包含声明的路径，提交前核对暂存区、提交后核对 tree 与文件清单；没有硬重置、丢弃历史或强制推送。

详细证据位于 `.test-artifacts/forward-integration-20261211/`：

- source-disposition.json、source-file-review.json：61 目录及 280 文件的去向、哈希与性质。
- independent-history-review.json、history-ref-audit.json：独立 Git 与 reflog 审查。
- recovered-checkpoint-verification.json、wsl-integration-review.json：历史对象及 WSL 已合入证明。
- requirements-live.json、events-live.json、modern-records-audit.json、retired-records-audit.json：真实输入与审计结果。
- validation.json、self-review.json、implementation-delivery.json：实际命令、范围审查与提交凭据。

本报告的提交及远端包含关系在交付后另存 git-delivery.json；最终工作区、恢复包和运行状态另存 final-verification.json，不将生成的证据文件提交进源码。
