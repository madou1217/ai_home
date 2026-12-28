# W7 Q7 联合修订候选 v2：原子保留登记、控制格式与平台准入

- owner：Arendt；日期：2026-12-28。**PROPOSED / SOURCE_ONLY / 联合设计候选独审通过；未实施、未注册、不可执行。**
- 本子任务固定基点：`8cae8362aa74f3c44eb6b8f850707737668728cf`（与BASE已存提交回执一致；未运行Git）。输入按§9冻结。
- v2仅修Curie的J7-B1/J7-B2及J7-N1措辞；v1 SHA `43917e98f764f8e8032b99cd06fb85f6534792cc48eb5b048cb6180d3e51fb38`、BLOCKED审查SHA `e41b198ffb40130c5a4101c82e58ac90f4ab349a74351267276e9acaefdbb19c`原样保留。本文仍待复审，不宣称阻断已独立关闭。
- 本文是Q7 §8 J7-L/R/P的**联合修订提案**，非自动采纳。不改Q12 typed种类、强previous边、Q5 APPEND_COW/两像/JP1–JP8；不赋予旧票新权限。原历史、B/A/WB、失败与UNKNOWN保护和身份外运边界照旧。

## 1. 单owner原子面：RetainBarrier不新增互锁

**选定方案**：RetainBarrier是Q3同一个`ViewMu`上的短API临界区，不是第二把互相嵌套的mutex。内仅改内存根/引用/状态/计数；禁止IO/SQL/RPC/遍历、等待或预算获取。

完整操作序保留Q5第144行：`runtime close/read-activity guard（准入并持有activity token）→ 必要NamespaceLease（按contextID/目录身份排序）→ WriterGate → short ViewMu/RetainBarrier`。既有安装/独立witness OS leases是owner存续前提，不替代activity guard，也不在下层锁内重抢。guard的准入互斥只短持；activity token持续到本操作实际收尾。NamespaceLease不锁全历史，GC只独占无引用候选。预算/队列名额先在准入前预留；NamespaceLease在activity准入后、WriterGate/ViewMu前取得。所有路径可跳过不需要的层，但不得逆序。

`ControlWriter`为单owner有界队列，只写独立控制目录/AnchorCAS，不拿业务WriterGate/对象NamespaceLease、不回调业务；调用者不持ViewMu/WriterGate等它。目录锁不得重合，无法按序获取返回BUSY。提交者在等待期间保留activity token；ControlWriter借该已准入责任完成队列工作，不反向申请新的业务guard准入。

- **capture/ReadLease**：先activity准入，再必要NamespaceLease；capture在WriterGate内取实际image/W/V/SB/sourceMutationSeq，ViewMu只短取证书/引用。ReadLease可跳过WriterGate但不跳过activity token；放ViewMu后才IO，实际close/join和lease交回后才结束activity。
- **publish/hold**：ControlWriter的slot/hold提交等待在WriterGate/ViewMu之外完成；其后同一activity内按序进入Q5捕获/发布检查，Install仍为短ViewMu。Q5既有事务IO责任不变，不在发布gate内新等Q7队列。
- **Close/join**：先在原guard短临界区设CLOSING、拒绝新准入，放开准入互斥后等待已准入操作/其ControlWriter工作；等待时不持NamespaceLease、WriterGate或ViewMu，也不先停ControlWriter造成循环等待。实际join后才关闭SQL/image/context/owner leases。UNKNOWN保留原owner/token与资源，不冒充join完成；既有RootReadLease不被强夺。

内存状态：

| 项 | 字段与状态 |
|---|---|
| RetentionSession | `incarnation, state, durableHeadRef, ledgerSeq, pinEpoch, rootSetToken, pendingTransitions, resourceGuards`；state=`RECOVERING/READY/GC_DISABLED/CLOSING`。真实新owner产生incarnation；不从旧JSON继承。 |
| ResourceGuard | `resourceID, holders, reclaimOwner或null, ioState`；`NORMAL/PROVISIONAL/RECLAIMING/UNKNOWN`。未知holder不能折成0。 |
| OperationHold | `holdID, owner, reason, targetSetRef, state, reservationID, transitionID`；`PROVISIONAL/HELD/DRAINING/RELEASED_KNOWN/RETAINED_UNKNOWN`。 |
| ScanToken | `incarnation,publicationSeq,rootSetToken,ledgerSeq,pinEpoch`；rootSetToken绑定完整根集合分页ref，不是根计数。 |

