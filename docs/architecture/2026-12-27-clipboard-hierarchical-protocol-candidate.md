# W7 分层归档协议候选 v2：Q1/Q2 字节、字段与成员一致性

- 日期：2026-12-27；design owner：Gauss；独立 reviewer：Halley（仅 SOURCE_ONLY/PROPOSED 存档复审）。
- **SOURCE_ONLY / PROPOSED / 未注册、未实施、不可执行。** 本文不是格式批准、迁移/启动许可、W6/W7 验收或密码安全证明。
- 存档来源：`.test-artifacts/w7-archive-design-20261227/protocol-candidate-v2.md`，49,986 B，SHA256 `21d7b794fe0611e5f9b96fca003d14994c6ff44123490ac2410fc4113bc9bc48`。本次仅交付设计文档，不改已存档 ADR、proposal、旧原件、产品、测试或配置；不远端、不运行候选、不签票。
- 承接 `docs/architecture/2026-12-27-clipboard-hierarchical-archive-adr.md`（提案存档审查通过，不是完整设计批准）与原 `proposal.md`。只细化 Q1/Q2；Q3/Q6 及实施门禁不因本稿关闭。
- v2 仅修正 Halley 的 Q2-B1 与 reviewer 标记，保留 v1（SHA256 `1f4f2a2a34e93963c92b6799b6bf00160f8db72ed96ea6f253e37d2e8f5827b5`）为 BLOCKED 原件。依据 `protocol-candidate-v1-independent-review.json`，18,189 B，SHA256 `49fd9fb0051367ba5ab9700b9cd25ac8ebe1accd0f77f5c421f6ce83c5f59c79`；源候选提交后，Halley 有限复审为 `SOURCE_ONLY_PASS`：只解除 v2 的 Q2-B1，可作为提案存档；复审 SHA256 `12c7190af1b84ad8fc9793a2559bc8b14f518335f4b9e491429075715df73bbb`。这不关闭 Q1/Q2，更不关闭 Q3–Q8。文档修订号变化不注册/修改 `w7-pc1` 候选格式。
- 下文 `w7-pc1/*` **全部是本文的候选标签**，不是已分配产品 format、schema fence、版本号或 CLI。尤其没有注册 v11，也不复用 v10 标签承载新语义。实施前仍须版本/兼容审查和 W6 对应格式门禁。

## 1. 从实际源码得到的约束（先于新协议）

| 源位置 | 必须沿用的事实 |
|---|---|
| `core/clipboarde2ee/metadata_archive.go:3–13` | `MetadataArchiveRecord` 只证明历史副本，不证明 freshness、不授权 startup；Counts 顺序固定为 disposition/exchange/confirmed/receipt/outbox |
| `core/clipboarde2ee/history_segments.go` | manifest/record/generation 的字段顺序、JSON tags 及数值类型已有定义，不可套新规则重写 |
| `clipboard_external_archive_rows.go:25–30,82–169` | 五类固定字段/类型、approval 原 bytes、合法域；receipt expiry 可以是负数，不能统称“历史时间必须正数” |
| `clipboard_external_lookup.go:85–94,122–187,238–322` | header/row typed canonical 比较、LF 完整性、类型内排序与局部父项语义；历史按储存值验证，不调用当前时钟重解释旧行 |
| `clipboard_history_segments.go:101–136,205–276` | 原 manifest 是 Go Marshal 后加一个 LF；逐段 bytes/lines/digest、原 archive 摘要、parser finish 与重新切分结果都需一致 |
| `clipboard_segment_index.go:72–89` | `makeSegmentIndexKey(kind0..4)` 为 tag1..5，kind5/tag6 是 parser 私有 outbox counter，不是业务历史成员 |
| `clipboard_runtime_disk_index.go:164–209` | runtime seq 也用 tag6，但属另一临时索引域；page 用 tag7，seq 编码 big-endian；不能直接混用两种 tag6 |
| `clipboard_runtime_generation_runs.go:135–169,252–277` | 全局父项/seq/page 检查；disposition key 是十进制字符串字节序，另算每 issuer 的**数值最大 cursor** |
| `clipboard_segment_authority.go`、`clipboard_segment_repack_head.go` | 权威由独立 witness + 当前 head/binding 选定；repack base 与来源 tip 必须验证，不是按 catalog 最大 revision 选“最新” |
| `clipboard_segment_chain.go` 与 `clipboard_segment_append_apply.go:77–168` | 离线 cumulative snapshot 链与运行期 delta 权威是两种模式；前者会比较旧成员/增量，不能把所有 registered snapshot 直接并入后者 |

本轮实际只读 wire、loader、codec 及其 networkidentity 校验/投影依赖。源文件摘要见末尾；没有调用产品函数、编码器、构建或测试。未读取私钥、DB 或活跃 Book/自然源。

## 2. 首先定义“哪些历史属于当前 authority”

### 2.1 初次迁移只支持精确选中的 clean v10

本候选 v1 的导入入口只接受：原安装/独立 witness 的排他维护责任已确认；无 runtime/append/repack/compaction 未决 transition；原 source checkpoint、clean witness 的 `(binding,revision,digest)`、当前 canonical head、source receipt binding 和两副本全部按旧入口对账成功。

**SelectedOld** 严格等于旧 `loadRuntimeRuns` 路径实际选择的 baseline/repack base 加当前 head 的有序 append log。按原 `basePrevious`、`repackRecord`、generation/append commitment 验证整条选择链；原 chain 的零前驱仅在旧函数明确允许处成立。迁移器不得：

- 对 catalog 中所有 record 做 union；只看最大 revision、目录 mtime 或对象自报 `Source`；
- 把历史 inspection/`FreshnessProven` 字段或一个合法 `MetadataArchiveRecord` 直接当启动授权；
- 把过去的 cumulative snapshot 中已被替换的旧分支、旧值、原地重复表示重新加入当前权威。

初始新根的逻辑成员必须与 **SelectedOld 逐条相同**，不是“包含 SelectedOld 且计数更多”。source/witness 的 freshness/admission 仍由原协议加未来新绑定门禁判定；新 root 只是其提交对象，不能自证 freshness。

### 2.2 authority、provenance 与重复表示分域

