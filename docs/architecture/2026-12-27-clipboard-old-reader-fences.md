# W7 Q6：旧 reader 启动 fence / 首次写入顺序的独立源码分析

**结论：Q6 保持 OPEN。** 已找到可复用的、范围明确的旧 reader 拒绝点；没有证明所有旧版本、所有配置、所有平台在首次任何副作用前都拒绝 Vnext。本文只提供原 ADR 的设计依据，不冻结新 DDL/字段/迁移顺序，不进入 W7 实施。

## 0. 快照、范围、方法

- 发布来源：上述原始审计报告 SHA256 `db4acb9d54cf44c91f725929ace5d7a1cd1f815d2fd6f1b131d8cf7c15d77927`；本持久文档仅整理来源与基点措辞，不扩大源码结论，不构成执行许可。

- 日期：2026-12-27；作者 Arendt，真实 thread `01a2b222-3d46-7ab1-be02-899c081b6c5b`；记录时间 `2026-12-27T15:53:27.472118+08:00`。
- 原始源码审计 HEAD：`c9b666ae4d7a2682f7d5a47fa63270aefece5caa`；固定 d7：`d7f4e5f14d0b6b76cc9444d70d35f4a4549b39b8`；必要 c2：`c2cec391d01d82bd826be8836341209c9971f2d1`。
- 本文引用的 **33份源码逐字节在工作区/d7/c2相同**；因此下列这些函数不需要虚构三个不同实现。具体字节和SHA见末表。这不证明三份实际发行二进制、编译条件、SQLite版本及部署配置都相同。
- 原 ADR `docs/architecture/2026-12-27-clipboard-hierarchical-archive-adr.md`：29143 B，SHA256 `b03cab4aa75b3bf5b3758276fb4402cd9e24528f3924b96f9a7fa9c94eebfe19`，未改动。
- 只读本地源码/Git对象、行号及哈希。未运行旧binary、产品、测试、SQL、网络或远端；未读取真实数据库或私钥。密码原语仅作为现有接口边界，不研究强度或弱点。
- 精确追踪 Store 的四个Open入口、CLI选择器、Server的Store周边启动以及失败关闭路径。普通离线导出/所有历史恢复命令、完整server启动的其他子系统和更早发行版不因此被全部审完。
- 下文短文件名默认指 `internal/adapters/networkidentity/`。引用行号对应末表固定字节。

## 1. 核心发现

1. **不能只看 `store.go:342` 的外层 `identitySchemaLayout`。** 索引模式先在 `beginReceiptIndexedOpen` 内做 `bindingFromImage → identitySchemaLayout`；有witness策略的非索引模式先做 `rejectUnindexedBoundOpen → bindingFromImage`。这两个内层拒绝点可早于其显式witness状态写入。
2. **不能把“存在内层只读检查”改写成“全启动无写”。** `preparePrivateRoot`、平台lease、scratch及目录可写性探测分属不同阶段；没有策略的普通Open会先打开源库RW连接；Server可先bind listener。必须明确“首次写”是哪一种。
3. **witness精确DDL校验不是所有入口共有。** 索引模式的 `openFenceWitnessState/promote` 有；普通 `openWitness/validate/transition` 不是同一套校验。固定列SELECT与CAS UPDATE不能自动成为未知schema拒绝器。
4. **新增普通表/独立页/未读取字段本身不是版本fence。** 旧reader对选中的已知表/索引/规范head较严格，但不是“任何新增对象都拒绝”。所有旧结构、状态、摘要保持自洽时，新增普通对象可能完全未参与版本识别。
5. **旧recognized身份名字全部缺席也不是“未知新版”信号。** 在无binding/无额外拒绝条件时，`identitySchemaLayout`可返回`false,false`；非fenced路径随后允许schema初始化，后续`Store.Identity`还具有正常的新安装身份生成分支。这是必须防止误判为新安装的原因，不是建议构造这种状态。
6. **双fence/先witness后source只能列作后续候选。** 它有索引只读前检的源码依据，但还要证明非索引/缺配置路径如何被旧binding或另一已证实拒绝条件挡住、混态如何恢复。本文不生成新DDL，不批准把两个DB当共同原子事务。

## 2. 先定义“首次可能写入”

本轮结论必须按证据层级分别阅读：