`pinEpoch`是本进程内严格递增变更序：新lease/hold、目标集合扩张、发布、释放、UNKNOWN或reclaim登记都推进。`ledgerSeq`只随持久选定head推进；**不能用它代替pinEpoch**。两者溢出前拒绝新工作并安全收尾，不回绕。计数0仅能由已知完整登记/释放得出。

## 2. J7-L：原子登记、提交、释放及恢复

### 2.1 Q3 ReadLease（无每次读的磁盘事务）

1. 预算在外并先经原runtime activity准入。按§1取得必要NamespaceLease后，ViewMu内检查READY、Q3证书/owner及目标root仍可用；增加真实lease并推进pinEpoch，同一原子步骤取得ScanToken来源。然后放ViewMu才读目录/数据，activity责任仍保持。
2. 该lease保护整个已验证root闭包，GC必须计入所有retained views，不能只数正在打开的FD。新root发布不撤旧lease；跨操作缓存不能携带旧lease重新登记。
3. 所有本次IO已知关闭、worker真join、结果移交完成后，ViewMu内减lease并推进pinEpoch。close未知转RETAINED_UNKNOWN，lease/预算仍计入；没有磁盘“release=true”可替代真实关闭。

### 2.2 BUILD/BACKUP及持久hold

`BeginHold`与`AdoptResources`采用相同两段协议：

A. 外部预留完整Q4预算、控制队列容量及受控私有slot；**尚不创建/复用数据**。ViewMu内检查incarnation/READY、目标非RECLAIMING，放入PROVISIONAL guard并推进pinEpoch。目标清单或其有界生成scope必须精确；不能授权任意目录。

B. 放锁后ControlWriter按§4提交`ACQUIRE`，把hold及targetSet/私有allocation slot原子纳入新head。只有head和AnchorCAS都KNOWN_COMMITTED才返回持久receipt；UNKNOWN时保留guard、两head及额度，禁止开始受保护动作。

C. ViewMu内核transitionID、owner、receipt和预期状态；成功转HELD，之后才可打开/采用对象或创建该slot。取消若发生在B后，不抹去hold，进入DRAINING。若确认未提交也须先证明无IO发生，才撤PROVISIONAL；不能以超时当“没创建”。

动态builder先持有私有slot的BUILD hold再写。真实文件ref/身份出来后，经同协议扩张targetSet；原slot到新ref的保护**重叠**，不先释放slot。O_EXCL失败或create结果不明也保留slot责任。复用content-addressed旧对象亦先Adopt，不能先验hash再登记。`objectInventory`继续用Q5原字段；它与hold通过opID/opSeq及最终PlanRef精确关联，不给Plan加秘密字段。

BACKUP先借Q3 lease捕获owner内精确cut，私有snapshot创建沿上述slot协议；持久BACKUP hold已确认覆盖cut/root/images后才放借来的lease。长复制不持WriterGate；一致cut本身仍遵循Q5原pinned FD、quiescent条件，不能借此宣称已有在线WAL备份实现。

### 2.3 发布和移交无空窗

Q5从BUILDING进入PUBLISHING之前：其HELD集合必须覆盖C0/C1、Plan、B/A、双copy及必要控制材料，PlanRef可完整核验。做不到则不进T_PREP；进入后仍按原Q5执行一次source mutation。

Q5 `InstallCertifiedRoot`在同一ViewMu步骤安装新Q3 view，并将旧view转RETAINED_SNAPSHOT、推进pinEpoch/rootSetToken；不先释放builder保护。持久Current/Pending/Outcome本身也是保护根，即使进程在内存发布前崩溃，恢复仍并集这些根，不靠old ledger猜authority。

跨owner先持久`TRANSFER_ACCEPT`再ACK，旧holder收到ACK前保留；重叠计费，不存在“已发送即无人负责”。

### 2.4 释放与UNKNOWN

