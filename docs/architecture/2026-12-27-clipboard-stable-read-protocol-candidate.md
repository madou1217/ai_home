# W7 Q3 稳定读取协议候选 v1

- Design owner：Arendt；实际 thread `01a2b222-3d46-7ab1-be02-899c081b6c5b`；冻结时间 `2026-12-27T16:26:08.175311+08:00`。
- **PROPOSED / SOURCE_ONLY / 经Dirac有限独审，可作候选存档 / 未实施、不可执行。** 本文不是Q3已关闭、释放旧pins许可、格式注册、迁移许可或W6/W7通过。
- 原始设计阶段仅新增候选；本次仅存档设计文档，不改产品、ADR、protocol v2或其他原件，不新增测试、不运行候选/旧binary/远端/迁移。
- 适配`protocol-candidate-v2.md`的`w7-pc1`候选引用、七lane、页区间、RowRef及F0–F5；**不新增/改写其线格式字段**。以下RootView、token、锁名、错误名均为进程内设计术语，不是现有API或正式DDL。
- Q4预算、Q5跨库提交/恢复、Q6旧版拒绝仍OPEN。提出一个有明确实现接口的Q3候选，同时把现有适配器不能证明的点明确留下；不靠增加64FD口号或关闭合法业务并发“证明”成立。

- 存档来源：`.test-artifacts/w7-archive-design-20261227/stable-read-q3-candidate-v1.md`，44,268 B，SHA256 `0842f817eb62d7de61656ce5333014112ba87db97e891febadcaec037e3a3415`。实际独立reviewer为Dirac / `01a2b21a-9286-7862-a310-3bda28474d39`；源码设计审查SHA256 `318cc3d6d8ef84ab40a0939719125d6a8f600846f0953e557afee8a2643220dc`。只批准PROPOSED/SOURCE_ONLY存档，不关闭Q3或其他实施门禁。

## 1. 固定依据与实际源码核对

当前HEAD记录`5e9e1ea57b9ce8819f6f4e1aa60f2dd32bb89f69`；本轮33份所引源码全部与固定`d7f4e5f14d0b6b76cc9444d70d35f4a4549b39b8`逐字节相同，完整SHA在末尾。这里确认的是这些文件的当前字节，不代表已审所有运行版本/平台。

| 已有事实与行号（短名在networkidentity） | Q3复用/缺口 |
|---|---|
| `clipboard_external_archive.go:83–122`，`clipboard_history_segments.go:278–293` | 已有副本目录身份、相互物理祖先拒绝与lease；但采用路径反查，不是新页全链句柄相对寻址实现 |
| `clipboard_external_archive_file_other.go:25–39` | Darwin/Linux当前读句柄有O_RDONLY/O_NOFOLLOW/O_NONBLOCK/O_CLOEXEC，保护最后分量；不等于已保护所有中间路径分量 |
| `clipboard_external_archive_file_windows.go:46–59`，`privacy_windows.go:79–129` | 当前绝对CreateFile、OPEN_REPARSE_POINT及同handle身份/DACL/链接检查；读句柄允许FILE_SHARE_WRITE，不能称排除并发写；中间父链仍需新适配 |
| `backup_privacy_linux.go:13–34`，`backup_privacy_darwin.go:18–40` | owner、单硬链接、ACL拒绝可复用；Unix权限/目录flock不能约束恶意同UID或特权写者 |
| `clipboard_external_archive.go:315–334,359–412` | 有界同FD、完整长度/额外EOF/摘要/前后身份，适合作为验证原语参考；不能把后续重新打开同path当成原FD |
| `clipboard_segment_authority.go:222–338` | 旧durable路径确实保留被同步的实际member FD，重新读取这些FD；`validatePinned:482–498`再检查身份。新设计必须替代这个具体保证，而不是只删切片 |
| `clipboard_segment_append_log.go:21,259–267` | 每副本跨成员总pins最多80；旧导入预算仍可能160个，不能拿新读窗口预算掩盖 |
| `clipboard_runtime_disk_index.go:28–87,89–121` | 进程私有runtime索引持一个spool，读每个固定record核偏移绑定tag；不把它持久化为新的page信任源，也不复用其secret |
| `identity_writer.go:30–71,73–124,205–229`，`store.go:462–518` | 已有writer gate、poisoned、Close排读者；适合增加进程内发布协调，但现有代码尚没有RootView/epoch lease |
| `lease_unix.go:11–25`；`lease_windows.go:12–39` | Unix lease是目录FD的flock；Windows lease是owner.lock句柄，**不是目录句柄**。新RootContext在Windows须另持真实目录handle |
| `backup_witness_windows.go:9–11`，`clipboard_external_archive.go:127–145` | Windows目录掉电耐久目前明确未证明；Q3只读验证不能替Q5签发布耐久 |

`backup_checkpoint.go:196–214`的sameBackupFile是regular + SameFile + size + mtime，不包括“证明期间从未改过”。本候选可以增加同handle类型/链接/权限/身份核验，但绝不把首尾相同当无ABA证明。

### 1.1 承接的协议版本（不是自动升格）

- protocol v2 §§3.2/4.3/4.4：引用有kind、objectDigest、byteLength；页与shard有binding/tree或lane/level/半开区间；root索引七lane不能缺省。
- §§7–8：每个新root首次成为权威前，必须完整F0–F5验证原行↔索引双射；新增root不能仅由局部读证明。
- §9：同操作内有界缓存可以保留已验bytes；不允许跨操作持久正/负缓存；两副本各实际读取；名字、immutable声明及首尾相等都不是证据。
- 已审protocol v2只是SOURCE_ONLY候选；本稿不能默认Q5/Q6实现已经存在。

## 2. 目标、信任前提与不可承诺项

### 2.1 要保持的安全性质

每次成功查询返回的是**一个明确已提交、已完整认证RootView的逻辑内容**。每个对结果有贡献的磁盘对象，都在本次操作实际打开的FD上读成完整受验证bytes；MISS来自该同一root中被完整覆盖、排序且真实校验的区间，不来自缺文件/IO错误。结果不得混合新旧root、另一lane、另一副本或provenance。