| 结论层级 | 本轮状态 |
|---|---|
| 指定旧reader/配置/状态，在首次显式业务或见证写事务前由相应谓词拒绝 | 仅对下文逐项列明的控制流条件有静态源码依据，不是全入口保证 |
| 打开mode=rw之后仍实现源/见证/文件系统字节级零写 | **未验证**；没有固定旧binary的VFS/自动恢复/平台实际I/O证据，不能由没有显式UPDATE推导 |
| 所有崩溃混态、断电、unknown Commit/Close恢复矩阵成立 | **未验证**；只有待验证条件和既有源码参考，没有真实崩溃执行结果 |
| 因上述未验证而新增W6门槛 | **没有**；这是原W7 Q6的设计开放项，不回灌成新的W6验收条件 |

| 类别 | 实际源码行为 | 本文能/不能说什么 |
|---|---|---|
| 路径/文件系统副作用 | cfg=nil时`preparePrivateRoot`；Darwin/Linux `MkdirAll`；Windows新root创建及DACL处理 | 已存在目录不等于每次改权限，但新目录可在格式识别前创建；不是业务历史写入 |
| lease | Unix `os.Open(root)+Flock`；Windows `owner.lock`的`OPEN_ALWAYS+LockFileEx` | Unix这条lease不创建owner.lock；Windows可能创建lock文件。两者都不是SQL业务写入，不能混称 |
| 普通打开/连接参数 | `sql.Open`，`mode=rw`，`_txlock=immediate`，busy_timeout、synchronous；`verifyDurableSQLite`读两个PRAGMA | `sql.Open`本身不证明已连库/已写；连接级参数、只读PRAGMA不等于持久UPDATE。RW路径也不能凭源码这几行宣称不可能有SQLite/文件系统内部I/O |
| 只读固定VFS | 固定FD、SectionReader、`mode=ro&immutable=1&query_only(1)`，拒绝sidecars | 能与普通RW打开区分；仍不把读取可能影响atime说成物理无变化 |
| scratch/探测文件 | runtime runs/parser spool；`checkFenceDirectoryWritable`创建、关闭、删除私有探测文件并同步 | 属真实临时文件写，不是历史/见证状态写；通常在相关只读格式检查之后，但在最终Store返回之前 |
| 明确见证状态写 | `transition`内UPDATE+admission marker及COMMIT；`consumeAdmission` DELETE+COMMIT | 这是明确可持久化的协议状态变化；成功后不能再称“从未写入” |
| 明确源库写路径 | `db.ExecContext(ddl)`、迁移、seed、后续Identity/业务事务 | 列为源业务/schema首次显式可能写入点。IF NOT EXISTS实际可能no-op，不能据调用就伪称已改字节 |
| 网络副作用 | Server在Store前可`net.Listen`；实际协议服务/认证另有启动过程 | bind不等于业务请求已处理，但也不是“尚未开端口” |

依据：`store.go:217–365`；`privacy_unix.go:10`；`privacy_windows.go:18–65`；`lease_unix.go:11–25`；`lease_windows.go:12–39`；`backup_witness.go:219–263`；`identity_schema_fence.go:62–70`；`identity_schema_fence_maintenance.go:83–122`。

`setFencePageCap`设置pager限制，`promote`获得写句柄；本文不把这两个动作直接等同已持久UPDATE，也不声称借此证明操作系统完全无I/O。对缺guard的RW源连接，SQLite自动恢复/建sidecar的具体时机须由固定driver/真实平台确认；这里没有执行来证明它发生或不发生。

## 3. 入口选择与函数顺序

### 3.1 CLI配置不是一个统一入口

`cmd/aih/network_clipboard_witness.go:78–104`：

- `ParseReceiptIndexConfig`同时要求合法directory/revision；缺一项或非法即拒绝（`clipboard_receipt_index.go:28–42`）。
- 有index：还必须runtime=1、绝对witness路径 → `OpenWithRuntimeReceiptIndex`。
- 无index且runtime=1 → `OpenWithRuntimeWitness`。
- 有required witness但非runtime → `OpenWithRequiredWitness`。
- 都没有 → `Open`；不过磁盘上仍可能有持久guard策略，不能只从环境变量推断无witness。

CLI业务常见入口在`cmd/aih/network_clipboard_e2ee.go:526–543`、`network.go:189–203`、`proxy_serve_fabric.go:27–40`：先Open Store、再建立manager/激活。失败不自动重选无index入口。

### 3.2 索引/runtime：只读内层检查在显式witness状态写前

`store.go:208–257` → `clipboard_receipt_index_open.go:16–145`，真实顺序如下：

