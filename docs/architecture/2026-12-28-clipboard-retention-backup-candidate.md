# W7 Q7：保留、备份与同一 authority 冷恢复合同候选 v1

- 2026-12-28；owner：Arendt。**PROPOSED / SOURCE_ONLY / 候选范围独审通过；未实施、未注册、不可执行。**
- 仅补 H §5.3(4)/ADR Q7，不重写Q1–Q6。AWS/W6/真人确认未闭环不阻止独立设计，本稿也不关闭它们，不授权执行、迁移、restore、GC或信号。
- 当前依据为Q12 v2、Q3/Q4 v1、**已落实JP1–JP8的Q5/Q6联合发布版**，不是旧Q5。各PASS仅限候选/发布；实际字节与审查见§9。

## 1. 不变量与身份保护域

1. 永久认证历史不因年龄、空间紧张、封存epoch或协议retired而删除。authority/provenance/原始表示分域不变；catalog-only不伪装成bytes-retained，不补造遗失材料。
2. Q12 `Root.previous`是强引用：本v1递归保护全部历史root及其闭包。新root发布、Q3 QUIESCENT_RETAINED、Q5 ABORTED/COMMITTED或FD关闭都**不是删除许可**。不截链、不加大常数解容量问题。
3. Q5原owner内受保护B/A、WB、typed source images及失败证据必须保留、引用、计账。S1的`IdentityBytes`是长度字段；其对应identity.db实际内容可能含秘密，不能把长度/摘要与秘密内容混称。
4. 本地受保护快照不是跨设备克隆活跃身份。同一authority独占冷恢复可引用这些材料；外运包含identity.db内容的包、导出key、跨设备激活/接管均需另案显式批准及保护规则。本稿不以泛禁令排除必要B/A，也不默认授权外运。
5. 只复用既有typed codec、摘要/认证和发布信任机制。raw SHA只是字节绑定，不是新认证/anti-rollback协议；备份自报verified不能产生可信根。

## 2. 引用账本：对象、状态、有界遍历

以下是**Q7外部控制协议候选**，不是给Q12对象枚举、Q5 Plan或数据库加字段。D/H/R沿Q12；其它对象用显式domain及原codec，不能假装R(archive)。公开记录不含秘密。

| 记录 | 必需字段/约束 |
|---|---|
| InventoryEntry | `resourceID, domain, typedRef, role/copyID, storageContextRef, relativeLocator, actualIdentityRef, byteLength, rawSHA256, sensitivity, originReceiptRef`。domain区分Q12对象、Q5控制、source/witness像、恢复包、scratch、外部依赖。路径仅定位；实际卷/文件身份另验；rawSHA与objectDigest不互填。 |
| Hold | `holdID,binding,kind,ownerDomain,ownerIncarnation,opID/opSeq或null,root/cut/planRef,resourceSetRef,state,acquisitionReceipt,releaseReceipt或null`。kind为CURRENT/HISTORY/READ/BUILD/PENDING/RECOVERY/BACKUP/AUDIT/EXTERNAL。缺记录不是无引用。 |
| LedgerSnapshot | `binding,ledgerSeq,policyRef,entriesRef,holdsRef,unresolvedRef,priorSnapshotRef,writeReceiptRef`。seq checked递增；可信入口绑定原owner控制目录及独立审批，不按mtime选最大seq。 |

### 2.1 保留根与完整closure

根来自真实source/witness Current、Pending、保留Outcome/Plan，Q3 current/retained views及leases，builder/backup/restore/audit holds。Q5失败/UNKNOWN的B/A/C0/C1、WB/WP/WF、旧行/DDL、journal、原回执均为恢复根；copy配置、policy、恢复包、外部依赖也计入。不是扫描目录猜authority。

沿Q12完整typed边递归：root的previous/origin/copies/policy/authority/provenance/七lane，全部页、unit/previous、archive、原manifest/part；Q5跟Plan和完整两像/控制槽/恢复证据。按Q2逐行/逐引用及Q3实际FD校验，计数/顶层hash不替代闭包。环、缺对象、错类型、第三像BLOCKED。两copy各记实际实例；同digest/两个路径不证明独立故障域。