- `authority`：当前根选择的逻辑原行集合，每个 `(业务类型,logical key)` 恰好一次。五类 unique logical rows 才计入 W7 的 262144 边界。
- `provenance`：已注册但非当前选择的 snapshot、旧 canonical catalog record、旧 head/前像和替代物理表示的来源材料。保持原 bytes/关联，不进入当前查询/去重判定，不增加 authority counts，不用于撤销当前分支。
- 同一 cumulative snapshot 集合内反复出现的同一行是重复物理表示，不是新增逻辑历史；也不能把两副本、索引辅助项、root 版本、日志或 provenance 算作新增行。
- **冻结的保守冲突规则**：SelectedOld 或新 authority 的不同输入位置出现同一业务 logical key，两份原行 bytes 相同也拒绝 `DUPLICATE_AUTHORITY_KEY`；bytes/旧 rowDigest 不同则拒绝 `CONFLICTING_AUTHORITY_ROW` 并保留两份输入/来源。增量遇到任何旧 key 同样拒绝，不采用 latest-wins、按 revision 选值或覆盖旧原行。
- provenance 内相同 key 的多个表示可以原样并存；若与 authority 不同，报告“非权威历史表示差异”，不自动合并/抹除/升级。只有按原精确 head 证明被选中的行能进入 authority；选择关系无法证明即 BLOCKED，不用冲突策略替代选择证明。
- 对其他旧布局、catalog-only 源、正在恢复的源，v1 **不定义迁移许可**。不得借“字段可解析”自动支持。

## 3. 编码域、canonical bytes 与上限

### 3.1 新类型的公共类型规则

`D`：JSON string，内容为 `0` 或 `[1-9][0-9]*`，数值范围 0..9223372036854775807；`D+` 限 >0。禁止 number、`+1`、前导零、`-0`、指数、小数、空串及 null。historyEpoch/revision 的操作推进另外预留 running/clean 所需空间，溢出前拒绝，不环绕。新 root/page/shard 的计数、字节、offset、层级与总量一律 D，不经 float64 或 JS Number；业务原行及 legacy Source 是下文的**例外旧编码域**，绝不隐式转换。

`H`：64 个 lowercase hex，表示确切摘要字节；不把空串、全零占位符当“未知/没有”。绑定必须等于旧安装真实 witness binding。`K104`：208 个 lowercase hex，对应 104 个固定 key bytes；`K8`：16 个 lowercase hex，对应一个正整数的 uint64 big-endian（值仍≤MaxInt64）。UUID 字段须规范 lowercase hyphenated UUID、非零；新 copy ID 的实际值以后单独固定，不在本稿生成。

所有**新对象**：UTF-8，无 BOM/CRLF/缩进/空格/尾随空白；固定字段顺序就是各表列出的顺序；大小写精确；无 `omitempty`；空数组必须 `[]` 而非 null；boolean 只允许表中常量。所有字段必须出现。只有表中明确 nullable 的字段允许 JSON null；不得用 `""`/全零 H/空对象替代 null。新字符串均为限定 ASCII（枚举/H/K/D/UUID）；不做 Unicode 归一化、大小写折叠、路径清理或 JS 重编码。

解析先在有界 token/深度内拒绝未知字段、重复键（递归，包括嵌入 legacy 类型）、不正确类型/数组长度，再以固定 typed encoder 重编码逐字节比较；**只用普通 map/json.Unmarshal 最后值覆盖不能算验证**。禁止 NaN/Infinity、后接第二 JSON 值、缺字段、bool 当整数；canonical 整数/base64 必须与对应旧/新类型精确一致。纯新对象的最大 JSON 嵌套深度建议 16，流式结构树最大层数另见上限；旧原 bytes 不套新对象的字段重排规则。

### 3.2 新对象摘要与引用（不替换旧 Digest）

`C(T)` 是按表序生成的单个新 JSON 对象，不含 LF。普通新文件 bytes 为 `C(T) || 0x0a`，**恰好一个 LF**；索引 shard 为下文有界 JSONL。所有新内容引用均为固定对象：

| 字段（顺序） | 类型 | 要求 |
|---|---|---|
| `kind` | 枚举 string | 仅下文已定义的对象种类；接收位置还要核验特定 kind |
| `objectDigest` | H | `SHA256(ASCII("w7-pc1") || 0x00 || ASCII(kind) || 0x00 || 完整文件bytes)` 的 hex |
| `byteLength` | D+ | 必须等于真实 EOF 长度且≤该 kind 上限；不是读取者可以放宽的建议 |

kind 枚举：`root,source-anchor,copy-set,policy,page,index-page,index-shard,unit,archive,provenance-item,legacy-head,legacy-catalog-record,legacy-manifest,legacy-part`。后四类的**载荷是原样旧 bytes**（不补 LF、不重编码）；父引用的 `objectDigest` 是新的容器引用域，原载荷内部/原 Source 的 `Digest` 属旧域，两者不得互填。

每副本候选对象名可确定为 `objects/<kind>/<objectDigest[0:2]>/<objectDigest>.obj`；不从网络/对象内接受任意路径、`..`、符号链或别名。该名字仅是定位提示，**不是正确性、身份、授权或内容证明**（Q3 仍 OPEN）。新 root 不含自身 digest，避免循环摘要；引用根在 witness/source binding 外部保存。

### 3.3 必须保留的旧编码/摘要规则

| 旧对象/字段 | 原规则，必须调用既有逻辑验证 |
|---|---|
| `MetadataArchiveRecord`（含 manifest 的 Source） | 字段序 `version,revision,checkpointDigest,digest,bytes,counts,publicationMode`；Version 是 JSON integer 1；Revision 是 positive int64 的 decimal **string**；Bytes 是旧 JSON int64 **number**；Counts 是五个旧 int64 **number**。保留旧合法域、上限/PublicationMode 枚举，不用新 D 重编码 |
| archive JSONL | header 序 `format,binding,revision,checkpoint`，format 仍 `aih-clipboard-metadata-archive/1`；每行 typed Go Encoder 输出并带 LF；Source.Digest 为 header+全部原行+各 LF 的完整旧 SHA256 |
| row | `{"table":...,"values":[...]}` 的旧 typed Go Marshal bytes（不含末 LF）；旧 RowDigest=SHA256(该原行无 LF)；物理 JSONL 中仍必须有 LF |
| legacy manifest | `HistorySegmentManifest`/SegmentRecord 既有字段序、数字类型，`encodeSegmentManifest = json.Marshal(typed manifest)+LF`；ManifestDigest 为该原 manifest **含 LF**的 SHA256；原各段 Digest 为该段完整原 bytes（含所有 LF）的 SHA256 |
| legacy generation chain/append | 分别通过 `segmentChainCommitment` / `segmentAppendCommitment`：各自已有域分隔；Go Marshal(binding)+LF；Go Marshal(g 且 Digest="") **不加末 LF**。保留旧 full struct 字段，不能新字段排序后重算覆盖旧 Digest |
| delta digest | `newSegmentChainDelta` 的既有 `aih-clipboard-history-delta/1\0` 加其按旧规则选择的原行+LF；不可用 index digest/全体历史摘要代替 |
| v10 head / catalog record | 原 canonical Go Marshal，无新文件 LF；通过 `readSegmentAuthorityHead` / `archiveCatalog` / repackRecord 等原核验；路径、appendLog 和 RepackBase 字符串内容也不规范化改写 |
| disposition runtime projection | `historyDispositionDigest` 是 `SHA256(json.Marshal(values))`，既不同于 rowDigest，也不是 approval digest |
| runtime scratch | `runtimeHistoryDisk.tag` 是原 HMAC-SHA256(进程私有 secret, BE64 offset || 原 200B data)；不是持久根/对象摘要，也不导出 secret 或重用上次 scratch |