1. `cfg.Valid`及路径格式 → 安装root元数据/lease；有cfg不调用`preparePrivateRoot`。
2. 读guard策略，确认required路径一致；`openFenceWitness`（不是普通`openWitness`）。
3. `openFenceWitnessState`：witness lease → no-sidecar/头格式 → 固定FD fingerprint → 只读immutable VFS → integrity/record → clean状态 → **`verifyFenceWitnessSchema`精确已知DDL及marker检查** → 再fingerprint/validate（`identity_schema_fence_witness_open.go:80–159`）。
4. `openFenceImage`获得只读源FD；`checkpointWithImages`与独立witness digest比较。
5. **`bindingFromImage`**在只读VFS内先`identitySchemaLayout`再`readReceiptBinding`（`clipboard_receipt_binding.go:115–147`）。未知critical identity index DDL在此拒绝，不必等外层342行。
6. `checkReceiptPublicationPolicy`核publication trigger、head/binding一致（`clipboard_receipt_migrate.go:181–199`）；依据binding选择segment或旧catalog，完整load/reconcile，`verifyReceiptBindingConfig`，再次源checkpoint。
7. index load可能已有临时scratch；写权限预检打开源FD但不写内容，随后**两次目录可写性探测会创建/删除临时文件**（index-open 90–108；maintenance 107–122）。
8. `w.promote`：原witness重新fingerprint → RW句柄 → 重读record相等 → **再做`verifyFenceWitnessSchema`** → pager cap/fingerprint（witness-open 165–217）。不是在此创建新witness。
9. 源再次checkpoint、关闭只读源、策略和ctx重查。
10. **`w.transition(...running...)`**（index-open 128）是这一正常入口的首次显式witness状态更新；其事务还写admission marker。同步后 **`w.consumeAdmission`**（134）删除该marker并提交。
11. 返回同一个witness owner与idx。外层才`openRuntimeIdentityImage`、源RW SQLite句柄/连接检查，再走`store.go:342–361`的第二层schema/binding/identity检查。
12. 外层`db.ExecContext(ddl)`（363）及后续迁移/seed才是明确源schema/业务写路径；普通服务激活与业务在更后面。

**可以证明的有限结论：** 对固定这些reader，若未知index DDL仍位于其实际读取的critical identity index位置，且代码执行此索引入口，内层只读检查会在第7–10步之前返回错误。不能将该结论扩大为所有新增对象、所有配置、整个Server无副作用或所有发行旧binary。

### 3.3 无index但存在guard策略：也是内层源检查，但witness打开方式不同

`beginGuardedOpen` → `prepareGuardedOpen`（`backup_witness_admission.go:74–82`；`backup_witness.go:566–606`）：

1. 读策略；required路径不符则拒绝。策略存在时`openWitness(create=false)`；这是RW SQLite连接，不是immutable witness VFS。
2. 检查witness记录clean、源物理checkpoint与记录digest相同。
3. **`rejectUnindexedBoundOpen`**要求无sidecar，读固定源FD，通过`bindingFromImage → identitySchemaLayout`。有任何已识别binding即拒绝：不能把现有v10源当无index运行（binding 150–179）。
4. 只有第3步通过后才`w.transition(running)`，随后`beginGuardedOpen`的`consumeAdmission`。
5. 返回后外层再开源库并做342行schema检查。

顺序澄清：`backup_witness.go:602`的`transition(running)`确实早于`store.go:342`的外层`identitySchemaLayout`，但**不早于全部identitySchemaLayout**：`backup_witness.go:599 → clipboard_receipt_binding.go:172 → 同文件144`已先在只读固定源像调用一次内层检查。不能忽略这一条，也不能据此声称witness此前从未打开RW句柄或任何前置副作用不存在。

所以，**源仍是保留recognized binding的v10时**，无index入口本来就被binding挡住；不需要虚称普通witness打开也精确检查了所有DDL。普通witness表的新增字段是否被忽略与整条v10入口最终会否被binding拒绝，是两个不同问题。

### 3.4 无index且没有磁盘guard策略

`readWitnessPolicy`在guard目录不存在时返回空（`backup_witness.go:46–51`），`prepareGuardedOpen:577–579`返回nil；若要求required则早拒绝，不会走此可选分支。

可选普通Open继续：

`preparePrivateRoot/lease → 无witness owner → identity.db排他创建尝试（已存在则保留） → sidecar权限检查 → mode=rw SQLite句柄 → identitySchemaLayout → readReceiptBinding/matchesReceiptBinding → fenced必须有witness → DDL/migrations`。

依据：`store.go:222–365`。此处没有前面的只读binding preflight。未知critical identity DDL仍会阻止后续明确DDL，但不能据此证明RW打开前的文件/SQLite内部I/O全不存在。

