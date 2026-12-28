# W7 Q5：跨库 root 提交与恢复契约候选（整合首次 IMPORT 联合修订）

- Owner：Arendt；实际 thread `01a2b222-3d46-7ab1-be02-899c081b6c5b`；冻结时间 `2026-12-27T16:48:48.604219+08:00`。
- **PROPOSED / SOURCE_ONLY / 经 Dirac 有限独审，可作候选存档；未实施、未执行、未验证平台耐久。** 本文不注册 v11，不提供可用执行 profile/迁移票，不关闭 Q4/Q6，不代表 W7 通过。
- 原始设计阶段仅新增候选；本次将有限独审通过的JP1–JP8落实到本文对应段落，仍仅存档设计。ADR、Q1/Q2 v2、Q3 v1、历史源码/原件不变；未执行产品、候选、测试、远端、SQL或迁移。
- 本稿规定可实现的逻辑记录、责任和操作顺序，不提供可直接执行的 DDL/脚本。新名字均是候选接口/字段，不声称当前数据库已经具有这些表或状态。

- 存档来源：`.test-artifacts/w7-archive-design-20261227/commit-recovery-q5-candidate-v1.md`，48,510 B，SHA256 `b6ae8c27aabd8612f87279662c8ce417b25292055c2ca5f3316512d1643db291`。实际独立reviewer为Dirac / `01a2b21a-9286-7862-a310-3bda28474d39`；审查SHA256 `9b158ad50ad7e343854ad552482f878b5b36770b6d7ed29f77391f2c6bf7f187`。仅PROPOSED/SOURCE_ONLY存档，不关闭Q5或其他实施门禁。

- 联合修订来源：Q6 v2 `.test-artifacts/w7-archive-design-20261227/version-admission-q6-candidate-v2.md`，58,786 B，SHA256 `9422dbc9614d455cb52ee20b7307d2b332254536224b39d2cf0bce0a7a902089`；Dirac有限联合复审SHA256 `e4c7260f22d9e0cc0967aa5d36cc1fbff8b038f1dc74a07fb25af27a6d645c82`，Q6-B1为CLOSED_IN_JOINT_SOURCE_DESIGN。本次明确修订的原发布基线为49,000 B、SHA256 `a079a49263199e5e91c1abc0a102a8d461f075e40c81b7a9e105243ea4ddb4dd`，不改写原Q5审查历史。
- 本次与 `2026-12-27-clipboard-version-admission-candidate.md` 同步记录联合设计；最终两份发布字节仍待有限publication复核。没有产品实现、平台运行证明、执行/迁移许可；Q4/Q6/Q7等未完成门禁仍保留。

## 1. 已读实际实现：可复用机制和不能照搬的部分

以下短文件名位于 `internal/adapters/networkidentity/`，全部引用字节见末表。复核聚焦列出的函数/范围，不把全文件摘要当全文件实现已验证。

| 实际源与行号 | 已有事实 | Q5 处理 |
|---|---|---|
| `backup_witness.go:164–249,363–427` | witness 是独立 SQLite；实际行有 binding/revision/state/digest；UPDATE 谓词包含全部旧值，要求 RowsAffected=1；nil Commit 后才更新内存 record | 复用精确 CAS/已知提交原则；不假设跨库原子提交 |
| `backup_witness.go:566–650` | 普通 guarded open 会先推进 running；abort 只有精确原像才可 clean | 新 pending 必须在普通 admission 前分派；不从通用 open 自动恢复 |
| `backup_witness_runtime.go:25–60,78–135,145–215` | runtime checkpoint 与 admitted_digest 分开；恢复拒绝其他 offline marker；当前恢复仅接受 sidecar-free 精确像 | 在线 Q5 必须有专用 owner 接口，不能混用原 runtime/offline marker 消费逻辑 |
| `identity_writer.go:30–124,205–229,284–386` | 唯一 writer gate；写前清 runtime checkpoint，写后发布；Commit/rollback 错会 poison；先关 SQL 后关 raw image FD | root-switch 是同一 owner 内的专用事务，不在普通 BeginTx 中嵌套抢 gate；未知状态继续阻断 |
| `identity_schema_fence_maintenance.go:23–64,66–125` | offline maintenance 独占 source+witness leases，要求 clean；openFenceImage 拒绝 sidecars；目录可写检查实际创建/删除小文件 | 首次停写迁移可复用责任模型；**不是**现有在线 COW API；可写检查不等于容量或掉电保证 |
| `clipboard_receipt_binding_preview.go:19–108` | 相同私有 source copy、相同 SQLite 操作预测；复制前后精确 checkpoint；preview 不保留为自动恢复授权 | 复用预测/真实同算法；不得把任意 SQLite backup 像假装字节等于 live source |
| `clipboard_segment_append_apply.go:17–169,337–505` | 固定 at 分类；生成完整 canonical delta；预测/实际比较 head、generation、完整 encoded bytes；source binding CAS；独立见证 begin→source→finish | 新协议继续全 tuple/原 bytes 对比，不改成 counts/digest 单项比较 |
| `clipboard_rollover_preview.go:189–270` | DELETE journal、EXTRA synchronous、secure_delete、temp_store 和 page cap；purge 还检查 RowsAffected | 这些设置是实际预测适配合同，不承诺任意 driver 都能重现同字节后像 |
| `clipboard_segment_authority.go:565–696` | 现有 begin 在 witness 存候选 head+前/后像，finish 按像保留或回退 head | 复用两像恢复原则，但新 `current` 在 pending 期间不提前改为候选 |
| `clipboard_segment_repack_witness.go:57–220` | 同一 witness tx 保存 prior、plan、marker；已知 Commit 与后续 Close 错分开 | 新 outcome 与 current/pending 必须在同一 witness tx 内变更 |
| `clipboard_receipt_binding_recovery.go:126–216`；`clipboard_segment_repack_apply.go:375–477` | 原恢复不重做业务，只验指定 revision、精确像、原/新头和真实副本 | 新恢复同样不调用 classifier/purge；热 journal 恢复是新增专用 pager 接口，非现有能力 |
| `backup_checkpoint.go:24–153,196–268`；wire `backup_checkpoint.go:15–24` | exact fingerprint 是离线/静止像，包含两库长度/存在性；live 必须用原 owner image FD，不能随便开关同 inode 的 FD | 精确 B/A 和在线 snapshot 都从实际 owner 取；原 fingerprint 不是跨重启防回滚签名 |
| `identity_schema_fence.go:29–69`；`identity_schema_fence_witness_open.go:165–238` | witness 限额 1MiB；page budget 和 reserve 控制逻辑页上限；promote 设置 pager cap | **不是**已实际保留磁盘块，也不是 SQLite FULL 时必能写 marker 的证明 |
| `clipboard_external_archive.go:443–491`；`backup_witness_unix.go:12–19` | file Sync、Close、身份复核、目录 Sync；Unix 目录 Sync 重新按 path 打开 | 新耐久路径要求 Q3 绑定的真实 dir handle，不声称现有 path-based helper 已防全链替换 |
| `backup_witness_windows.go:9–11`；`clipboard_external_archive_file_windows.go:13–80` | Windows 明示不声称目录掉电耐久，目录 sync 返回 nil；CreateFile 最终 reparse/ACL 检查，不是全父链相对打开 | Windows 新强耐久 profile 当前不可启用；不得把 nil 当保证 |

## 2. 已确定的核心选择

1. **不做两库原子性假设。** source 和独立 witness 分别提交；先耐久记录足以决定恢复的两像 intent，source 再提交，witness 最后决议。待决窗口必须被读/写 admission 隔离。
2. **唯一 authority publication 在 witness 最终决议。** pending 期间 witness.current 保留 C0，source 可能 B 或 A，均不准新业务把两者混用。磁盘 `current` 文件、mtime、候选目录都不是 authority。
3. **一旦 source=A，只能前向完成 C1 或停在 BLOCKED，不能取消为 C0。** source=B 时才可作 ABORTED_BEFORE_SOURCE；恢复永不再次执行实际分类/purge，也不从保存的 B 覆盖实际 source。
4. **在线使用有限发布窗口，不停写整个构建阶段。** 捕获 B 和最终提交需 writer gate；COW 写对象及全 F0–F5 验证在 gate 外。并发业务使计划过时则 PREPARE_STALE，无循环自动重试、不停业务等它成功。
5. **精确两像是 pending 的封闭恢复集合，不是永久 source 哈希。** 最终决议后正常业务可以继续改变 source；此后启动跟随最新 runtime checkpoint+current binding，不能要求永远仍等于该操作的 A。
6. **判定与收尾分轴。** source commit、witness decision、平台 durability、关闭/等待、内存发布分别记录。一个后续 Close 错不会把已提交事实改成未提交，更不能返回可安全重试。