对会影响业务写入/重放防护的查询，还必须在使用结果的writer事务中验证该RootView仍是当前生效历史；**旧root上的正确MISS不允许授权新root上的写入**。

### 2.2 对手与合作边界

| 边界 | 处理 |
|---|---|
| 正常并发业务、COW构建/新root发布 | 允许；读者持快照lease不长锁住发布。业务writer按已有gate串行，不因一次慢文件读取永久停全局 |
| 外部文件替换、软链/硬链、目录搬移、途中改字节 | 不信path/stat/名字；使用受控根句柄与每次完整bytes验证；发现不符立即ERROR，不改从别处读取 |
| 同UID写者不遵守flock | 目录锁不是防护证明；仍按敌对文件输入处理。实际权限无法阻止的操作不被写成不可能 |
| 特权/内核/存储驱动伪造handle/内存，进程私有状态被改 | 超出本协议信任基础；不能用普通文件API给出抵抗此类对手的证明 |
| 整个source+witness+配置在重启前一起回滚 | 本稿没有独立持久防回滚根；必须由Q5/Q6的真实独立witness/恢复政策决定，不能靠旧hash或新内存UUID解决 |

只复用既有内容摘要与private scratch原语；本文不研究密码弱点、攻击算法或强度。

### 2.3 绝不把以下两件事混在一起

- 可以保证的**内容性质（待实现验证）**：消费的bytes与受信root引用一致，且业务使用时root资格正确。
- 无法从有限首尾观察保证的**历史性质**：文件或路径在两次stat之间从未A→B→A，或远端/同UID从未碰过文件。

如果文件途中变动但最终读取序列确实就是完整期望bytes，查询最多证明期望bytes；不能附带“未发生替换”声明。若验收要求检测任意瞬时替换事件而不仅是内容/authority正确性，本候选不满足，标为OPEN，不靠inotify/FSEvents/USN的无事件记录代替。

## 3. 进程内对象与可检查的状态图

以下都是拟新增的内部抽象，不是已写产品代码。

### 3.1 OwnedStore与StorageContext

- **OwnedStore**：现有安装lease、独立witness lease、source writer gate的唯一真实owner。只它可发布当前RootView；不由目录轮询或页文件mtime更新root。
- **StorageContext**：`(copy ID, role, approved path text, volume identity, pinned root directory identity, actual root handle, namespace profile)`；两副本分别建立、分别持有。Windows另记owner.lock与真实root handle，不能混成一个FD。
- 受准入的路径与copy-ID映射只来自已批准本地配置并与Root.copies相等；对象内容不能自选路径。新CopySet必须先建完整新StorageContexts再提交，旧context保留至最后一个读lease结束。此流程需Q5，不在普通读中偷偷换路径。
- Context持有足以安全到达根的祖先/固定边界句柄或等价平台能力，数量计入Q4；不持有所有数据页。其目录身份与权限失败会poison对应view，不用新路径“补一个根”。

### 3.2 CertifiedRootView

字段为内存记录：`owner incarnation, publicationSeq, historyEpoch, binding, rootRef, copiesRef, policyRef, originRef, storageContexts, admissionCertificate, leaseCount, state`。

- `admissionCertificate`仅指本进程真实完成F0–F5且Q5明确提交/恢复后建立的事实记录，绑定全部上述引用；不是磁盘上的`validated=true`、外部JSON或可迁移证书。
- 初次进程启动必须真实重做完整准入，不载入跨进程缓存来跳过；新root只能由授权发布路径建立新的certificate。
- `publicationSeq`是进程内不回退序号，每次合法authority发布递增；溢出前停发。`incarnation`由真实owner建立而非文件声称，防止把上进程token视作本进程token；不宣称提供跨重启防回滚。
- 旧view可在新view发布后仍被纯快照读者使用，但不能变成当前业务写入的history；不能由外部文件恢复它的current资格。

```text
OwnedStore: CLOSED -> ADMITTING -> READY -> PUBLISHING -> READY
                                \                 /
                                 -> POISONED/RECOVERY_REQUIRED
                                 -> CLOSING -> CLOSED

RootView: BUILT_UNTRUSTED -> FULLY_VALIDATED -> COMMITTED_CURRENT
                                         \-> not committed: no reads
COMMITTED_CURRENT --publish next--> RETAINED_SNAPSHOT
RETAINED_SNAPSHOT --leases==0--> QUIESCENT_RETAINED
(any live view) --anchor/integrity/close fault--> INVALID_FOR_NEW_RESULTS
```

`QUIESCENT_RETAINED`只是没有读lease，**不是删除许可**。Q7还未授权GC，源/前后像继续保留。

### 3.3 每操作ReadOperation

```text
NEW -> BUDGET_RESERVED -> VIEW_LEASED -> ROOT_PAIR_VERIFIED
    -> PATHS_AND_SHARDS_VERIFIED -> ROWS_VERIFIED / VERIFIED_MISS
    -> ALL_LOCAL_IO_CLOSED -> SEALED -> RETURNED
any stage -> ERROR/CANCELLED -> CLOSING -> RELEASED
close/IO ownership uncertain -> FAILED_OWNER_RETAINED (not SEALED)
```

- `SEALED`前所有业务可见结果是tentative；不把未经完整digest/EOF证明的部分记录流给客户端当成功。
- `FAILED_OWNER_RETAINED`不以“达到timeout”强制遗弃未知FD/lease；实际关闭/责任明确前不归还该预算。只在安全状态阻断相关新准入，不假装已释放资源。
- 保存错误分类和哪个copy/ref/阶段失败；不得将ERROR/CONFLICT/CANCELLED变成MISS。

## 4. 锁/所有权图与正常并发

### 4.1 锁职责

