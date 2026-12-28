# W7 Q4：资源所有权、配额预留与并发调度协议候选 v1

状态：**DESIGN / SOURCE_ONLY / NOT_EXECUTION_AUTHORITY**。2026-12-27。

- Owner：Gauss，实际 thread `01a2b22d-9aa3-7392-b9f8-1a1eb6e42d13`。已由 Halley 有限独审，允许作为 PROPOSED/SOURCE_ONLY 设计存档；不关闭 Q4/W7。
- 原始设计阶段仅新增候选；本次只作设计文档存档，未改已发布 Q1/Q2、Q3、Q5、旧原件或产品。未执行候选、测试、远端或签票。
- 承接的是已发布**协议候选**，不是已实施协议；本文方括号引用对应末尾固定路径/字节/hash。采用现有 SHA/HMAC/见证原语，不提出密码算法或强度研究。
- 核心决定：按**实际 owner 资源集合**统一记账；先完整 reserve 后获得资源；共享只能按真实同一实例去重；失败未闭不释放额度。分层窗口使 FD/工作内存不随总历史线性增长，磁盘仍必须覆盖全部历史及共存版本。有限物理空间不可能无限接收新历史。

- 存档来源：`.test-artifacts/w7-archive-design-20261227/resource-budget-q4-candidate-v1.md`，40,825 B，SHA256 `87e3a6318077cee6fd70817c7d463021744151838086d0e35d180da418ea9fbe`。实际独立reviewer为Halley / `01a2b27f-1fe1-7d10-a159-0ff2891d1f94`，报告SHA256 `5c2f117c3a8ace91146e1dceccdc0767cfc2b12eb1ca61f22bb52c8f0bab675f`。本存档不证明预算、profile或任何运行结果已通过。

## 1. 承接约束，不借 Q4 改语义

1. [Q12 §3.4、§7–8]：小对象≤64KiB；索引 shard≤16MiB且≤32768条；8KiB record line；page fan-out≤128、深度≤8。单 legacy archive≤16MiB/65536行，epoch≤32 units/64MiB/262144行。**全局**总量另计，不能通过 epoch 重置消掉历史。增量仍对新根全体执行 F0–F5，不做 count/hash 相等即完整的捷径。
2. [Q12 §5]：五个 primary lane 加 aux-seq、aux-page 共七个命名空间；parser counter 不进入持久 index。disposition primary key 的十进制字节排序不改，issuer 的数值最大 cursor 另验证；历史 expiry 的合法负数不改。
3. [Q3 §3、§6、§12]：根/context共享，ReadOperation独占临时 I/O；每次同 FD 完整校验后才使用；两个副本都必须验证。对象路径的3层中间目录给出 **一次 pair 8FD**，不是全进程8或64FD。旧view可继续合法快照读取。
4. [Q5 §4–6、§9–10]：初次 IMPORT_V10 是既定维护停写，不推广到普通 COW。在线捕获/最终发布用 gate，构建和全验证在 gate 外；只有一次 source apply。source=A 后只能前向决议或保留 pending。所有 SQL 活动/worker 必须真实结束/join，不能把取消当已清理。
5. [W6 §7] 的旧 durable 单pair是 `2 leases + ≤160 source pins + ≤39 loader scratch FD + ≤1 transient = ≤202`，**尚未加 F_base、caller、候选 snapshots**。现有202局部上界已经不能装进64；Q4不把它隐藏在“新对象只开8个”里。

本文不改 Q1 的 canonical/legacy摘要域、Q2逐条双射、Q3稳定性前提、Q5状态机，也不扩大或削减合法业务。新的资源配置是本地调度契约候选，不能自动插入现有 Q1/Q5 wire 字段。

## 2. 记账域与计量口径

### 2.1 多维预算向量

一次 admission 的需求向量至少包含：

`(FD, memory_capacity_bytes, scratch_logical_bytes, scratch_objects, worker_slots, view_slots, context_slots, image_bytes, logical_delta, physical_bytes[volume], finalization_credit[volume])`。

所有整数用 checked 非负整数；配置/审计表达沿 Q1 D 的 decimal string、范围0..MaxInt64，不经过float/JS Number。额度0表示明确禁用或已无余量，**unknown不能填0**；必需上界未知即该profile不具备可执行准入条件。

- **FD**按实际打开的唯一 handle实例计，包括目录、lease、spool、SQL/VFS及临时输出。同inode上两个独立 `open` 是两个FD；两个引用借同一真实handle才是一份FD。
- **内存**按仍存活/保留的allocation capacity计：raw、typed decode、排序元素、buffers、结果及编码副本、队列/ledger、goroutine stacks。`len=0`/clear/slice[:0]不释放capacity。[S1、W6 §3] 已显示2048行可对应6144个索引元素。
- **文件字节**同时记logical length和按卷physical obligation。稀疏长度、压缩、reflink和fstatvfs free都不是独占reservation。共享物理extent没有可证明allocator合同，就保守对每个可能COW副本计完整后续分配，不凭同inode/摘要猜共享blocks。
- **历史逻辑量**：unique authority rows与全局raw archive bytes/generations/epochs；provenance、旧root、候选、B/A不是新增业务行，但它们占用的对象/文件/physical空间全部计账。
- **结果移交**：函数返回的buffer仍由RPC/调用者持有，必须连同memory/必要FD额度转交到明确owner。没有transfer ACK，不因返回或日志成功归还额度。

### 2.2 共享owner，不按操作重复造账或漏账