## 3. 身份、记录和无循环绑定

沿用 Q1 的 D/H/R 类型和既有摘要域，不分析/修改密码原语。所有字段必须精确 typed/canonical 校验；下文 null 只在明确位置允许。这里的“精确”包括完整复合字段，不只是某个计数。

### 3.1 三种互不替代的序号

- `historyEpoch`：Q1 root 的持久切换序号，初始1，后续严格+1。
- `opSeq`：拟新增、由独立 witness 分配的持久 Q5 操作序号，严格+1且溢出前拒绝；包括终止的尝试，不能替代 historyEpoch，也不能在目录文件里自报授权。
- `ownerIncarnation / publicationSeq`：Q3 当前进程 token。捕获、最终 gate 检查和结果带齐；重启创建新 incarnation/本进程序号，历史 intent 中的旧 token 只作来源关联，不接受为新进程授权。
- witness `revision` 仍是原动态协议序号；以下 begin/final 各消耗一次，保留后续正常关闭所需余量。不得把四种序号互填。

### 3.2 复合值

`C0/C1 = WitnessArchiveBinding(format,binding,historyEpoch,root,copies,policy)`，字段完全沿 Q1。首次旧 v10 的 C0 为 **显式 LEGACY_V10 分支**：原 source receipt binding、完整原 head bytes/ref及旧选中关系，不用“空 root”掩盖缺失。C1 为 Q1 初始 root；后续 C1.previous=C0.root，epoch=C0.epoch+1，origin 不变。

`Image = (BackupCheckpoint.Version,Digest,IdentityBytes,MailboxPresent,MailboxBytes)` 使用原类型；另外保留 sourceRoot identity、identity/mailbox 实际 handle identity、schema-layout fingerprint 和 source-binding 完整 typed 值。身份来自实际 owner，副本路径来自独立批准配置，不能由 plan 自选。

- `B`：捕获时精确 source 复合像；`A`：同一私有 B 上运行本操作后得到的精确预测复合像。要求 B!=A；v1 的真实 SQL mutation 仅改 identity.db，mailbox 的存在性和全字节必须不变。B/A的内容比较不要求私有预测文件与线上文件具有相同inode/FileID；线上路径/句柄身份另记为安装绑定E，实际提交前后必须仍匹配E，不能拿私有copy的身份替换它。
- `SB0/SB1`：source 内 root-binding 行候选；完整含 Q1 binding、`lastRootOpID`、`opSeq`。SB0 首次用原 legacy binding 代替；SB1 指向 C1。
- `SB1` **不含自身 A.digest、整个 Plan.digest 或自身数据库摘要**；先固定 opID/opSeq/C1/SB1，再预测 A，最后生成 Plan，避免自引用。Q1 root 不增加 A.digest；原 origin 也不被动态后像覆盖。
- `W0=(binding,revision,state,digest)`；在线还必须有实际 `V0=(revision,admitted_digest,checkpoint_digest=B.digest)`。维护模式 W0.state=clean 且 W0.digest=B.digest；在线 W0.state=running，W0.digest 是旧 admitted digest，不要求等于 B.digest。

### 3.3 持久对象与来源表

| 对象 | 唯一来源/所有者 | 写入/寿命 |
|---|---|---|
| 旧 root、units、raw archives、provenance | 现有真实 owner/原 Q1 引用 | 完整保留；无 Q7 许可不 GC，不因本操作失败回删旧史 |
| C1 对象集合，两副本 | 本 op 的 COW builder；refs 来自验证后的父链 | 只 O_EXCL/不覆盖发布；源未切换前全部完成耐久及 F0–F5；失败残留仍非 authority |
| B 私有快照、A 私有预测像 | 原 owner 下的固定 snapshot handle；有界私有 control 目录 | 仅本操作预测/证据，权限同 source；不导出身份内容到报告；不是自动 restore 输入；计入 Q4/Q7 保留 |
| `Plan` 控制记录，两份独立副本 | 同一个 op；下表完整 canonical 数据 | 先于 witness intent 固定；大小先验限额；不是新的业务 root/page kind |
| source `ArchiveRootBinding` | 唯一 source SQL writer | 和分类/purge同一 source tx，SB0→SB1；正常业务不得改 lastRootOpID/root |
| witness `ArchiveCurrent` | 独立 witness SQL writer | 首次在I_PREP与W1 schema原子建立并填C0；已有W1模式用既有单例。仅最终决议可改C1，含activeOpID/opSeq |
| witness `ArchivePending` 单个控制slot | witness prepare tx | 已有W1用既有slot；首次I_PREP在同一事务建schema并写本op PENDING/B/A/C0/C1/P_ref，提交前不存在独立schema准备态。决议同事务清active字段 |
| witness `ArchiveOutcome` 保留记录 | prepare预留、final/abort决议 | 首次I_PREP创建本op RESERVED槽；已有W1在无DDL准备事务中使用已准入容量。最终同事务改COMMITTED/ABORTED，RESERVED不是成功；不覆盖旧终态 |
| 原 witness 主行、runtime checkpoint | 唯一 runtime/maintenance owner | 与 Q5 pending/current 的变化同事务协调；绝不由另一 generic recovery 独立消费 |
| witness `ArchiveCounter` 与reserve | 独立witness/受控allocator | 首次I_PREP要求Q5控制表全无，原子建立counter=1；以后q→q+1。真实物理reserve先批准，不把真实库提前DDL或page cap当作预留 |

`Archive*` 是逻辑记录名，**不是本文执行或注册的表**。Plan 控制文件不加入 Q1 对象枚举；它有独立待审编码/长度合同、明确路径和双副本 ref，不准被业务查询读作 provenance/authority。一个根切换只能有一个 active pending；普通业务不分配 pending slot。 首次I_PREP的W1主表、Layout、Current、Pending、Counter和本op Outcome槽必须一起提交；已有W1的ONLINE/bridge模式使用完整既有schema，不能临时补表。

### 3.4 Plan 字段候选（顺序即待审 canonical 顺序）

| 字段 | 类型/来源与校验 |
|---|---|
| format, binding | 普通ONLINE为`w7-q5-plan/1`；IMPORT及bridge为`w7-q5-import-plan/1`，按下方显式变体解析；H等于真实witness binding；均不是产品格式版本 |
| opID, opSeq, kind, mode | 唯一非零 UUID、D+；kind=IMPORT_V10/APPEND_COW/REPACK_EQUIVALENT；mode=MAINTENANCE/ONLINE；v1不含COPYSET_CHANGE/GC/RETIRE |
| captureOwner | incarnation/publicationSeq/sourceMutationSeq；真实进程 token，只用于同进程 final gate |
| beforeWitness, beforeRuntime | W0；V0或维护显式 null，不能伪造 online clean |
| beforeSource, afterSource | B/A 完整 Image+schema/SB0/SB1；路径身份在独立本地配置/owner记录中精确绑定 |
| beforeAuthority, candidateAuthority | C0 legacy/Q1判别联合类型；C1 的 Q1 binding；不把null用作未解析旧源 |
| sourceOperation | 固定classifier/version、selectionAt、SQL/settings fingerprint、固定源构建哈希；不是自由SQL或程序路径 |
| deltaProof | 完整canonical流引用、每条原tuple及RowRef的来源、单位序号范围、比较算法版本；counts仅冗余校验；repack是双向全字段/原bytes双射 |
| objectInventory | 按 kind/ref 排序的确切新增/复用对象清单及两副本身份；有界外部清单引用可避免无界Plan；清单不是完整性证明的替代 |
| durabilityEvidence | 真实完成的文件/目录/数据库barrier profile、关联对象；静态profile名字本身不表示完成 |
| budgetReservation | source/witness卷身份、分别计量的reserve/临时空间/FD/时间额度；Q4尚未填值，无默认许可 |