释放顺序：ViewMu转DRAINING（仍保护）→锁外完成IO关闭/join/移交→ControlWriter提交`RELEASE_KNOWN`及证明→ViewMu确认receipt后才撤guard、推进pinEpoch。若最后一步失败，保守多保留，不少计。持久历史/恢复/AUDIT根不会因临时hold释放而消失，Q7排除项仍不可删。

UNKNOWN保持原hold、allocation及最坏预算。原进程已证结束时仅结其FD/内存；磁盘责任由恢复owner按原transitionID认领。旧incarnation日志只作来源，不能驱动新IO。

启动：先RECOVERING，读可信anchor选择的完整head，按页核闭包，合并真实Q5 Current/Pending/Outcome、两像、未决allocation及失败回执；再建新Q3证书/新incarnation。缺页、未知commit/close、来源或owner不清→GC_DISABLED/恢复保留，不能从目录最大seq或文件年龄推断release。恢复只识别既有结果，不重做ACQUIRE数据动作、unlink、source apply或旧票。

## 3. GC最终校验与新hold竞态

长mark/spool在锁外，对ScanToken固定的全部根做Q7有界闭包。候选还须原owner已知结束、可再生且不在Q7永久/恢复排除集合。

`ReserveReclaim(exactSet, ScanToken)`在ViewMu原子执行：五项token逐一相等、无pending transition、每项holder已知为0、未属任何保护根，才一次把集合标RECLAIMING并推进pinEpoch。失败整项STALE；无自动循环重审。mark期间新ReadLease即使尚无磁盘event，也因pinEpoch令此步骤失败。

放锁后提交精确`RECLAIM_PREP`；此时新BeginHold/Adopt命中同resource立即BUSY，不可从未写完ledger里读成可用。Q5发布若要采用该对象也失败，不挪动GC保护。持久化失败/未知保留reclaim guard及原实例，不unlink。

执行前在原owner NamespaceLease内核exact object/hash、实际卷/parent/file身份和审批。每项unlink前短回ViewMu核本reclaim token及最新根/ledger/pin变化；除本transition已知推进外任何并发变化均停止余项并重新提案，不复用旧扫描授权。放ViewMu后仍**持NamespaceLease/固定父handle至unlink、dir barrier、close结果确定**。因此校验至动作之间新adoption被guard拒绝、旧路径被原namespace责任保护；不靠“刚才查过”安全性。

新hold先赢则GC失败，reclaim先赢则新hold不得IO；不撤旧lease、不锁全历史，GC可STALE/饥饿而非冻结业务。

unlink至多一次。UNKNOWN不因随后ENOENT升级成功；必须分别记`unlinkResult`、`directoryDurability`、`closeResult`，原owner未结清不撤guard。已知unlink但dir barrier未知也不是RECLAIMED。重启不按文件名重试；同名新实例不属原票。无受锁稳定namespace或已审条件unlink能力的平台为UNSUPPORTED。

## 4. J7-R：新控制codec候选（不是Q12新kind）

### 4.1 公共字节/类型/上限

提议唯一外层format=`w7-q7-control`、version=`1`（字符串）；**未注册**。canonical JSON字段顺序严格按以下表，UTF-8、ASCII字段值，无多余字段/重复键/空白、无omitempty；完整文件恰一LF。读取先限长/深度/类型，再重编码逐字节等于原bytes。单frame≤65,536B（含LF）、嵌套≤16；所有算术checked。

类型：`H`=64 lowercase hex；`U`=非零canonical UUID；`D`=0..MaxInt64规范十进制字符串，`D+`>0；`S`=1..128 ASCII `[a-zA-Z0-9._:/-]`（标识符非路径）；`K`=1..192 ASCII `[a-zA-Z0-9._:-]`；`Bool`只true/false。无unknown=空串/0惯例。

`Ref`固定序`format,version,type,sha256,byteLength`：前两值固定；type属下文表，sha256为完整文件raw SHA（不是Q12 objectDigest），byteLength为D+且≤frame上限。`BlobRef`固定序`codecID,sha256,byteLength`，codecID为S且必须在已审RecoveryBundle中明确登记；上限按该原codec，未登记拒绝。raw-private-image只是受保护bytes引用，不授权导出，也不凭ref认定是合法source像。