新对象中的 `legacySource` / `legacyGeneration` 子对象分别**委派给原 fixed Go 类型 codec**；其内部 numbers 不变。原 manifest、原行、旧 head/catalog raw bytes 另行保留。全局总量的 D 编码与单个 legacy Source 的数字字段不是同一格式。新 `objectDigest`、旧 manifest Digest、archive Digest、rowDigest、values digest 各用不同名称，不以“都叫 SHA256”互换。

### 3.4 候选设计上限（未验预算）

- 普通新 root/anchor/copy-set/policy/unit/archive/provenance-item/page/index-page 每对象≤65,536 B（含 LF）；page fan-out/点条目≤128；树高 level 0..7、最多8层；新 JSON line≤8192 B（不含 LF），普通 page 可是一条≤64KiB的单对象而不受 shard 的逐行上限。
- 索引 shard≤16,777,216 B，header≤65,536 B，record line≤8192 B，records≤32768；同时满足字节与条数上限，不因其中之一未满而忽略另一项。
- 原 legacy-head≤32768 B，catalog record≤4096 B，manifest≤512KiB，part≤2MiB；legacy archive 单元仍≤16MiB/65536行，原每类主体/单代检查保持。epoch≤32个 unit/64MiB/262144行；**全局总量不随 epoch 重置**。
- 本稿不提高现有常数或注册新配额。新全局 quota 必须以 policy 显式固定、可高于旧累计值但有限；没有已填 RSS/FD/磁盘/时限预算时，不存在“可执行”的默认 profile。

## 4. 全部新对象字段（表列顺序就是 canonical 顺序）

记 `R(kind)` 为上述引用且 kind 必须相符；`P(tree)` 为 R(page) 且 tree 相符；`I(lane)` 为 R(index-page) 且 lane 相符。以下所有新对象的 `format` 固定为 `w7-pc1/<kind>`；`binding` 固定为同一真实旧 witness binding。凡列出 format/binding 的位置均必需，不隐含省略。

### 4.1 Root / 绑定 / 初始选择

**Root**：字段序为：

| 字段 | 类型/约束 |
|---|---|
| `format`,`binding` | 以上常量/H |
| `historyEpoch` | D+，根切换序号；不是 key epoch、代数、OS boot 或 witness revision；初始1，此后仅+1 |
| `previous` | R(root) 或 null；仅初始为 null；非初始必须是本次操作前真实被 witness 绑定的根 |
| `origin` | R(source-anchor)，固定指向最初的精确 v10 迁移来源，后续不得换成其他 catalog 分支 |
| `copies` | R(copy-set) |
| `policy` | R(policy) |
| `authority` | P(authority)，当前全部 unit 的目录（不是只列本次 delta） |
| `provenance` | P(provenance)，来源记录；绝非业务索引 fallback |
| `indexes` | 固定对象，序 `disposition,exchange,confirmed,receipt,outbox,seq,page`；值分别 I(primary-disposition/exchange/confirmed/receipt/outbox/aux-seq/aux-page) |
| `totals` | 固定对象，序 `uniqueRows,counts,generations,epochs,rawArchiveBytes,indexRecords,outboxHigh,provenanceItems`；标量均 D，counts=[5]D，indexRecords=[7]D |

`uniqueRows=sum(counts)`；五类 counts 来自去重规则成功后的**逐条扫描**。generations/epochs 为当前选择的实际描述数/非空容器数，不算 previous roots；rawArchiveBytes=当前选择的每个 archive Source.Bytes 一次之和，含各 header，不含副本倍数、provenance、索引、日志。indexRecords 的前五项等于对应 counts，最后两项各等于 outbox counts；outboxHigh 为全体 authority outbox 的数值 max seq，空为0，不能借此降低本地 SQLite watermark。

**候选 WitnessArchiveBinding**（只是协议投影，未给生产 DDL/版本 fence）：字段序 `format,binding,historyEpoch,root,copies,policy`，format=`w7-pc1/witness-binding`，其余分别 H/D+/R(root)/R(copy-set)/R(policy)。source 的 archive binding 必须精确指向同一组值；旧 witness `(revision,state,digest)` 仍是独立的动态状态，不用 historyEpoch 替代。witness-binding 自身不在普通对象 kind 枚举内，不作为对象文件保存/自证授权。版本/fence 如何注册及所有旧入口如何拒绝仍 Q6 OPEN。

**SourceAnchor**：字段序 `format,binding,sourceLayout,sourceCheckpoint,sourceWitness,head,selectedUnits,provenanceInventory`。

- sourceLayout 固定 `v10`；sourceCheckpoint 为 H，等于原可信 source 精确像摘要。
- sourceWitness 固定字段序 `revision,state,digest`；revision D+，state=`clean`，digest H；必须与实际持锁校验的旧 witness 和 checkpoint 对齐，不是来自 snapshot 自述。
- head=R(legacy-head)，保存原 canonical head bytes（无新 LF）。selectedUnits 为有序 R(unit) 数组，1..32项，逐项等于旧选择路径的 baseline/repack base 与 append；不从所有 catalog record 推算。
- provenanceInventory=P(provenance)，初始来源清单；初始 Root.provenance 必须同引用。后续可保留追加来源，但 origin 不变。

**CopySet**：字段序 `format,binding,primary,replica`。两个 slot 都是固定对象 `role,id`；role 分别=`primary`/`replica`，id 是两个不同的 canonical UUID。实际绝对目录映射/身份由独立批准的本地配置持有，不能让 object 自选路径。逻辑独立性不等于不同物理故障域，见 §9。

**Policy**：字段序 `format,binding,profile,caps`，profile=`bounded-design-v1`。caps 固定序：`maxUniqueRows,maxRawArchiveBytes,maxGenerations,maxEpochs,maxObjects,maxPhysicalBytesPerCopy,maxScratchBytes,maxScratchFiles,minFreeBytes,maxTaskFDs,maxOperationSeconds,maxResidentBytes,maxPrincipalRows`。前12项均 D+，最后[5]D+；操作前必须有精确批准的实际值，空/null/省略不是有效 policy。固定页/单元上限不得被 policy 放宽；超过深度/数量/算术范围同样拒绝。这里不提供可用于签票的具体 profile。

### 4.2 Archive / Unit / ProvenanceItem

**Archive** 字段序 `format,binding,legacySource,manifest,parts`：