Plan 的两个实际文件均完整核 bytes/EOF/摘要，且彼此一致。`ArchivePending` 保存 Plan ref 加恢复必须的有限标量 B/A/C0/C1，不能只存文件路径；外部Plan不可读时不得猜测推进。witness 对 opID/opSeq 和全部旧条件做 exact CAS；摘要作绑定，不免除 typed 字段和真实源检查。

**联合IMPORT扩展。** 上述通用字段由普通ONLINE `w7-q5-plan/1` 使用；首次与bridge重提改用 `w7-q5-import-plan/1`。旧format不默许DDL或额外字段，新format未知即拒绝。首次另需`import.prepare.atomic-codec.1`，专用恢复另需`recover.import.dual-schema.1`能力。

| 新字段 | 联合合同 |
|---|---|
| prepareVariant | FIRST_IMPORT_ATOMIC_CODEC / BRIDGE_REIMPORT_DML_ONLY；后者禁止DDL |
| witnessBefore | D0/schema摘要、WB保留像、R0完整值、L0及位置/句柄身份；bridge为既有W1终态及原Outcome引用 |
| witnessSchemaTarget | 完整D1定义/schema-only摘要、固定W1 state codec及控制表定义，不接受自由SQL |
| codecTransformID | 首次legacy-witness-to-w1-atomic/1；bridge为none |
| controlAllocation | Current/Pending/Counter单例、本op Outcome RESERVED槽及字段/容量约束，由Plan+P_ref精确派生 |
| counterBootstrap | 首次明确ABSENT→1，要求全部Q5控制表原本不存在；bridge按实际q→q+1 |
| legacyPreservation | 除main row声明转换外，D0既有schema/全部行和外部旧对象的保留清单 |
| witnessPeakBudget | DDL/shadow/同时新旧表、rollback journal、决议/恢复和失败证据实际空间 |
| terminalPolicy | KEEP_W1；IMPORT的B分支为BRIDGE_RECOVERY_ONLY |
| recoveryDecoderSet | 固定D0/D1 decoder和driver/VFS/bundle；不得用普通open代替 |

先固定WB、schema-only D1摘要和typed目标模板/B/A/C0/C1/opID，再封口Plan得P_ref；Pending由模板加P_ref派生。不得把包含自身P_ref的完整WP hash再放回Plan。实际WP/WF整库hash是结果证据，不替代logical CAS，也不修改原批准Plan。


## 4. 状态图、锁和 Q3 接口

```text
Process coordinator:
 READY --capture B--> BUILDING (ordinary writes allowed)
 BUILDING --stale/error--> NOT_PUBLISHED (C0 remains current)
 BUILDING --final gate valid--> PUBLISHING
 PUBLISHING --W_PREP durable--> PENDING_SOURCE
 PENDING_SOURCE --source known A--> PENDING_DECISION
 PENDING_DECISION --W_FINAL durable + IO joined--> INSTALL_C1 --> READY
 PUBLISHING/PENDING_* --unknown/close fault--> RECOVERY_REQUIRED
 PENDING_* --B + IMPORT abort--> BRIDGE_RECOVERY_ONLY
 PENDING_* --B + ONLINE abort + known close--> READY(C0)

Witness authority:
 CURRENT(C0), no pending
   -> CURRENT(C0), PENDING(M: B,A,C0,C1)
   -> CURRENT(C1), OUTCOME(COMMITTED), no pending
   or (only source=B) CURRENT(C0), OUTCOME(ABORTED_BEFORE_SOURCE), no pending

Source:
 B/SB0 --one exact SQL transaction--> A/SB1
 no automatic A->B transition; no recovery reexecution of this arrow
```

Lock order：`runtime close/read-activity guard -> WriterGate -> short ViewMu`；StorageContext建立/目录I/O不在ViewMu内；预留/全构建不持WriterGate。关闭先禁止新任务，再join活动操作，最后关SQL/原image/context/lease。已有读取者的Q3 RootReadLease不能被强制剥夺。

- `CaptureQuiescentSource()`：唯一owner下持 WriterGate，确认 no pending/poison/closing，取得B、W0/V0/SB0及Q3 token。source与mailbox都用原有image FD，不另开关同inode描述符。
- `EnterPublishing(expectToken, expectB)`：最终 WriterGate内重新核全部值及 sourceMutationSeq。短持ViewMu置PUBLISHING，不安装C1。source/history组合读、fresh root lease、所有业务writer从这时起排队或明确BUSY；已持旧lease的**纯历史快照查询**可继续。
- 已有W1使用`PrepareArchiveIntent(M)`；首次使用`PrepareFirstImportAtomicCodec(M)`，不能落到无DDL的普通T_PREP。其后`ApplyArchiveSourceOnce(M)`与`DecideArchive(M,branch)`仍是两个独立持久边界；同一WriterGate owner承担责任，不嵌套普通BeginTx重抢gate。
- `InstallCertifiedRoot(M,C1)`：W_FINAL 完整耐久、真实source=A、同操作全验证证据/关闭状态均通过后，短持ViewMu安装C1并 publicationSeq+1。这时才有Q3 CertifiedRootView；不从Plan的validated flag加载证书。
- `MarkRecoveryRequired`：未知状态阻断新业务，不自动 `defer READY`。长I/O可能超deadline时留真实责任，不能因取消释放正在使用的lease。

所有 source SQL mutator（包括mailbox、schema改动、可能改物理像的尝试）参与同一gate和单调 sourceMutationSeq。旧运行时目前没有完整这个接口，必须新增并审查所有入口；**漏一个绕gate的writer就不允许在线模式**。普通Q3快照lease不等于source读写锁。

## 5. 首次 IMPORT_V10：专用原子I_PREP与停写维护

首次IMPORT是明确的联合协议变体，**不是§6 ONLINE无DDL T_PREP的隐含例外**。其顺序为私有准备→I_PREP→一次T_SOURCE→DML-only T_DECIDE。真实witness上不存在提前DDL、但还没有pending的准备态。

1. 独立批准维护窗口；原Store/业务owner真实关闭、等待结束。维护owner持原source+witness两OS leases，保留guard，不杀进程或按时间抢锁。
2. source为精确B，旧receipt binding/head/SelectedOld完整验证；WB必须是批准的完整legacy schema D0、原行清单L0和唯一主行R0=(1,b,r,clean,D_B)，Q5控制schema全不存在；旧pending/runtime/admission残留均阻断。
3. 旧v10 source、两副本、原pins及旧行完整保留。私有B预测A、构建并验证C1/Plan/双副本、准备物理reserve；不在真实witness预建表。A预测已包含S1 critical index、source envelope、SB1和真实迁移内容，不留待source提交后补fence。S1/W1仍是候选codec，不注册v11。
4. `PrepareFirstImportAtomicCodec`在一个BEGIN IMMEDIATE中重核D0/R0/L0/控制名称不存在/source=B；建立固定shadow主表，写派生RP；在同一事务换成W1主表并建Layout/Current/Pending/Counter及本op Outcome RESERVED。验证完整D1、无shadow、所有旧行/DDL除声明转换外不变，取消检查后Commit至多一次。nil Commit加平台DB/journal/目录barrier全部已知后才允许T_SOURCE。
5. T_SOURCE仍只执行一次，原行/typed tuple及最终A精确一致；提交后T_DECIDE只做D1内DML。A分支换C1；B分支保留C0但成为桥态，不等于普通READY。未知Commit/close/journal均走§11，不重跑I_PREP或source。

### 5.1 WB/WP/WF：schema、行与槽的原子关系

B/A是source像，D_B/D_A是source checkpoint摘要；不要混同witness整库hash。WB保留像和schema/行清单是独立来源；RP仅将原主行r→r+1、clean→w7q6-pending，id/binding与digest=D_B不变，其他legacy行/DDL完整保留。原R0保存在WB/Plan来源，不能另造第二行id=1。