`Protected = Closure(持久根 ∪ live holds ∪ unresolved holds)`。原件默认HISTORY/AUDIT保护，未知owner或未分类物不能从mark差集取得删除资格。ledger缺失/损坏/恢复中禁止GC及新破坏性准入；只在Q4余量内继续无关合法工作。

### 2.2 不出现无界JSON/内存集合

所有`*InventoryRef/resourceSetRef/entriesRef/holdsRef/exactEntryListRef`指向**有界分页清单**，不内嵌全历史数组；页ref列表本身也分页。候选控制codec复用Q12已审的上限形状：节点≤64KiB、fanout≤128、深度≤8，记录页同时限行长/条数/bytes；不是给Q12增加kind，精确新codec须§8联合冻结。达到总数/深度/整数上限即拒绝新增长，不能漏尾。

游标绑定`binding,cutRef或ledgerSeq,inventoryRootRef,lastKey,rangeEnd`；换cut/seq失效。全遍历验证页范围、连续性、真实EOF和总数，游标不是完整性证书。闭包去重/visited、反向引用join、mark差集用Q4固定窗口及计费外部排序/spool，禁止全量visited set、全图JSON或一次load所有refs。总工作/磁盘随历史增长，不能声称O(1)全扫描。

### 2.3 生命周期/并发

`ACQUIRING -> HELD -> DRAINING -> RELEASED_KNOWN`；create/transfer/close/join未知进`RETAINED_UNKNOWN`，TTL不回收，不重试同数字FD。确证进程终结只结清内存/FD；磁盘、Plan和hold交恢复owner，source仍按Q5选路。

创建/复用对象先有BUILD责任；备份在复制前取得持久BACKUP hold。READ沿Q3 RootReadLease，不永久pin所有页；发布不撤旧lease，结果/句柄移交需ACK。

拟增每store短`RetainBarrier`，同步租约登记、对象采用与GC封锁。锁序沿Q5 `runtime activity -> WriterGate -> coordinator/ViewMu`；不在ViewMu内IO/等预算。长遍历锁外做，最终比较ledgerSeq/root token。联合接点未实现前不允许GC；不能假装旧代码已有。

## 3. 一致backup cut

`BackupCut`字段：`cutID,binding,cutMode,ownerIncarnation,publicationSeq,sourceMutationSeq,C,W,V或null,SB,sourceImageRef,witnessImageRef,sourceLayoutRef,copySetRef,policyRef,closureInventoryRef,protectedRecoverySetRef,externalDependenciesRef,recoveryBundleRef,coverage,originReceipts,captureReceipt,copyReceipts,finalization`。

C/W/V/SB沿Q5完整typed值；running的admitted digest不等于当前source摘要。cutMode为`OWNER_LIVE_EXACT/CLEAN_COLD`，不能把running改写为clean。coverage逐域区分`AUTH_HISTORY/SOURCE_AND_AUTH_HISTORY/RECOVERY_EVIDENCE`及missing/external；元数据备份不自动包含所有payload。finalization分别记录bytes/closure、双copy、durability、close/join、外部依赖，任一UNKNOWN不发布“完整可恢复”。

1. Q4先预留完整预算；原owner持runtime guard/WriterGate，要求no pending、no poison/PUBLISHING、无未知SQL。用原FD取得Q5 CaptureQuiescentSource、W/V/SB、当前已准入root及READ/待落盘BACKUP hold。IMPORT pending/bridge只能收RECOVERY_EVIDENCE，不叫READY备份。
2. 在同一静止边界封口**source及独立witness的受保护实际快照**，含schema/原owner状态、mailbox存在性和bytes。只采摘要再顺序裸拷live DB不成立。S2只支持quiescent/无sidecar及live原pinned FD，不是在线SQLite备份实现；适配器未证明一致cut则UNSUPPORTED/BUSY，不另开关live inode、不删journal或执行checkpoint帮忙。
3. 私有快照及持久BACKUP hold已确证后放短gate；长期复制只依cut和Q3 lease，允许后续合法业务/COW，不锁全页或全程停写。先有hold后放lease，落盘失败原owner留责。
4. 有界逐页、逐行独立验证两copy完整Closure/F0–F5，保存原行、manifest、head、provenance bytes。备份容器可对**两份各自实读相等**的载荷只存一份，但两份来源核验回执分别保留；不减少运行copy，不宣称跨盘冗余。
5. 子对象先于manifest，私有CREATE_NEW、同handle写/Sync/Close和目录barrier按Q5平台profile；精确manifest SHA由独立可信记录绑定。晚失败保留partial及hold，不拿成功计数覆盖失败。