| owner | 拥有/借用关系 | 释放条件 |
|---|---|---|
| ProcessBase | stdio、既有网络、DB/VFS/WAL/journal、原image、原锁、runtime/GC等不在下列记录中的实例 | 实际实例关闭/归还；预配置上界不能设0 |
| StorageContext | 每copy的根/必要祖先/合作lease；同context由多个view共享 | 最后真实引用消失且所有真实close明确完成 |
| CertifiedRootView | 小型根/证书/计数记录；借context，不永久持有全部页 | 不再current、无lease/结果引用、无未知I/O后可释放内存记录；**不因此删除磁盘历史** |
| Operation / worker | 临时pair、parser、run、B/A、COW输出和结果buffer | 实际join/关闭及必要删除/transfer均有确定证据；每种资源独立归还 |
| RetainedOwner | 失败或失联的原owner及其剩余资源 | 同owner完成收尾，或独立确认其生命周期结束并完成恢复归属；超时无此效果 |
| DurableInventory | 当前/旧可达root、provenance、Plan/B/A/失败产物的持久占用 | 有合法删除许可且实际释放才减物理账；本稿不给历史GC许可 |

每个resourceID只有一个charged owner，borrow有引用而无第二次charge。若实现不能证明两个逻辑对象借的是同一实例，预算就相加。legacy pair的两lease不可因同时存在new context而默认扣除；真正复用须列实例映射。root相同不意味着不同进程共享FD。

## 3. 统一 reserve / acquire / retained / release 协议

这是拟新增接口/记录合同，不是已实现allocator，也不是现有磁盘schema：

`Reservation = (id, ownerIncarnation, operationID, storeID, role, phase, expectedRootToken, profileDigest, ceilingVector, consumedVector, state, childOwners, outstandingResourceIDs)`。

状态图：

```text
QUEUED -> RESERVED -> ACTIVE -> DRAINING -> RELEASED_KNOWN
                       |           |
                       +-----------> RETAINED_UNKNOWN -> DRAINING / RECOVERY_REQUIRED
```

1. `PlanNeed` 用已核root/typed metadata和固定格式上限算完整最坏预算，不能信未验count直接分配；未知元数据先用固定kind上限的小验证窗口。排队仅持有有界请求描述，不持WriterGate/ViewMu/新增SQL或文件。
2. 在coordinator短临界区对**全部轴/全部实际卷/所有七lane和主体增长**原子检查并预留；任一不足整项进入有界队列/BUSY，不能hold-and-wait逐卷/逐lane占住部分额度。高成本physical backing安排在无ViewMu/WriterGate时；未全部backing成功不得进入工作。
3. `Acquire`从本owner预留转换为实际资源实例，不增加全局grant；预留部分也算已用额度。创建前检查、创建后登记；创建结果不明则保留最坏额度，不能“没拿到handle所以没发生”。
4. 子worker继承父reservation的**切片**；父扣除同额available、child取得，不复制额度。跨阶段复用只有在前阶段join/close确证后才允许取max；有重叠或未知就求和。全量验证若是builder内部子阶段，不再作为独立V job重复相加。
5. 开始COW前预留B/A、双copy新对象、全验证、候选view/context和Q5finalization credit；后者不能借给普通构建。T_PREP以后预算不可临时缩小、追加借用共享空闲来掩盖不足。
6. 停止/取消不改变资源事实。worker slot在真实join前仍占用；`RETAINED_UNKNOWN`可以隔离原owner，但不能借改分类偷偷释放FD、memory、worker、view或physical额度。新准入按剩余额度决定；被Q3/Q5 poison/pending的store另按其安全门禁拒绝，不扩成无关store的强制关闭。
7. 每个handle：OPEN→CLOSING→CLOSED或CLOSE_UNCERTAIN；一次实际Close，成功才减FD。未知保留实例/预算，不重用数字FD去close。buffer归还pool但pool仍持capacity时转给pool owner，不减进程总memory。
8. 关闭文件不等于删除文件，删除名字不等于证明所有physical extent已回收。memory、FD、logical scratch和physical各自给release证据。确认无child/真实join是必要条件，日志“done”不是证据。
9. 重启后旧reservation日志只是恢复线索；旧incarnation不能发新工作。原进程终止有真实证据后，其FD/内存可从原进程账结清，磁盘/未决Plan/source/witness仍必须盘点并归属恢复owner，不能通过重启重置磁盘quota或重派source apply。

`RETENTION_LIMIT`是阻止**后续准入**的阈值，不是拒绝记录失败的阈值。已有责任即使超过预估也必须如实保留、停止新准入并报告overrun，不能截断ledger或伪释放以回到配额内。

## 4. 全局、主体、七lane、objects与epoch限额

### 4.1 逻辑配额

设五类authority unique rows为 `n[0..4]`，`N=Σn[k]`，`O=n[4]`。

- 七lane实际记录数严格为 `(n0,n1,n2,n3,O,O,O)`，总 `E=N+2O≤3N`。最后两个分别aux-seq/aux-page，不是parser counter。各lane有独立有限ceiling，且总E也有限；给每lane Nmax不意味着总量可放宽到7Nmax。
- 每主体每类 `p[principal,k]` 跨全部epoch累计，限额来自Q1 `maxPrincipalRows[5]`。主体计数和最大cursor等聚合必须流式排序/受限磁盘表，不建全history map。相同logical key冲突仍按Q1拒绝，不用latest-wins或quota dedup掩盖历史。
- `Current + Σuncommitted-positive-delta reservations ≤ cap`：并发COW各自预留完整正增量，不赌最后只有一个会提交；从reserved转为committed原子transfer，不再加第二次。确认未提交、source/witness无未知、所有使用者结束后才撤销逻辑增长预留。物理失败产物继续占账。
- authority行上限不计重复cumulative snapshot为新行；保留那些原件的physical/provenance对象账不能免除。必须保留的旧bytes缺失仍是阻断，不能用catalog-only降格来省预算。