| 锁或token | owner/范围 | 持有多久 | 不用于证明什么 |
|---|---|---|---|
| 现有安装/独立witness OS lease | OwnedStore | 原进程/维护责任期间 | 不是抵抗同UID绕锁的隔离，也不是全量页内容锁 |
| StorageContext根/必要祖先句柄及合作lease | OwnedStore/context | 存在相关view/操作引用期间 | 不永久打开所有页，不说明磁盘故障域独立 |
| `WriterGate` | 沿用现有runtimeWriter唯一写owner | source/witness业务事务和发布线性化必要窗口 | 不包住普通分页/文件IO全流程 |
| `ViewMu` | 内存coordinator | 只捕获/引用计数/发布指针/Seal检查的短临界区 | 不在持有时做磁盘IO或等待预算 |
| RootReadLease | 单ReadOperation | 该操作开始至结果Seal/错误关闭 | epoch快照与存活引用，不阻止新root COW发布 |
| PerOperationBudget | 单操作 | 实际FD/内存获得到真实关闭/释放 | 超时不自动把未知FD从账中抹掉 |

锁序约束：需要两个内存写临界区时只许`WriterGate -> ViewMu`；读者只拿ViewMu后立即释放，**不得持ViewMu再等待WriterGate、IO、OS lease或预算**。新StorageContext先在独立构建阶段按copy ID确定顺序建立；不可持全局ViewMu遍历祖先/文件系统。

### 4.2 Publish与读者的交错

1. owner在无全局读锁下构建候选并完整验证；不是用当前查询的缓存代替F0–F5。
2. 发布涉及source/witness一致性时用现有WriterGate协调Q5事务；持久结果未知时不安装新current、不接受业务写。
3. 仅在Q5报告明确可准入后，短持ViewMu安装新的CertifiedRootView，publicationSeq递增；旧view转snapshot且已有lease保留。
4. 当前读者继续对旧view读其固定refs；合法新root发布不把它误报为hostile ABA。新操作获得新current。
5. 内存发布与持久可准入之间的缝隙必须由Q5保证不可见（PUBLISHING时BeginRead/业务提交排队或明确返回BUSY）；这不是已实现事实。

普通业务可以继续并发，不为了Q3锁死所有页或停掉所有业务。长验证采用固定source snapshot/预测像、提交时CAS的具体做法仍属Q5；CAS冲突就拒绝本候选提交，不回放业务。初次旧v10迁移按原ADR的独立停写维护授权处理，不能把这唯一维护阶段推广成所有查询的前提。

## 5. BeginRead：先得到真实root，而不是信文件名字

步骤编号供实现审查/后续真实验收逐项定位。

**R0 输入/预算。** 明确本操作是SNAPSHOT_QUERY还是CURRENT_BUSINESS_USE；验证lane/key/range/limit的原协议类型，先申请Q4允许的并发操作/内存/FD预算。没有已填profile就无执行准入。禁止caller直接传任意路径/期望摘要。

**R1 捕获view。** 短持ViewMu，要求owner READY且未poison/closing；从唯一current pointer取得完整view并增加RootReadLease，记录incarnation+publicationSeq。view来源必须是本进程准入certificate，而非磁盘最新root。之后释放ViewMu。

**R2 绑定环境。** 对两个StorageContext的真实handle核身份/namespace profile和权限，确认与已批准path/copy ID映射相符且互不重叠；校验root、copy-set和policy引用与captured view一致。与动态source/witness接触只能通过其真实owner，不跨线程独立重开活跃SQLite文件。

**R3 双侧实际根读取。** 用第6节ReadObjectPair分别真实打开captured rootRef（不是按“current文件”再选root），完整验证两份bytes、root header、historyEpoch、origin/copies/policy和七lane。所需copy-set/policy同样逐次双侧读，验证实际映射/值。origin引用须等于certificate的已验来源；查询需要原来源内容时再按引用实读，不能从provenance替代authority。

**R4 初次/新root全认证限制。** R3的根字节验证只绑定本次读取；它不能生成certificate。尚未F0–F5完整认证并明确提交的root即使格式/digest都正确也拒绝查询。所有root切换、重新进程启动都通过独立全准入路径，不把一次点查询升级为全root证明。

R2中合法业务可能推进动态witness revision或source checkpoint而不改历史root：不能机械要求所有业务期间这些值保持起始相同。纯snapshot查询绑定历史view；涉及source的结果在第8节通过当前WriterGate重新检验。F0–F5迁移/提交要求的精确前后像不被此规则削弱，交给Q5。

## 6. ReadObjectPair：每次打开的可检验契约

### 6.1 预先建立的预期

输入只能是`(RootReadLease, trusted-parent-ref, expected kind, expected header constraints)`。ref的kind/byteLength/objectDigest来自已认证父bytes或根锚，先检查kind枚举、D溢出、类型上限和调用位置。相对路径只由该ref派生：`objects/<kind>/<digest前2>/<digest>.obj`；禁止未知路径、绝对路径、`..`、替代copy、ADS/设备名或自由大小写规范化。

### 6.2 两份真实打开与预读检查

对primary和replica各做：

1. 从该copy的**被持有根目录handle**逐个固定路径分量打开目录；每一步不跟随link/reparse/magic-link，不允许未准入mount/namespace跳转。持有本次中间目录handle到文件验证与命名反查结束。
2. 在父handle下打开只读regular文件，先对**实际FD**做type/owner/ACL/linkcount/identity检查，再读内容；不读未知类型或超限文件后才拒绝。
3. `fstat.size`必须等于ref.byteLength并在kind cap内；pipe/FIFO/device/socket/directory均拒绝。判断大小不能只看上次缓存stat。
4. 得到本次FileIdentity与父目录下无跟随命名对象身份；同一次打开范围内应一致。跨copy还要拒绝相同实际文件ID/硬链接或同一目录对象别名，不能只比较UUID/path字符串。
5. 文件身份仅作当前已持有handle的绑定，不将(dev,ino)/(volume,fileID)存成跨重启永久防ABA依据。

### 6.3 完整字节、EOF、header、区间