- legacySource 为原 MetadataArchiveRecord 子对象，按 §3.3 原 canonical规则；source.Revision 与原 header、manifest.Source 精确相等，Source 字段本身不授权新根。
- manifest=R(legacy-manifest)，保存原 manifest 完整 bytes；其旧 SHA256 必须等于选中 generation.ManifestDigest（原导入时）及原 codec 校验结果，不能拿新 objectDigest 代替。
- parts=P(segments)，键为 ordinal 的 K8，必须从1连续至 manifest.Segments长度；值 R(legacy-part)。每项真实 bytes/原段摘要与对应旧 SegmentRecord 逐一一致。拼接后完整旧 archive Digest/Bytes/行数都要验证。

**Unit** 字段序 `format,binding,generation,epoch,previous,archive,origin,legacyGeneration`：

- generation/epoch 为 D+。当前 authority 的 generation 从1连续，不因 epoch/repack 重置；每 unit 一个 archive；同一 archive 不能作为多个 authority unit 重复计数。epoch 从1连续、非递减，每个≤§3.4容器预算。
- previous=R(unit) 或 null，generation1仅 null，否则必须精确引用上一 generation 的 unit；不能按“能接上某个旧摘要”改选分支。
- archive=R(archive)；origin 只能 `selected-v10` 或 `native-delta`。
- selected-v10 的 legacyGeneration 是**原 HistorySegmentGeneration 子对象**：序 `source,manifestDigest,previousDigest,deltaCounts,deltaBytes,deltaDigest,digest`，完全沿用原 typed wire 数字与字符串，必须经原选链函数核验且 Source/manifest 与 archive 精确一致；包括 baseline/repack source 的真实前驱语义。
- native-delta 的 legacyGeneration 必须 null，不能伪造旧注册/chain approval；其原 archive 的格式仍保持，新的 authority 只由新 root/精确 delta 事务绑定。
- 导入的 legacy unit 是 authority 前缀，后续 native unit 不能插入/替换该前缀。native 单元必须实际增加非零逻辑行；空操作不产生“新代”或伪造超32代证明。

**ProvenanceItem** 字段序 `format,binding,purpose,recordBytes,archive,availability`。

- purpose 固定=`historical-copy-not-authority`；recordBytes=R(legacy-catalog-record)，保存真实旧 catalog record bytes，依旧 parser 验证。
- availability 只能 `bytes-retained`（archive=R(archive) 且 Source 与 record 相同）或 `catalog-only`（archive=null）。catalog-only 明确只保留原记录，**不证明原 archive bytes 已保存/可恢复**，不能生成不存在的旧 bytes。
- 迁移前应批准“现存哪些来源材料必须保留”的精确 inventory；缺失待保留对象或该映射未证明，保留 OPEN/阻断，不能用 catalog-only 擅自降格必须保留的材料。v1 不做远端抓取、历史修复或 GC。
- provenance 树的 key 是该 item 的 objectDigest（H）。原 head、旧 root 链及精确前后像另按 origin/previous 和迁移恢复证据保留，不用 provenanceItems 总数宣称完整来源链。

### 4.3 有限点目录 Page

字段序 `format,binding,tree,level,lower,upper,entries`。tree∈`authority,provenance,segments`；level 是 D 值0..7。键域分别为 K8(generation)、H(provenance item digest)、K8(segment ordinal)。lower/upper 为同域 key 或 null；null 分别只表示 -∞/+∞，绝非一个数据 key；范围均 `[lower,upper)`。根两个边界均 null。

- level=0：entries 为至多128个固定 `key,value` 点对象；value 分别 R(unit)/R(provenance-item)/R(legacy-part)。key严格递增、均落在区间；authority/segments另需全树逐项验证连续的整数序号，不能用边界区间就假定没有漏条。
- level>0：entries 为1..128个固定 `upper,child` 对象，child=P(同tree)且 level=父-1。首个 child.lower=父.lower；每个 child.upper=本项 upper；下个 child.lower=前项 upper；末项 upper=父.upper。有限边界严格递增，除最右端不得 null。因此 child 所辖区间连续覆盖父区间，不重叠、不缺口；不允许省掉某区间然后宣称负例。
- 每个 child 实际 header 要与父要求完全相等；只相信父自报边界而不读 child 不算验证。层级递减且受上限约束，禁止环、跨 tree 引用、混入 provenance 的 unit 或 arbitrary path。
- 空集只用根 level0、两个边界null、entries=[]；不能存在“未找到根文件即空集”。segments 对合法 archive 必须非空。非空树中无空子树；新建树允许不同合法分组布局，但计划摘要必须绑定实际全部 bytes，不宣称逻辑集合相同就有相同根摘要。

### 4.4 全局索引目录 IndexPage 与有界 Shard

IndexPage 字段序 `format,binding,lane,level,lower,upper,entries`，lane 为七个固定命名空间之一；边界均 K104 或 null。entries 的固定字段为 `upper,child`（1..128项），边界覆盖规则同 Page。

- level>0 子为 I(同lane)、level=父-1；level0 子为 R(index-shard)，后者 header 的 binding/lane/lower/upper 必须完全相等。
- 每个索引树根覆盖 `[-∞,+∞)`；分片不能按 epoch 各自查完后取 latest，必须是跨所有 epoch 的单一有序逻辑树。
- 空 lane 是 level0目录一个 child 指向空 shard，二者边界均null；不能省略七个 lane 的任一个根。

IndexShard 是 JSONL：第一行 header 字段序 `format,binding,lane,lower,upper,records`，records D（0..32768）；接着恰好 records 行 entry，每行字段序 `key,row`；key=K104、严格递增，row 为下表 RowRef。每一行恰好一个 LF，EOF 不含额外空行。header/entry 固定序编码，全部文件 bytes 参与新 objectDigest。

| RowRef 字段序 | 类型与意义 |
|---|---|
| `generation` | D+，只能在**当前根 authority**解析，不能指向 provenance/previous root |
| `part` | D+，该 archive 的原 part ordinal |
| `offset` | D，原 part 内相对首字节的 byte offset，必须在经解析证实的行首 |
| `length` | D+，该原行完整长度**含末 LF**；不能跨 part；不指向 header |
| `rowDigest` | H，旧规则 SHA256(原行去掉恰好一个 LF)；只是核验字段，不能替代原 bytes 比较 |

所有五类 primary index 只存指向**完整原行**的 locator，不把96B runtime projection当永久历史。seq/page 辅助项也引用同一 outbox 原行。查询 payload 从该原行严格解析；可派生旧投影但不得丢掉原字段。总量、分片条数、边界及 Ref.length 均须在独立扫描中重算。

## 5. 七个持久索引命名空间与固定 key bytes

**全局索引身份是 `(lane,key104)`，不是单独 tag 或裸 key bytes。** lane 在根字段、所有目录页和 shard header 三处均绑定；key 的 tag/填充再验证为该 lane 的唯一合法布局。比较器统一为 104 个 bytes 的 unsigned lexicographic order；hex只是无损JSON表示。