### 4.2 分层与对象配额

1. epoch单独满足Q1的32 units/64MiB/262144行，不修改旧合法域；全局另有有限 `maxUniqueRows/maxRawArchiveBytes/maxGenerations/maxEpochs`。跨epoch索引仍是七个全局有序lane，不是每epoch另起相互不查的索引。
2. `maxObjects`至少覆盖全部当前/历史可达对象的union：kind+digest+length相符且真实bytes验证后才认为同一逻辑对象；双副本分别physical记账。若Q1现有计数含义尚不涵盖所有retained root，本地执行envelope必须采用更保守的union，不静默改wire计数。
3. COW未发布对象、临时runs、Plan/B/A、失败产物另有finite staging/retained count和physical额度；不属于authority对象不等于不受限。根/页/目录/分片均有对象/目录metadata额度，不能只统计payload。
4. 深度/fan-out/单对象byte上限始终保持；目录页按栈或顺序遍历，不能把所有页、全部object path或epoch表一次装进内存。持久盘点自身也使用受预算的有界排序/索引，不以无界内存set去证明去重。
5. 单epoch/单shard上限不因总量大而增大；超旧累计规模通过更多unit/epoch/目录页/有限分片表达。适当profile可覆盖>32代、>262144 unique rows、>64MiB，代价是持久文件总量增加，不是把旧数组和旧累计常量改大。

### 4.3 Checked arithmetic 与更新原子性

所有加法先验证 `b<=cap` 且 `a<=cap-b`；乘法先验证 `a==0` 或 `b<=MaxInt64/a`，再检查乘积同时落入该轴cap。`ceil(n/d)`用`n/d + (n%d!=0)`且d>0，不先算可能溢出的n+d-1。nextpow2逐步检查翻倍前值≤MaxInt64/2；P、S、2*W*P、两copy、文件块向上取整及多job求和都必须如此。多卷相加前分别验证，不能把一种资源的负余额抵另一种资源。

释放先验证owner/resourceID与已消费/保留余额，`released<=charged`才减，拒绝重复归还；状态和所有受影响计数一次提交，不允许半更新。逻辑delta只从已验原行重算；负数历史expiry等合法业务字段保持原域，不能作为负字节或负行数抵扣配额。epoch切换不会减全局N/O/bytes；revision/epoch/owner序号到边界须拒绝新转换，不wrap、不通过换owner重置累计历史。

## 5. 普通查询：完整FD/内存/文件责任

设 `L=3`为对象路径中间目录数，`Fpair=2(L+1)=8`。每copy相对路径若被平台适配器改长，必须重算L，不沿用8。

- context根/祖先借用，只在context账；Q3重新验证过程的临时目录/文件8FD在操作账。关闭本次pair后再打开下一层/下一目标；不预取，不持有上个shard FD去开下个pair。
- 查询过程中存下已验小页/目标行，不在复读时重用未经本次验证的bytes。完整16MiB shard流式核摘要/排序/EOF；legacy-part≤2MiB流式核验，命中行≤8192+LF保留。不为普通查询复制全历史到scratch。

```text
F_query = 2(L+1) + F_query_extra
M_query_raw = P*(D_index+D_authority+D_parts+N_small)
              + B_manifest + B_shard_header + 2*B_chunk + B_line
              + B_result + B_result_serialized
M_query = M_query_raw + M_decode_arena + M_path_ledger + M_task_stack
D_query = 0                         [本稿无spill实现时]
```

其中 `P=65536`，三树深度各≤8；manifest≤512KiB，shard header≤64KiB，line≤8193。结果条数和**合计bytes**均约束；不允许每条各占B_result。若新增prefetch、spill、压缩、外部排序，必须显式增加F/M/D并重新审查，不能塞进“额外”未定量项。

合法大查询用Q3绑定同一view的分页/continuation输出，不删记录、不改查询语义、不把资源不足解释为MISS。每页完整验明才返回；取消/期限未完成返回明确错误而不是成功截断。若调用方要保持跨页一致view，则持续持有lease/相应view slot；不是把每页token当免费无限租约。

## 6. 全扫描验证与增量：有界工作窗口，不是常数总工作

### 6.1 拟实现的排序窗口

- 沿Q2 F0–F5逐条读authority原行→七lane期望E→独立排序→逐条merge-join实际索引→RowRef回到完整原行/父项核对。原类型、seq/父项/跨epoch约束全保留。
- 每批≤2048输入行，至多6144期望项。fan-in `f≤8`，按 `(lane,key104)` 的一个组合临时流排序，完成后逐lane验证；所有七lane都访问，但无需七个完整buffer和七组FD同时驻留。
- `s`是**未来已审临时descriptor的实际上界**，含lane、完整locator/摘要及认证/记录开销；不能拿旧232B projection记录直接当完整RowRef。本文数值profile暂设s=256B；这是可行布局预算的proposal，不注册新codec、没有证明现有实现可原样容纳。若未来codec/header超过该预算须重审，而非暗中截字段。
- 初始runs边写边关，磁盘有界manifest追踪；所有runs的FD不常开。归并一次只开≤f inputs+1 output；全局pass coordinator分配不重叠的至多f个input分组（全pass至多一个不满组）给W个worker，因此outputs≤ceil(K0/f)，不由worker分别产生额外尾组。某pass全部输入不能因numRuns大而全部open。

保守计数（允许每unit尾批，空输入仍显式空流）：