状态：`RESERVED -> CAPTURED -> COPYING -> SEALED -> BYTES_VERIFIED -> RETAINED`；失败为`PARTIAL_RETAINED/OWNER_UNKNOWN`。RESTORE_ELIGIBLE另判，不是SEALED别名。

## 4. key、外部依赖与受保护原件

`ExternalDependency=(kind,publicID,version/epoch,consumerRefs,protectionDomain,availabilityProofRef,exportDisposition)`，只描述实际格式已有依赖。旧公钥/peer/证书/approval材料原样保留，历史认证按原规则，不用当前时钟/新证书重解释旧行。

- source内原有私钥/身份状态保存在同owner私有snapshot；公开清单仅长度/hash/存在性/受保护locator。不得抽取到日志、JSON或源码仓库，也不创建第二个活跃节点。
- 外部/不可导出key保留versioned非秘密引用及批准域可用性证据，不枚举/导出钥匙。引用存在不等于可用；缺依赖标EXTERNAL_BLOCKED，可说原件保留，不说恢复完整。
- B/A/WB/Plan和关键失败证据不因新备份失效；协议retired的key仍受历史验证/恢复依赖保护。本稿不授权销毁key或撤证书。
- 外运即使加密也另许：固定收件/设备、逐项秘密范围、既有受审保护机制、落地权限及独占冷恢复责任。不默认“备份”可绕过身份复制边界。

## 5. 同一authority冷恢复

`RestorePlan`含`restoreID,cutRef,trustedLatestAnchorRef,originalBinding,source/witness/copyMappings,originalOwnerClosureRef,approvedDestinationIdentities,RecoveryBundleManifestRef,inputInventoryRef,expectedOutputRef,permissionRef,noReplay=true`。facts未取得不得补true。

批准域内原owner/运行副本必须确证结束且leases可取得；一次lsof负值、TTL、PID数字不够。owner未知可离线检查，不能激活第二个authority；不发信号，也不冒称排除全世界私拷贝。

`PLANNED -> STAGED_PRIVATE -> VERIFIED_COLD -> INSTALL_PENDING -> INSTALLED_NOT_ADMITTED -> COLD_ADMITTED`；异常留RECOVERY_REQUIRED。

1. 匹配Q6恢复包先辨schema/codec、Plan/import变体及pending/bridge，再分派；未知拒绝，普通open不能先消费标记。旧版仍拒绝S1/W1，不删fence兼容。
2. 核cut与独立最新anchor及后续全部必须保留数据的关系。旧backup不自证freshness；后续认证历史无法闭包时拒绝无损恢复，不能按counts/最大epoch猜分支。
3. 仅materialize到批准私有冷目标，不覆盖活跃source/witness；原cut/B/A/WB字节不改。两copy分别写/验/barrier，不用一个inode硬链接冒充双份。新路径/卷须Q3映射准入，不默改CopySet UUID/Root字段。
4. B/A、WB/WP/WF、IMPORT_ABORTED只走联合Q5/Q6专用分支。A只能前向C1或BLOCKED；不能拿旧B覆盖当前source。若需结束cut内旧running状态，由匹配恢复能力处理并另记输出像，原cut不改；不重跑classifier/purge、不补消息/身份、不改原失败。
5. 成套验证source+witness+两copy+独立anchor后才能申请激活。路径切换先耐久`RestoreIntent(restoreID,cutRef,oldInstallRef,newInstallRef,outputImageRefs,phase)`，旧install保留。崩溃仅由专用恢复识别完整旧/新安装，不拼半套；新安装全部验证、原owner结束、barrier/close已知及显式授权后才CAS安装选择并建新Q3证书。该安装CAS/启动intent识别须§8联合定义，未支持则停VERIFIED_COLD。