| lane | key104 的精确构造 | 唯一性/语义 |
|---|---|---|
| primary-disposition | tag0x01 + node71 + decimal(cursor)的ASCII + 0填满最后32B | `(issuer,decimal cursor)`；cursor正整数、规范十进制；**字节序而非数值序** |
| primary-exchange | tag0x02 + node71 + exchangeID32ASCII | `(node,exchangeID)`；旧 historical exchangeID允许全零32hex，不以 ValidMessageID替代 |
| primary-confirmed | tag0x03 + node71 + exchangeID32ASCII | `(node,exchangeID)`，沿用 confirmed 对ID非零等原谓词 |
| primary-receipt | tag0x04 + node71 + messageID32ASCII | `(sender,messageID)` |
| primary-outbox | tag0x05 + node71 + messageID32ASCII | `(issuer,messageID)`，原行 seq 另由 aux-seq 全局唯一 |
| aux-seq | tag0x06 + BE64(seq) + 95个0B | seq为正int64；剩余bytes必须全0；一条outbox恰有一条 |
| aux-page | tag0x07 + issuer71ASCII + BE64(seq) + 24个0B | `(issuer,seq)`；一条outbox恰有一条，定位回同一原行 |

node71 使用原 `network.ValidNodeID`，不是补空格/截短后的值；IDs与cursor按旧 `newArchiveLookupKey`/`archiveField` 验证，填充只用于允许短于32B的 cursor。不存在通配 tag、counter lane 或不匹配 lane 的合法 key。

**禁止导入 parser kind5 counter/tag6。** 它在 `segmentDiskIndex` 的私有 scratch 域与 runtimeSeqKey 的 tag6 本来不同；本协议只有 `aux-seq` 可持久化 tag6。任何扫描器若看到“解析器counter”，必须在临时验证域消费/释放，不生成业务索引项，不把其值当 seq。

分页沿用当前语义：索引正序为 `(issuer,seq升序)`；对外页逆序，首次允许MaxInt64，continuation严格小于上次内部seq。当前在线按同issuer+messageID转换游标等接口语义不改；`2^63` 只可作当前 runtime 初次查找的临时上界sentinel，不能作为持久 seq/RowRef/D计数合法值。空页必须在同一已验证根及完整区间里成立，不能把 I/O 错当作页尾。

## 6. 五类原始历史全字段与合法域

原行固定为旧 `table,values`，Values长度精确；字段位置从0起。原整数保留 signed int64 的**旧 JSON number**编码；BLOB保留Go标准base64字符串并逐字节验证；不转成hex、decimal string或重排数组。

| table / Values长度 | 固定位置与字段（顺序） | 原合法域/检查 |
|---|---|---|
| disposition /6 | 0 issuer；1 cursor；2 digest；3 approval；4 retired_at；5 archived_at | issuer原NodeID；cursor>0；digest32B；approval1..4096B原bytes；保持 validArchivedDisposition/24h最小老化、expiry≤archived、溢出保护及superseded cursor；**不附加所有时间为正** |
| exchange /3 | 0 node_id；1 exchange_id；2 aborted_epoch | historicalID允许全零；aborted_epoch 0..2^62；不能丢失abort信息 |
| confirmed /7 | 0 node_id；1 exchange_id；2 local_epoch；3 peer_epoch；4 local_generation；5 peer_generation；6 expires_at | 2..5各>0且≤2^62；expires_at>0；关联原exchange且未aborted；不虚构父表没有的额外字段对等关系 |
| receipt /4 | 0 sender；1 message_id；2 digest；3 expires_at | messageID原谓词；digest32B；expires_at为**任意合法signed int64，可负/零**，不能按当前时钟重判旧receipt |
| outbox /11 | 0 issuer；1 message_id；2 seq；3 issuer_epoch；4 expires_at；5 digest；6 state；7 attempts；8 revision；9 cursor；10 reason | seq>0；epoch>0且≤2^62；expiry>0；digest32B；attempts0..8；revision≥2；accepted要求cursor>0/attempts>0/reason空；expired/retired要求cursor=0、各自原理由 |

outbox理由精确为 `"" / "expired_unconfirmed" / "retired_unconfirmed"`；state精确为 `accepted/expired/retired`，相互约束用原函数验证。不得把非终态/带活动lease/含envelope记录偷偷导出。原行没有导出的 archived flag/密文/私钥/token/lease 不得新增进本格式；“全部字段保留”指全部原认证行字段，不是把活动DB或秘密整库外传。

approval 的外层 Values[3] 是原 []byte 的base64；解码后的**完整原JSON bytes**保留。其结构来自 `StaleInboxApproval`（无小写json tags），字段序/大小写为：`Issuer,IssuerEpoch,After,Cursor,Header,Digest,CurrentExchangeID,CurrentLocalEpoch,CurrentPeerEpoch,CurrentLocalGeneration,CurrentPeerGeneration`。Digest为原[32]byte整数数组，**不是**外层blob的base64。Header内部固定为 `version,id,sender,recipient,exchangeId,senderEpoch,recipientEpoch,senderGeneration,recipientGeneration,expiresAt`。旧uint64/签名或批准结构的合法域完全交原typed codec与结构谓词，不用新 D 规则重新发明；Header是未认证历史 envelope metadata，不是原消息内容/发送人freshness证明。本协议不生成任何用户批准。

### 6.1 原行序、全局索引序与跨 epoch 的分别处理

- 每个旧 archive 的类型顺序及内部序不改：disposition 原行按 `(issuer,cursor数值)`；exchange/confirmed/receipt按`(node,id)`；outbox按seq数值递增。
- 排序生成 primary-disposition index 时，按其 decimal cursor字符串key排序，故 `"10"` 排在 `"2"` 前；**原行顺序和索引顺序可以不同**，不为适应索引改写原行。
- 主体最大 cursor 需在所有分片/epoch上按issuer流式取**数值max**，不是某页最后一个lexical key；source当前cursor必须继续满足原 superseded 关系。
- 所有旧单位的局部 `archiveLookupParser`（包括confirmed父项要求）照常运行；新单位v1亦沿用该单位合法域。全局confirmed→exchange join再跨整个根验证。因此分片可把二者分开，但**本稿不宣称已允许把原先必须同有效导出单元的父子任意拆到两个epoch**。这种新分包模式若确有需求，保持 `OPEN-Q2-PARENT-PACK`，不能通过关闭旧parser检查实现。
- seq在全根唯一，但不同unit/epoch之间不强制时间/seq单调增长；较早分配而较晚终态的合法outbox可以归档，只要旧分类器、原每单元排序、全局seq唯一及watermark对账通过。不能把离线 cumulative-chain 的 priorSeq限制直接搬成运行期新语义。

## 7. Q2 全量验证算法：原行↔索引的逐条双射