特别是`identitySchemaLayout`在两个recognized identity名称均未出现、binding也为空时，不把它判成未知Vnext，而可返回`false,false`；`store.go:44,356–364`会选legacy schema。后续`Store.Identity:523–544`在非fenced且无行时有正常生成新身份分支，`networkfabric.New:46–60`会调用它。**故“只增加新名字、旧名字不再可见”不能作为防止旧版误建新身份的设计依据。** 这只描述既有源码分支，不构造或执行这种数据库状态。

## 4. witness究竟在哪些路径精确检查DDL

| 函数/路径 | 检查什么 | 是否在任何持久UPDATE前精确比较witnessSchema |
|---|---|---|
| 普通`openWitness(create=false)` | 路径/lease/sidecars/size；RW打开与durability PRAGMA；SELECT固定列、binding/revision/state/digest值；文件validate | **否**。`backup_witness.go:164–248`没有`verifyFenceWitnessSchema` |
| `witnessOwner.validate` | 目录/文件身份、权限、大小、lease、sidecars | **否**；267–295没有SQL schema比较 |
| `readFenceWitnessRecord` | 固定列及值合法性 | 单独**否**；witness-open 66–74 |
| `openFenceWitnessState` | 固定只读VFS record + integrity + `verifyFenceWitnessSchema` | **是，限定这条入口**；139–151 |
| `fenceWitness.promote`中的重读 | record等于先前值、`verifyFenceWitnessSchema`、pager cap、fingerprint | **是，限定promotion**；200–217 |
| `transition/updateRecordTx` | 文件validate、revision/digest范围、旧record值CAS、admission事务 | **不自行完整比对DDL**；backup-witness 363–425 |
| `consumeAdmission` | witness文件validate、running值/绑定/marker匹配及删除 | **不自行完整比对DDL**；admission 33–68 |
| `checkpointAndFinish/abortOpen` | 策略、源精确checkpoint、unchanged条件、随后clean transition | **不自行完整比对DDL**；backup-witness 613–636 |

所审目录未找到名为`refresh`的witness方法。若“refresh”指promotion重读，就是`readFenceWitnessRecord`加紧随其后的精确校验；若指普通`w.validate`，那只是对象/路径校验，不能替换成schema验证。

`verifyFenceWitnessSchema`的真实边界（`identity_schema_fence_witness.go:13–160`）：

- `witness`及列出的已知marker表做精确DDL比较；`witness`必须存在，record只能有一条且类型和值匹配。
- 只读预检要求clean及已知空marker/一致head；running只有明确恢复分支可读。
- 它不是“所有ordinary table名字的完整allowlist”：SELECT只覆盖列出的名字。未知普通表未因此自动拒绝。
- main中的view/virtual等非普通table对象及未允许trigger、已知witness表上的索引受到额外拒绝；不能把这条规则缩成“所有新增表都忽略”，也不能扩成“任何新增表都拒绝”。
- 普通`openWitness`不走这套校验；新增列可能仍能被固定列SELECT及CAS使用。是否发生其他错误要具体证明，不能预设。
- 但普通`openWitness`并非完全无版本相关拒绝面：`backup_witness.go:235–243`读取固定的binding/revision/state/digest并**只接受state为clean或running**，随后`prepareGuardedOpen:589–591`进一步要求clean。一个不在该集合中的状态会在本路径执行`transition`前拒绝；这属于named-field/state值判定，不是精确DDL比较。打开RW连接、检查PRAGMA及平台lease等已经可能发生，故仍不是所有副作用前拒绝。
- 索引路径的`readFenceWitnessRecord:66–74`同样只接受clean/running，然后才叠加`openFenceWitnessState:146–150`的状态/恢复模式与精确schema检查。不能把索引路径额外的DDL保证归给legacy路径。

## 5. 已知拒绝机制与“新增对象”分类

以下均以对象确实被这条reader读取为前提；若改动导致checkpoint/完整性/权限失败，是另一个拒绝原因，不等于发现新版格式。