| 状态 | Schema/主行 | Current / Pending / Outcome / Counter | 准入 |
|---|---|---|---|
| WB | D0；(1,b,r,clean,D_B) | Q5控制schema全无，原L0完整 | 原legacy合同；未决/未知时不擅自启动 |
| WP | D1；(1,b,r+1,w7q6-pending,D_B) | legacy C0 / 本op PENDING M / 本op RESERVED / 1 | 仅专用IMPORT恢复 |
| WF_COMMITTED | D1；(1,b,r+2,w7q6-clean,D_A) | C1 / EMPTY / COMMITTED / 1 | 完整新准入后才业务 |
| WF_ABORTED_BRIDGE | D1；(1,b,r+2,w7q6-clean,D_B) | legacy C0 / EMPTY / ABORTED_BEFORE_SOURCE+BRIDGE_RECOVERY_ONLY / 1 | 仅桥态入口，不READY |

D1=不变的D0对象+W1主表定义+固定控制定义；不覆盖旧catalog/head来冒充其原先就指向C1。依赖重命名若产生未声明变化，事务内验证失败就不提交；未支持D0/profile不能把DDL挪出事务。r留够本次及规定后续转移空间，溢出前拒绝。首次opSeq由明确ABSENT→1，同步提交；后续不重置。

### 5.2 决议与桥态

T_DECIDE在同一事务CAS完整D1/RP/Pending M/Current C0/Outcome RESERVED/counter及实际source分支，更新主行、Current、Outcome并清Pending，禁止DDL。IMPORT_ABORTED是`ABORTED_BEFORE_SOURCE + kind=IMPORT_V10 + admissionDisposition=BRIDGE_RECOVERY_ONLY`的组合展示名，不新增冲突的主decision枚举。

- A/C1完整：WF_COMMITTED；未知收尾不抹掉提交事实。
- B/C0完整：WF_ABORTED_BRIDGE；保留D1/W1、旧Outcome和所有原件。保留C0仅是authority未推进，不能据此启动普通legacy或W7业务。
- I_PREP根本未提交且确认完整WB+source B：PREPARE_NOT_COMMITTED，不伪造持久opSeq/ABORTED槽；实际关闭后才交回原legacy管理责任。

`InspectImportBridge`只读；`BeginNewImportFromBridge`必须新opID/独立批准、新Plan及重新验证B/A/双副本，variant=BRIDGE_REIMPORT_DML_ONLY，既有D1内q→q+1、预留新Outcome并建立新Pending，不做DDL、不覆盖旧Outcome、不自动重试。`RestoreLegacyAdmissionFromBridge`本联合版本明确拒绝REVERSE_CODEC_PLAN_REQUIRED；回旧业务需另审完整逆codec/两像/保留计划，不借本票执行。

一次维护停写不推广为正常COW前提。B备份不授权启动旧binary；A已提交只能前向或阻断，不可丢弃新增历史回旧版。

## 6. 后续 ONLINE COW：从捕获到发布的精确流程

### O0 捕获、释放业务gate

先预留Q4快照/验证预算。持WriterGate确认原runtime checkpoint已知、无未完成SQL，取得B/W0/V0/SB0/C0/token。通过**原owner raw image FD**复制静止完整B到固定私有快照；核复制Image与B完全相等，再释放gate。

v1选择有限的字节一致捕获暂停，**不声称现有SQLite backup API一定生成相同物理字节**。快照复制/哈希的暂停上界必须由Q4给出；超过预算，在未写pending前终止该操作并让业务继续。需要更短暂停的在线snapshot/VFS版本化方案属于后续独立适配，不能悄悄替换精确B合同。全COW/排序/验证不在该暂停内。

### O1 在gate外构建/预测

- opID/opSeq预期值、selectionAt、C1的所有根字段固定；在本次B副本上使用固定SQLite构建/PRAGMA/分类器顺序，生成D及SB1/A。opSeq最终仍以witness CAS分配，过时即拒绝。
- APPEND：D非空，原eligibility/terminal/自然老化/授权条件不放宽；不生成消息、不执行native/网络、retire或console。新root=U⊎D且每条旧原行/locator保留，完整Q2七lane验证。
- REPACK_EQUIVALENT：不是新逻辑代/容量。必须另有该kind批准，按原repack源校验双向逐条原字段/bytes，不由counts相同推断；v1默认业务追加scope不包含它。
- 复用原 `selectionAt`，真实执行再次核原谓词、状态、实际时钟未倒退；不改时钟、不把未来expiry提前。所有会改变选择的参数属于plan，不让callback自由换源。
- C1的副本文件/Plan按第8节耐久发布；以B、预测A、真实双副本完整执行F0–F5，得到**本操作内候选证明**，尚不是Q3可查询证书。
- 构建期间允许普通业务继续写source。如此时新写发生，不尝试把它们“合并进”旧plan或重做一部分delta；最终一律PREPARE_STALE。

### O2 最终前置检查与 T_PREP（已有W1，禁止DDL）

本节仅用于已有完整D1/W1的ONLINE或经独立批准的BRIDGE_REIMPORT_DML_ONLY；首次IMPORT必须走§5 I_PREP，不把其DDL混入本事务。

重新取得WriterGate，要求incarnation/publicationSeq/sourceMutationSeq、C0/SB0、W0/V0、完整B、schema/路径身份与捕获一致，无SQL/子任务未知。任一不同在pending前PREPARE_STALE退出，不改source/current，候选保留。

通过后置PUBLISHING，复核C1、双copy/policy/Plan/同op全验证、reserve和新Outcome槽容量。一个DML-only T_PREP：

- exact CAS W0、完整D1、Current C0、实际Counter q、空Pending和V0（bridge无V0）；不得创建缺失schema来修复它。
- q→q+1，写Pending M及本op Outcome RESERVED，移除精确V0；逻辑Wp=(binding,r+1,running,B.digest)，W1物理state=w7q6-pending，Current仍C0。RESERVED不表示已提交source。
- **不新建/扩大schema、不换codec**；只在先前准入容量内DML。nil Commit和平台DB/journal/目录barrier全部已知才W_PREP_DURABLE。
- Commit未知不碰source，按§11识别现状；nil Commit后路径/Close错也保留pending和责任，不假装未开始。

在线Wp不是普通fresh admission；旧generic runtime/admission恢复不得消费它。桥态重提必须新op/新批准，不能从旧Outcome重放。

### O3 T_SOURCE（唯一source SQL事务）

仍持同一WriterGate，先再核source=B和所有实际源句柄身份、mailbox不变，确认W_PREP_DURABLE。使用原owner连接的**专用 RootSwitchTx**，不是离线 `rolloverImageTx` 另开连接；契约要求与私有预测相同SQLite/设置/页预算/操作序列。

1. BEGIN IMMEDIATE并验证完整SB0及schema/真实source状态；固定predicate选出实际delta，见第7节全tuple比较。
2. 在同一事务完成原分类/purge和SB0→SB1 exact CAS。影响行必须恰好1；所有原purge条件和计数检查仍保留，但计数不是完整性证明。
3. 提交前核实际完整D与预测D逐条相等、所有未迁出/活跃关系和watermark符合Q2；canonical bytes/RowRef不匹配先回滚，不得在事务外补数据。
4. Commit调用至多一次；任何错误/自动rollback未明确完成均按SOURCE_UNKNOWN处理，不重新执行。即使Rollback返回nil，要允许T_ABORT/恢复业务仍须等实际活动结束、sidecar清晰并核完整source=B；不能单凭返回码把未知物理像称为原像。
5. nil Commit后执行DB/VFS所需barrier，利用原image FD和静止gate核**完整实际Image=A**、SB1、mailbox原样，以及实际delta原始证据。不得接受“tuple相同所以physical digest随便改成新的”。

既有实现未证明在线预测/实际pager字节总相同；若实际提交后出现非B非A，即使业务字段相同也进入BLOCKED_OTHER_IMAGE，不回写witness成“新的预测值”。这需要固定适配器运行证明，但失败分支已经定死。

### O4 T_FINAL（witness决议）与Q3安装

仅source完整A、C1全认证证据仍绑定本op、全部实际I/O已知时允许提交：