```text
E = N+2O
S = s*E
K0 <= max(1, ceil(N/2048)+G)
K_pass_live <= K0 + ceil(K0/f)
D_sort <= 2*S + H_run*K_pass_live + D_sort_metadata
P_unit = 144 * max(2, nextpow2(2*(N_unit+O_unit)))
D_verify_scratch <= D_sort + 2*W*max(P_unit)
```

`2*S`只在上一pass的私有scratch已**确定关闭并按预授权temp规则释放**后才可复用。旧input若不能释放，就计各pass仍保留集合的实际和；预留不足则停止，不继续制造output。私有scratch从未成为authority、可达历史或必留证据，须有严格owner白名单才能走该清理规则；失败证据未获清理授权则转retained。本文当前不删除任何东西。

单unit沿用旧16384主体等parser局部限制；`P_unit≤36MiB`源自[S4、W6 §6]，每worker两个副本同时parser最多72MiB **disk**；W个不同unit worker同时存在时须再乘W，不能只保留一个72MiB。它不是heap。若未来新unit放宽旧合法范围，公式和profile必须重审，本稿不放宽。

### 6.2 FD与内存

一个worker允许保持归并inputs/output，同时顺序做一个Q3 pair；parser-vs-merge阶段确定不并存才能用max：

```text
F_worker <= 2(L+1) + max(2 parser + 1 output, f inputs + 1 output)
F_verify <= F_control + W*F_worker + F_verify_aux
M_verify <= M_job_ledger + W*(M_query_window + M_batch
                            + M_merge_heads + M_writer_buffers + M_worker_extra)
M_batch <= 3*2048*s_mem
```

`W`是真实worker槽，job彼此并行也各计W；实际join前槽不释放。保留整个16MiB shard、unbounded decoded[]或G代map均不符合此窗口模型。每条E/A比较及原行回读仍要做，I/O/CPU/全扫描耗时随历史增长；本稿不宣称常数时间或性能预算通过。cooperative期限中止只改变结果，不结清未知资源。

全扫描增量在U⊎D上采用同样峰值，N取**新根全部N**，不是只取delta；旧根读取view/context的共享账另外计，old/new对象/候选输出physical并存计。Q2所需独立expectation不能与被验证索引复用同一“自证”记录。

## 7. 首次导入、并发COW与发布预留

### 7.1 IMPORT_V10

维护窗口只约束该store，与其他store正常查询/构建可并存。设J为仍保留的独立legacy authority pair数量（通常选中源1个；如old/next真实共存必须J=2等），`H_F/H_B`为调用者另留资源：

```text
F_import = Σ_pair(2 + pins_pair + K_loader_pair + delta_pair)
           + H_F + F_new_verify_child + F_import_control_and_images
           + F_preview_SQL_extra
pins_pair <= 160, K_loader_pair <=39, delta_pair<=1
M_import = ΣM_legacy_path + M_new_verify_child + M_import_controls
           + M_preview_SQL_extra + M_caller_buffers
D_import = D_legacy_scratch + H_B + D_new_verify
           + D_B_snapshot + D_A_preview + D_control
           + D_new_objects[copy0,copy1] + D_finalization
```

legacy 348MiB loader / caller另留完整runtime run可增至522MiB只在[W6 §6–8]受审流式入口域成立；它们是scratch logical bytes，不是全流程disk/RSS。legacy map路径、其他caller、第二个pair不得用该紧界“自动包含”。暂未证明的`M_legacy_path/F_preview_SQL_extra`保留OPEN。

先保持原pins完成旧选链、raw/manifest校验和初始构建，直到Q5确定切换/收尾才可关闭；不先丢pins再声称已省160FD。新分层窗口不能抹掉迁移时的共存峰值。旧原件即使不再打开也继续占持久空间。

### 7.2 ONLINE COW：不禁止正常并发

- 多个构建可以在各自固定B及root view下并行；各自B/A、runs、新对象、ledger、view/context引用都独立计费。共享old object只有真实只读同一bytes实例/文件归属清楚才去重。
- 同store最多一个进入Q5 publisher gate；这是source/witness线性化，不是把所有查询/全扫描/COW建造全串行。待发布builder仍有完整reservation，不能边排队边借finalization credit给别人。
- ordinary writer/快照查询在O1 gate外构建期间按原接口继续；捕获和发布仅占Q5必要窗口。B/sourceMutationSeq变了就PREPARE_STALE，清理/保留本候选，不循环自动重试、不停普通业务等构建成功。
- `F_build/M_build`包含其子验证与输出/快照控制；调度总式不要再加一次该子验证。若实现让生成和验证真正并行，子窗口求和，不按阶段max。
- 进入T_PREP前已经持有适用于T_FINAL/T_ABORT/recovery/normal-clean-close的专用credit；source=A时不受caller取消撤销该credit。时间到而仍有SQL/worker不确定，转同owner保留，绝不执行第二遍source apply。

### 7.3 B/A与持久输出

每个builder保存固定source的B和其私有A；由原image FD流式copy，用户源不移动、不覆盖。假设两者各≤I，**至少**2I逻辑/潜在COW物理责任，mailbox/sidecar若另复制还要加。预留到证据保留终结，不在W_FINAL成功就假定B/A可删。SQLite preview连接、原/预测image、snapshot writer FD分开；一个 `sql.DB` 不等于一个FD。

双copy的同digest对象仍是两份physical分配，卷相同则在同卷相加。候选objects在源切换前全部保留，COW既有共享对象不重写；旧root/Plan所引用的对象不得被新构建就地覆盖。

## 8. 六类路径的完整owner账（非局部FD口号）

下表均须再加**唯一共享** `ProcessBase + StorageContexts + RootViews`；“无新增文件”不是既有文件占用为0。