以下是待审算法契约，不是已执行验证器。计数/摘要只作最后交叉检查；核心判据是枚举双方并**逐条**对齐、定位回读、字段与bytes一致，且两边都到真实EOF。

### F0：固定来源与操作边界

初次迁移先按§2得到SelectedOld和实际旧checkpoint/witness/head；之后的操作先确定当前新根与候选 WitnessArchiveBinding。持有任务专属owner/所需原锁，记录操作前W0=`(binding,witness revision,state,digest,historyEpoch,root,copies,policy)`及source绑定；不把磁盘上的“最近root”当W0。

此处依赖 Q3/Q5：读取/取消/锁/close结果未知就不能继续；旧running源须专用恢复，不能边迁移边修复。所有双副本都按§9的有界读取前提取得bytes。

### F1：完整结构遍历，不凭目录摘要假定集合完整

1. 验证root、anchor/copies/policy与实际W0绑定。按父要求逐页核验child header/区间/level，真实EOF及对象摘要；index每个lane都从 -∞ 覆盖至+∞，禁止漏lane/空引用/重叠区间。
2. authority按整数序枚举generation 1..G，逐项验证unit previous链、epoch连续/预算、archive唯一及Source/parts。provenance仅按其自身树枚举，不加入这一流。
3. 同一archive两副本分别验证原manifest bytes、part bytes/行数/摘要、重新分段结果、header、原archive Digest与完整typed parser；除摘要匹配，还要求两份读取的原bytes/描述完全一致。
4. 导入时，枚举出的初始unit列表必须与anchor.selectedUnits和旧head实际选择一一对应；拒绝多加任一catalog snapshot或“缺了由其他旧分支补上”。

### F2：由真实原行生成独立的期望记录流 E

每解析一条完整原行，记录其精确 `(generation,part,offset,length,旧rowDigest,原bytes,typed values)`；header不产生日志成员。使用上述namespace规则从typed values生成**一条primary期望项**；outbox另生成一条aux-seq和一条aux-page，三者指向同一RowRef。临时项使用现有本进程认证run机制或等价已审scratch，不持久化秘密，不复用旧scratch。

缓冲≤2048输入行、有界fan-in≤8多趟归并；按 `(lane,key)` 排序，整个根不建无界map/slice/FD列表。相邻primary同key立即按§2.2拒绝，即使same digest也不直接dedup。seq/page重复亦拒绝。原行大字段仍保存在原始段；临时项可用受根约束的locator按需回读，内存不保存所有raw bytes。

### F3：期望 E 与候选持久索引 A 的逐条 merge-join

对每个lane同时推进E的独立有序流和A的完整目录/shard有序流：

- key不等、任一方提前EOF、重复/越界/字段类型错误 → 拒绝；不能用counts相同放行。
- 对同key，A.RowRef必须等于该行由F2实际解析得到的RowRef（含generation/part/offset/length/rowDigest）。不存在“另指一个相同digest位置也可以”的自由度。
- 再通过当前根的authority解析该RowRef，按有界同FD规则回读整段/定位行，逐字节比较**完整原行**并重新严格解析所有typed fields；RowRef不能只凭hash命中，也不能指header、行中部或provenance。typed key、outbox seq/issuer、各原字段都必须对应本记录。
- 每个E正好消费一个A，每个A正好消费一个E；都读到真实EOF才算该lane完整。不把索引声称的records当作循环提前终止依据。

此步骤禁止“缺一条+重复另一条仍counts相同”“同key改未投影字段”“seq/page转指另一条outbox”“把parser counter伪装seq”等情况获得准入。

### F4：全局关联与source账本语义

1. 对每条confirmed，从已验证的exchange primary流按相同 `(node,id)` 做有序join/已验证查询，必须恰有一条父项且aborted_epoch=0；缺失/中止/错误都拒绝。保留单元局部合法域，不把全局join当作关闭局部检查的理由。
2. 对每条outbox，要求aux-seq的seq和aux-page的`(issuer,seq)`都逐条定位回**同一原行**；反向完整枚举辅助流已在F3覆盖，不能仅查正例。跨epoch有同seq即拒绝，无论messageID/issuer是否相同。
3. 对disposition按issuer聚合所有分片中的数值最大cursor并核对原source cursor/不复活live disposition；逐条保持approval、retired/archived/expiry关系。receipt/exchange/confirmed/outbox按原`reconcile*`路径与source活跃账本/迁出谓词一致，不能借“外部历史完整”抛弃本地在途状态。
4. 保留SQLite outbox AUTOINCREMENT watermark：记 `W` 为持久分配watermark（`sqlite_sequence`），`H` 为已归档历史最大seq（空集0），`L` 为本地 `clipboard_outbox` 全体行的最大seq（空集0）。原对账要求 **`W >= max(H,L)`**，**不是 `L >= H`，也不是每条本地/活跃seq都必须 `>= H`**；允许空本地集合或较早分配、尚未终态且不冲突的本地行。原 `sqlite_sequence` schema/存储类型与缺失行处理、本地行类型/有效性、`archived=0`、总量/每主体容量、key与seq去重及与历史互斥检查均保留。未来fresh allocation仍在同一immediate writer事务重查floor：watermark必须满足原floor条件且未耗尽；新分配seq须严格大于分配前watermark及历史H、不得命中历史seq，并由唯一 `sqlite_sequence` 记录精确确认本次分配；允许原代码规定的最后一个可表示分配，但不能再分配下一条。不把 `root.totals.outboxHigh` 写回减小高水位。引源：`clipboard_outbox_migrate.go:50–138,150–193`。
5. source对账使用有界typed查询逐条匹配，不以SELECT count替代字段比较；所有未被分类/归档的live rows留在原source且完整保持，pending/密文/lease不进入新archive。

### F5：总量、双副本与收尾

仅在F0–F4全部通过后重算各D总量、主体峰值、物理/暂存配额与真实文件长度，再比较root/page/shard自报值。两副本在同一logical root下各自成功，且source精确像、W0/预期转换前后像、root epoch/copies/policy在操作末再核对。最终source/witness事务及取消/close/最后wait采用原已审收尾语义；任一未知/异常不输出“完整/准入成功”。本稿不声称已实现Q3/Q5所需的锁与替换证明。

## 8. Q2 增量验证算法：旧集合完整保留 + 精确新增

v1 **选择保守的全扫描增量**，不是只检查改动页就继承全树正确性。可复用未改页bytes，但每次准入仍对完整新根执行F0–F5；资源有界不等于O(1)时间。以后若要局部证明/快速启动，另立候选审查，不能默认为本稿已覆盖。