| 变化/对象类别 | 固定旧reader的源码行为 | 使用限制 |
|---|---|---|
| critical identity index的DDL不属于已知集合 | `identitySchemaLayout:105–111`拒绝；集合截至`segmentedHistoryFenceIndexSQL` | 是可复用版本识别候选；不提供或冻结新DDL |
| `device_identity_v2`表形状变化，或identity/index/binding组合不一致 | layout精确DDL/成对关系、`readReceiptBinding`拒绝 | 保留known-name拒绝路径，与隐藏旧名字不同 |
| recognized identity对象全部不存在 | layout可以返回false,false；没有额外guard时走新安装分支 | **不是**新版拒绝机制；必须另证阻止误初始化 |
| 仅`user_version`/`application_id`等独立marker变化 | 本次所追启动分派不以它们识别版本 | 不能当启动fence；别的维护工具可能把它们纳入摘要，也不能据此扩大结论 |
| 新增source普通表/无关ordinary index，旧已知结构和绑定仍自洽 | layout只选known identity名字；indexed reconciliation对known业务表核DDL，不是全ordinary-table名字拒绝 | 可能未参与版本识别；源checkpoint/业务一致性仍必须通过 |
| 修改已知receipt/history业务表列/索引DDL | indexed `reconcilePolicy`先做`verifyFenceLegacySchema`及known表精确schema检查 | 通常在索引前检拒绝；不要套用给没有调用该校验的入口 |
| witness记录state不在clean/running中 | 普通`openWitness:235–243`与索引`readFenceWitnessRecord:66–74`显式拒绝；普通准入还要求clean | 仅固定这些源码路径的named-field拒绝；不等于精确DDL比较、所有旧版拒绝或零副作用 |
| source新增view/virtual/未知trigger | indexed的`verifyFenceLegacySchema`有明确全局拒绝 | 这是该入口的拒绝，不是建议靠故意破坏schema当新版协议 |
| 已知witness表DDL变化 | indexed `verifyFenceWitnessSchema`精确拒绝 | 普通`openWitness`仅固定列和值读取，不共有这个证明 |
| witness新增未识别普通表/marker | 不在exact-name SELECT中；`rejectOfflineRecoveryMarkers`也只认固定列表 | 新名字本身不保证拒绝；不得借旧marker名称冒充旧事务语义 |
| 修改canonical `witness_segment_authority` head的字段/编码 | `readSegmentAuthorityHead:96–156`精确表DDL、合法值、重编码字节相等 | 新增未识别JSON字段通常因重编码丢字段而不相等；适用于被选择的head |
| 修改被选择manifest字段/规范编码 | `clipboard_history_segments.go:254–276`解析后canonical字节相等并复读 | 不代表未引用的新页被识别 |
| 仅新增目录页文件或保留旧root旁的新目录 | 旧reader按旧head/manifest读取已列成员，不因目录里有额外页就调用Vnext解释器 | 可被当未引用对象忽略；不是旧版拒绝证据，也不证明新历史已被完整覆盖 |
| 不更改old-readable root，只把新历史放在新增表/页 | 旧查询语义仍可能只看old-readable部分 | 不允许据此宣称完整历史保护/跨代去重；Q1/Q2必须让新reader绑定完整原始历史与索引 |

辅助依据：`clipboard_receipt_index.go:182–231`；`identity_schema_fence_legacy.go:28–79`；`clipboard_history_index_schema.go:115–138`；`clipboard_receipt_migrate.go:158–199`；`backup_witness_runtime.go:62–75`。

当前关键index的常量可见`identity_schema_fence.go:18–23`和`clipboard_receipt_binding.go:16–23`，包括既有`/* v10 */`编码。本文只分析它们已被精确比较，不输出新版本SQL、不改变比较规则。

## 6. 失败、abort与提交后像：错误退出不等于从未写

### 6.1 内层前检拒绝

- 索引模式在返回owner之前出错，其defer关闭idx/scratch和witness（index-open 32–62）。witness关闭是SQL/VFS/FD关闭，不自动转clean。
- 如果未知critical source/index/head在前检就被拒绝，则正常控制流尚未到`transition/consumeAdmission`。
- 但如果错误发生在`transition`已提交以后，即使函数最终返回nil owner，源代码也不能倒推没有持久见证变化；可能保留running/已消费状态，需专用恢复判断。

### 6.2 外层Store失败

`store.go:258–286`在内层返回后才注册`abortOpen`：

- 只有已有witness且相关DB/image关闭未使`cleanupOK=false`，才尝试`w.abortOpen`。
- `abortOpen → checkpointAndFinish(unchanged=true)`要求现有源像仍等于已准入digest，随后`transition(clean)`是**新的持久见证写入**，revision不会被当作从未推进。
- 如果字节不等、close不确定或checkpoint失败，不把running洗成clean；也不能靠自动重试原业务恢复。
- 上层已成功拿到Store而manager/启动后续失败时，`Store.AbortOpen → close(true)`同样先关读写资源，全部允许条件满足才写clean（store 475–518）。

所以“外层schema返回错误”“最后进程exit非零”“最后又clean”三者均不能单独证明无此前UPDATE。实际断点验收必须保存前后源/witness像、revision/marker和真实wait/close证据。

## 7. Server最早网络副作用另算

`internal/host/aihserver/network_fabric.go:82–155`：