`DataRef`固定序`domain,value`：domain=`Q12`时value为原R；`Q5_PLAN/Q5_VALUE/SOURCE_IMAGE/WITNESS_IMAGE/RECEIPT/RECOVERY_BUNDLE`时为BlobRef；`Q7`时为Ref。不得跨domain互换。Receipt只有匹配的已审validator可提供证明，任意JSON/hash不算receipt；缺validator为BLOCKED。

frame序`format,version,binding,type,body`，binding为真实authority H。type仅下列11项；P=page Ref；`?`可null，其余必需。

### 4.2 结构表（body字段顺序即编码顺序）

| type | body完整字段与类型 |
|---|---|
| page | `tree:S,level:D,count:D,low:K?,high:K?,items:[Item]`。level=0..7，items≤128且仍服从字节上限。leaf Item=`key:K,value:Ref`；branch Item=`low:K,high:K,count:D+,child:P`。只允许对应一种Item。 |
| head | `namespace:U,seq:D+,previous:Ref?,event:Ref,inventory:P,holds:P,allocations:P,plans:P,outcomes:P,rootSet:P,unresolved:P,policy:BlobRef`。previous仅genesis为null，event.seq=head.seq；seq逐次+1。 |
| anchor | `namespace:U,genesis:Ref,seq:D+,head:Ref`。作为AnchorCAS的完整compare值，绑定head.seq与namespace。 |
| inventory | `resourceID:K,ownerDomain:U,state:E,locator:Locator,object:DataRef?,placement:Placement?,sensitivity:E,origin:BlobRef,members:P?`；state=ALLOCATED/READY/UNKNOWN/UNLINKED_KNOWN；仅尚无确定对象时object/placement可null，UNKNOWN永不候选。sensitivity=PUBLIC/PRIVATE/SECRET。 |
| hold | `holdID:U,owner:U,reason:E,targetSet:P,rootToken:BlobRef?,opID:U?,opSeq:D?,plan:BlobRef?,state:E,acquire:BlobRef,release:BlobRef?,unknown:BlobRef?`。reason=READ/BUILD/BACKUP/CURRENT/HISTORY/PENDING/RECOVERY/AUDIT/EXTERNAL；state为§1的hold状态。opID/opSeq成对有值或null；release只RELEASED_KNOWN可有值。 |
| event | `transitionID:U,seq:D+,owner:U,action:E,subject:U,targetSet:P,before:State,after:State,evidence:BlobRef?`。action=ACQUIRE/EXTEND/TRANSFER_ACCEPT/DRAIN/RELEASE_KNOWN/RETAIN_UNKNOWN/RECLAIM_PREP/UNLINK_OBSERVED/RECLAIM_FINAL。State=`class:E,value:E`，class只hold/reclaim，value严格属对应状态机。action对应合法边，否则拒绝。 |
| cut | `cutID:U,owner:U,mode:E,token:Token,sourceMutationSeq:D,C:DataRef,W:BlobRef,V:BlobRef?,SB:BlobRef,sourceImage:BlobRef,witnessImage:BlobRef,layout:BlobRef,copies:DataRef,policy:DataRef,closure:P,recoverySet:P,dependencies:P,bundle:BlobRef,coverage:E,receipts:P,final:Axes`。mode/coverage沿Q7固定枚举；V只CLEAN_COLD可null。C允许Q5明示LEGACY_V10封装，不能伪造Q12空root。 |
| delete-plan | `deleteID:U,token:Token,policy:BlobRef,entries:P,ownerProofs:P,maxFiles:D+,maxLogicalBytes:D,maxAllocatedBytes:D,notBefore:D,expires:D,approval:BlobRef`。entries必须为delete-items树；窗口单位Unix秒，expires>notBefore；未知physical上界不得写0。 |
| delete-item | `resourceID:K,inventory:Ref,reason:E,expectedPlacement:Placement,expectedSHA256:H,expectedLength:D,ownerClosure:BlobRef,eligibility:BlobRef,approvalScopeKey:K`；reason仅REGENERABLE_SCRATCH/UNPUBLISHED_RESIDUE；证明绑定同一resource/实例。 |
| restore-plan | `restoreID:U,cut:Ref,latestAnchor:BlobRef,binding:H,oldInstall:Install,newInstall:Install,ownerClosure:BlobRef,bundle:BlobRef,input:P,expectedOutput:P,approval:BlobRef,noReplay:Bool`；noReplay只能true。Install见下；两者明确不同物理安装映射，同authority。 |
| operation-state | `operationID:U,resourceID:K?,kind:E,phase:E,plan:Ref,oldInstall:Install?,newInstall:Install?,items:P,axes:Axes,evidence:P`。kind=BACKUP/RESTORE/DELETE；phase沿Q7各状态机，DELETE为PROPOSED/RECLAIMING/PARTIAL/COMPLETE/UNKNOWN；install仅RESTORE非null。resourceID仅逐项结果非null；本type承载RestoreIntent/逐项结果。 |