- exact CAS Wp+pending M+current C0；同一witness事务设置current C1/activeOpID，写OUTCOME(COMMITTED)，清pending，主行→Wf；不得先清marker后另事务更新root。
- 在线成功 Wf=`(binding,r+2,running,A.digest)`，同事务建立 V1=`(r+2,A.digest,A.digest)`。witness admitted interval在此明确刷新；更新真实runtime owner.record/latest，使下次普通业务invalidate/publish使用新的元组。
- 维护成功 Wf=`(binding,r+2,clean,A.digest)`，无runtime/admission marker。重启恢复也一律在无业务owner时结束clean，而不是复活死亡进程的running token。 这些是逻辑状态；W1在线终态编码w7q6-running、维护终态w7q6-clean、待决编码w7q6-pending。必须使用W1 adapter，不能把prefixed值交旧generic helper。首次IMPORT的B终态依§5.2为BRIDGE_RECOVERY_ONLY，不走READY(C0)。
- nil Commit仅说明DB提交已知；必须满足第8节平台barrier才给DURABLE。之后完成本op临时句柄/任务收尾；短持ViewMu安装Q3 certificate并publicationSeq+1，再READY。

若已知W_FINAL提交但临时Close/目录barrier/回包失败，保留“决议已记录、耐久或收尾未完成”的事实，禁止caller重跑。current可能已是C1但memory仍RECOVERY_REQUIRED；不要因错误把W_CURRENT回C0。操作最终回包缺失仅丢失确认，不撤销提交。

## 7. “完整tuple一致”合同，不以counts/摘要取代实际比较

`T(row)` 至少包括：原table/lane、完整typed values（每个字段/类型/null形态）、原canonical row bytes、原rowDigest、logical key、seq/issuer关系、generation/part/offset/length。外部地址只由已认证C1派生；locator不得在实际事务中指向另一个相同摘要位置。

- 预测D和T_SOURCE内实际D以有界有序流 **逐条**比较，双端真实EOF；不只比较Moved、总行数、deltaDigest或最大seq。
- 所有需purge的行要与已导出原行形成双射；原 `purgeRolloverDelta` 的 RowsAffected 是补充，不能允许相同数量的另一批行被删。未被D选择的活跃/在途行必须保留且仍符合Q2对账。
- U⊎D的全原行和七lane匹配在gate外的私有A上完成；实际A整像等于该预测像，且实际D比对成功，才能将**同一次操作的**候选证明转成certificate。不是跨操作缓存/磁盘validated标记。
- F5操作末再次核真实source/A、witness精确pending/decision、root/copies/policy；Q3后续每次重开仍实读验证。COW合作writer不修改既有对象；hostile替换不能获得未验证内容的信任，见Q3边界。
- 后续普通业务allocation仍沿唯一sqlite_sequence和原事务谓词；本root切换不创建新业务id、不补发消息，也不通过REPLACE吞重复键。

## 8. 对象发布、DB提交与目录耐久顺序

### 8.1 双副本协议

每个copy从Q3已绑定dir handle向下操作，先验证准确设备/namespace和权限：

1. 有界私有staging名字 O_EXCL/CREATE_NEW；写实际bytes并核完整长度/EOF/摘要/codec/父约束。
2. 在**写入的同一实际handle**完成data+metadata耐久barrier；关闭结果必须已知。目标content地址已存在时，先完整实读匹配并验证真实身份，不能覆盖或只信名字。
3. 同卷、禁止替换既有不同对象的原子命名发布；支持接口可以是no-replace rename或经审定等价方案。跨卷rename/copy不算相同原子步骤。
4. 对新目录和受影响目录entry从叶到固定durable祖先完成真实目录handle barrier；不是只Sync一个无关父目录。两份分别取得完成证据。
5. 所有子对象先于引用父页，根和Plan最后；双方全部ready后才允许T_PREP。部分完成没有authority，不删除旧文件“腾空间”。

COW对象的“不可变”是合作writer规则而非文件系统不受攻击的证明。F0–F5/Q3实际读验证仍必需。root物理bytes可已存在，但authority只由witness.current选取。

### 8.2 数据库barrier

T_PREP和T_FINAL在witness单库，T_SOURCE在identity单库，各使用固定SQLite driver/VFS及明确journal/synchronous配置；不得凭SQL Commit nil推定另一个库或目录已同步。同一source的mailbox只读不改，避免引入第二个source事务。

每次commit分别记录：driver Commit是否返回nil、SQL活动是否真实结束、rollback journal/WAL状态、DB/VFS flush和相关目录entry barrier是否成功。该平台profile可以证明某barrier已经由SQLite EXTRA/VFS完成，但必须列具体事件，不能重复一个无意义no-op伪装证明。

**当前读取的代码有FULL与EXTRA两类路径，不能混称全部EXTRA。** Q5精确适配表必须固定source预测/实际使用的相同设置，witness至少其准入的FULL合同和目录barrier；新接口不能悄悄改变现有全局连接配置。

### 8.3 必需平台接口（待实现，不是假装已有）

| 接口 | 必须返回的事实 |
|---|---|
| OpenBoundChild / VerifyNamespace | Q3全父链、mount/卷、真实handle、权限及两副本不别名 |
| PublishNoReplaceSameVolume | 固定父handle，实际旧目标分支校验，无覆盖，实际名称落点 |
| SyncOwnedFile / SyncOwnedDirectories | 对指定实际file/dir handle的barrier完成，包含命名新建/移除，错误不吞 |
| CommitSQLiteAndDescribe | 固定driver/VFS、事务已知状态、所需DB/journal/目录barrier；不是自由布尔参数 |
| CaptureExactSource / VerifyExactSource | 原owner FD、gate内静止全B/A；不使用任意重新opened live inode |
| ReserveRecoveryCapacity / ConsumeReserve | 真实设备/分配块、保留额度归属与剩余，区别logical/page/free-space |
| RecoverPagerOnly | 第11节独占恢复模式，只让既有pager解决原journal，不执行应用mutation |

- **Linux**：现有File.Sync/目录Sync是可复用基线；仍须固定本地FS、挂载选项、VFS、真实dirfd和存储flush语义。openat2/rename能力未知时不声称支持；NFS/FUSE/overlay没有profile即拒绝。
- **macOS**：现有os.File.Sync不自动证明所有APFS/设备掉电要求；需独立核定是否要求/支持更强full-sync、目录持久性与rename/barrier顺序，结合实际设备/FS证据。不能凭APFS名字关闭门禁。
- **Windows**：当前syncWitnessDirectory是no-op；文件Flush/SQLite FULL不能补出目录entry掉电保证。须实现Q3句柄相对路径与具体volume上的创建/发布/目录barrier方案并证明；在此之前强耐久Q5 profile为UNSUPPORTED，不能退回“best effort但说通过”。

不支持平台只拒绝新的Q5迁移/切换能力，不指令停掉现有合法旧业务。本文没有为任何平台授予可执行profile。

## 9. 磁盘满、预置marker和保留预算

当前 `fencePageBudget(...,512<<10)`/max_page_count只说明逻辑DB增长边界，**既不是reserve file，也不是journal/WAL的实际物理空间预留**。1MiB旧witness上限是否容纳新schema/保留记录必须实算，不在本稿增大常数绕过Q4。

### 9.1 安全性的先后条件

- 所有恢复必需标量和Plan已完成耐久T_PREP（已有W1）或I_PREP（首次IMPORT），才允许source mutation。因此source完成后磁盘耗尽，即使T_FINAL不能写，旧pending已足以让新业务fail-closed；不要求再写一个“失败marker”才能安全。
- 已有W1的ONLINE/bridge要求完整schema及槽容量先准入，T_PREP只DML。首次IMPORT不在真实库做独立schema准备：私有预测/实际reserve先完成，控制schema、Current、Pending、Counter、本op Outcome RESERVED全在I_PREP同一事务建立。无合法的schema已改、pending未建准备态；已有未终结pending不可被新op覆盖。
- witness清pending、换current、写outcome必须一个事务；任一FULL/IOERR不得只留下无pending的混合authority。
- 决议写不进去时保留source A、pending和两个root/Plan，暂停新业务并报空间/恢复需要；绝不删旧历史、清日志或重跑source求成功。

### 9.2 物理预算候选

按**每个实际卷**计，不把另一卷free当作witness余量：

```text
Need_source = B_snapshot + A_preview + source_tx_journal_peak
              + candidate_control_scratch + source_metadata_margin
Need_copy_i = newly_allocated_objects_i + publish_metadata_i
              + retained_orphans_i + copy_control_plan_i
Reserve_witness >= max(extra_blocks(T_PREP), extra_blocks(T_FINAL),
                       extra_blocks(T_ABORT), extra_blocks(recovery_finalize),
                       extra_blocks(normal_clean_close))
                   + required_journal_and_metadata_margin
```