COLD_ADMITTED不继承旧进程证书、锁、票或真人确认/retire/console/24h许可。跨设备接管、旧版降级仍另案，Q6不可无损回退边界不变。

## 6. 删除：候选资格与锁内精确执行前提

**仅可提候选**：有创建/owner记录、真实close/join完成、固定输入可再生且不属任何闭包/审计/恢复hold的scratch/cache；未发布失败COW残留还需原owner确证终结，且不是两像/Plan/journal/失败证明。

**本v1排除**：所有authority/history/provenance闭包；B/A/WB/Plan/Outcome/关键失败原件及批准保留物；两运行copy、key/身份材料、离线唯一恢复包、UNKNOWN/未知owner。另一备份、逻辑等价、tmp名字不能解除。重索引淘汰/旧root回收须另审Q12引用替换，不能删previous强边。

`Eligible = KnownCreated ∩ ClosedKnown ∩ Regenerable ∩ OutsideProtected ∩ ExplicitlyAuthorized`。mark失败/清单不全不产候选。原用户“所有闭环后清理”条件仍有效，本设计不证明它已满足。

`DeletePlan=(deleteID,binding,ledgerSeq,rootSetRef,policyRef,exactEntryListRef,perEntryReason,ownerClosureRefs,expectedActualIdentities,maxFiles,maxLogicalBytes,maxAllocatedBytes,window,approvalRef)`。清单分页但完整，逐叶授权，无通配/路径前缀扩权；审批绑实际Plan SHA及reviewer/主owner职责，不模拟真人。

1. 长mark锁外；最终短临界区重核完整root token/ledgerSeq，变化则STALE。逐项耐久登记DELETE_INTENT/RECLAIMING，该标记不是删除成功。
2. 新builder/backup不能采用RECLAIMING对象；不撤Q3旧lease或等超时偷删。仅保护无引用候选命名空间，不禁止无关合法source并发。
3. 最终检查至unlink、目录barrier及结果确认，**持续持有原身份绑定的安装/必要目录维护锁及固定父/祖先handle**。可放短ViewMu，不能放这些namespace保护后凭旧路径unlink。重新核卷/文件ID、exact object/hash/长度、类型、链接/别名、权限。只删精确叶；目录仅在已批准子项结清且实际为空后处理，禁递归rm。
4. 平台必须证明锁保护下namespace不会被其它writer替换，或提供已审条件unlink；fstat后裸路径unlink本身不原子。同UID敌对替换/重绑/别名无法排除则UNSUPPORTED，不能以摘要补足。
5. unlink最多一次。unlink、dir barrier、close未知均记UNKNOWN_RETAINED、停止后续项并保留owner/intent；**再看到ENOENT不能补签成功**，更不能对同名新对象重试。恢复只对原实例/回执判定，区分UNLINKED_KNOWN、DURABILITY_UNKNOWN与NOT_PROVEN；部分成功不改成全无变化。

spaceReclaimed独立：删名字不等于全部引用关闭/extent释放；logical、allocated和共享extent不确定分别报告。未证明回收量为UNKNOWN/0可用credit，不预发Q4额度。

## 7. 容量耗尽与预算

所有BACKUP/RESTORE/RETENTION owner服从Q4多轴/每卷预算：source+witness像、两copy、长期保留物、分页清单/spool、输出、目录句柄、journal、恢复包及未知close均计费。同实例有证据才去重，生命周期重叠/未知求和，不拿pair临时FD当总FD。

逐卷新增至少`Need = 新备份/恢复载荷 + 控制清单/journal峰值 + 有界scratch + metadata余量 + 本操作收尾credit`；旧历史/失败残留计入占用，Q5专属finalization reserve不外借。先全轴预留再建对象；实际参数/backing由Q4另审，无执行常数。