公共复合值固定序：

- `Token=(incarnation:U,publicationSeq:D,rootSet:P,ledgerSeq:D+,pinEpoch:D)`；只是来源/竞态输入，磁盘token不复活原进程。
- `cut.sourceMutationSeq`必填D，属于同次原owner的source counter，不能用ledgerSeq/pinEpoch/publicationSeq代替。OWNER_LIVE_EXACT和CLEAN_COLD均取实际值；0仅可为实读的0，不代表未知；该模式无受控counter即无法生成完整cut，不塞进未指定receipt。capture在activity保护及WriterGate内读取n，完成实际source/witness像与C/W/V/SB捕获后再次核counter=n；capture receipt必须显式带相同n、owner/incarnation及实际sourceImage绑定，否则拒绝。source相关mutator仍全部遵Q5第152行参与同gate/counter。
- 放gate后合法新业务可推进counter，已封口cut保持历史值，不因此冒称当前source仍静止；后续若用于Q5发布，EnterPublishing仍按实际counter、精确B及原Q5条件重核，变化即STALE而非用cut/ledger替代。codec仍为未注册候选1；v2严格字段集合拒绝缺少此字段的v1 cut。
- `Locator=(contextID:U,segments:[S])`：1..8段，每段≤128B；禁空段、`.`/`..`、斜线/反斜线/冒号，须匹配批准slot/固定对象路径；ALLOCATED也须准确locator，placement已知时contextID一致。
- `Placement=(contextID:U,role:E,copyID:U?,volumeIdentity:BlobRef,parentIdentity:BlobRef,fileIdentity:BlobRef)`；role=PRIMARY/REPLICA/CONTROL/PRIVATE_SLOT；前两者copyID必需，其余null。实际identity由平台validator核，不把数字FD持久化当身份。
- `Install=(binding:H,source:BlobRef,witness:BlobRef,copies:DataRef,layout:BlobRef,locations:BlobRef)`；locations由批准配置定位，不让对象自选任意路径。
- `Axes=(io:E,unlink:E,durability:E,close:E,join:E,dependencies:E)`；各轴=NOT_STARTED/COMPLETE/FAILED_KNOWN/UNKNOWN/NOT_APPLICABLE，NOT_APPLICABLE须由kind固定证明，不能替代UNKNOWN。

交叉校验：head各索引对应同名tree，previous/head/event禁止混type。ACQUIRE与TRANSFER_ACCEPT为PROVISIONAL→HELD，EXTEND为HELD→HELD且集合只扩张；DRAIN使非释放态转DRAINING，RELEASE_KNOWN仅DRAINING→RELEASED_KNOWN且真实收尾证明齐全；未释放态可转RETAINED_UNKNOWN，未知澄清前不能释放。reclaim枚举NONE/RECLAIMING/UNLINKED_KNOWN/RECLAIMED/DURABILITY_UNKNOWN/RETAINED_UNKNOWN；PREP仅NONE→RECLAIMING，OBSERVED记实际unlink轴，FINAL仅全轴已知完成才RECLAIMED。完成phase要求适用Axes均COMPLETE，NOT_APPLICABLE由kind固定；operation/plan的kind及ID、delete-item与inventory的hash/长度/placement一致。Q5_VALUE/receipt等validator缺失即BLOCKED。

页的tree固定枚举inventory/holds/allocations/plans/outcomes/rootset/unresolved/targets/closure/dependencies/receipts/results/evidence/delete-items。tree到value.type有固定validator：inventory/allocations/targets→inventory；holds→hold；plans→cut/delete-plan/restore-plan；outcomes/results→operation-state；delete-items→delete-item；其余引用集合也须通过上述DataRef包装inventory记录，不塞任意JSON。rootset不可由清单自报，须与Q3/Q5真实来源核对。