首次IMPORT另算`PeakWitnessDB=max(D0原库, D0旧主表+shadow新主表+新控制schema/记录+B-tree/overflow峰值, D1及后续决议峰值)`；`NeedPrepare`包括额外实际分配、I_PREP rollback journal、VFS临时空间和目录metadata；`NeedFinish`覆盖B/A决议、pager恢复和必需关闭；`NeedRetain`覆盖WB、Plan及失败journal/两像。不能只看最终D1小于1MiB，不自动提高旧上限。缺额必须在I_PREP前拒绝，不能删旧行或把DDL移到独立准备阶段。

overlap按真实生命周期去重，不把已占old-history排除出卷总容量；压缩/稀疏逻辑length不能冒充allocated。预置page/freelist和专属真实分配reserve可降低缺额风险，但文件系统COW、journal metadata、配额、其他writer抢空间使“绝对总能提交”不成立。严格保证需要平台allocator可提供的实际预留合同；没有时只承诺**失败不丢authority/不重放**，不承诺满盘仍一定自动恢复成功。

reserve只可由专用受控allocator用于预定义metadata收尾，不能给普通COW或业务借用。释放reserve腾空间本身也可能需要目录barrier；失败照样BLOCKED。若当前只支持普通reserve文件，则标明其可用性限制，不能称为强隔离reservation。预算不足最迟在T_PREP前拒绝；T_PREP之后不能通过放宽上限继续。

Q4还须计：旧v10两侧最多160 pins、Q3 retained views/contexts、全Q2排序runs/merge、双源快照、源/见证DB与journal、并发普通业务和关闭未知责任。构建publisher最多一个不等于总FD/内存只有一个操作；不给64FD或RSS默认通过。

## 10. 结果模型、取消与真实close/wait

回包至少分轴（候选枚举，不是现有实现字段）：

- `sourceTxn = NOT_STARTED / ROLLED_BACK_KNOWN / COMMITTED_KNOWN / UNKNOWN`。
- `witnessDecision = NONE / PENDING / COMMITTED_RECORDED / ABORTED_RECORDED / UNKNOWN`。
- `durability = NOT_PROVEN / COMPLETE / UNKNOWN`；`cleanup = COMPLETE / FAILED_KNOWN / UNKNOWN`。
- `viewInstalled` boolean、opID/opSeq、C0/C1及实际before/after证据refs；另带kind/admissionDisposition。IMPORT_ABORTED按§5.2映射，Outcome RESERVED非终态，UNKNOWN不能填false伪装未发生。

按旧opID查询保留outcome只说明该次历史决议；若后续合法op已发布C2，不能要求current仍是C1或把它恢复成C1。只对当前activeOp/pending运行恢复选路；已终结op不重新消费，返回历史状态及当前authority的区别。

只有决议COMMITTED_RECORDED、所需durability和close/join全部COMPLETE、view已按模式准入，才可回本次“root切换成功”。`COMMITTED_CLEANUP_FAILED`或`COMMIT_RECORDED_DURABILITY_UNKNOWN`保留提交事实，但都不是可盲重试状态。真正维护关闭后启动验收另记，不由函数回包替代。

| 取消/错误点 | 确定动作 |
|---|---|
| 捕获/构建，pending尚未写 | 停本op/收尾；C0业务继续；保留候选证据，不回放 |
| T_PREP/I_PREP提交未知 | 不执行source；真实活动结束后专用判定。首次仅接受WB/WP/WF，未知不重做DDL；未能确定继续RECOVERY_REQUIRED |
| W_PREP已知、T_SOURCE未开始 | 按精确B完成DML决议或保留pending；首次IMPORT为桥态，ONLINE才可在已知收尾后READY(C0) |
| T_SOURCE进行中/Commit返回错误 | 等实际SQL活动结束并判B/A；context取消或sql.ErrTxDone不是rollback完成证明 |
| source=A（无论取消） | 不再听从“撤销为旧root”；用独立有界finalization责任完成witness或保留pending；不发新的业务操作 |
| W_FINAL已记录、后续错误/回包丢失 | 保留COMMITTED轴，不重复T_SOURCE；按opID查询结果/恢复收尾 |

finalization预算从Q4显式预留，可用脱离caller取消的有界上下文，但不得把timeout当已结束。单一owner持责任直至实际终结；关闭在ledger中OPEN→CLOSING→CLOSED/CLOSE_UNCERTAIN，未知不能删除记录或重用旧数字FD再次Close。

v1是in-process SQL/文件协议，**不启动native/helper/业务child**。若实现后来引入进程，那是新增scope：需要真实PID/start身份、父wait、双EOF与单独收尾审核；本稿不预授权。in-process并行验证任务也必须真实join，完成通知/日志PASS不等于join。任何close/wait未知都禁止“所有资源释放”声明，不发signal强制伪造完成。

## 11. 恢复入口、两像判定与每个崩溃切点

### 11.1 唯一恢复入口

新版本必须在普通 `beginGuardedOpen/prepareGuardedOpen` 和schema/业务写入口前识别Q5当前/待决记录。取得source和独立witness真实leases，确认无活owner，验证Q3路径/两副本与既定Q6格式；**不是通用startup自动清marker**。

恢复先完成witness自身pager恢复并读到自洽事务状态；source仍不开普通业务连接。witness未知或Plan缺失/不匹配都不能开始source应用写。真实恢复能力需要另批profile；本轮只规定算法。 首次必须由`RecoverImportCodecTransition`分派，能力含import双schema decoder；从实际D0/D1及控制记录区分WB/WP/WF，不先跑普通beginGuardedOpen/consumeAdmission。

### 11.2 sidecar-free 与热journal两分支

- 首次I_PREP的witness可能含DDL journal：先保留实际DB/journal/目录证据，用固定SQLite/VFS **pager-only恢复**结束原事务，再关闭/完成barrier并识别WB/WP/WF。不得重跑I_PREP、CREATE IF NOT EXISTS补表或DROP残shadow。无journal仍半schema/错槽/错op则BLOCKED_SCHEMA_OR_RESULT；不存在可准入的schema-only阶段。没有匹配profile继续阻断。
- 无sidecar：原owner方式取得完整S；pending下只接受S=B或S=A，还必须SB/schema/两库存在性及相关完整root对应。
- 热DELETE journal：**新增** `RecoverPagerOnly`，当前 `openFenceImage` 不支持。先保留并固定实际DB/journal元数据、原始证据和同卷私有副本；只在受控固定SQLite/VFS下，以恢复专用连接允许原pager原子恢复，不调用schema迁移、classification、purge或业务SQL。返回/真实关闭/barrier完成后再次取得sidecar-free S，并且只接受B/A。
- 该pager过程可能写DB/删除原journal，属于将来明确的恢复写范围，不是假称只读；恢复自身中断可再次进入**pager恢复**，不是重放应用事务。未有平台/driver崩溃证明前热journal分支不启用，保持BLOCKED_HOT_JOURNAL，不以复制预测A覆盖原DB。
- WAL/SHM、新未知sidecar、DB形态不匹配不套用DELETE分支；需要新的适配协议，否则BLOCKED。两像之外不依“更像新root”“计数正确”选路。

### 11.3 决策函数

```text
valid pending M and actual S == B and source binding == SB0:
    validate retained C0 and B; decide ABORTED_BEFORE_SOURCE(C0)
    if kind == IMPORT_V10: admissionDisposition = BRIDGE_RECOVERY_ONLY
    else if ONLINE and closure known: READY(C0)
valid pending M and actual S == A and source binding == SB1:
    validate C1 F0–F5 against actual A + retained old selection/delta;
    decide COMMITTED(C1)
pending with any other S / unknown identity / incomplete root:
    BLOCKED; preserve source, marker, all original objects
no pending, exact final outcome/current/SB relation:
    use final decision; apply ordinary current runtime checkpoint rules
no pending but source/current/outcome disagree:
    BLOCKED_INVARIANT; never infer by largest epoch or redo business
```