- 有`NetworkFabricProbeListen`时104行`net.Listen`；有`NetworkFabricClipboardListen`时118行`net.Listen`。
- 这些在145–151行选择任何Store Open之前发生；Store失败后defer会尝试关闭listener（126–137）。
- `validateOptions:204–211`检查配置组合，不读取迁移后源库的fence，不能替代格式拒绝。
- 实际manager创建/协议启动在Store成功后，故不能反过来说这些提前bind证明认证业务已执行。

因此ADR里的“在network admission前拒绝”必须明确是否包括bind。如果要求连监听端口都不能先创建，当前Server周边顺序还不能给出那个保证。本文没有改启动顺序；这一点交给Q6/Q1后续联审。

## 8. 双fence / 先witness后source：仅候选及混态条件

**有源码依据但不能直接签可实施：** 对索引入口，已知witness schema精确检查位于只读preflight；critical source index也有内层检查。因此将“见证版本拒绝面”和“源版本拒绝面”分别纳入未来设计，有可复用基础。

限制必须同时写清：

1. 普通`openWitness`不是精确witness-DDL拒绝器，不能只增加witness表/列就认为所有旧入口停在UPDATE前。
2. 保留现有v10 recognized binding及guard策略时，无index入口由`rejectUnindexedBoundOpen`拒绝，这个不同机制可以成为候选证明的一部分；不能在迁移中悄悄丢失它，再声称双fence仍覆盖全部配置。
3. 只有source的新critical DDL，虽可能令固定reader拒绝明确业务写，不证明此前没有witness动作/临时文件/连接I/O/Server bind。
4. 若未来评估未知新state及其新schema支持，旧`openWitness`的clean/running显式值限制提供了**可研究的工程拒绝点**，不依赖它比较DDL注释/全部字段。但是本报告不选state值、不设计其DDL、不证明更早发行版具有同一检查，也不保证所有恢复/管理入口及新reader都能正确处理混态；仍须绑定真实旧制品与精确前后像逐项验证。
5. 双DB不是同一个原子事务；这里不选定新DDL、不选择具体root字段、不生成迁移语句或批准动作。双fence必须分别说明“索引入口的精确schema拒绝”和“legacy入口的固定字段/state拒绝或既有binding拒绝”，不能统称为旧版自动识别新witnessSchema。

| 概念混态 | 固定旧reader能说什么 | 新reader/专用恢复必须补齐什么 |
|---|---|---|
| old witness + old source | 原协议可在原条件下运行 | 批准前像、owner和版本锚仍需真实匹配 |
| new witness + old source（先witness后的窗口） | 索引入口若变更触及精确拒绝面可早拒绝；普通路径不能仅靠witness-DDL作同一承诺，需现有binding等前提 | 有pending且owner受控；保留完整旧/新材料、精确前像及计划，不能让任一reader猜最新 |
| old witness + new source | 有critical source fence的入口可拒绝，但这是版本/绑定不一致，不是可正常启动状态 | 按精确状态与提交结果调查/恢复，不假设只可能发生正常顺序 |
| new witness + new source但尚未clean | 不能因两个“新”就准入 | 精确后像、双方root/计数一致、所有required sync/close结果明确后才能转clean |
| new clean +新业务已写 | 本文不证明旧格式能容纳新增历史 | 只能支持Vnext恢复或另审无损反向迁移；旧快照不得覆盖新增历史 |

已有repack的精确前/后像及unknown/committed-with-cleanup-error区分可复用为工程原则；不代表新格式恢复已经定义。缺页、错误head、未知commit/close、混态不符精确前后像均须继续闭锁，不自动清marker或重跑业务。此处只引用原ADR约束，不重审/实施新迁移。

## 9. 必须实施后真机验证的最小矩阵（现在不执行、不新增测试）

本表是需要未来独立许可和真实制品的证据维度，不要求任意笛卡尔积、不固定无关次数。

| 维度 | 必须覆盖/区分 |
|---|---|
| reader版本 | 真正支持的旧CLI/Server制品及其hash；至少d7/c2对应实际制品，不用源码相同替代binary/构建条件证据；更早无schema-layout reader单独列明 |
| 平台 | Darwin、Windows、Linux实际支持平台；Unix目录flock与Windows owner.lock不同，不能只跑一平台宣称物理零写 |
| 配置入口 | 合法index+runtime+required；缺/错一项；无index但有required；只有持久guard；无guard的普通Open；恢复/只读管理/离线发布另列 |
| 格式拒绝面 | 已冻结后critical source index、known witness表/marker、仅新增ordinary表/独立页、已知head/manifest变化，确认实际拒绝原因及阶段 |
| 崩溃状态 | 精确前像、见证先改/源未改、源后像/pending、clean后新增历史；unknown Commit与unknown Close不能合并成成功或未执行 |
| 最早副作用 | 分开记录目录/lock创建、临时scratch/写探测、RW句柄/sidecar、实际源DB变更、见证revision/marker变更、socket bind及认证业务启动 |
| 回退/恢复 | 不从旧备份覆盖新增历史；不得更换身份、移除guard或把未识别页当不存在；只按批准恢复状态机处理 |
| 结果锚定 | 前后完整字节/metadata与SHA、实际入口/环境、stdout/stderr、真实父/子wait、FD/lock/close责任、没有fallback重派的证据 |