leaf按K严格递增且唯一；非空count=items数、low/high精确首尾，空leaf仅count=0/items=[]/low=high=null。branch不得空，子level逐减、同tree、边界/计数逐项核实，children范围严格递增不重叠，count checked求和。**不是把数值区间空洞当漏历史的许可**：枚举必须访问每个child并核其真实EOF；业务引用完整性另按Q12/Q5逐边验证。

大集合全部经P，不容无限内嵌数组；Ref不得指向不符type。页循环/重复引用改变集合、超深度/总预算、count溢出均拒绝。visited/反向引用/差集用Q4有界外排，不建全量map。总数按真实policy限值，缺值/无限值=INVALID；cursor绑定head/cut/tree/lastKey/rootRef，head变化失效。

### 4.3 head提交与未知结果

新head及其完整COW页/记录在控制目录先O_EXCL写/核/Sync/Close/目录barrier。`AnchorCAS(expectedAnchor,newAnchor)`仅在expected精确一致时原子选择新head，并给KNOWN_COMMITTED/KNOWN_NOT_COMMITTED/UNKNOWN结果；head seq不是authority revision。genesis.seq=1、previous=null、首event=ACQUIRE真实根hold；其余previous是seq恰少1的head。恰一个event对应一个head，映射同点生效。head内proof只含既有输入/预提交/关闭事实，不含自身hash；最终CommitReceipt在head外绑定结果，避免自引用。

正面hold在AnchorCAS成功前已有PROVISIONAL内存保护；release在CAS及真实收尾均成功前不撤。UNKNOWN同时保留前后head和transition，GC_DISABLED；旧/新都不凭max seq选中。恢复待原IO确已终结后只读判定anchor，未判明不重提交原动作。

Expected参数为完整Anchor或显式ABSENT；ABSENT只用于原source owner另许的全新Q7 namespace，初始化完成前GC关闭。已配置namespace的文件缺失不等于ABSENT，不自动重建。

AnchorCAS需原owner批准的**独立可信控制位置/抗回退前提**，不把普通数据目录自报head当可信最新，也不借新Q7字段修改Q5 witness。其后端未在本稿实现，无法证明原子/耐久选择或最新下界时**BLOCKED_CONTROL_ANCHOR**。这是明确的共同实现前提，不是默认某平台文件rename已提供全部语义。

## 5. Q6可信来源、恢复包与旧reader拒绝

提议新配置格式名`storage-admission-q7/1`（未注册），完整保留Q6 StorageAdmissionConfig字段/顺序，末尾追加`q7Binding`，顺序为：`namespace:U,controlLocationID:U,anchorLocationID:U,genesis:Ref,codecDescriptorSHA256:H,retentionPolicy:BlobRef`。位置ID仅在批准本地配置中映射路径/实际身份，不能由页内容覆盖。启用Q7时必需，旧格式额外字段不得被忽略。

RecoveryBundleManifest在现有字段之后**明确追加**`q7ControlFormats`：数组≤8，按format/version唯一排序；每项顺序`format:S,version:D+,descriptorSHA256:H`。本版只允许一个`w7-q7-control/1`条目；descriptorSHA来自最终独审的本合同描述原件，不是任意注册表字符串或本文自嵌hash。

复用Q6 `artifactSHA256s/sourceReviewRefs/runtimeMatrixRef/publicationProofRef/entrypointCapabilities`验证：真实编译parser、control codec描述、支持平台及source review必须绑定同一受信发布链。新增required features精确名`retention.q7.1`、操作能力`q7.inspect.1/q7.backup.1/q7.restore-same-authority.1/q7.delete-detached.1`；单有inspect不能写、restore不能删或跨设备激活。未知版本/feature默认拒绝，不动态下载解析器。

启动先识别Q6源/见证及Q7配置/anchor；未知control/pending先分派专用恢复，普通open不得以ledger缺失seed新源。已有S1/W1双fence仍保持，不能声称新增q7文件会让旧reader必拒。Q6 SupportedArtifactSet里的CLI/Server/library/maintenance/projector每条入口都须拒绝未知required feature；若任何已支持reader接受S1/W1却忽略Q7要求，本联合启用为**BLOCKED_OLD_READER_FENCE**，不能只宣布淘汰该入口规避矩阵。需另审可被该旧实现实际检查的fence，本文不发明DDL或注册v11。