清单总工作随历史增长。超总量/空间时拒绝新增长，保留当前authority/pending/原件并报容量阻断；已发生失败仍入账，不截断UNKNOWN，不删历史或journal腾空间。无关合法只读/安全收尾按余量继续；不承诺满盘总能完成备份/恢复。

## 8. 联合amend与实现证明

| 请求 | 不得默改的边界 |
|---|---|
| J7-L（Q3/Q4/Q5） | 联合加入RetainBarrier租约/采用/交回和持久hold恢复；以opID/opSeq/PlanRef关联外部Hold。不改Q12字段、Q5 kind/C0/C1/JP1–JP8，不把GC/RESTORE塞进APPEND_COW。未接入不开放GC。 |
| J7-R（Q6/安装owner） | RecoveryBundleManifest拟增`q7ControlFormats`，能力清单显式覆盖inspect-cut/restore-same-authority；另冻结分页控制codec/字段顺序/上限、安装CAS和启动pending分派。旧manifest不隐含兼容，未支持仅离线验证/保留。 |
| J7-P（Q4/平台owner） | 补完整预算、真实快照/barrier/受锁删除/cold安装能力。Linux固定FS/VFS；macOS不能以Sync泛称掉电耐久；Windows现有dir Sync no-op不足。未知平台拒绝新操作，不改变旧业务。 |

这些是**待联合接受的接口/字段amend**，不是已批准修改。Q7记录只在外部受保护控制域；若实施要放入Q12/witness，还须列确切字段/事务另审，不能静默注册v11。

已定逻辑合同仍需独审；runtime证明须覆盖：有界分页/游标与完整反向引用、同owner source/witness一致cut、并发COW/lease、双copy与外部依赖、满盘及未知close、锁内删除/崩溃恢复、旧reader拒绝与冷安装成套选择。本稿不含测试代码/用例，不安排执行。恢复/删除各需新精确许可；外运秘密/跨设备接管另需真人批准。Q4/Q6和完整W6/W7均未因此通过。

## 9. 固定引用

`D=docs/architecture/2026-12-27-clipboard-`；`E=.test-artifacts/w7-archive-design-20261227/`。以下短路径按前缀展开，hash均已核完整实际字节。旧v1/BLOCKED及所有原件不改。