- 在这两个本次实际FD上从offset0分别读足expected byteLength；两个独立计数器/摘要按protocol v2的既有对象域计算。禁止读一份然后把结果填进另一份记录。
- bounded chunk成对比较**实际完整bytes**；必须两份都匹配同一ref的完整摘要和长度。分块边界可以不同，比较的是拼接字节，不是每次read返回长度。
- 在expectedLength位置做额外一字节读取，必须真实EOF；随后前后fstat/权限/链接检查一致，并沿保留的目录handle链逐级复核父→子命名身份及根→批准路径映射，不只检查最后文件。该复核是采样绑定，不证明两次观察间无搬移/ABA。短读、增长、异常、未知EOF或任一侧未验均ERROR。
- 普通页≤64KiB可以保留一份已比较bytes；shard≤16MiB采用受限流式parser，最多保留本次limit允许的tentative RowRefs。parser先严格限长/嵌套/字段，不因payload自报数值扩大分配。legacy manifest可到512KiB，不能错用64KiB页预算。
- 完整bytes验证后才信header：format/kind、binding、tree或lane、level、expected [lower,upper)、records/entries个数、canonical字段/LF、类型边界、排序与重复全检。header约束来自父，不能由child自报覆盖。
- 不用已核FD再次seek/read产生的**未重新验证**bytes；结果只由此次验证期间保存在私有内存的bytes/受限tentative数据形成。若必须再次读取完整对象，作为另一次ReadObjectPair重新验证。
- EOF+摘要通过不是“物理文件在某时刻原子快照”的声明；敌对并发文件修改不能影响已保留的经过验证内容。

### 6.4 关闭与结果发布

每个新增文件/目录handle反向关闭：先把同一责任记录从OPEN转入CLOSING，再尝试一次Close；不得在调用前抹掉责任。明确成功才标CLOSED并归还预算；未知close转入CLOSE_UNCERTAIN并保留owner、对象身份与预算，不以原数字FD再次Close（数字可能已被复用）。错误累加，清理其他已知handle，最终结果不能SEALED。StorageContext根句柄是借用的，不随单个对象关闭；PerOperation的临时FD都应在操作完成前实际关闭。

缺primary/replica、身份或digest错：**无自动另一副本降级、无inline repair、无追新root、无重试猜路径**。可产生可读诊断并保持实际owner；修复/重试是另外授权动作。

## 7. 路由、HIT、MISS与分页完整性

### 7.1 逐层路由不是只验目标record

1. 从R3验证的root取得固定lane/tree入口。读父页完整bytes；核全部children上界严格递增、首尾与父区间一致、相邻边界连续覆盖、level严格递减。
2. 点查询只选唯一包含key的子区间；把父推导出的expected kind/binding/tree或lane/level/lower/upper传给下一次ReadObjectPair。不能先让child告诉自己“覆盖哪段”。
3. 完整F0–F5已为该root证明所有树合法和原行↔索引双射；本次仍实际验证所用route/shard。未认证root不能仅凭沿途页凑一个MISS。
4. Page点目录在叶端全枚举≤128 entries；authority/segments若期待某个应存在序号却无entry，是完整性ERROR，不解释为“历史从来没有”。
5. IndexPage到shard的expected header必须完全一致；shard顺序扫描所有record直至真实EOF，验证records、key/lane/tag/padding、严格排序、全部keys落区间，保留符合查询的受限结果。

### 7.2 HIT要回到完整原行

- RowRef只定位**当前RootView.authority**：用generation点查unit，再查archive/manifest/segment ordinal，不读provenance或previous根当fallback。
- Unit的generation、epoch、archive、origin必须与父成员和certificate一致；前驱整链已在F1认证。点查询不递归重读G个旧unit来伪装有界调用。
- 从被验证的manifest/parts路由获取确切legacy-part ref；原part≤2MiB。对该part两侧完整验证，按真实LF边界扫描核offset为行首、length包含且仅包含该行LF、不跨part、不指向archive header；加法溢出先拒绝。
- 保存这次扫描得到的原行bytes，核rowDigest（原域、去一个LF）、旧canonical/字段合法域、计算lane/key与请求一致。aux-seq/page必须指回同一outbox行，核其seq/issuer；不能只拿96B投影替代原行。
- 仅第一legacy-part可能含archive header；出现时按原codec和已验legacySource校验，不能给每个part虚构新header。完整archive拼接/旧摘要/局部父项仍由F0–F5在root准入时验证，点读不宣称再次做了全archive扫描。
- 如果返回原始字段，使用本次已验原行；所有检查/关闭完成前只形成tentative HIT。

### 7.3 MISS与空集

只有以下条件全有，才能形成tentative VERIFIED_MISS：根有本进程有效全认证certificate；路由从全区间根无缺口地选到唯一叶；实际双侧shard完整通过验证且全枚举没有该key（或已认证显式空shard）。没有文件、少一lane、上界不覆盖、child不存在、读错/关闭错/timeout均ERROR。

因此“没有返回一行”不是MISS证明；`outboxHigh`/counts或一次二分邻居也不替代当前格式的完整目标shard扫描。可优化成其他证明结构是新候选，本稿不偷偷改变v2。

### 7.4 range/pagination

- 在一个RootReadLease里列出所有与请求半开区间相交的已验child区间；通过已验父栈按序继续到所有相交shard。跨页必须显式覆盖相邻边界，不用最后key推测中间没有被跳过。
- 每shard全读，输出可以只取limit项；如果尚未扫描完需要覆盖的区间，只能返回明确bounded page/continuation，不声称整区间无更多结果。
- aux-page采用v2既有issuer+seq字节序和逆序continuation，明确下界/上界包含性；disposition cursor保持其字节排序与另计数值max的区别，不自改比较器。
- 跨**多次请求**默认每次是新操作/新root；既有业务cursor不自动提供跨请求同root快照。若产品需要多请求固定snapshot，需额外有界session/retention协议与Q1/Q4审查，当前OPEN；不能无限持lease或把旧负缓存藏进cursor。

## 8. Seal：不能用过时负查询触发当前写入

### 8.1 SNAPSHOT_QUERY

所有本地对象IO关闭后，短持ViewMu核owner未poison/closing、lease与certificate仍有效，形成携带view身份的结果并释放操作lease。**快照选择的线性化点是R1捕获RootView；Seal只是结果可见前的最终资格检查。** R1之后（包括Seal之前）合法发布新root不抹掉这个指定历史快照的正确性；响应不得声称它就是Seal或发送完成瞬间的current root。

如果发现根context身份或未知持久锚变化，不得因缓存内容正确就继续发成功。响应序列化失败/部分发送不改写为完整成功。StorageContext可能仍服务其他view，不声称单个查询返回就关闭所有全局句柄。