1. 按F0–F5取得本次原owner下的完整旧authority流U和实际W0；缓存不能替代本次核验。
2. 复用真实 `classifySegmentAppend` / 原 typed exporter 在固定私有预测像上选择Delta，保持原时间/终态/自然老化条件，得到完整canonical delta原行流D。Delta不把U复制进去；导出、分类前后source的精确后像与待迁出typed tuples逐条对应（不能只比较Moved计数）。审批绑定这一次计划/source像/操作，不构造新消息或模拟真人批准。
3. D非空；单元codec/原字段/局部父项验证成功。按primary key merge(U,D)：任何交集（bytes相同或不同）均拒绝；并同时逐项验证old(U)所有原行与其locator仍在新authority，不能漏删、改字段或用新位置偷偷替换它。
4. 明确新期望V=U⊎D（不做latest-wins）。旧unit/旧archive bytes不改，新增unit序号/epoch递进；封存epoch只是分组，不减少counts。旧provenance映射保留，新增来源不能成为新业务成员。
5. 从U与D的全体typed原行生成七lane期望E(V)，再完整执行F3/F4，验证跨旧/新epoch的seq唯一、父项、数值cursor最大值及watermark。允许合法较早seq晚到达，不允许相同seq再次出现。
6. 新root总量=从V逐条重算的唯一逻辑量；旧source执行真实分类/purge时必须复现预测的所有typed delta bytes和精确after image（沿用现有CAS/见证前后像方法），并与保存的U保持一致。事务/镜像适配代码尚未实施；无法证明的source adapter保持OPEN，不根据计数推定成功。
7. 按原子见证running→source CAS/fence→精确after→clean完成；old before/after根、旧四份所需对象及失败证据保留。未知Commit/取消/close不重新发业务，不删marker或重放原票。

物理repack/重分片若不增加逻辑行，是另一维护操作：逐条证明Before与After全部原字段/bytes集合双射，计数不增长；不能把“又写了一份旧snapshot”算W7容量突破。v1常规增量不重排/删除旧unit；更复杂物理换代策略另审。

## 9. Q3 读取、区间/负例与双副本：必要前提，详细证明仍 OPEN

本稿给出**必须满足的读取契约**，没有提供或宣称已证明稳定路径实现：

- 每次从已受控的root dirfd逐级 `openat`/等价平台接口，只接受固定派生相对路径、受准入的owner/mode/非软链/非别名。每个文件在**同一实际FD**读完：核对regular/身份、精确expected length和kind上限、读至EOF且无额外bytes、前后fstat/目录绑定、完整真实objectDigest，再解析/使用。新路径返回的对象不能沿用先前stat、旧对象实例或负缓存。
- content-addressed名称不是证明。即使来自上次相同路径，也重新验证本次FD的真实bytes与父引用；校验前不可据其记录作“无历史”/准入判断。bounded shard若暂存流式读取，在完整对象digest/结构/EOF成功前不发布查询结果；tentative结果遇到晚失败必须撤回。
- F0/F5比较实际witness/source绑定的root及historyEpoch、copies/policy和动态revision/digest；保持适当owner/维护锁，遇到变化停止。**仅首尾数值相等不足以证明中途无替换/ABA**；锁责任、路径替换/回退防护、两次open间稳定性和重开反证仍Q3 OPEN，不以immutable口号取消原pins。
- 负例只在同一个受验证root下，完整且区间覆盖的路由、真实child header/页/目标shard全部验证后，从严格排序、完整枚举中得出不含该key。根/child文件缺失、读取错误、digest错、无法证明区间覆盖、跨epoch范围不全都是ERROR而不是MISS。lane空集必须是显式已认证空shard。point目录中的序号缺项同理报错，不能解释为从未有过历史。
- 本轮候选不允许跨操作持久缓存正例或负例；同操作内只可使用已验完整bytes且绑定当前root/ref的私有对象，root/epoch/绑定变化即失效。尤其不能把旧根的不存在结果用于新根或另一lane/copy。
- 两副本各有独立copy ID和已批准非重叠安全目录；每个对象都分别实际读取/核验，不能用primary缓存代替replica bytes。双方应得到相同新root/ref及原bytes；不同path/UUID不证明inode独立，更不证明磁盘/故障域独立。实际dev/inode/祖先/文件别名、root dirfd责任和同盘故障范围还要独立审查。witness仍必须独立，不能放入任一副本当作普通page。

上述任何前提未证明，不能启用“释放全部pins后的持久查询/迁移”。64 task FD等目标只是ADR待审profile，现v10导入可能需2×80 pins；本文不声称已经同时满足这些目标。

## 10. 未关闭项与下一轮精确审查入口

| 项 | 本稿进展 | 仍不能宣称 |
|---|---|---|
| Q1 | 候选canonical/引用/字段/整数/LF/空值/边界/legacy codec域已逐项定义 | 产品版本注册、实现正确或格式批准；跨语言codec真实一致性未执行 |
| Q2 | 权威选择、provenance分域、七namespace、全量/全扫描增量逐条双射与冲突拒绝已定义 | source预测/事务适配已证明；缺原来源映射可自动修复；任意旧布局可导入 |
| OPEN-Q2-PARENT-PACK | legacy unit/新unit v1保留原局部父项谓词，全球join不取代它 | 允许先前非法的父子跨导出单元/epoch拆包 |
| OPEN-Q2-PROVENANCE | 区分catalog-only与bytes-retained、保留来源且不复活分支 | 既有所有历史材料的可用性/完整inventory已经确认 |
| Q3 OPEN | 必要同FD/限长/摘要/区间/缓存/双副本契约列清 | 路径稳定性/无ABA/替换/负例完整准入已证明、可释放所有pins |
| Q4/Q5 OPEN | 数值为设计上限；根epoch与witness/source绑定投影明确 | RSS/FD/磁盘/时间预算、跨库原子转换/平台耐久性已验 |
| Q6 OPEN | 不复用v10或臆定v11，候选binding与拒绝原则保留 | 已证明所有旧CLI/Server/Open/配置入口在写入前明确拒绝；DDL/fence尚未注册 |

| Q7 OPEN | 保留来源、旧像及重复物理表示；本稿未授权GC | 保留期/备份/可达性与owner释放协议已解决 |
| Q8 OPEN | 本轮只冻结Q1/Q2候选，沿用ADR的阶段门禁 | W6实施基线、跨owner衔接及W7宿主/证书验收已闭合 |

本候选已完成上述有限独审，主owner据此形成本文档scoped交付；不将候选存档提升为格式或实施批准。后续另经授权才可做codec/存储实现审查和真实新私有安装验收。届时需保留原生唯一历史、跨旧边界、实际资源、平台/旧版拒绝、崩溃精确前后像和最终父/子wait证据；本轮不新增测试用例、不执行或操作远端。

## 11. 相对存档ADR的有限差异