| ID | 文件 | 版本/范围 | SHA256 |
|---|---|---|---|
| H | `/Users/model/Downloads/AIH-remote-network-handoff-2026-12-06.md` | §5.3(4)–(5), L146–150 | `ff2235642a2803a51cf8524bef94057b55912fda38ad2cba5f793fd5b4ac408b` |
| ADR | `Dhierarchical-archive-adr.md` | §4–8 | `b03cab4aa75b3bf5b3758276fb4402cd9e24528f3924b96f9a7fa9c94eebfe19` |
| Q12 | `Dhierarchical-protocol-candidate.md` | v2; §2–4,7–9 | `7d13a3bdcf50deadd13a677e53f07e40a3e63ea5ffda13436245ec4528a21cdd` |
| Q3 | `Dstable-read-protocol-candidate.md` | v1; §3–6,9–12 | `62a5538b0639e81c43f94dbcae3674516b6d5d6bc2dd4c923c9a20c0a35c5266` |
| Q4 | `Dresource-budget-candidate.md` | v1; §2–3,7–11 | `f4be5293348953b9a218d74a01cbcf6008711b911944970318ca0eb1844760ef` |
| Q5 | `Droot-commit-recovery-candidate.md` | JP1–JP8联合版; §3–11 | `6d1a6e283bd862d99e87b4dc08595e11cee7af5781f1d59c6be02e4497b6f9d2` |
| Q6 | `Dversion-admission-candidate.md` | v2联合发布; §4–10 | `89b9cf4cd45660bedd8f2c73537d5cdefc811171f68df01777cf5e6a76d5aba1` |
| R12 | `Eprotocol-candidate-v2-independent-review.json` | SOURCE_ONLY_PASS | `12c7190af1b84ad8fc9793a2559bc8b14f518335f4b9e491429075715df73bbb` |
| P12 | `Eprotocol-publication-review.json` | 限定发布PASS | `66c53219003cfc7048c5e936bddfc1108f5c3cc97df5e76b575662b51844ae36` |
| R3 | `Estable-read-q3-candidate-v1-independent-review.json` | SOURCE_ONLY_PASS | `318cc3d6d8ef84ab40a0939719125d6a8f600846f0953e557afee8a2643220dc` |
| P3 | `Estable-read-q3-publication-review.json` | 限定发布PASS | `bc078fef24437d22e08a54d650e662cb6aa1a90366a04bb4c6f1495d7c53f4b0` |
| R4 | `Eresource-budget-q4-candidate-v1-independent-review.json` | SOURCE_ONLY_PASS | `5c2f117c3a8ace91146e1dceccdc0767cfc2b12eb1ca61f22bb52c8f0bab675f` |
| P4 | `Eq4-publication-review.json` | 限定发布PASS | `81c51d1c1124b1270ab0fec815fb5d0ac70322b5a9cbcb693fbfcd2e65f91458` |
| R56 | `Eversion-admission-q6-candidate-v2-independent-review.json` | SOURCE_ONLY_PASS; 联合JP1–JP8 | `e4c7260f22d9e0cc0967aa5d36cc1fbff8b038f1dc74a07fb25af27a6d645c82` |
| P56 | `Eq56-publication-review.json` | PUBLICATION_SOURCE_ONLY_PASS | `a0cf1254567a915f3596e2715e028369e0cc8a011d8dd044639a052ed6e33978` |
| S1 | `core/clipboarde2ee/backup_checkpoint.go` | L15–24 | `97cd4ae965e055ae0090aace7f3212abbd26216369f36f390457282a96b745c3` |
| S2 | `internal/adapters/networkidentity/backup_checkpoint.go` | L24–69,176–192 | `e2ced2b73e90bced00b79962f1a13a6e69a57f34589c6d2418f40dd986f92c72` |
| S3 | `internal/adapters/networkidentity/backup_witness_runtime.go` | L13–24,91–108 | `705a5b7afb8a8177a914afdee5126cb1953d19814db81186a81cc2f1d2322f31` |


## 发布与验收边界

本文件只发布已审设计候选，不注册协议、不修改产品格式或实现。原候选位于`.test-artifacts/w7-archive-design-20261227/retention-backup-q7-candidate-v1.md`，SHA256 `f0827f83f0e64913d8b552f514df4765306b47d39166444aeb3bdc833f0b81a9`。除首行候选审查状态和本发布说明外，协议正文保持原样。

Curie独审`SOURCE_ONLY_PASS`，报告`retention-backup-q7-candidate-v1-independent-review.json`，SHA256 `1878677db87666f9241c81a368d3afb627560220785abae2d3083cdb2fc7f99b`。J7-L/J7-R/J7-P仍需联合接受及实现验证；本文件不是迁移、GC、身份外运、冷恢复或任何真人确认的许可，也不关闭W6/W7/整个handoff。


## 2026-12-28 Q7联合候选接点（仅设计，未实施）

本文件§2.2–2.3、§5–6、§8涉及Q7保留/备份的接点，按[Q7联合修订候选](2026-12-28-clipboard-retention-joint-amendment.md)§1–7及其精确字段/状态约束在设计层整合。原J7-L/J7-R/J7-P抽象接口在设计层以联合规范§1–6的精确字段、顺序和状态转换补齐；永久历史、秘密、UNKNOWN及真人确认门禁保持。原文“待联合接受”的状态仅在本次已审设计范围更新，不能解释为接口已实现、平台已通过或可以执行GC/restore。

本接点不追溯修改原候选/旧审查，不改变无关协议；仅覆盖上述列定交集。联合候选v2的有限SOURCE_ONLY_PASS不等于产品实现或新格式注册，CODEC/TRUST、INTEGRATION、PLATFORM/BUDGET、支持制品及真实运行门禁均另验，未授权迁移、备份/恢复、GC或任何删除。