### 8.2 CURRENT_BUSINESS_USE

- 查询先在writer gate外产生`candidate result + view token`；禁止结果先改source再验证epoch。业务入口仅接受本操作创建的进程内只读result handle，绑定规范query、view和已验结果，不接受调用方回填的HIT/MISS、token字段或跨进程旧结果作为授权。
- 在将要执行业务的**同一个**WriterGate/SQLite事务责任范围内，确认current pointer/incarnation/publicationSeq/historyEpoch/root/copies/policy仍匹配该token，certificate未失效、owner未poison/closing，source binding/动态witness状态与本次真实owner一致，且未处于pending/unknown。
- 若合法新root已发布：返回`ROOT_ADVANCED_CONFLICT`或在caller明确的只读重算预算内重新获取view；**不重放已经执行的业务动作、消息或旧批准**。不能拿旧MISS接受新写入。
- root发布也用同一WriterGate，确保“校验当前资格→业务写入使用”的区间不会被root切换插入。此处允许现有必要的writer串行；不要求把所有文件扫描放在锁内。
- 动态source业务变化由原事务/对账语义检查；只比较historyEpoch不是全部并发控制。Q5尚未提供该连接点的真实实现，**无此接口就不启用新reader服务写事务**。

## 9. ABA、替换与缓存的四个不同问题

| 场景 | 本候选依据 | 剩余限制 |
|---|---|---|
| 合作owner连续发布A→B→新A形式内容 | 每次新publicationSeq/epoch，不复活旧token；新root必须满足v2.previous/全认证/增量语义 | 重复逻辑root也不是旧publication身份；不能wrap计数 |
| hostile磁盘把current文件A→B→A | 不从current文件重选authority；捕获owner内存已提交rootRef，逐object期望来自它 | 不检测所有中间事件；被使用的bytes仍必须匹配受信ref |
| inode数字复用 | 根/当前路径handle存活期间按实际handle绑定；关闭重开必重新验bytes/身份，不靠裸inode缓存 | 没有通用跨重启FileID防回滚承诺 |
| 整个根路径被替换/搬走又回来 | 读从已授权原根handle出发，不跳到替身；命名反查发现分离即错误 | 不能从最终相等断言路径全过程未搬动；原handle与内容身份是本次依据 |
| 原进程内已验页bytes | 只在**同ReadOperation**、同ref+constraints内复用私有不可变bytes | RootView的全认证状态不是每key HIT/MISS缓存；新operation必须重新读所用对象 |
| 跨操作/跨进程缓存 | v1禁止复用页数据、stat、HIT/MISS、disk validation flag来替代实读 | 操作后清引用；异常未关闭记录不是可读缓存 |
| 双侧看似相同内容 | 两份各真实打开/验EOF/摘要，拒绝相同实际文件或root alias | 同盘/reflink仍共享物理风险，不宣称不同故障域 |

“原进程内certificate”是当前权威准入状态，不能被任意页或cache填入。实现必须把这条创建路径限制在F0–F5与Q5结果之后；否则整套负查询证明失效，独立评审应阻断。

## 10. 文件系统/平台适配器契约

### 10.1 统一的必需能力（拟建接口，不是现有函数已做到）

`OpenChildDirectoryNoRedirect(parentHandle, fixedComponent)`、`OpenChildRegularRead(parentHandle, fixedComponent)`、`StatActualHandle`、`StatNamedChildNoFollow`、`VolumeAndNamespaceIdentity`、`CloseOwnedOnce`。

- 只能处理单个已验证路径分量；不接受页内自由路径。
- 有明确regular/目录、owner/权限/ACL、单硬链/拒绝reparse、volume/mount越界策略。
- 整个对象路径的目录handle链在本次对象验证窗口内实际保留，反向close；检查父子命名链接不靠字符串prefix。
- 平台无法给出所需能力时`UNSUPPORTED_STABLE_READ_PROFILE`；不能回落到裸绝对路径open或关闭校验。

### 10.2 Linux

候选实现使用逐分量openat（O_DIRECTORY/NOFOLLOW/CLOEXEC；文件另O_RDONLY/NONBLOCK），复用现有同FDowner/ACL/link检查；已有最终分量open函数不能原样冒充全链实现。若采用openat2的beneath/no-symlink/no-magic-link/no-cross-mount能力，必须核固定内核和返回条件；不在这里宣布所有部署支持。

挂载身份必须在namespace profile明确：允许已准入本地挂载，禁止未经批准的目录内bind/mount跳转。仅st_dev相等不能总是识别所有mount alias；无可靠mount identity能力时，该严格profile为OPEN/不支持，而不是声称no-follow已覆盖挂载。目录flock只是合作owner锁，不停止同UID改文件。

### 10.3 macOS

候选使用逐分量openat与实际目录FD，最终regular文件同FD验证；复用Darwin ACL/单硬链检查。APFS大小写不敏感、reflink/快照及rename不由名字排除：配置路径保持原批准文本，实际对象身份以handle为准。卷/挂载越界与大小写别名需固定profile及真实验证；FSEvents或首尾stat不作为完整期间无替换证明。

仍不以“普通文件读完一次”承诺磁盘原子快照；使用已验私有bytes。不同inode的APFS克隆只能说明不同namespace对象，不是不同物理盘/故障域。

### 10.4 Windows

**现有绝对CreateFile+OPEN_REPARSE_POINT不足以证明全父链稳定。** 候选需要真正的handle相对逐分量打开能力，或经独审证明等价的目录handle绑定方案；必须检查每个实际目录和文件的reparse/type/owner/DACL及卷+FileID。单次最终`GetFinalPathName`/字符串前缀不作为authority。

实现选择可评估系统原生根handle相对打开接口，但具体Go绑定、NT路径/对象管理器重解析语义、case/ADS/网络redirector处理尚未核定，列OPEN-WIN-RELATIVE；未定前不启用Windows新读路径，**不退化成只检查最后分量**。