恢复包只识别已存cut/计划/结果；Q5 Pending/IMPORT_BRIDGE仍先按原联合协议识别，不能让Q7普通动作消费。RestoreIntent采用operation-state(kind=RESTORE)完整closure。冷安装激活的安装CAS与source/witness成套判定未证明时只到VERIFIED_COLD；不得借控制codec完成而签恢复成功。

## 6. J7-P：有限预算与平台能力

沿Q4 Reservation，仅增BACKUP/BUILD/RECLAIM/RECOVERY的role/phase，七lane不变。ceiling必须有限；缺值/unknown/no-limit不是0，无保守上界则BLOCKED_BUDGET，已发生未知仍计最坏责任。

逐卷分开登记`existingDurable, newControlPages, privateImages, dataOutput, sortSpool, SQLJournal, directoryMetadata, retainedUnknown, finalizationReserve`。共享extent未知不扣重，两个实例默认分别计；Q5 finish/recovery reserve不得给控制GC借用。Anchor/head提交也要预留失败证据与两head保留峰值。所有控制记录、cursor页、counter遍历都有FD/内存/字节/时间上界；实际释放必须close/join或allocated观测有证，不按预计unlink量预发credit。

平台profile绑定artifact/OS/FS/volume/VFS/证据ref；逐项SUPPORTED/UNSUPPORTED/UNKNOWN，后两者拒绝操作：

| 能力 | 所需操作/判据 |
|---|---|
| BoundNamespace | Q3实际dir/ancestor/volume身份、无别名和同ownerNamespaceLease；所有Q7 IO必需。 |
| DurableControlCAS | §4完整closure+独立anchor的原子/耐久/回退边界；所有持久hold/reclaim必需。 |
| ExactOwnerCut | 源/见证在同owner静止边界的完整像及真实close；backup必需，不能用普通live file copy冒充。 |
| StableIdentityUnlink | §3持续锁内exact实例操作；delete必需，fstat后解锁的路径unlink不支持。 |
| DirectoryDurability | 对实际受影响目录/祖先barrier，不是空实现；control选择、删除、安装分别需证明。 |
| ColdInstallCAS | 原owner结束、新旧整套安装识别/选择/恢复；restore激活必需。 |

Linux有openat/rename不等于通过；macOS Sync不自动证明掉电耐久；Windows dir Sync no-op不合格。均无默认SUPPORTED，不停既有合法业务；预算足不替代能力。

## 7. 逐文档insert/replace（只提案，未编辑原文）

必须联合接受后发布，不因本稿存在而称原协议已兼容。

| 目标 | 拟插入/替换的规范条款 |
|---|---|
| Q3 §3.3、§4.1–4.2、§9 | 插入§1–2保留原runtime activity guard的完整锁序、Close/join/ControlWriter等待责任，以及同一ViewMu、pinEpoch、ReadLease原子登记/释放和发布保护并集；以§3补充reclaim限制。原Q3验证、旧lease及缓存边界不变。 |
| Q4 §2.2、§3、§8–10 | 插入§2 hold/transfer/UNKNOWN和§6控制页、anchor、双head/namespace账；仅追加role/phase枚举，不改Reservation字段/七lane。 |
| Q5 §3.3、§6 O0–O4、§10–11 | 保留第144行activity guard锁序及第146–152行实际sourceMutationSeq检查；补§1等待/Close责任、BUILD/Plan绑定、T_PREP前持久hold、同临界区Install及重启并集；释放遵§2.4。JP1–JP8/两像/C0/C1/事务/APPEND_COW不变。 |
| Q6 §5.1–5.3、§6.3、§8、§11 | 追加§5配置/包字段及strict codec/feature检查、control恢复分派、全入口矩阵；S1/W1/IMPORT不改，安装未证BLOCKED。 |
| Q7 §2.2–2.3、§5–6、§8 | 以§1–6替换J7-L/R/P抽象接口说明；永久历史/秘密/UNKNOWN门禁不变，旧manifest不宽松兼容新codec。 |
| Q12 | 零改动：不增typed kind，不截previous，不改root/APPEND_COW语义。 |