失败条件要具体：例如“源业务与见证record都未持久变更”与“连owner.lock/临时文件/监听端口都没创建”不是同一个验收项。原ADR的最终Q6准入范围由主owner/Curie明确，不能由本分析偷换。

## 10. 给Gauss/Curie的接口结论

- 可把现有精确critical source index比较、索引入口精确witness表检查、recognized binding强制要求index、canonical head复核纳入Q1/Q2/Q6候选依据。
- 不可把新增页/ordinary表/未被读取版本marker当必拒，不可假设普通witness读取有完整DDL检查，不可将后面的外层layout行号当所有入口最早gate。
- Q1/Q2需要说明新字段在**哪个实际旧reader读取点**触发什么行为、哪些状态旧reader会误当legacy、哪些来源/索引仍由新reader完整覆盖；本文不规定字段编码。
- 必须明确mixed state与guard/binding保留不变量以及失败后责任；跨DB原子性、实际制品/平台矩阵、Server预bind仍未被本报告关闭。
- **最终状态仍是 Q6 OPEN / SOURCE_ONLY / 未进入实施。** Curie联审后由主owner统一scope交付；本人不提交、不改已落盘ADR或同伴源码。

## 11. 精确源码字节清单

以下SHA同时对应本次工作区、固定d7和必要c2；只按引用行段分析，不冒充整仓库所有行为完整审计。未保留源码副本。