- Windows的owner.lock句柄单独记账；必须另外持actual root目录handle。
- 可评估只对当前短读文件不允许share-write/delete的打开模式以缩小并发改写窗口；不能因此永久锁全树，也不能无验证地认为既有允许FILE_SHARE_WRITE的handle做到了这一点。
- 不让这种模式阻止正常向其他新对象COW发布；若产生共享冲突，报ERROR/BUSY并保留当前root，不自动降级共享模式。具体sharing/handle映射仍需真机证明。
- volume+FileID、权限及hardlink检查按实际handle；相同磁盘不同FileID不是物理独立性证明。
- Windows发布目录sync未证仍归Q5，和只读Q3分别记录；不能因read通过就允许跨库迁移。

### 10.5 未支持文件系统

NFS/SMB/FUSE/overlay等不能只凭平台名称视为本地稳定语义：需各自证明真实handle读/EOF/一致性、root namespace与锁行为及预算。当前没有这些profile，显式不支持；这是新存储适配的公开限制，不是宣称现有业务必须全部停止。若某目标必须用该FS，Q3保持阻断而非换掉用户数据或减少并发掩盖问题。

## 11. 关闭旧pins后的“等价”到底是什么

| 旧责任 | 本候选替代责任 | 不等价/仍需证明 |
|---|---|---|
| 从已同步原FD读取对应member | 每次新开FD完整实际bytes与受信ref核对，使用同次私有副本 | 不是保持旧原inode连续打开；同步/持久发布保证仍属Q5 |
| 两副本真实存在且完整 | 当前涉及对象双侧真实读且一致；每新root先完整F0–F5 | 不在每个点查询再次验所有未访问页当前物理可用性 |
| 原source/witness确定选中的head | owner内已提交certificate + R1原子捕获 + 写入时当前资格检查 | Q5/Q6未定前没有可信certificate创建/恢复实现 |
| private runtime index内容/偏移校验 | 持久ref摘要+完整header/区间/原行定位，跨操作不缓存 | 不把旧HMAC secret或spool当持久真实性来源 |
| Close保留错误/责任 | 每对象close latch、操作级ledger与Store排读关闭 | 未知关闭不能以预算过期抹掉 |

所以“等价”仅指对指定logical RootView的内容与业务准入性质，不等价于持有全量原member的所有物理/时间性质。若部署要求任意时刻所有历史对象都同时开着、或所有替换事件都被探测，就不能宣称此有界重开方案满足；须更换需求/平台证明或保持原实现，**不擅自释放旧pins**。

已有v10导入继续走原固定pins/来源核验，不在本稿换成新低FD算法。Q3启用必须在新root完整认证/明确提交和上述新reader接口已审后另批，不能边导入边提前关掉旧必需FD。

## 12. Q4预算：给出生命周期，不填伪造64FD结论

### 12.1 同时FD

对一次ReadObjectPair，若每copy相对路径有`L`个中间目录（当前对象路径L=3），保持父链再打开文件，则临时FD数最多`2*(L+1)=8`；这是该子步骤的结构数，**不是总进程FD**。

规划总账：

```text
F_total(t) <= F_base(t)
            + F_contexts(H,t)
            + C_read(t) * (2*(L+1) + F_op_extra(t))
            + F_full_verify(t) + F_publish(t) + F_old_import(t)
            + F_close_uncertain(t)
```

- F_base含source/witness DB/VFS/WAL/日志/stdio/网络/现有运行任务及其锁；不能设0。
- F_contexts包含H组仍有view使用的两root、必要祖先及合作lease；Unix目录lease可与root handle同一唯一FD，Windowsowner.lock另加；不同contexts真实共享FD才去重。
- 当前对象关闭后才进入下一页/shard/RowRef，不按树全量同时打开。若实现为pipeline/预取，其额外FD进入F_op_extra，不默认免费。
- F_full_verify/F_publish包括完整Q2的parser、runs、输出及预提交source；F_old_import仍可能两副本160pins加其他，不被8替代。
- 已超时但尚未close/reap的实际责任继续计入；既有native子任务也不被本新查询预算覆盖掉。

### 12.2 工作内存/磁盘

```text
M_reads <= C_read * [P*(D_index + D_authority + D_parts + N_small_objects)
                    + B_legacy_manifest + B_shard_header
                    + 2*B_chunk + B_max_line
                    + M_bounded_results + M_path_ledger + M_parser]
           + M_contexts_and_certificates
M_process <= M_reads + M_base + M_full_verify + M_publish
             + M_old_import + M_close_uncertain
```

P≤64KiB；三条树路径深度各≤8。legacy manifest≤512KiB；record line≤8192+LF，B_shard_header≤64KiB，不能把header套8KiB。N_small_objects表示同时保留的根/policy/unit/archive等有界对象个数，不是字节；decode/allocator容量另算。legacy-part可整文件流式核验并仅保留命中原行；若实现保留完整part，则另计≤2MiB缓存。流式读取不需要常驻完整16MiB shard，但实际实现若保留它，必须把完整缓冲列入额外项，不藏在“流式”里。M_bounded_results同时计入选中RowRef、命中原行和响应序列化缓冲。M_base含DB/VFS/runtime；并发全认证、发布、旧导入和未知关闭责任分别计账，不能由本读者公式当成零。

并发读者C、保留contexts H、结果条数/bytes、parser增长、验证任务并行、读超时/Close失败账、实际物理allocated/temp空间/旧前后像均需Q4批准。protocol v2固定字段不在本稿偷偷加字段；如需要额外本地配额参数，交Q4/Q1统一冻结。证据只给参数化预算，**不宣布已满足64/192FD或RSS阈值**。

任一读取系统调用可能阻塞超过合作deadline；不能靠timeout取消就声明FD已释放。限制新准入、保留真实owner，调度/重试/运维策略待Q4，不能发送未授权signal。

## 13. 错误状态与验收检查表（仅设计）