| 路径 | 独占FD ceiling | 活动/保留内存 | 文件/physical责任与终点 |
|---|---|---|---|
| 普通查询 | F_query；RPC等extra明确列项 | M_query；返回buffer转交而非消失 | 不新增scratch；借用全部可达history；结果完成/所有临时close后归还操作额度 |
| 全扫描 / 全扫描增量 | F_verify；worker数W有限 | M_verify，无全N map | D_verify_scratch；增量另保留新根对象及旧U；每pass release要确证，异常保留前缀/inputs |
| 初次导入 | F_import，含每pair≤160 pins与legacy runs/caller | M_legacy + 新窗口 + caller + SQL | legacy原件、新双copy、B/A、全部scratch/控制及finalization同时预算；关闭原pins不删历史 |
| 并发COW builder | 每builder F_build + preview SQL；publisher slot另保留 | 每builder窗口/preview/预测/结果 | 每builder B/A+scratch+new objects，stale/失败产物继续收费；发布成功不自动清除前后像 |
| 旧view/旧context保留 | 无临时查询时仅真实context handles；有旧读者再加其独占窗口 | 每view小型证书/lease+读者buffers；无全部历史常驻 | 旧root及所有可达对象仍在DurableInventory；refs=0只允许回收已知无owner的内存记录/实际close context，不给disk GC许可 |
| 失败未闭/未知SQL或join | 所有尚未结清资源原ceiling，不按“推测已close”减 | 原buffer/stack/worker/队列/结果责任保留 | 文件、B/A、pending/Plan和未发布对象保留；只改变owner分类，不重置额度、不timeout回收 |

## 9. 调度、背压与死锁边界

全局coordinator对process、store、principal、lane、实际卷同时准入；publisher gate按store，不以全局大锁包住工作。采用有限队列、每store/角色公平轮转+有界aging，memory与条目数双cap。排队/公平策略可以调参，但不得重新排序source apply或让未验数据成功。

- 排队不能持ViewMu/WriterGate/新context链/部分physical reservation；完整grant以后才进行I/O。需要增加需求时退出到安全边界、归还**已证明**未使用部分再排队，不能握住两个卷之一等另一个。
- 长扫描按record/chunk/pass边界让出CPU/I/O配额，但仍保留原view/reservation；不从“yield”产生新的当前authority。允许普通读与至少一个验证、多个COW后台构建有配置支持；不以把W或C固定为1证明总体资源安全。
- `BUSY_RESOURCE`、`QUOTA_EXHAUSTED`、`RETENTION_BLOCKED`、`PREPARE_STALE`、`RECOVERY_REQUIRED`和`INTEGRITY_ERROR`分开；都不是MISS或无历史。
- 不能为抢额度取消/强闭别人的旧view/SQL/Book任务、调整无关进程优先级、借其lock/FD。其他任务负载进入base/external-pressure观测，不取代归属账。
- 队列等待deadline可撤回尚未ACTIVE的请求；ACTIVE取消走drain/retained。worker失联、close异常、kernel阻塞时承认资源不可用，不用timeout/signal或换numeric FD制造空闲。

## 10. 每卷physical admission与Q5恢复credit

对每个真实卷v分别检查（同卷两copy只记同一卷，但两份bytes相加）：

```text
Charged_v = live_reachable_v + old_reachable_v + provenance_v
            + retained_artifacts_v + active_staging_v + source_DB_and_images_v
Grant_v   = not_yet_allocated_reservations_v + protected_finalization_v
Charged_v + Grant_v <= managed_quota_v
observed_allocatable_v - new_backing_need_v >= minFree_v + other_required_margin_v
```

第一式按真实文件/对象唯一归属去重，不在current与old引用处重复计同一文件；硬链接计单physical对象但所有链接存活都挡释放。第二式只计尚未分配的grant，避免物理文件已分配又完整再加一次。读权限、hardlink/COW/压缩的实际规则须平台适配器证明；无法解释的extent共享就取保守最坏分配。

Q5 credit至少覆盖：`max(extra(T_PREP), extra(T_FINAL), extra(T_ABORT), extra(recovery_finalize), extra(normal_clean_close)) + journal_peak + metadata/barrier_margin`，不是五次事务同时峰值相加，也不是把witness文件当前1MiB当未来journal保证。[S7]一连接/当前文件限制不证明这些extra已知。

profile中的普通reserve文件/预置page是**逻辑或弱backing**，不能证明他人不会抢占卷空闲。没有可证明的allocator/文件系统reservation合同，只能声明“额度内仍可能ENOSPC，保留authority/pending且不重放”，不能承诺满盘必能自动完成。reserved credit不得给普通builder，释放它也可能需要barrier；失败保留Q5状态。

### 有限空间与全部历史保留并不矛盾的准确边界

分层解决的是寻址/验证窗口，不把无限历史塞入有限磁盘。系统只接受能为**全体可达原始历史+索引+共存旧版本+本次最大增量**取得额度的新变更；不足即背压/拒绝新增归档，不删旧行、不只保留摘要、不“滚动清空epoch”、不把旧provenance复活成authority。普通业务是否还能进行按各自实际增长/安全门禁判断，不自动释放最后一份历史。

Q7未许可前，即使旧view内存回收，旧root/pages及其可达历史仍保留。相同原始对象可由多个root引用而只物理存一份；不同COW index版本则分别占空间。长期版本/失败产物累积最终可能耗尽quota，这是可见、可解释的 `RETENTION_BLOCKED`，不是隐藏泄漏、更不是自动GC授权。扩容/明确增加已审profile或Q7另审的非破坏回收是后续选择，本稿不执行。