恢复决议在同一个**无DDL**witness事务内CAS完整D1、pending M/Wp、Current C0、Outcome RESERVED及Counter，更新同一Outcome/Current并清Pending；死owner结束逻辑clean（W1为w7q6-clean）、revision=r+2、digest选B/A，无runtime/admission残留。仅已W1 ONLINE的同一活owner且SQL已知未执行/回滚，才可选择running+B/runtime checkpoint后READY(C0)；首次IMPORT不适用这个READY规则，也不复活旧incarnation。

首次Commit未知在活动真实结束后只判一次结果分支，不重调DDL：完整WB+sourceB+控制表全无→PREPARE_NOT_COMMITTED，不伪造持久opSeq/Outcome；完整WP+B→专用B决议为桥态，原Commit失败/未知后不自动T_SOURCE；完整WP+A→仅前向；完整WF→返回同op既有决议与收尾；混态/错槽/第三像→BLOCKED。观察失败可在新恢复会话继续读实际状态，但不能重交原DDL/业务。

无pending的WF_ABORTED_BRIDGE走InspectImportBridge，只有新op/新批准的BRIDGE_REIMPORT_DML_ONLY才能再次IMPORT；原票不重放。已确认WB未提交不是桥态；原legacy管理责任的交回仍要实际关闭完成。

source=A但C1损坏/缺一副本：**BLOCKED而非回C0**，原source已经迁出；修复是另授权流程。source=B也不能删候选根，只可将其记为未引用。恢复要验证既定两像/Plan，不以重复执行classifier重新“得到”A。

### 11.4 崩溃/失联切点矩阵

| 切点 | 可见持久状态 | 唯一合法处理 |
|---|---|---|
| snapshot/COW任一文件未写完 | 无pending，current C0，source旧/后来合法新像 | 新业务仍用旧authority；残留不选为root，无自动GC |
| 一副本已发布/另一未完或Plan未耐久 | 同上 | 不进入T_PREP，保留两侧实际状态 |
| 两侧ready、T_PREP尚未调用 | 无pending | 原op未改source；不能仅看到Plan就执行 |
| T_PREP/I_PREP提交中/回包丢失 | 普通为原状态或Wp；首次为WB/WP/WF或hot journal | 先专用pager/decoder后判定；首次不重做DDL，半态拒绝；source未准入前不执行 |
| W_PREP durable、T_SOURCE前 | pending，source B | 精确B可DML中止；首次为WF_ABORTED_BRIDGE，ONLINE才可按收尾条件READY(C0) |
| source SQL中/Commit未知 | pending，source可能journal/B/A/其他 | 先真实结束或pager-only恢复，再两像；不调用应用mutation |
| source nil Commit，未完成source barrier/后验 | pending，通常A但耐久未证 | 重验actual/barrier，A才前向；未知不签成功 |
| source A耐久、T_FINAL之前 | pending，current C0 | 完整C1后T_FINAL C1；取消不能退C0 |
| T_FINAL提交中/返回错误 | pending+C0，或outcome+C1，无跨表半事务合法态 | 重读同op决议；前者依A完成，后者只收尾，不再T_SOURCE |
| W_FINAL nil Commit、目录sync未知 | DB已记录可能C1，掉电耐久未知 | 保留COMMIT_RECORDED轴；固定profile重验并完成barrier，不能改写成未提交 |
| W_FINAL durable、未安装memory view | current C1、source A、outcome | 活ownerjoin后安装；重启完整准入创建新certificate/token |
| 安装后回包丢失/外部父未wait | 持久C1，caller未知 | 按opID读结果；消息/业务不重发，父wait未知单列 |
| 此后普通业务使source从A变为X | C1/SB1不变，runtime checkpoint随原协议变化 | 按新runtime精确X恢复；不能用旧A判其“异常”或回退C0 |

未指定的混态一律BLOCKED。例如current=C1而source=B、current=C0且source=A但无pending/outcome、pending为另一op、多个pending/旧marker冲突，都不是可自愈近似态。

## 12. Q1/Q2/Q3 的精确兼容需求与不变项

1. Q1 root/page/shard/Unit/CopySet/Policy 字节不变；historyEpoch严格+1、previous精确C0、origin不变。新增控制Plan/schema不混入业务对象kind。
2. Q1 `WitnessArchiveBinding` 候选投影足够表达C0/C1，但source/witness持久记录还需Q5 `opID/opSeq/pending/outcome` 关联和schema版本识别。请Q1 owner审定这些**外部控制字段**，不是改root格式；若需引用新对象kind则另版提案，本文不擅改。
3. Q2须接受“gate外预测像全F0–F5 + 同op真实delta逐条相同 + gate内实际A整像相等”的组合实现；F5仍核实际末态。若独审要求在gate内再全扫所有历史，应明确额外暂停成本并回Q4，不隐瞒为零开销。
4. Q3 `CertifiedRootView`仅在W_FINAL耐久和收尾已知后生成；old RootReadLease可完成指定旧快照，当前业务结果必须核同一WriterGate下publicationSeq。Q5 pending期间不允许新的source/history混合读。
5. 重启不加载disk certificate作为信任；完整F0–F5及独立witness当前绑定重建新incarnation。持久opSeq不能替代独立防回滚来源，source+witness一起被回滚仍超出本稿根信任；沿旧Q6限制。
6. 不使用“新marker存在，所以所有旧reader都会拒绝”的假设。Q6候选S1 critical index与W1 state域是已有限独审的双拒绝面设计；新adapter与所有旧版本/入口/平台真实拒绝证据仍必需，不能凭字符串自称运行通过。
7. 本文已将Q6 v2 §9.1–9.10和JP1–JP8联合设计落实：首次I_PREP原子codec/槽，已有W1无DDL，专用IMPORT Plan/decoder与B桥态。此为明确的正文修订，不声称旧Q5或原独审自动包含该合同；两份最终发布字节仍需publication复核。

## 13. 已定决定、实现门禁与剩余工作

**已定，不交给实现者猜：** 三事务顺序；pending时current保持C0；两像唯一恢复分支；A之后只能前向；在线短捕获+锁外构建+有限发布；完整tuple比较；source与mailbox修改边界；witness running/clean两模式映射；nil Commit和Close/耐久分轴；正常业务后像变化规则；所有旧史/失败对象保留。

| 项 | 具体待交付，不是笼统OPEN | 阻断范围 |
|---|---|---|
| Q5控制schema/编码 | 依据本稿字段冻结精确DDL/codec、单slot与outcome容量、所有startup/owner API分派；本候选已有限独审，具体DDL/codec另审 | 实现前 |
| 在线预测适配 | 原owner连接的RootSwitchTx、静止B精确复制、物理A可重现证明、所有source mutator归gate；实际tuple对比可定位 | ONLINE执行 |
| 平台barrier与pager | 每平台具体VFS/FS/handle函数、热journal纯pager恢复、掉电各切点真实证据 | 该平台执行；不满足fail-closed |
| Q4 | 实际snapshot暂停、发布窗口、排序/双副本/旧pins同时资源、满盘和reserve额度；非自动放大1MiB/64FD | 任何可执行profile |
| Q6 | S1/W1及首次IMPORT联合设计已有限独审；完整codec/DDL、旧制品/入口/平台拒绝与恢复制品、不可无损回退仍须落实 | 产品接入/首次迁移 |
| Q7 | 控制outcome/孤儿候选/旧前后像保留与归档容量政策 | GC/长期容量；当前不删 |

后续真实验收应逐一定位第11.4表的持久切点，复核实际DB/对象/父wait/结果轴；本轮没有编写测试用例或运行故障实验。Dirac独审通过也只代表这个设计候选可继续细化，不代表Q5 runtime proof、W7或迁移许可。

## 14. 引用字节冻结

本表只记录限定阅读的现有文件，不扫描全repo/旧票/用户HOME，不读活跃DB或私钥。source digest是完整文件字节；语义审阅范围见第1节。原始Q3 v1 SHA保持 `0842f817eb62d7de61656ce5333014112ba87db97e891febadcaec037e3a3415`，未改其任何字节。