| 情形 | 必须结果/后续状态 |
|---|---|
| ref/类型/长度越界 | 读前拒绝，不分配超界buffer |
| 软链/reparse/mount越界/副本alias | ERROR，不追踪、不换路径 |
| 短读/额外byte/异常EOF/digest或header错 | ERROR，tentative HIT/MISS作废 |
| 单副本不可用 | ERROR，不降级成单副本成功 |
| 关FD结果未知 | 不SEALED，保留责任账与诊断 |
| 合法root切换，普通snapshot操作 | 可对旧view完成明确快照结果，不混用新root |
| 合法root切换，旧MISS欲用于当前写 | ROOT_ADVANCED_CONFLICT，未执行动作，不重放业务 |
| 非owner发布/未知source-witness变动 | POISONED/RECOVERY_REQUIRED，未发结果作废 |
| 预算不足 | 明确资源拒绝，不增大常数/扫描全树/借无限FD |
| 进程Close | 停新操作、让实际读者退出并关闭，再关context/source/witness；Close错不伪装正常收尾 |

未来Halley/实现审查至少核：

1. 所有文件打开都只能来自RootReadLease+父ref，缓存无法制造certificate；对象header、kind上限、真实EOF及双侧原bytes可定位核验。
2. source/witness当前资格与业务写在同一个真实writer责任中；无持ViewMu做IO、无读/发布死锁、合法COW发布可与旧snapshot读交错。
3. 途中替换、A→B→A、hardlink/目录alias、末端/中间软链或reparse、mount切换、不同副本内容、短读/close错都不能变成错误MISS。
4. range跨边界/空lane、row定位到header/非行首、错lane辅助项、旧root/MISS被新业务使用等拒绝路径。
5. 固定Linux/macOS/Windows实现的实际FD/identity/共享/取消行为，及root切换/进程退出时责任闭合；没有测试执行结果前不得写成通过。

这是一张未来真实验收矩阵，不是本轮新建测试用例或故障执行许可。

## 14. OPEN事项与本稿可交付范围

| ID | 未决及影响 | 关闭条件的类型（未执行） |
|---|---|---|
| Q3-ANCHOR/Q5 | CertifiedRootView实际创建、跨库明确提交、pending阻断、重启防回滚依赖独立witness；现有代码尚无该接口 | Q5状态机/owner适配源码独审、真实前后像/失败证明 |
| Q3-NAMESPACE | 全链无redirect、卷/mount profile、目录实际身份与copy-ID映射 | 各平台新FS adapter独审+真机，未知FS不能启用 |
| Q3-WIN-RELATIVE | Windows根handle相对打开及share/reparse规则尚未确定 | 核具体API/Go绑定、并发COW兼容与真实Windows证据 |
| Q3-WRITE-USE | root资格检查与现有业务writer事务的锁序/线性化未实现 | 无旧MISS授权新写的可追踪实现与并发实证 |
| Q3-NO-EVENT-PROOF | 不保证发现每个瞬时A→B→A事件；只保证受信内容与authority性质 | 不可用普通有限stat消除；若需求更强须明确新的支持前提 |
| Q3-MULTI-REQUEST | 多请求固定root分页需有界session保留协议 | Q1/Q4另审；当前仅每请求的RootView语义 |
| Q4 | C/H/结果buffer/验证与发布/旧导入的同时预算未填未测 | 参数/算法分配上界+真实资源依据；不自动扩64FD |
| Q6/Q7 | 旧reader入口、回退、保留/GC没因本稿关闭 | 已有OPEN保持，不能删除前后像或移除旧保护 |

**本轮交付：一个可实现接口/状态图清晰的Q3候选，不是Q3完成。** 能先审算法及责任图，但在以上必要条件被证明前没有新reader执行或关旧pins许可。由Halley独审本固定字节；主owner协调Q1/Q2/Q4/Q5/Q6与后续唯一scope，不自行提交。

## 15. 引源哈希冻结

### 15.1 已读设计依据

| 文件 | Bytes | SHA256 |
|---|---:|---|
| `docs/architecture/2026-12-27-clipboard-hierarchical-archive-adr.md` | 29143 | `b03cab4aa75b3bf5b3758276fb4402cd9e24528f3924b96f9a7fa9c94eebfe19` |
| `.test-artifacts/w7-archive-design-20261227/protocol-candidate-v2.md` | 49986 | `21d7b794fe0611e5f9b96fca003d14994c6ff44123490ac2410fc4113bc9bc48` |
| `.test-artifacts/w7-archive-design-20261227/protocol-candidate-v2-independent-review.json` | 14550 | `12c7190af1b84ad8fc9793a2559bc8b14f518335f4b9e491429075715df73bbb` |
| `.test-artifacts/w7-archive-design-20261227/old-reader-fence-analysis.md` | 33709 | `db4acb9d54cf44c91f725929ace5d7a1cd1f815d2fd6f1b131d8cf7c15d77927` |

### 15.2 实际源码（均与固定d7相同）