## 11. 参数化总式与一个可配置profile草案

### 11.1 全进程总式

设Q/V/B/I是**独立**query、validator、builder、import job集合；builder内部validator不另入V。R是已经从上述集合移出的其他未结清owner；若worker尚可能运行，其worker槽仍占用。每个job只出现在一个资源分类中：

```text
F_granted <= F_base + F_contexts_unique + F_views_extra
             + ΣQ F_query + ΣV F_verify + ΣB F_build + ΣI F_import
             + F_retained_other + F_protected_finalization
M_granted <= M_base + M_contexts + M_views
             + ΣQ M_query + ΣV M_verify + ΣB M_build + ΣI M_import
             + M_retained_other + M_protected_finalization
D_granted[v] = 第10节按对象唯一集合的Charged_v + Grant_v
```

这里是**admission ceiling**，不是实际峰值测量；F_base含原SQL，新增preview SQL须加在各job外部项，不能漏计或重复计。存量不明时不能凭这张公式输出一个精确全进程数字。

### 11.2 Profile `q4-balanced-proposal-1`（未实施/未验）

以下都是**可配置proposal值**，来源标注是设计依据，不是测量成功。其用途是让reviewer能检查“如何配置”，不是当前机器可签发的默认profile。

| 参数 | proposal | 来源/有效前提 |
|---|---:|---|
| global unique rows / raw archive bytes | 1,048,576 / 1GiB | 设计容量，分别为旧累计4倍/16倍；不是把旧loader直接换常量 |
| generations / epochs | 128 / 64 | 多层树；每epoch仍遵守Q1单epoch上限，global不重置 |
| principal rows[5] | 各262144 | 设计策略，可再配置；旧导入仍先满足旧合法域 |
| lane ceilings[7] / total E | 每lane1,048,576 / 3,145,728 | 每lane各限+E=N+2O关系必须同时成立 |
| reachable unique objects / physical per copy | 1,048,576 / 16GiB | union及copy规则；小对象/层深/单shard不变；不保证所有cap能同时填满 |
| staged+failed非authority objects / 全部physical file instances | 合计524288 / 3,200,000 | 新草稿、stale/失败对象共享同一池；已可达对象在上行，不重复计；2*(1048576+524288)+8192+4096(control)=3,158,016≤3,200,000。实际额外原件/第三地点文件还要另记，超额不准入 |
| global scratch logical / objects | 48GiB / 8192 | 包括B/A与retained scratch；新copy对象另入per-copy physical cap |
| per-volume managed cap / minFree | 128GiB / 8GiB | 都是proposal；卷映射/实际free/外部负载尚未知，不合条件不准入 |
| concurrent query / standalone verify / COW build / import | 8 / 1 / 2 / 1 | 全进程角色槽；同store IMPORT维护条件不改，其他store可并发 |
| workers per verifier / merge fan-in | 2 / 8 | 不是禁并发；多job仍各有2worker，需要全部原子预留 |
| live/leased/候选 view slots / context groups | 32 / 4 | 包括待发布目的slot；context group含两copy，H不是view数 |
| query result rows / aggregate raw result bytes | 64 / 1MiB | 一页窗口，不是业务总行上限；序列化副本另计1MiB |
| small-object slots / chunk | 30 / 64KiB | 三路径各8+6小对象；实际占用不得突破解码arena |
| s_mem / s_disk / run header | 256B / 256B / 64KiB | 未来完整locator临时codec预算proposal；现有200/232B非此格式证明 |
| per-operation query FD / memory | 8 + 显式extra / 16MiB | 无预取/spill；解码、ledger、stack须在以下预算证明 |
| per-verifier core FD / memory / scratch | 48 / 64MiB / 2GiB | F_control=2，2worker×17=34，aux≤12；memory为受限arena设计额度 |
| per-builder core FD / memory | 64 / 128MiB | 含48FD/64MiB子验证，另pair8、image4、control4；新preview SQL另算 |
| per-import core FD / memory / scratch | 272 / 256MiB / 3GiB | J=1时202+48+aux≤22；legacy+caller scratch≤1GiB再加新验证2GiB；legacy/aux memory待证明 |
| each B or A image cap | 2GiB | 两像各自满足；每builder/import至少4GiB另加mailbox/sidecar实际需求；不计作2GiB总额 |
| preview SQL extra per B/I | 32FD / 128MiB | 三个并发owner各计；是待适配器证明的proposal，不是SQLite事实 |
| F_base / M_base provision | 128FD / 512MiB | 未证明；真实DB/VFS/其他业务/Go runtime必须纳入，不能默认满足 |
| context upper / view memory | 每group≤16FD、1MiB / 每view≤1MiB | 示例A≤6祖先/copy及Windows额外2lease；Q3适配器未证明，超出需调整 |
| retained backlog threshold | 512FD / 512MiB / 16GiB scratch | 仍在全部global cap内；停止后续准入，不抹掉超阈值既有责任 |
| protected finalization（每B/I owner） | 8FD / 32MiB + 各卷J_witness+growth+64MiB | 并行2B+1I先保留3份；同store提交串行不表示其他store或未使用credit免费；SQL/真实journal及metadata需求不得省略 |
| process FD / accounted memory envelope | 2048 / 4GiB | proposal准入上界，**不是2048 FD/RSS已满足** |
| queued descriptions | ≤64，合计≤4MiB | 独立计入base/coordinator memory，不持IO/gate |
| operation cooperative deadline | 可配置，示例3600秒 | 不是完成时长承诺，超时不释放未知资源；finalization责任独立保留 |