| 文件 | Bytes | SHA256 |
|---|---:|---|
| `docs/architecture/2026-12-27-clipboard-hierarchical-archive-adr.md` | 29143 | `b03cab4aa75b3bf5b3758276fb4402cd9e24528f3924b96f9a7fa9c94eebfe19` |
| `.test-artifacts/w7-archive-design-20261227/protocol-candidate-v2.md` | 49986 | `21d7b794fe0611e5f9b96fca003d14994c6ff44123490ac2410fc4113bc9bc48` |
| `.test-artifacts/w7-archive-design-20261227/protocol-candidate-v2-independent-review.json` | 14550 | `12c7190af1b84ad8fc9793a2559bc8b14f518335f4b9e491429075715df73bbb` |
| `.test-artifacts/w7-archive-design-20261227/stable-read-q3-candidate-v1.md` | 44268 | `0842f817eb62d7de61656ce5333014112ba87db97e891febadcaec037e3a3415` |
| `.test-artifacts/w7-archive-design-20261227/stable-read-q3-candidate-v1-independent-review.json` | 14002 | `318cc3d6d8ef84ab40a0939719125d6a8f600846f0953e557afee8a2643220dc` |
| `.test-artifacts/w7-archive-design-20261227/old-reader-fence-analysis.md` | 33709 | `db4acb9d54cf44c91f725929ace5d7a1cd1f815d2fd6f1b131d8cf7c15d77927` |
| `internal/adapters/networkidentity/backup_checkpoint.go` | 7699 | `e2ced2b73e90bced00b79962f1a13a6e69a57f34589c6d2418f40dd986f92c72` |
| `internal/adapters/networkidentity/backup_witness.go` | 17302 | `4d4234b14d52cac05e43220c9e7b28ef1e26f960d69d2f3fb8dff8ef2d16237f` |
| `internal/adapters/networkidentity/backup_witness_runtime.go` | 8374 | `705a5b7afb8a8177a914afdee5126cb1953d19814db81186a81cc2f1d2322f31` |
| `internal/adapters/networkidentity/backup_witness_admission.go` | 4656 | `bd50413c655a136e14b83de5d00b65647ff2f05abe801bffad657e74a3fadbae` |
| `internal/adapters/networkidentity/backup_witness_unix.go` | 351 | `1716e3961f732d68d713bc3789e122004fa43e65b91a0258d49fdf7dbfeb9b8b` |
| `internal/adapters/networkidentity/backup_witness_windows.go` | 328 | `e89aec615f6ca011cf44af906eb1877f7c97b338d3b5d798602cd3bf26fbc8e3` |
| `internal/adapters/networkidentity/identity_writer.go` | 9882 | `a582b67e8d6179ba45a7228b1cd08be65bbd0ac45743fc54607ad8691b16fc12` |
| `internal/adapters/networkidentity/identity_schema_fence.go` | 10924 | `eb5f1e65abea777809a815a52769fd4ab4038571659313553ce14f8f7f2a0ce5` |
| `internal/adapters/networkidentity/identity_schema_fence_witness.go` | 6408 | `c3426de9226b7b80468e3cd0db8d3d137475f802d3780a94dae62c6f672e098b` |
| `internal/adapters/networkidentity/identity_schema_fence_witness_open.go` | 5964 | `7a37b6535908d6ff4de63e4977a2561d39a3a63bc1da3967b274c1e37e29fbf7` |
| `internal/adapters/networkidentity/identity_schema_fence_maintenance.go` | 18955 | `2ffed94e643ca0b8fb801fb9e0d8cad27a5a9615d89a1bd0e33af8877735962b` |
| `internal/adapters/networkidentity/clipboard_metadata_maintenance.go` | 1437 | `94ef1c963577e16799a39182fde1a3a2cc1cc24e7f26e21d62f9d7306d661554` |
| `internal/adapters/networkidentity/clipboard_receipt_binding_preview.go` | 4021 | `60b50e6ac4dd022c9109bfd70d418ac5781d47d8982ef794b6373a6202c2c358` |
| `internal/adapters/networkidentity/clipboard_receipt_binding_recovery.go` | 7495 | `3ba57209ce4ee706122dd2684d4f4f4486b113f3d319fc8fb1c8235d91db499b` |
| `internal/adapters/networkidentity/clipboard_segment_maintenance.go` | 6235 | `9b17ca20ec0b409c89d3f426fed61ab36339d6b8df6cd83281b85aa3a310d4b4` |
| `internal/adapters/networkidentity/clipboard_segment_append_apply.go` | 17712 | `4fc4b2886dfa2d61320a475a3e0807796d814faa71af0d82d3d8c797b501a734` |
| `internal/adapters/networkidentity/clipboard_segment_append_log.go` | 8365 | `ac669e690f36cfd2dfa1cc63620ea1f34a873560187a572a2107888d9f5e6260` |
| `internal/adapters/networkidentity/clipboard_segment_authority.go` | 33046 | `4f3d2693a08b87e8eaac0809aea36fdabdf74191190c118635a1535d8a75a86e` |
| `internal/adapters/networkidentity/clipboard_segment_repack.go` | 10974 | `b19af7525b9a0c508081be6aa3b0426a04b9a8195c5eba908f0764aa1a060b26` |
| `internal/adapters/networkidentity/clipboard_segment_repack_head.go` | 3706 | `c79b2a1abdad7f598709179ca52ebec8917de03085d64e31e2ea2db150bc241b` |
| `internal/adapters/networkidentity/clipboard_segment_repack_apply.go` | 14463 | `7814782264c8f0f67ed5aa79022664b643ebcb0e2c785ec9ef5dd450f88cdea4` |
| `internal/adapters/networkidentity/clipboard_segment_repack_witness.go` | 7570 | `db8405904fedaf55ec75079d9a66b1b982d72ce32630e0db8f8ad5032c64ed40` |
| `internal/adapters/networkidentity/clipboard_rollover_preview.go` | 13113 | `b3176b9e0e91a265ec1d97c1b7720454f9d9346fa1b99ccf73ec8e847bd44be2` |
| `internal/adapters/networkidentity/clipboard_rollover_witness.go` | 4863 | `4f6ab4e1843ec5c09c8b330472b41ce2a77f286921800374bd7093362000b23b` |
| `internal/adapters/networkidentity/clipboard_external_archive.go` | 18256 | `0cc9625db7f314e4a6a2682837345738ba1d228971e2c85a4d326dcaac2ac1d8` |
| `internal/adapters/networkidentity/clipboard_external_archive_file_other.go` | 966 | `9607f4017d5a059e7988e4d7817171cb4c201db14d8dc0be42fc16a11acbe6a6` |
| `internal/adapters/networkidentity/clipboard_external_archive_file_windows.go` | 2278 | `e7862de29a508ae136aa9003404b438b6806ec5ff4f71962c49964702bf1297b` |
| `internal/adapters/networkidentity/lease_unix.go` | 583 | `86b5d4e30485ad5d753a01ebf5ff7e9c09fa22b3d18cbbad99a6f2c1ad142e5d` |
| `internal/adapters/networkidentity/lease_windows.go` | 1155 | `0172c32cb3a2abe4f7c9a70e2e0d586f77613ed58069c2d4156ea6145839239a` |
| `core/clipboarde2ee/backup_checkpoint.go` | 888 | `97cd4ae965e055ae0090aace7f3212abbd26216369f36f390457282a96b745c3` |

交接：已完成上述有限独审并作候选存档；原冻结候选保持不变，后续协议修改另立v2并保留v1。


## 2026-12-28 Q7联合候选接点（仅设计，未实施）

本文件§3.3、§6 O0–O4、§10–11涉及Q7保留/备份的接点，按[Q7联合修订候选](2026-12-28-clipboard-retention-joint-amendment.md)§1–7及其精确字段/状态约束在设计层整合。原runtime close/read-activity guard和实际sourceMutationSeq检查保留；联合规范§1–2将NamespaceLease按序插入，补BUILD/Plan持久hold、Install同一临界区和重启保护并集。不得持WriterGate/ViewMu等待ControlWriter；Close先阻止新准入再放锁join。JP1–JP8、两像/C0/C1、事务与APPEND_COW语义不变。

本接点不追溯修改原候选/旧审查，不改变无关协议；仅覆盖上述列定交集。联合候选v2的有限SOURCE_ONLY_PASS不等于产品实现或新格式注册，CODEC/TRUST、INTEGRATION、PLATFORM/BUDGET、支持制品及真实运行门禁均另验，未授权迁移、备份/恢复、GC或任何删除。