## 8. 共同实现依赖仍BLOCKED

缺compiled control/Q5_VALUE/receipt/image validator、可信发布或AnchorCAS后端/独立最新下界：**CODEC/TRUST BLOCKED**。有ReadLease/adoption/发布未接同一barrier：**INTEGRATION BLOCKED**。真实锁/barrier/cut/安装、有限预算/backing未证：**PLATFORM/BUDGET BLOCKED**。旧reader全入口拒绝或安装唯一选择未证：**UNSUPPORTED/VERIFIED_COLD**。

需实证新hold先/后于reclaim、两head崩溃、UNKNOWN保留及逐项收尾；不生成测试用例或执行安排。备份/恢复/删除各需新许可，秘密外运/跨设备另需用户批准。未签票/迁移/GC，W6/W7总体未通过。

## 9. 固定输入及审查引用

`D=docs/architecture/2026-12-27-clipboard-`；`E=.test-artifacts/w7-archive-design-20261227/`。表内hash对完整字节；Q7为已发布12-28文档。输入在写本稿前再次核对，未运行Git/产品/远端。

| ID | 路径（按D/E展开） | SHA256 |
|---|---|---|
| Q12 | `Dhierarchical-protocol-candidate.md` | `7d13a3bdcf50deadd13a677e53f07e40a3e63ea5ffda13436245ec4528a21cdd` |
| Q3 | `Dstable-read-protocol-candidate.md` | `62a5538b0639e81c43f94dbcae3674516b6d5d6bc2dd4c923c9a20c0a35c5266` |
| Q4 | `Dresource-budget-candidate.md` | `f4be5293348953b9a218d74a01cbcf6008711b911944970318ca0eb1844760ef` |
| Q5 | `Droot-commit-recovery-candidate.md` | `6d1a6e283bd862d99e87b4dc08595e11cee7af5781f1d59c6be02e4497b6f9d2` |
| Q6 | `Dversion-admission-candidate.md` | `89b9cf4cd45660bedd8f2c73537d5cdefc811171f68df01777cf5e6a76d5aba1` |
| Q7 | `docs/architecture/2026-12-28-clipboard-retention-backup-candidate.md` | `a9e6007d505f0c4b8cde0944ff313a773f7c80665ae41785c5f2846d41e69637` |
| R7 | `Eretention-backup-q7-candidate-v1-independent-review.json` | `1878677db87666f9241c81a368d3afb627560220785abae2d3083cdb2fc7f99b` |
| P7 | `Eretention-backup-q7-publication-review.json` | `76c84dffbeedc8fc7c30264b03ff1387d07c52924fa0de3bd53b62d62c016afd` |
| P56 | `Eq56-publication-review.json` | `a0cf1254567a915f3596e2715e028369e0cc8a011d8dd044639a052ed6e33978` |
| BASE | `Eretention-backup-q7-commit-receipt.json` | `2a73022bcad52564c4067a5e0e9f588f996714947d95984ffaf63ceb79402327` |


## 10. 本次发布及接点整合边界

原v2候选SHA256 `d2c422f8384cb40d15757cdad0d7961a48946c101353bdb9d10c5f27cdf954f7`；Curie有限复审`SOURCE_ONLY_PASS`，报告`.test-artifacts/w7-archive-design-20261227/q7-joint-amendment-candidate-v2-independent-review.json`，SHA256 `563409c62ce60e2ff29f326ae0f1aebdb041d64c35d3cb8a78d175ef3aa6dddf`。原v1和BLOCKED审查保留，不回写历史。

§7的目标接点以五份原候选文档末尾的同名“Q7联合候选接点”实现设计整合：仅在这些列定接点，以本联合规范的精确合同补充/替代原抽象J7接口；无关规范不变，Q12零改动。§9记录的是整合前固定输入，不声称是追加接点后的文件哈希。

本次只将J7-L/J7-R/J7-P在候选设计层定案，不注册新格式，不声称compiled validator、AnchorCAS、平台barrier、锁实现或发行支持集已存在。§8列出的CODEC/TRUST、INTEGRATION、PLATFORM/BUDGET以及W6核心串行门禁仍有效；不得据此调用backup/restore/delete。