例子中的maxScratchBytes、maxTaskFDs、maxResidentBytes等若映射Q1已定义caps必须逐项一致；本地新增并发/队列/每lane/保留阈值不能默默加到旧canonical Policy。最终实现需把完整执行envelope与既有policy/root/plan关联、规定重启后一致加载方式；字段/版本如何注册交Q1/Q5接口复审，未解决前不可把此profile签成产品许可。

### 11.3 可检查的算术，不是可执行结论

- query raw窗口：`30*65536+524288+65536+2*65536+8193+2*1048576 = 4,792,321 B`。再加≤4MiB decode arena及≤512KiB ledger/stack仍小于16MiB **设计额度**。必须实现相应allocator容量检查；普通Go decode不因此天然有4MiB上界。
- N=1,048,576全outbox时E=3,145,728；s=256给S=805,306,368B=768MiB。G≤128给K0≤640，fan-in8的inputs+outputs≤720。`2*S+720*64KiB+2*2*36MiB+16MiB(metadata)=1,825,570,816 B=1741MiB <2GiB`。前提是受审pass release与run/header布局成立；这是scratch logical包络，不是allocated/RSS。
- 同时8读、1独立verify、2builders、1import、4context并保留上述backlog，用profile核心FD：`128+4*16+8*8+48+2*64+272+512+3*8+3*32 = 1336`，低于proposal 2048。它**依赖**base≤128、preview SQL≤32/owner、import J=1及各aux成立；不是当前进程实际FD证明。J=2或caller多保留一个pair就按公式增加，不硬塞272。
- 同组合memory按proposal上界：`512+4*1+32*1+8*16+64+2*128+256+3*128+512+3*32 = 2244MiB`，低于4GiB设计envelope；allocator/GC/stack/pool/调用者遗漏为0的假设不允许。实际RSS还依赖以下OPEN项，不能用2244MiB称已经通过RSS指标。
- 同组合纯新验证scratch≤8GiB，另legacy≤1GiB、三个owner各B+A≤4GiB计12GiB、retained16GiB，合计≤37GiB<48GiB，余量给受控metadata/已明列extra。若mailbox/sidecar/actual journal等不在余量内或单卷已满，应拒绝/重新配置，不截短原件。两copy的16GiB/侧及base源文件另外在卷总式累计；这里不证明128GiB卷配额已获实际backing。

CPU/吞吐/时延没有从上式推导；大规模全扫描会更慢。该profile保留8读+2后台build+验证的并发能力，但能否在指定主机资源内支持仍需来源契约与真实验收。

## 12. 不能省略的 OPEN / 实施阻断

| 项目 | 仍缺什么 | 本稿处理 |
|---|---|---|
| Q3平台安全/稳定读取 | 精确ancestor数量、Linux/macOS/Windows句柄/lease语义、关闭异常、ABI/FS限制 | F_context/F_extra参数化；没证明不能把16/8当适用所有平台 |
| Q5 source快照/发布 | 所有mutator统一gate/sourceMutationSeq、B/A精确物理像、finalization/sidecar-free恢复 | 未实现不启在线COW；不让预算替代两像协议 |
| SQLite/VFS F_base/M_base | SQL pool连接数≠OS FD数；journal/WAL/SHM/临时排序/cache、preview库、raw image重复开关 | [S7] SetMaxOpenConns(1)只是连接限制；列额外项待真实路径证明，未知不填1/0 |
| Go/allocator/RSS | decode额外分配、goroutine stack、GC待回收、pool capacity、caller结果生命周期、OS页缓存 | 2244MiB只是accounted设计之和；真正RSS/heap上界未证。要有有界arena/归属转移与进程base证明，不能clear即减账 |
| legacy非流式路径 | map/repack/caller持有全量的实际分支峰值 | 只已核流式入口可用202/348/522；其余保留参数，不能用最小路径替代 |
| 新scratch布局/排序器 | s=256、header、manifest数、7lane互独及逐条回读 | 待实现/源码审；不能把现有projection字段重解释为已验证RowRef |
| physical backing与共机 | 每卷COW/稀疏/metadata、其他writer抢空间、真实reserve能力 | 没强allocator只承诺失败保留，不承诺满盘恢复成功；不能抢原Book资源 |
| 统一policy/恢复加载 | 全profile字段/版本绑定、ledger持久恢复、Q7可删集合 | 不改现有格式；产品实施前需接口review；可达历史一律不自动删 |

### 已有约23MiB观测的边界

[W6 §11.1] 是2026-12-27 16:58:27.399210–16:58:36.451647 +08:00，原Book第四批native producer的10个离散样本：VmRSS最大24,092,672B（22.9765625MiB），VmHWM25,010,176B（23.8515625MiB），FD目录项24–29且一个样本metadata ENOENT，结论 `ACCEPTED_LIMITED_TEN_SAMPLES_WITH_PARTIAL`。报告引用hash `f19200b38e1d50e1462dfdc243907c4feda6d5e58b17905ba3ec8ca6d8b91b29` 来自已发布账本，**本轮没有重新读取远端或重验该运行**。

该进程同进程调用原生API，不是CLI/Server，也不是未来W7；没涵盖160pins导入、七lane新codec、全扫描COW/并发旧views/失败retained峰值。不能把23MiB填进M_base/M_import，不能据此称64FD、4GiB profile或总磁盘配额满足。

## 13. 分阶段真实验收计划（未来另审/另许，本轮未执行）