| 文件 | Bytes | SHA256 |
|---|---:|---|
| `internal/adapters/networkidentity/clipboard_external_archive.go` | 18256 | `0cc9625db7f314e4a6a2682837345738ba1d228971e2c85a4d326dcaac2ac1d8` |
| `internal/adapters/networkidentity/clipboard_external_archive_file_other.go` | 966 | `9607f4017d5a059e7988e4d7817171cb4c201db14d8dc0be42fc16a11acbe6a6` |
| `internal/adapters/networkidentity/clipboard_external_archive_file_windows.go` | 2278 | `e7862de29a508ae136aa9003404b438b6806ec5ff4f71962c49964702bf1297b` |
| `internal/adapters/networkidentity/clipboard_external_archive_file_unsupported.go` | 437 | `5e5bd55743612c170126159d9ac1c80a15c19be4887259045da86bdb26ad7d2b` |
| `internal/adapters/networkidentity/clipboard_external_archive_rows.go` | 11327 | `1b937d52cea3b0431b75cf5e733fdb8adc7399f77c0840b143d5013c7a79222a` |
| `internal/adapters/networkidentity/clipboard_history_segments.go` | 13446 | `118a7aa5ab504d139c8ddb8faa90c50de70193e2b21abdf1d7f2ca51973270b9` |
| `internal/adapters/networkidentity/clipboard_segment_authority.go` | 33046 | `4f3d2693a08b87e8eaac0809aea36fdabdf74191190c118635a1535d8a75a86e` |
| `internal/adapters/networkidentity/clipboard_segment_append_log.go` | 8365 | `ac669e690f36cfd2dfa1cc63620ea1f34a873560187a572a2107888d9f5e6260` |
| `internal/adapters/networkidentity/clipboard_runtime_generation_runs.go` | 8533 | `d3b229311e3eb66b40d56f7f450aba563d2af752d3e86b124ae852c326d9c86c` |
| `internal/adapters/networkidentity/clipboard_runtime_disk_index.go` | 12707 | `37498fc9b9b5ae1181721c114d43c3dbe0be8bd74408d6d22d103424e45e3f4b` |
| `internal/adapters/networkidentity/clipboard_segment_index.go` | 7166 | `4af1b0d37028766cab657da0c7613f4448af7604a99d26a77d70ebdc2e6d734e` |
| `internal/adapters/networkidentity/backup_checkpoint.go` | 7699 | `e2ced2b73e90bced00b79962f1a13a6e69a57f34589c6d2418f40dd986f92c72` |
| `internal/adapters/networkidentity/backup_privacy_linux.go` | 709 | `0f209ac97a7acc650a0c33272fd7ff693f3d3aad66d57bf458e02ba2489b47d1` |
| `internal/adapters/networkidentity/backup_privacy_darwin.go` | 1290 | `410f8957f029a72be46a16d5dadd5f2c310cb89123c441f315cdb99456f164be` |
| `internal/adapters/networkidentity/backup_privacy_windows.go` | 344 | `c15569aace0925b6eb438b31d672ba98d27f0922732a4c4158d702e373e220cf` |
| `internal/adapters/networkidentity/backup_privacy_other.go` | 228 | `18e125ef338e84eae77982193681618152f71c485b343607fbdfdc99a83a6860` |
| `internal/adapters/networkidentity/privacy_unix.go` | 517 | `21e7655cfe8785522f706b029444f23213b0dff93199842e3882adf42374649c` |
| `internal/adapters/networkidentity/privacy_windows.go` | 5766 | `7ee08a3e5201dfebf5b91fa697b4993451f59ef622e6da33f468ca43eb1a038b` |
| `internal/adapters/networkidentity/lease_unix.go` | 583 | `86b5d4e30485ad5d753a01ebf5ff7e9c09fa22b3d18cbbad99a6f2c1ad142e5d` |
| `internal/adapters/networkidentity/lease_windows.go` | 1155 | `0172c32cb3a2abe4f7c9a70e2e0d586f77613ed58069c2d4156ea6145839239a` |
| `internal/adapters/networkidentity/lease_other.go` | 235 | `8f0062aa47af8382faf02371f4d3c2f84d27a613f861bf8ef6e220aa3a19fd0c` |
| `internal/adapters/networkidentity/backup_witness_unix.go` | 351 | `1716e3961f732d68d713bc3789e122004fa43e65b91a0258d49fdf7dbfeb9b8b` |
| `internal/adapters/networkidentity/backup_witness_windows.go` | 328 | `e89aec615f6ca011cf44af906eb1877f7c97b338d3b5d798602cd3bf26fbc8e3` |
| `internal/adapters/networkidentity/storage_privacy.go` | 880 | `3e8db65d29cfd8360e0b03c40b06f0290540e893913a67b971b217bd0d8f11b3` |
| `internal/adapters/networkidentity/spool_unix.go` | 329 | `eec00adfcd4c91248e3bf597af0be721f6e7931bd2adc0162281a7cee9a22600` |
| `internal/adapters/networkidentity/spool_windows.go` | 1427 | `d70391da6d4f1aa77d82c1aa8f1de3632bc52a0ae02e186395ee9cdf13798178` |
| `internal/adapters/networkidentity/store.go` | 21832 | `21c3033b7bda5632722ce6929b73272f17be38c6f97618954fcad863af93ef17` |
| `internal/adapters/networkidentity/identity_writer.go` | 9882 | `a582b67e8d6179ba45a7228b1cd08be65bbd0ac45743fc54607ad8691b16fc12` |
| `internal/adapters/networkidentity/backup_witness.go` | 17302 | `4d4234b14d52cac05e43220c9e7b28ef1e26f960d69d2f3fb8dff8ef2d16237f` |
| `internal/adapters/networkidentity/identity_schema_fence_witness_open.go` | 5964 | `7a37b6535908d6ff4de63e4977a2561d39a3a63bc1da3967b274c1e37e29fbf7` |
| `internal/adapters/networkidentity/clipboard_receipt_index_open.go` | 4159 | `fff7e937039e4dc5ba3f3f756bd967b555cfe2729a40c3f3587d64fc7540cb6d` |
| `core/clipboarde2ee/history_segments.go` | 3113 | `638cb9d1fc9a60418b06a9d424a66ac894ebbf189769539685afe8d7f23cf40b` |
| `core/clipboarde2ee/metadata_archive.go` | 615 | `470688af46ac230f71b3f1fcd7deb29923e5eb73d528728ff1ef3de48f1d76b1` |

取证只用明确小文件、受限目录元数据/符号检索与本地Git对象比较；未读取用户数据库、key内容或运行任何产品代码。写入前后复核以上固定字节，保留同伴所有修改。


## 2026-12-28 Q7联合候选接点（仅设计，未实施）

本文件§3.3、§4.1–4.2、§9涉及Q7保留/备份的接点，按[Q7联合修订候选](2026-12-28-clipboard-retention-joint-amendment.md)§1–7及其精确字段/状态约束在设计层整合。联合规范§1–3补充原runtime activity guard、NamespaceLease、WriterGate及短ViewMu的完整顺序；ReadLease的登记/释放与pinEpoch推进同一临界区。新hold/reclaim必须先登记保护，不能只凭持久ledgerSeq或打开FD数判定无引用。原Q3验证、旧lease和缓存边界不变。

本接点不追溯修改原候选/旧审查，不改变无关协议；仅覆盖上述列定交集。联合候选v2的有限SOURCE_ONLY_PASS不等于产品实现或新格式注册，CODEC/TRUST、INTEGRATION、PLATFORM/BUDGET、支持制品及真实运行门禁均另验，未授权迁移、备份/恢复、GC或任何删除。