1. 把Q1的小根/分页设想细化为候选对象、固定字段顺序、decimal-string64、有限引用/区间和LF规则；legacy Source/原行/manifest/head保持各自原编码，不统一重编码。
2. 把Q2的“完整索引”细化为精确selected authority导入、全原字段指针、七个显式namespace、全量及全扫描增量的逐条双射；拒绝重复/冲突而不是latest-wins。
3. 明确counter/seq同tag不同旧域、disposition字符串序与数值max、receipt负expiry、cumulative snapshot物理重复不计新历史、历史副本不证freshness。
4. Q3/Q6只列必要前提与OPEN，未扩成存储/网络框架；未修改ADR、旧源码/原件/版本常数、未生成任何产品或许可数据。

## 12. 沿用v1的引源快照与v2本轮复核

下表27项保留v1的引源快照，不冒称本次重新扫描全部来源。v2仅重新只读核验固定v1、Halley原review及 `internal/adapters/networkidentity/clipboard_outbox_migrate.go`；实际源7,072 B，SHA256 `c3b7ae83c296ff2fbe9be6902ef575e9812c7271dc79f1f6027127c169050309`，与原表一致，已直接核对50–138及150–193行的对账/未来分配谓词。v1与review的本次精确摘要见开头修订依据；三项均按≤128KiB、20秒边界和同FD前后/路径身份读取，写入后再核对未变。未改旧原件，没有运行任何源函数/测试/候选。

| 路径 | 字节 | SHA-256 |
|---|---:|---|
| `.test-artifacts/w7-archive-design-20261227/proposal.md` | 28881 | `63638db7cb19199530c261f372d37ab25f6503a2301f36417e04ffd53fe12724` |
| `docs/architecture/2026-12-27-clipboard-hierarchical-archive-adr.md` | 29143 | `b03cab4aa75b3bf5b3758276fb4402cd9e24528f3924b96f9a7fa9c94eebfe19` |
| `core/clipboarde2ee/metadata_archive.go` | 615 | `470688af46ac230f71b3f1fcd7deb29923e5eb73d528728ff1ef3de48f1d76b1` |
| `core/clipboarde2ee/history_segments.go` | 3113 | `638cb9d1fc9a60418b06a9d424a66ac894ebbf189769539685afe8d7f23cf40b` |
| `core/clipboarde2ee/backup_witness.go` | 1640 | `27c430dcab2cca2dfe43e6cedf646d15fd97f91a32e745fbe91c58e1577c3d94` |
| `core/clipboarde2ee/disposition.go` | 1121 | `01c51465262a67e750a231923196ea205ddb131a3d9ec9085d64dd49c34e2b33` |
| `core/clipboarde2ee/envelope.go` | 3656 | `c555cc0bfbf607e29dc457d9c6cab76a4bc624e0d36b8fe54d6dbfb7fc190d43` |
| `internal/adapters/networkidentity/clipboard_external_archive_rows.go` | 11327 | `1b937d52cea3b0431b75cf5e733fdb8adc7399f77c0840b143d5013c7a79222a` |
| `internal/adapters/networkidentity/clipboard_external_lookup.go` | 9583 | `6a8c647789277d7c9f3aa8a134b9e0ae772159dc790c1f5185aa952f161d8cc4` |
| `internal/adapters/networkidentity/clipboard_history_segments.go` | 13446 | `118a7aa5ab504d139c8ddb8faa90c50de70193e2b21abdf1d7f2ca51973270b9` |
| `internal/adapters/networkidentity/clipboard_segment_index.go` | 7166 | `4af1b0d37028766cab657da0c7613f4448af7604a99d26a77d70ebdc2e6d734e` |
| `internal/adapters/networkidentity/clipboard_runtime_disk_index.go` | 12707 | `37498fc9b9b5ae1181721c114d43c3dbe0be8bd74408d6d22d103424e45e3f4b` |
| `internal/adapters/networkidentity/clipboard_runtime_streaming_generation.go` | 7006 | `7bd69307da74d23b315d352c9200bc379da38ad670324b98974b5e9f3ee64109` |
| `internal/adapters/networkidentity/clipboard_runtime_generation_runs.go` | 8533 | `d3b229311e3eb66b40d56f7f450aba563d2af752d3e86b124ae852c326d9c86c` |
| `internal/adapters/networkidentity/clipboard_history_index.go` | 8800 | `d1c323af9bd6351b77f4e7b040d8d857d879d3cc10b640ac7bb13415f17b50b6` |
| `internal/adapters/networkidentity/clipboard_history_index_reconcile.go` | 4839 | `a0823151a88e52d9493b898ed018fc418bdd2bf3642d1a0e6c174a4087aef86e` |
| `internal/adapters/networkidentity/clipboard_segment_authority.go` | 33046 | `4f3d2693a08b87e8eaac0809aea36fdabdf74191190c118635a1535d8a75a86e` |
| `internal/adapters/networkidentity/clipboard_segment_append_log.go` | 8365 | `ac669e690f36cfd2dfa1cc63620ea1f34a873560187a572a2107888d9f5e6260` |
| `internal/adapters/networkidentity/clipboard_segment_append_apply.go` | 17712 | `4fc4b2886dfa2d61320a475a3e0807796d814faa71af0d82d3d8c797b501a734` |
| `internal/adapters/networkidentity/clipboard_segment_directory.go` | 4564 | `a09b66de022f8a1106f428456d80308ccab0d8af1ab0d7da179131b4eef00eb8` |
| `internal/adapters/networkidentity/clipboard_segment_chain.go` | 8081 | `900fbec4a0efd63379129be587fa1435e0d9118b8ec5698196c038aa04ec47ee` |
| `internal/adapters/networkidentity/clipboard_segment_repack_head.go` | 3706 | `c79b2a1abdad7f598709179ca52ebec8917de03085d64e31e2ea2db150bc241b` |
| `internal/adapters/networkidentity/clipboard_disposition_archive.go` | 15466 | `a5c9c491f7dbe29502d7c873b743793ee2e4655a73886c4eb27a9bd0f183549e` |
| `internal/adapters/networkidentity/clipboard_exchange_archive.go` | 9609 | `952fdfaec81eb392d4b6b550675eb9a6c740fb1b1221a60eac8922f0ad90094e` |
| `internal/adapters/networkidentity/clipboard_outbox_migrate.go` | 7072 | `c3b7ae83c296ff2fbe9be6902ef575e9812c7271dc79f1f6027127c169050309` |
| `internal/adapters/networkidentity/backup_witness.go` | 17302 | `4d4234b14d52cac05e43220c9e7b28ef1e26f960d69d2f3fb8dff8ef2d16237f` |
| `internal/adapters/networkidentity/clipboard_external_archive.go` | 18256 | `0cc9625db7f314e4a6a2682837345738ba1d228971e2c85a4d326dcaac2ac1d8` |

本轮交付仅此协议候选。所有新标签、边界与类型规则均待独立审查；不得将本文或摘要当执行许可、已注册安全格式或完整W7验收。