1. **契约/源码阶段**：Halley按本稿所有权表逐项审；冻结Q1/Q3/Q5接口和profile映射。对实际allocator/SQLite/legacy caller给逐项有限源界；未知项保持BLOCKED，不先制造数字PASS。
2. **正常查询与全扫描阶段**：在自有固定新源、精确source/boot/permit下，记录实际owner-ledger及外部FD/memory/卷占用；覆盖HIT/MISS/跨页/七lane/超过旧累计的unique history；逐行源↔索引比对完成，不只对count/hash。
3. **迁移与并发阶段**：合法最大旧selected范围的160pins峰值，B/A+new copies共存；后台至少2个COW与普通读取/写入、旧view跨publish。观察峰值应对照同时间owner集合，不把各时间最小值拼成一个总体预算；允许stale分支且不重派。
4. **资源耗尽/晚失败阶段**：后续独立计划规定本任务私有配额/存储故障与可恢复边界，覆盖reserve不足、per-volume ENOSPC、Close/SQL/join不明及晚取消；确认额度保留、正常其他owner不被干预、pending不重放、无自动删历史。不得向无关PID发信号或占用活跃Book锁。
5. **恢复与发布阶段**：真父wait/真实join、Q5 B/A决议、原件完整保留、恢复ledger重建；compare allocated/logical/RSS口径，审明确profile是否可启用。通过某profile的有限负载不推出所有平台/无限历史通过，更不关闭其他W7项。

不写测试用例、不在本文生成许可或执行命令。任何profile采用、源码实施、真实验收、提交/推送均是后续主owner分别批准的阶段。

## 14. 固定引用与本轮差异边界

本稿新增Q4预算/所有权/调度候选；未修改下列来源，未改变其状态。文件hash仅固定本轮所读字节，不声称全文实现已经验收。行号/章节引用以这些字节为准。

| ID | 本地源路径 | 字节 | SHA256 |
|---|---|---:|---|
| Q12 | `docs/architecture/2026-12-27-clipboard-hierarchical-protocol-candidate.md` | 50316 | `7d13a3bdcf50deadd13a677e53f07e40a3e63ea5ffda13436245ec4528a21cdd` |
| Q3 | `docs/architecture/2026-12-27-clipboard-stable-read-protocol-candidate.md` | 44741 | `62a5538b0639e81c43f94dbcae3674516b6d5d6bc2dd4c923c9a20c0a35c5266` |
| Q5 | `docs/architecture/2026-12-27-clipboard-root-commit-recovery-candidate.md` | 49000 | `a079a49263199e5e91c1abc0a102a8d461f075e40c81b7a9e105243ea4ddb4dd` |
| W6 | `docs/remote/2026-12-27-w6-resource-accounting.md` | 33326 | `5d8ef5636ae98c20379d005afa8e2298b2af71d3f7041f818f653f87226e46bb` |
| S1 | `internal/adapters/networkidentity/clipboard_runtime_streaming_generation.go` | 7006 | `7bd69307da74d23b315d352c9200bc379da38ad670324b98974b5e9f3ee64109` |
| S2 | `internal/adapters/networkidentity/clipboard_runtime_generation_runs.go` | 8533 | `d3b229311e3eb66b40d56f7f450aba563d2af752d3e86b124ae852c326d9c86c` |
| S3 | `internal/adapters/networkidentity/clipboard_runtime_disk_index.go` | 12707 | `37498fc9b9b5ae1181721c114d43c3dbe0be8bd74408d6d22d103424e45e3f4b` |
| S4 | `internal/adapters/networkidentity/clipboard_segment_index.go` | 7166 | `4af1b0d37028766cab657da0c7613f4448af7604a99d26a77d70ebdc2e6d734e` |
| S5 | `internal/adapters/networkidentity/clipboard_segment_append_log.go` | 8365 | `ac669e690f36cfd2dfa1cc63620ea1f34a873560187a572a2107888d9f5e6260` |
| S6 | `internal/adapters/networkidentity/clipboard_history_index.go` | 8800 | `d1c323af9bd6351b77f4e7b040d8d857d879d3cc10b640ac7bb13415f17b50b6` |
| S7 | `internal/adapters/networkidentity/backup_witness.go` | 17302 | `4d4234b14d52cac05e43220c9e7b28ef1e26f960d69d2f3fb8dff8ef2d16237f` |
| S8 | `internal/adapters/networkidentity/backup_witness_runtime.go` | 8374 | `705a5b7afb8a8177a914afdee5126cb1953d19814db81186a81cc2f1d2322f31` |
| S9 | `internal/adapters/networkidentity/identity_writer.go` | 9882 | `a582b67e8d6179ba45a7228b1cd08be65bbd0ac45743fc54607ad8691b16fc12` |

取证仅限定小文件本地读取/静态算术；未读取活跃Book root、数据库、私钥或任何远端路径。Q1/Q2/Q3/Q5发布状态依据既有本地交付记录定位，原始取证阶段未运行Git或重新联网确认发布。


## 2026-12-28 Q7联合候选接点（仅设计，未实施）

本文件§2.2、§3、§8–10涉及Q7保留/备份的接点，按[Q7联合修订候选](2026-12-28-clipboard-retention-joint-amendment.md)§1–7及其精确字段/状态约束在设计层整合。联合规范§2、§6补充hold/transfer/UNKNOWN、控制页、双head、AnchorCAS、namespace及备份/恢复资源的完整分账。原Reservation字段和七lane不变；未知或未支持资源不能计零，平台未验证不获得执行准入。

本接点不追溯修改原候选/旧审查，不改变无关协议；仅覆盖上述列定交集。联合候选v2的有限SOURCE_ONLY_PASS不等于产品实现或新格式注册，CODEC/TRUST、INTEGRATION、PLATFORM/BUDGET、支持制品及真实运行门禁均另验，未授权迁移、备份/恢复、GC或任何删除。