| 路径 | Bytes | SHA256 |
|---|---:|---|
| `internal/adapters/networkidentity/store.go` | 21832 | `21c3033b7bda5632722ce6929b73272f17be38c6f97618954fcad863af93ef17` |
| `internal/adapters/networkidentity/backup_witness.go` | 17302 | `4d4234b14d52cac05e43220c9e7b28ef1e26f960d69d2f3fb8dff8ef2d16237f` |
| `internal/adapters/networkidentity/backup_witness_admission.go` | 4656 | `bd50413c655a136e14b83de5d00b65647ff2f05abe801bffad657e74a3fadbae` |
| `internal/adapters/networkidentity/backup_witness_runtime.go` | 8374 | `705a5b7afb8a8177a914afdee5126cb1953d19814db81186a81cc2f1d2322f31` |
| `internal/adapters/networkidentity/backup_checkpoint.go` | 7699 | `e2ced2b73e90bced00b79962f1a13a6e69a57f34589c6d2418f40dd986f92c72` |
| `internal/adapters/networkidentity/identity_schema_fence.go` | 10924 | `eb5f1e65abea777809a815a52769fd4ab4038571659313553ce14f8f7f2a0ce5` |
| `internal/adapters/networkidentity/identity_schema_fence_witness.go` | 6408 | `c3426de9226b7b80468e3cd0db8d3d137475f802d3780a94dae62c6f672e098b` |
| `internal/adapters/networkidentity/identity_schema_fence_witness_open.go` | 5964 | `7a37b6535908d6ff4de63e4977a2561d39a3a63bc1da3967b274c1e37e29fbf7` |
| `internal/adapters/networkidentity/identity_schema_fence_legacy.go` | 3089 | `ee7b796cec8bba0c212bbf2242298f5efef715076e5902fae7eb74de3714c3f8` |
| `internal/adapters/networkidentity/identity_schema_fence_maintenance.go` | 18955 | `2ffed94e643ca0b8fb801fb9e0d8cad27a5a9615d89a1bd0e33af8877735962b` |
| `internal/adapters/networkidentity/clipboard_receipt_binding.go` | 13619 | `1264b67e7b646476e88ac89a60242f38f92db1c57127796d63f75cb4fff95471` |
| `internal/adapters/networkidentity/clipboard_receipt_index_open.go` | 4159 | `fff7e937039e4dc5ba3f3f756bd967b555cfe2729a40c3f3587d64fc7540cb6d` |
| `internal/adapters/networkidentity/clipboard_receipt_index.go` | 12801 | `1c90da1260c2d68be230058f844c065ec79202b7f732803f75c42d1731818be9` |
| `internal/adapters/networkidentity/clipboard_receipt_migrate.go` | 6804 | `5c33525d146d9fe3eadca3cd7cc2aa3a500ff664bb0b533eada9a43b61446f1f` |
| `internal/adapters/networkidentity/clipboard_history_index_schema.go` | 7055 | `9dd12eb94fe6dc331f8ec7c74df4cd8039c4aed695e1f089344cecd59a232dc7` |
| `internal/adapters/networkidentity/clipboard_history_index_reconcile.go` | 4839 | `a0823151a88e52d9493b898ed018fc418bdd2bf3642d1a0e6c174a4087aef86e` |
| `internal/adapters/networkidentity/clipboard_segment_authority.go` | 33046 | `4f3d2693a08b87e8eaac0809aea36fdabdf74191190c118635a1535d8a75a86e` |
| `internal/adapters/networkidentity/clipboard_runtime_generation_runs.go` | 8533 | `d3b229311e3eb66b40d56f7f450aba563d2af752d3e86b124ae852c326d9c86c` |
| `internal/adapters/networkidentity/clipboard_history_segments.go` | 13446 | `118a7aa5ab504d139c8ddb8faa90c50de70193e2b21abdf1d7f2ca51973270b9` |
| `internal/adapters/networkidentity/clipboard_external_archive_rows.go` | 11327 | `1b937d52cea3b0431b75cf5e733fdb8adc7399f77c0840b143d5013c7a79222a` |
| `internal/adapters/networkidentity/lease_unix.go` | 583 | `86b5d4e30485ad5d753a01ebf5ff7e9c09fa22b3d18cbbad99a6f2c1ad142e5d` |
| `internal/adapters/networkidentity/lease_windows.go` | 1155 | `0172c32cb3a2abe4f7c9a70e2e0d586f77613ed58069c2d4156ea6145839239a` |
| `internal/adapters/networkidentity/privacy_unix.go` | 517 | `21e7655cfe8785522f706b029444f23213b0dff93199842e3882adf42374649c` |
| `internal/adapters/networkidentity/privacy_windows.go` | 5766 | `7ee08a3e5201dfebf5b91fa697b4993451f59ef622e6da33f468ca43eb1a038b` |
| `internal/adapters/networkidentity/storage_privacy.go` | 880 | `3e8db65d29cfd8360e0b03c40b06f0290540e893913a67b971b217bd0d8f11b3` |
| `internal/adapters/networkidentity/spool_unix.go` | 329 | `eec00adfcd4c91248e3bf597af0be721f6e7931bd2adc0162281a7cee9a22600` |
| `cmd/aih/network_clipboard_witness.go` | 2981 | `0bfe23a343921e72133db79a3bd7260b4e8bbd44094178abf49efbda5ed05861` |
| `cmd/aih/network_clipboard_e2ee.go` | 45992 | `1237bb6d2d2c6e4059ee9bd2a91d2868f6866c61fe4b475e3771c87efacd7d95` |
| `cmd/aih/network.go` | 21966 | `6a0f4081c289938e401356251802c43f75511d3bdd3ea3ba11173bee6cf4f1cd` |
| `cmd/aih/proxy_serve_fabric.go` | 6267 | `1332a749a2de855fb741104899e9025b5807c88d2fdcbbc81aeab2dd9418a85d` |
| `internal/host/aihserver/network_fabric.go` | 13728 | `0885ea251fa7647b30638dd50adb97ee2c5db182341e583a300835a2eab7bdea` |
| `internal/host/aihserver/options.go` | 9843 | `b825506df35b6abca81508866cf13739dc042f1d14a074c737b8e8b3818d729f` |
| `internal/runtime/networkfabric/manager.go` | 7304 | `7c96981ceca8031dcefdced92c1f08dd125eea1f025a976c5dc9cf7d465237ff` |

## 12. 操作与限制记录

- 目录体量先按一级metadata计数；唯一跨`internal`的导入定位先`du`（42MiB），再限定Go非测试文件、256KiB单文件上限、排除.git/node_modules/vendor/snapshots并设15秒超时。其余为明确小文件/行段/Git对象读取。
- 工作区已有其他owner修改只观察状态，不读取其业务内容、不回退、不暂存。
- 原始审计时唯一新增文件：`.test-artifacts/w7-archive-design-20261227/old-reader-fence-analysis.md`。
- 本次没有真实SQL、旧binary或故障注入执行；没有远端、网络、产品启动、测试、新票或Git写操作。源码所示“可能写”不是本机发生了这些操作。
