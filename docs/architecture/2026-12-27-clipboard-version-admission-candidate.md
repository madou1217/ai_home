# W7 Q6：版本、准入与旧版拒绝协议候选（首次 IMPORT 联合修订）

- Owner：Arendt；实际 thread `01a2b222-3d46-7ab1-be02-899c081b6c5b`；冻结时间 `2026-12-27T17:15:21.899836+08:00`；交独立 Dirac 审查。
- **PROPOSED / SOURCE_ONLY / 经Dirac有限联合设计复审，可作候选存档；未实施、未验证发行二进制、不可执行。** 不注册 v11；原候选未改产品、ADR、Q1/Q2/Q3/Q5或原分析，本次仅与Q5按已审JP1–JP8同步归档；不测试、不远端、不执行候选/迁移、不签票、不操作Git。
- 本文保留v1的双fence、入口、配置、版本与平台边界，重写第9节以回应Dirac的Q6-B1。选择FIRST_IMPORT_ATOMIC_CODEC专用事务，明确提出对旧Q5的联合修订；**本次Q5正文已逐项整合JP1–JP8，旧Q5及其审查历史未被追溯改写**。Q4/Q7/用户确认及runtime proof不由本稿关闭。
- `S1/W1/Q6-*` 等是**本文候选schema/codec标签**，不是已发布产品版本、CLI版本或运行许可。现有密码原语只按接口使用，不研究强度或弱点。

## 0. v2 修订身份与Q6-B1处置

- 本发布稿仅从58,786 B的已审v2（SHA256 `9422dbc9614d455cb52ee20b7307d2b332254536224b39d2cf0bce0a7a902089`）调整来源/当前review状态及Q5当前引源。Dirac有限联合复审SHA256 `e4c7260f22d9e0cc0967aa5d36cc1fbff8b038f1dc74a07fb25af27a6d645c82`；Q6-B1=CLOSED_IN_JOINT_SOURCE_DESIGN，不代表实现/迁移或各平台已通过。
- Q5原发布基线SHA256 `a079a49263199e5e91c1abc0a102a8d461f075e40c81b7a9e105243ea4ddb4dd`；本次同步修订路径 `docs/architecture/2026-12-27-clipboard-root-commit-recovery-candidate.md`，当前SHA256 `6d1a6e283bd862d99e87b4dc08595e11cee7af5781f1d59c6be02e4497b6f9d2`。本稿设计字段、事务步骤、双fence/入口/预算/用户门禁不变；最终两路径diff/hash另待有限publication复核。

原v1 SHA `174b8ed067bc9b9c8de4c92f3a7b8d846cfa247a8ce0507dbf4bd2c248e7420c` 保留；Dirac BLOCKED回执 SHA `4c0fa72a08e5506ec013937037ca4a2a16f8ebbeac13e302f43a65ef37e3540a` 保留。Q5候选与已发布文档仍分别是 `b6ae8c27aabd8612f87279662c8ce417b25292055c2ca5f3316512d1643db291`、`a079a49263199e5e91c1abc0a102a8d461f075e40c81b7a9e105243ea4ddb4dd`，未修改。

B1成立：v1 M2要求在T_PREP重建W1，而Q5 O2禁止DDL、§9.1要求预置控制schema；不能把这说成单纯state编码映射。v2明确选择**首次IMPORT的专用、带原子DDL的I_PREP**，不选择“先在真实witness安装schema、以后再写pending”的方案。正常ONLINE T_PREP继续禁止DDL。

Dirac已对联合设计有限复审并确认Q6-B1在源码设计范围关闭；第9.1–9.9及JP1–JP8已作为一组整合入本次Q5/Q6候选正文。第9.10保留对应原基线的修订映射；其余拒绝面/门禁不变，最终发布字节仍待publication复核。

## 1. 当前“支持哪些版本”：证据分类，不伪造发行清单

已发布旧reader分析记录：其中33份关键源码在当时工作区、固定 `d7f4e5f14d0b6b76cc9444d70d35f4a4549b39b8`、必要 `c2cec391d01d82bd826be8836341209c9971f2d1` 相同。本轮以末表完整文件SHA重新绑定所用当前字节；**没有运行git重新证明所有文件/提交等价**。

| 项目 | 本轮证据 | 可作何结论 |
|---|---|---|
| 当前源码及原d7/c2分析覆盖的reader族 | 固定文件、具体分支/行号；原分析的历史比较记录 | 能推导这些字节在给定输入分支的行为；不是三套已验发行二进制 |
| 旧layout v1…v10 | 源码中的identity index/receipt binding枚举和reader分派 | layout编号，不等于CLI/Server的release版本 |
| 工作区package.json | name=`proxy.meadeo.com`，version=`1.0.0` | 仅工作区声明；不能推出实际安装版本或全部受支持release |
| CLI `--version`实现 | `native_cli_info.go:25–65`查找安装相邻package.json | 输出不绑定ELF/Mach-O/PE完整字节、SQLite/VFS或入口实现；本轮未执行 |
| 当前应支持的全部release/补丁/发行渠道 | 本轮没有完整owner批准的support manifest/逐制品矩阵 | **UNKNOWN，不写成仅一个版本或支持零个版本，也不据此删掉入口范围** |
| 所有支持平台上的旧binary拒绝实证 | 本轮无运行；原分析也未证明 | OPEN；迁移门禁必须补齐，不得用源码推导替换 |

### 1.1 必须新增的支持清单接口

发行owner提供并冻结 `SupportedArtifactSet`（逻辑记录，不在本轮新建）：

`setID, release/channel, component(CLI/Server/library/maintenance/projector), artifactSHA256, buildSourceID, GOOS/GOARCH, SQLite+VFS buildID, configSchemaID, reachableEntrypointIDs, supportedLayoutTags, lifecycleMode, supportStatus, sourceReviewRef, runtimeEvidenceRef`。

- 每个实际支持artifact是单独条目；相同version字符串而字节不同不能合并。包装脚本、原生binary和Server组成部分分别绑定。
- `supportStatus`严格区分 DECLARED/SOURCE_REVIEWED/RUNTIME_PROVEN/RETIRED；版本较大或`--version`正常不能升格。
- Q6发布须对清单中的**每个artifact×入口类×适用平台/配置**完成矩阵；没列入或没证据的项为UNKNOWN/OPEN，不以“只支持indexed入口”绕开原范围。
- 清单来源须走既有受信发布/owner审批链；自报JSON/hash不是自授权。当前不给任何真实release填RUNTIME_PROVEN。

## 2. 写入等级与拒绝目标

| 等级 | 行为 | 本候选的拒绝承诺 |
|---|---|---|
| E0 | 参数/配置读取、lstat、实际文件只读、只读schema查询 | 可在拒绝前发生；atime/缓存等不是零物理写证明 |
| E1 | root/lock文件创建、目录权限操作、scratch/写权限探测、日志 | 明确标记；新入口尽量移到layout识别之后，但不能声称旧实现此前没有 |
| E2 | SQLite `mode=rw`连接及PRAGMA、pager自动恢复/sidecar/VFS行为 | 必须与显式DML分开；旧guarded/raw路径可先发生，本轮没有证明zero-byte-write |
| E3 | witness UPDATE、marker消费/创建、enrollment或协议状态事务 | 对已封装新layout，已覆盖旧入口的目标是**E3前拒绝**；新实现也必须先分派 |
| E4 | source schema迁移、identity seed、历史/业务DML、purge、root切换 | 对已封装新layout，所有write-capable入口必须在E4前拒绝不支持artifact |
| E5 | 网络listen、handler启动、发消息/激活业务 | 旧Server可先listen，不能称“没开端口”；新业务handler/激活不得先于准入 |
| E6 | 配置/投影文件更新、诊断结果输出 | 不是source业务DML，但可能影响后续目标；不能把它遗漏或宣称磁盘零改动 |

“E3/E4前拒绝”是明确状态写边界，不是“整个程序首次任何系统调用前拒绝”。SQLite恢复、目录scratch、日志、Windows lock文件、Server早期bind的实证分别列出，不混写成数据库业务成功或字节零写。

## 3. 实际拒绝面与入口调用链

短文件名默认`internal/adapters/networkidentity/`；完整hash见末表。以下为源码推导，尚不是新fence已部署后的运行结果。

### 3.1 source的被检查名字，不是“任意额外表”

- `identity_schema_fence.go:84–131`对`device_identity/device_identity_v2`的kind/name/target和index SQL作精确分派；已有允许集合止于`segmentedHistoryFenceIndexSQL`。
- `clipboard_receipt_binding.go:16–24`的v8/v9/v10已有不同DDL/注释；`readReceiptBinding`遇未知index SQL拒绝。`bindingFromImage:115–149`先调用layout识别。
- 两个recognized身份名字都缺失并不等于新版；旧代码可把它当未初始化，随后DDL/seed。因此候选**保留recognized表和冲突index，不通过删除它们来标新版**。
- 原最老schema的`CREATE TABLE IF NOT EXISTS device_identity`碰到同名真实index会拒绝；这对具有该DDL顺序的artifact才有依据，未知更早版本仍需逐个核对。

### 3.2 witness的两个不同拒绝面

- 普通 `openWitness`（`backup_witness.go:219–247`）在RW连接/PRAGMA后读取固定列，仅接受`state in {clean,running}`；`validate:267–297`不比较完整witnessSchema。
- indexed/maintenance的 `openFenceWitnessState` 通过只读固定FD/VFS读record，并精确检查已知witness DDL；`readFenceWitnessRecord:66–77`同样只接受clean/running。
- 因此仅新增witness表、列或未读marker**不能**覆盖普通guarded入口；需要实际旧代码会拒绝的字段值/critical DDL，而且新reader需明确解释其含义。

### 3.3 已覆盖调用链

| 入口族 | 当前真实链 | 新layout候选的旧版拒绝点及限制 |
|---|---|---|
| `OpenWithRuntimeReceiptIndex` | `store:208–254 → beginReceiptIndexedOpen → openFenceWitnessState → bindingFromImage → promote/admission` | W1的record/DDL先拒绝；S1 critical index为第二拒绝面；此前有lease/E0，不宣称E1/E2全无 |
| `OpenWithRequiredWitness / OpenWithRuntimeWitness / Open`且磁盘有guard | `beginGuardedOpen → prepareGuardedOpen → openWitness → checkpoint → rejectUnindexedBoundOpen → transition → consumeAdmission` | W1陌生state在transition前拒绝；即使环境未传required/index，磁盘guard仍被读取 |
| `Open`无guard、无index | source RW-open→`identitySchemaLayout`→`readReceiptBinding`→DDL/seed | S1在明确source DDL/seed前拒绝；RW/pager可能先发生。若源还是迁移前B，则它仍是旧layout，见第9节边界 |
| CLI常规/relay/proxy | `network_clipboard_witness.go:78–105`统一selector；`network_clipboard_e2ee.go:526–543`、`proxy_serve_fabric.go:27–40`先Store再manager/activate | 配置减项不会绕过磁盘S1/W1；不可捕获错误后改走nil-index或新identity |
| Server | `cmd/aih-server/run.go:99–116`解析；`host/.../network_fabric.go:138–170`同四分支；options:205–211有组合约束 | 同Store拒绝；但network_fabric:97–129可先listen，不能据此声称启动无网络副作用 |
| offline bind/append/repack/compaction/recovery | CLI直接到相应API；大多数进入`withSchemaFenceWitness:23–64`/`openFenceWitnessState` | W1在promote/应用事务前拒绝；必须逐个制品确认无旁路，不能只审Store |
| archive export/replicate/stage | `withMetadataArchiveWitness:34–75 → openWitness` | W1 state拒绝，早于work callback；这类命令可能写archive，不能当全是只读 |
| witness init/enroll | `EnrollBackupWitness:453–537`先要求guard目录不存在 | 已迁移安装必须保留guard，旧enroll因其存在先拒绝；删除guard后不能继续声称有同等保护 |
| witness status/recover/inspect | 普通或fence witness reader，现有恢复有各自marker约束 | W1 state/DDL拒绝；新实现统一先识别Q5 pending，不让旧generic消费 |
| exact checkpoint /独立原始文件读取 | `ExactBackupCheckpoint`只指纹，不解释完整新schema | 可产生有限只读结果；不是新layout准入/恢复证据，不把其成功升级为版本兼容 |

## 4. 双fence的具体候选：S1 + W1

这是一组**拟新增codec值与DDL候选**，没有写入任何数据库。新reader必须同时检验schema、字段、实际目录/文件身份、binding和Q5状态；字符串本身不授予信任。

### 4.1 S1：被旧layout检查实际覆盖的source barrier

保留真实`device_identity_v2`和其唯一原身份记录，不生成/替换任何key。`device_identity`仍为真实unique index，名字与target不改。候选stored SQL字面量为：

`CREATE UNIQUE INDEX device_identity ON device_identity_v2(id COLLATE BINARY ASC /* w7-q6-s1 */)`

这是已存在critical index的一种新、明确不在旧allowlist中的编码，不是附加普通表。新实现仅把**预先冻结的实际stored SQL字节**识别为S1；必须核同index的列/排序/唯一性和表完整性，不只比较注释。

SQLite对DDL存储的规范化必须在固定driver平台实证：只允许已审的存储形式，不设计“去掉注释/所有空白都接受”的宽松归一化；若目标实际DDL不等于冻结形式就拒绝/更新候选再审，不宣称本文已经证明所有SQLite版本保存注释。

同时新增source layout singleton候选（非单独fence）：

`format=w7-q6-layout/1, role=source, sourceSchemaTag=S1, witnessCodecTag=W1, binding=原binding, objectFormat=w7-pc1, commitProtocol=w7-q5-plan/1, requiredFeatureSet=固定集合, sourceBindingSchemaRef`。

候选singleton的`id`固定integer 1；format/role/schemaTag/objectFormat/commitProtocol均为固定ASCII枚举，binding与sourceBindingSchemaRef为64字符lowercase-hex摘要。requiredFeatureSet为已登记能力枚举的严格排序、无重复数组（最多32项）；未知项不得忽略。schemaRef绑定完整冻结DDL，不由记录自报值替代实际sqlite_schema/结构核验。没有实现或登记这些上限为产品默认值。

source root binding沿Q1/Q5，含精确root/copies/policy/historyEpoch和lastRootOpID/opSeq。没有这些记录、错singleton数、错binding、未知schemaTag或与S1不一致都拒绝；**新增记录不代替critical index barrier**。

### 4.2 W1：普通旧open确实不接受的磁盘state

保留原`witness`表名、`id/binding/revision/state/digest`字段含义、单行身份及独立location。候选state域精确替换为：

`w7q6-clean`, `w7q6-running`, `w7q6-pending`。

候选witness schema的核心差异是`state TEXT NOT NULL CHECK(state IN ('w7q6-clean','w7q6-running','w7q6-pending'))`；其他字段类型/唯一行/正revision/原binding仍保留。最终完整canonical DDL必须由codec owner按这套字段和约束冻结，不通过临时兼容视图给旧reader返回clean/running。

- 旧普通`openWitness`读取到任一上述值会在E3前错误返回；旧fence reader还会因record或witness完整DDL不同拒绝。
- 不能只扩充CHECK而继续给旧reader暴露clean/running；也不设置兼容trigger把旧UPDATE翻译成新状态。
- 同库新增W1 layout singleton、Q5 Current/Pending/Outcome逻辑记录。它们参与新准入，但**不是旧普通reader的唯一防线**。
- Q5现稿里的`clean/running`是**逻辑状态**；W1 adapter显式编码/解码，不把prefixed string直接塞进legacy `BackupWitnessStatus`后调用旧helper。

### 4.3 Q5逻辑/物理状态映射

| Q5/运行状态 | W1磁盘state | 新准入条件 |
|---|---|---|
| 最终离线clean，source/current一致 | w7q6-clean | 无pending，完整F0–F5和正确包/配置后，才可做新的runtime admission |
| 已准入live owner | w7q6-running | 精确runtime marker、owner身份、当前root；不是另进程可同时open |
| Q5 T_PREP已提交、未最终决定 | w7q6-pending | 必须存在唯一matching Pending；普通Open/activate/legacy recover禁止 |
| pending对应记录缺失或普通running却有pending | 任意 | INCONSISTENT，不能选“更像”的分支 |
| 首次导入中止，source仍legacy B而witness已W1 | w7q6-clean +显式IMPORT_ABORTED outcome/legacy Current | BRIDGE_RECOVERY_ONLY，不自动当普通legacy READY；见第9节 |

pending→final的CAS谓词同时核物理state和Q5全部旧元组。Q5 r/r+1/r+2、B/A、root和opID不变；只是需要新增明确W1 codec和import-abort分派，不能令旧generic `runtimeTx`消费它。

## 5. 新实现统一版本识别与操作准入

### 5.1 必需内部接口（逻辑签名，不是已存在API）

- `InspectExistingInstallation(intent, approvedLocation) -> ObservedLayout`：只读固定FD/允许的锁；不得在格式未知时建源库/seed/admit。
- `DecodeWitnessEnvelopeNoAdmission(actualHandle, expectedBinding)`：可识别精确legacy/W1 schema和state，读取Q5 discriminator；不transition、不consume、不repair。
- `ResolveLayoutAndIntent(sourceEnvelope,witnessEnvelope,persistedPolicy,projection,artifactCapabilities)`：返回LegacyReady/W7Ready/RecoveryRequired/BridgeRecoveryOnly/Unsupported/Inconsistent，而不是bool。
- `OpenReadyLegacy`与`OpenReadyW7`：只接受各自内部、不可由外部JSON伪造的admission token；所有source/witness mutator也必须持相应token。
- `OpenQ5Recovery`：独立scope，不能由普通Open错误后自动fallback进入；只支持既定plan/codec/状态机。

所有现有Open wrappers、CLI直接maintenance API和Server factory都调用同一个识别层。nil cfg、空env、直接library API都不能表示“跳过识别”。实际root已存在却识别失败时，禁止new identity/空catalog/legacy-schema自动初始化。

### 5.2 必须执行的读取顺序

1. 验参数/意图与已批准root映射。若明确CREATE且真实root不存在，另走既有创建scope；OPEN_EXISTING的root/身份缺失不能转CREATE。
2. 以Q3能力检查实际root/guard/witness location及必要lease；新入口对已有root不先调用可能创建/改权限的prepare函数。Windows lock创建等E1单列。
3. 验持久guard与独立配置一致；保留现有`witness-path`的绝对路径语义，不把文件改成JSON让旧parser误读。
4. 使用实际FD只读snapshot/VFS识别witness envelope及source critical schema。固定schema查询，不注册扩展/执行数据库提供的业务SQL；限DDL大小、行数、嵌套和singleton数，失败不读取身份秘密来“试试看”。
5. **先看Q5 Pending/W1 state组合**，再考虑普通runtime/admission。pending不因source恰好等于A就被普通open当已完成。
6. 验artifact整套能力、配置投影、S1/W1完整schema与绑定。source/witness布局不匹配、陌生数据对象/未知协议版本、错copies/policy均拒绝。
7. 只有W7Ready才按Q1/Q2完整F0–F5、Q3 stable-read和Q4预算执行新准入；之后才允许W1 runtime transition、source writer、manager/network业务activate。

source/witness有热journal时，不把主文件部分可见schema当最终布局；返回`RECOVERY_REQUIRED`，由匹配包的Q5专用pager流程处理。当前普通open不得为了识别自动改以RW方式打开它。没有该平台只读分类能力时fail-closed，不退化成legacy。

### 5.3 source/witness布局分派表

| source / witness | 结果 |
|---|---|
| 精确legacy / 精确legacy /无Q5状态 | 仅既有支持能力与原准入，不自动迁移 |
| S1 / W1 /clean且无pending | W7Ready候选，继续完整准入；不是马上返回Store |
| S1 / W1 /running | 若不是本进程真实owner恢复自身状态，则需要专用runtime恢复；不二次admit |
| S1或legacy / W1 /matching pending | RecoveryRequired；Q5 B/A选路，普通open禁止 |
| legacy / W1 /IMPORT_ABORTED无pending | BridgeRecoveryOnly；不得新建identity或忽略witness |
| S1 /legacy或witness缺失 | Inconsistent/Unsupported；不重建witness、不旧版fallback |
| source缺失 / W1或持久guard存在 | Inconsistent；不自动seed新身份 |
| 任一未知schema/state/不完整layout | Unsupported/Inconsistent；保留原件，不试写探测兼容 |

## 6. CLI、Server、离线维护与配置投影的完整覆盖责任

### 6.1 CLI及直接library入口

所有四个Store wrapper保留为外部入口，但不把外部参数当格式判据：磁盘实际S1即必须有W7能力。`runClipboardWitness`、schema fence、segment chain、compaction、archive等直接API也先取layout token；不能仅靠常规`openNetworkStore`覆盖它们。

- witness-init对已有guard继续拒绝；新实现还要明确拒绝S1/W1/UNKNOWN source，不允许以“指定了新witness路径”重新登记。
- schema-fence-enable/bind/rotate/旧repack/旧generic recover在S1/W1上返回`UNSUPPORTED_OPERATION_FOR_LAYOUT`；不能用旧command实现新迁移。
- 新Q5 recover与新版只读inspect分开的command/API意图、包能力和批准scope；普通`open`不自动给恢复写权限。
- 只读legacy归档解码可保留为`READ_LEGACY_ORIGINALS`：限定离线原件、无source/witness写token，不代表旧产品可运行新root。
- exact checkpoint/status只报告其实际观察范围，不能输出newlayout可运行/已恢复的推定结论。

### 6.2 Server及后台启动

`Options`需新增typed `StorageAdmissionConfig`（见下节）；解析层和直接host library构造层都校验，避免只修env parser。

- factory先识别storage布局和pending，再决定是否可构造fabric manager；`StartNetworkFabric/ActivateRuntimeWitness`必须拿到同一个token，不能凭已有Store指针跳过检查。
- 新storage业务handler必须在准入后才accept/activate。Server其他管理listener或日志可能先存在，明确E5/E1范围，不把“监听了但拒业务”报告成zero-side-effect。
- 配置更新触发reload/restart时先完成新token/旧owner正确关闭交接；失败保留错误状态，不用默认legacy配置启动另一个owner。
- owner token含process incarnation、实际root绑定及读取时的layout/pending序号；配置变化或owner替换使旧token失效，不能跨进程传“admitted=true”。

### 6.3 配置/投影字段候选

`StorageAdmissionConfig = (configFormat, intent, binding, expectedRootLocation, requiredWitnessLocation, layoutFamily, requiredFeatureSet, copyIDToApprovedPath, policyRef, recoveryPackageRef?)`。

- 必须区分配置为空、字段遗漏、明确legacy、明确W7。对已存在S1/W1，遗漏不是opt-out。
- requiredFeatureSet候选固定原子名：`layout.s1.read`, `witness.w1`, `objects.pc1`, `stable-read.q3`, `commit.q5.v1`, `recovery.q5.v1`；写入另需`layout.s1.write`。不以semver大小比较替代集合匹配。
- `AIH_NETWORK_RECEIPT_INDEX_DIR/REVISION`是现有legacy snapshot选项，不能把revision默认为historyEpoch；新布局遇到只有旧projection应报配置不兼容，不回退。
- 正常配置不冻结每次会变化的current root/epoch为永久目标；实际current来自独立witness。一次操作的expectedRoot另作CAS输入，过时应明确拒绝，不追随另一root。
- root路径映射、原binding、witness位置须与磁盘实际身份一起核；换AIHome到空目录不能称“修复原安装”，CREATE_NEW需独立意图/授权。 intent为固定操作枚举；binding为H，路径沿现有≤4096字节、绝对/规范文本及禁控制字符规则，copy映射恰含Q1规定的两份不同UUID。未知字段、重复键、不完整配置一律拒绝；configSchema版本未知不得向旧schema降级解析。
- wrapper/服务管理器/子进程投影必须逐字段传递并核回最终effective config digest；父层通过而子层丢字段不算支持。旧projector会忽略新字段时仍靠S1/W1磁盘fence拒绝；**不能说新增环境变量迫使旧binary拒绝**。

本轮已核env→CLI selector及env→Options→host selector；全量部署投影器/桌面包装/远端管理渠道没有完整制品清单，标PROJECTION_MATRIX_OPEN，纳入同一支持集合，不从目标中排除。

## 7. Q5 pending必须先分派，不能让普通open消费

```text
NO_ACCESS
  -> LEASED_AND_INSPECTED
  -> KNOWN_LEGACY -> LEGACY_ADMISSION (原合同)
  -> W1_PENDING -> RECOVERY_ONLY -> Q5 exact decision -> REINSPECT
  -> W1_CLEAN/S1_MATCHED -> FULL_VALIDATION -> W7_ADMISSION -> ACTIVE
  -> UNKNOWN/MIXED -> BLOCKED
```

- `DecodeWitnessEnvelopeNoAdmission`不得调用旧`beginGuardedOpen/consumeAdmission`，也不得先把w7q6-pending解码成generic running再走`RecoverInterruptedRuntime`。
- W1 pending记录必须恰好一个；物理state、opID/opSeq、W revision、B/A、Current/Candidate、Plan refs、SourceBinding实际值整体匹配。state缺marker、marker缺state、多marker/legacy marker共存一律不自愈。
- Q5恢复只对pending的完整B或A决定；先完成专用pager恢复、完整对象/原行验证，随后witness最终事务。source=A不可降成B，不能重新做classifier或发业务。
- 终态已落盘但运行时关闭/等待未知依旧不能普通activate；重开按真实责任/lease及Q5结果确认。查询老op outcome不能把其老root重新设为current。
- 只读inspect返回`layout/phase/recoveryRequired`和有界公共标识/摘要；不复制私钥、任意DB值或原始SQL错误到报告。

## 8. 发行与恢复包的匹配合同

新增逻辑 `RecoveryBundleManifest` 至少包括：

`bundleID, artifactSHA256s, GOOS/GOARCH, compiler/runtimeID, SQLite/VFS buildID, sourceSchemaTags, witnessCodecTags, objectFormats, q5PlanFormats, recognizedLegacyLayouts, entrypointCapabilities, sourceReviewRefs, runtimeMatrixRef, publicationProofRef`。

- CLI、Server、maintenance helper、配置投影器不得随意混搭；每组件实际字节与能力清单相符，包不能只包含“最新Server”却缺恢复reader。
- 向前未知layout/Plan版本默认拒绝；不尝试尽力解析后清pending。向后支持必须有明确分派，不能传给旧generic helper碰运气。
- 迁移前即安装并固定可离线取得的匹配恢复包及原件索引；目标平台必须已有Q3/Q5能力实证，不能依赖迁移后临时联网下载。
- 新binary虽包含写能力，普通inspect invocation也不因此有写票；恢复能力、实际用户/owner批准和具体scope是三件事。
- 版本banner/package.json只能辅助展示；真正绑定按文件hash+构建依赖+已审矩阵。该清单不是新密码协议；真实性复用已有可信发布/审批机制，不从自述manifest产生信任。

## 9. 联合 IMPORT 合同：首次专用原子I_PREP，而非提前schema准备

本节提出Q5新变体；不把已发布Q5的无DDL T_PREP解释成已经允许以下操作。选定顺序为：

```text
FIRST_IMPORT_ATOMIC_CODEC:
  捕获WB/源B -> 私有预测+双副本构建+预算预留
  -> I_PREP〔同一witness事务：legacy -> W1 + Pending + Current + Outcome槽〕
  -> 一次T_SOURCE〔源B -> A/S1〕
  -> T_DECIDE〔W1内DML-only：WF_COMMITTED 或 WF_ABORTED_BRIDGE〕

ONLINE_COW / BRIDGE_REIMPORT_DML_ONLY:
  已有W1且控制schema完整 -> T_PREP〔DML-only〕
  -> 一次T_SOURCE -> T_DECIDE〔DML-only〕
```

**不存在合法的“真实witness已转W1、既无pending又无终态outcome”准备态。** 私有预测像、Plan和reserve文件不是witness authority，不改变此规则。schema重建途中、hot journal、未知Commit也不是另一个可准入的稳定态。

### 9.1 命名、before/after与无循环引用

`B/A`继续指Q5的两份**source**完整像，`D_B/D_A`是其source checkpoint摘要；不把它们与witness整库摘要混用。保留Q5的SB0/SB1、legacy C0/候选C1、opID、原binding和原selected history。

- **WB**：本次I_PREP之前的实际legacy witness。包含固定SQL schema集合D0、完整原表/行清单L0、main row `R0=(id=1,binding=b,revision=r,state=clean,digest=D_B)`、原guard/location及实际句柄身份E。Q5控制schema在WB必须**明确不存在**，不是“忽略存在的未知表”。
- **WP**：I_PREP提交后的W1 witness，schema集合D1。main row `RP=(1,b,r+1,w7q6-pending,D_B)`；唯一Current为legacy C0；唯一active Pending是本op；Outcome有本op的RESERVED槽；op counter为1。WP的逻辑Q5 state是running，但绝不交旧generic running helper。
- **WF_COMMITTED**：schema仍D1；main row `(1,b,r+2,w7q6-clean,D_A)`；Current=C1；本op Outcome=COMMITTED；Pending为空；source必须A/SB1。
- **WF_ABORTED_BRIDGE**：schema仍D1；main row `(1,b,r+2,w7q6-clean,D_B)`；Current仍legacy C0；Outcome=ABORTED_BEFORE_SOURCE、kind=IMPORT_V10、admissionDisposition=BRIDGE_RECOVERY_ONLY；Pending为空；source必须B/SB0。

D0是本次已识别、批准的完整legacy schema，不是随意复制未知DDL。D1由**D0中不变对象 + W1主表定义 + 固定新增控制定义**构成；不修改旧catalog/head/归档行。支持的D0依赖集合必须预先可验证；未认识的trigger/FK/schema对象在I_PREP前拒绝，不临场修补。

WB的原main row原始值、全库原像及L0有独立保留引用。RP只对声明字段做转换：id/binding不变，r→r+1，clean→w7q6-pending，digest仍D_B。所有其他legacy业务/目录/旧头行的完整值不变；最终C1由新的Current选择，不覆盖旧head冒充它从前就指向C1。

计划不含“自身Plan摘要参与计算自身摘要”的循环：先固定WB引用、D1的**schema-only**摘要及typed目标模板、B/A/C0/C1/opID，再封口Plan得P_ref；Pending由该模板加P_ref派生并逐字段核对。实际WP整库hash另作结果证据，不回填Plan改变批准字节。WB/实际WP/WF的hash不能代替logical CAS或原行核验。

### 9.2 新IMPORT计划与固定控制记录

首次IMPORT使用新候选格式 `w7-q5-import-plan/1`，不能让旧`w7-q5-plan/1`解码器默默接受多出来的DDL权能。它保留Q5 Plan的B/A、C0/C1、原行/双副本/预算等字段，并增加：

| 新字段 | 精确定义 |
|---|---|
| prepareVariant | `FIRST_IMPORT_ATOMIC_CODEC` 或 `BRIDGE_REIMPORT_DML_ONLY`；ONLINE旧plan不从此推导DDL权限 |
| witnessBefore | D0/schema摘要、WB保留像ref、R0完整值、L0/实际location身份；bridge变体为其已终态W1和旧outcome引用 |
| witnessSchemaTarget | 完整D1 codec/schema-only摘要、主表state编码、固定控制表定义；不是任意SQL字符串 |
| codecTransformID | 首次固定`legacy-witness-to-w1-atomic/1`；bridge固定`none`，禁止调用重建器 |
| controlAllocation | Current/Pending/counter单例和本op Outcome RESERVED槽的字段/上限/长度预算；记录必须均可由Plan+P_ref精确派生 |
| counterBootstrap | 首次显式`ABSENT -> 1`，要求所有Q5控制表此前不存在；bridge要求实际counter=q并CAS到q+1 |
| legacyPreservation | 除main row声明转换外，D0已有schema/行/外部对象的保留清单及校验规则 |
| witnessPeakBudget | I_PREP DDL峰值、rollback journal、I_DECIDE、pager恢复、目录metadata及失败保留的各卷预留 |
| terminalPolicy | `KEEP_W1`；B分支固定产生BRIDGE_RECOVERY_ONLY，不暗中恢复legacy codec |
| recoveryDecoderSet | D0/D1两套精确decoder及固定driver/VFS/bundle引用；普通open不能作为decoder |

普通已W1的ONLINE仍使用`w7-q5-plan/1`，不因新format获得DDL权限。source的长期commitProtocol标识不冒充首次控制Plan格式；Pending中的format及RecoveryBundleManifest.acceptedPlanFormats必须明确包含`w7-q5-import-plan/1`。首次prepare另需`import.prepare.atomic-codec.1`，专用恢复另需`recover.import.dual-schema.1`能力；只有普通`commit.q5.v1`能力的包必须拒绝。

所有数值继续使用既定精确D/int64域；新format/enum未知即拒绝。首次opSeq=1由WB“明确无Q5表/计数器”建立，不从某个缺列默认补0。r必须给本次两次转移及规定后续关闭/准入留够原协议余量，溢出前拒绝，不换小counter规避。

D1控制记录候选（逻辑名；完整codec/DDLs由上述固定target定义，不在本轮注册产品schema）：

- `Layout`：W1 tag、原binding、固定source S1/对象pc1/新IMPORT-plan能力。只有tag而记录不完整不算W1。
- `Current`：单例；I_PREP填legacy C0及其原source binding/selected-head引用；WF后按B/A分支保留C0或换C1。
- `Pending`：单例；WP.phase=PENDING，存opID/opSeq、P_ref及B/A/C0/C1恢复必需标量。WF.phase=EMPTY，active op字段按固定nullable规则清空；不能留“好像还活跃”的半记录。
- `Counter`：单例；WP=1，后续只增不退。首次提交前不存在不等于初始值已耐久。
- `Outcome(opID,opSeq)`：I_PREP时即创建RESERVED记录，含足量的公共decision envelope；WF只将该槽改成COMMITTED或ABORTED_BEFORE_SOURCE及规定disposition。RESERVED**不是终态成功**。

Outcome中opID/opSeq唯一，其他失败/后续op不能覆盖本槽；Q7未授权前保留全部终态。后续ONLINE需新槽容量且不得DDL扩schema。fixed-width/容量预留仍不能消除SQLite journal/COW开销，见9.4。

### 9.3 真实目标上的I_PREP：允许集合与事务边界

**前置，无authority schema写入：** 首次独立维护批准；旧业务已真实停写/关闭并持source+witness leases；原guard保存；source精确B；WB精确D0/R0/L0；无旧pending/runtime/admission残留；私有预测的A/C1/Plan、双副本及Q4空间条件全部完成。

外部reserve/私有预测只能在批准的私有路径创建；不得在真实witness提前CREATE/ALTER/插入控制行，不得用“迁移准备”名义设置持久schema/元数据PRAGMA。必要连接级设置保持有界并验证；任何可能改变目标持久字节的准备必须包含在声明事务或被拒绝。

I_PREP由独立的`PrepareFirstImportAtomicCodec`入口执行，参数只能是固定变体Plan/token，不接受自由DDL/callback。它从WB切到WP，唯一写事务内容如下：

1. **同一 BEGIN IMMEDIATE 内**重核完整D0、R0、旧行/marker约束、所有Q5名称不存在、source仍由同一owner固定在B。实际R0字段全等且唯一，不能只比较revision/digest；不在事务外核完就省略内部核。
2. 在事务内建立固定私有shadow主表，填入由R0派生的RP；验证恰一行。其临时名字必须预定且此前不存在，不能覆盖同名对象。
3. 在**这同一事务**替换legacy主表为W1主表，安装D1控制schema，创建Layout/Current/Pending/Counter和本op Outcome RESERVED槽。保留L0中除main row声明转换外的全部既有行/DDL；如果引擎对依赖重命名产生未声明变化，验证失败即不提交。
4. 读取事务内最终schema及完整控制记录，与D1/派生模板逐项相等；无shadow表、无多余pending/重复槽、旧行保留成功；再次核实际剩余预算与固定pager约束。
5. 取消检查只能发生在Commit尝试之前；随后**只调用一次Commit**。成功返回后完成该平台DB/journal/目录barrier；在全部已知之前不调用T_SOURCE。

采用SQLite事务原子DDL并不等于现在已真机证明所有driver/FS；支持profile必须证实该原子行为。若profile不能原子完成声明D0→D1，**该profile不能实现本变体**，不能另把DDL挪到事务前/后凑成成功。

普通只读观察在此期间看到WB或WP；热journal/损坏/正在恢复不是第三个可准入态。首次转换若失败，不能调用旧`witness.abortOpen/finish`把陌生schema“清成clean”。

### 9.4 DDL、journal和满盘预算：首次独立计算

首次变体不复用ONLINE的“无DDL、表已存在”空间假设。按实际卷分别保留：

```text
PeakWitnessDB = max(原D0库,
                    D0旧主表 + shadow新主表 + 控制schema/记录 + B-tree/overflow峰值,
                    D1提交后库与允许的后续决议峰值)
NeedPrepare = PeakWitnessDB的额外实际分配
              + I_PREP rollback-journal上界
              + SQLite/VFS临时空间与目录metadata开销
NeedFinish  = max(I_DECIDE_B, I_DECIDE_A, pager_recovery, 必需关闭)的额外块/journal
NeedRetain  = WB证据像 + Plan/控制记录 + 失败journal/两像证据保留
```

WB原占用不能从卷总账扣掉；临时shadow和新表同时存在的空间必须计入，不能只看最终D1小于1MiB。Q5旧witness上限仍不自动提高；中途页数/最终格式上限和物理allocated/journal上界都必须满足。若不够，**在I_PREP之前拒绝**，不增大1MiB、不删旧记录/历史。

真实物理reserve须先取得并属于本op，不能只用`max_page_count`或free-space快照冒充。普通reserve文件不能排除其他writer/FS COW抢空间时，明确其可用性限制；不能承诺任意满盘一定能commit。

满盘/IOERR安全结果固定：I_PREP尚未提交时source仍B且WB或待恢复journal；I_PREP已提交时WP已有全部恢复依据和Outcome槽。即使以后写不出终态也保持WP并阻断业务，**不依赖再写一个失败marker才能安全**。决议只做DML，不追加DDL；B/A分支均不删除旧数据腾空间。reserve释放/消费本身的metadata耐久也计预算。

### 9.5 WB/WP/WF的可识别CAS与旧行保留

| 稳定状态 | Schema/主行 | Current / Pending / Outcome / Counter | 普通准入 |
|---|---|---|---|
| WB | D0；R0=(b,r,clean,D_B) | Q5控制schema全无；旧数据L0原样 | 仍为legacy，先按原guard/lease合同；未知I_PREP未决不能擅自启动 |
| WP | D1；RP=(b,r+1,w7q6-pending,D_B) | C0 legacy / 本op M / 本op RESERVED / 1 | 仅IMPORT专用恢复，不走普通open |
| WF_COMMITTED | D1；(b,r+2,w7q6-clean,D_A) | C1 / EMPTY / COMMITTED / 1 | 继续完整新准入，不从decision直接开始业务 |
| WF_ABORTED_BRIDGE | D1；(b,r+2,w7q6-clean,D_B) | C0 legacy / EMPTY / ABORTED_BEFORE_SOURCE+BRIDGE_RECOVERY_ONLY / 1 | 仅桥态入口，不是READY(C0) |

r和opSeq为首次示例值；bridge重提与后续ONLINE按各自实际r/q递增。两次决议事务均必须CAS当前schemaD1、完整RP、唯一Pending M、Current C0、Outcome RESERVED、counter及源B/A；任一不符停止，不以主行一个字段代替全绑定。

旧main row的原值保存在Plan/WB证据和Pending来源中；它不再作为另一行id=1并存。旧业务表和目录记录逐行值不变，旧catalog/head不被改成新Current。D1中新Current改变只是authority选择，不是重写历史。B分支也不丢掉已经建立的D1/审计槽。

WB整库指纹用于证明前像；WP/WF状态识别必须实际decode完整已知schema/控制记录并核来源，不靠“hash看起来像”或`state=clean`单项。一次hot journal恢复可能改变物理证据文件；保存恢复前后hash，不拿首尾相同宣称从未发生写入。

### 9.6 Commit/Close未知：只判结果，不重新执行DDL

`PrepareFirstImportAtomicCodec`的Commit尝试至多一次。`Commit=nil`但后续directory barrier/Close失败仍记已知DB提交与未知耐久/收尾，不改写成“未开始”。Commit错误、取消竞态、SQL自动rollback/Close未知分别保留；没有真实结束证据就不重开同一库或释放owner。

原活动已真实结束后，使用专用decoder/恢复入口**判定同一op的结果**，不重调I_PREP：

| 观察结果 | 唯一处理 |
|---|---|
| 完整WB、无Q5对象/marker、source仍B | PREPARE_NOT_COMMITTED；不曾有durable opSeq/Outcome槽，不伪造数据库中的ABORTED。保留本地失败原件，停止原op；实际关闭完成后才可交回原legacy管理责任 |
| 完整WP、同op/P_ref、source=B | 已准备，进入专用恢复B分支；若原Commit返回过未知/失败，本v2不自动续跑T_SOURCE，选择终结桥态 |
| 完整WP、source=A/SB1 | 按Q5仅前向决议；用于崩溃恢复，不假定未知prepare之后从没发生过source调用 |
| 完整WF且同op Outcome已终结 | 返回已记录结果并继续收尾；不再I_PREP/T_SOURCE、不重复增加r/opSeq |
| D0/D1混合、残shadow、部分控制行、错op、source第三像 | BLOCKED_SCHEMA_OR_RESULT；不CREATE IF NOT EXISTS补齐、不DROP“残留”使其像正确态 |
| journal存在或schema读不能证明一致 | 进入9.7，不作为WB/WP/WF，不选择最大revision |

“只判结果”允许为完成一次受中断的pager恢复或终态记录在新恢复会话中再次观察当前状态；**不意味着只看一次stat就成功**，也绝不允许重新提交原DDL程序/重复source业务。若观察自身失败，报告UNKNOWN并留责任，不猜测未发生。

若WP的barrier此前未知，恢复必须按固定profile确认实际持久状态并完成所需barrier，再DML决议。即使WB被确认，新的IMPORT也是新opID/新批准，不自动循环重新使用失败票。

### 9.7 热journal/半态只由IMPORT专用恢复处理

新增必需入口 `RecoverImportCodecTransition`，匹配`w7-q5-import-plan/1`和固定D0/D1 decoder。它在普通Open、generic runtime/admission recovery之前分派，取得原source+witness leases，验证guard、Plan、B/A与实际库身份。

1. 对可能含DDL中的witness journal，先保留实际DB/journal/目录证据；使用**固定SQLite/VFS的pager-only恢复**得到事务边界，不执行I_PREP、业务SQL、schema迁移器或补表逻辑。
2. pager完成、真实连接/任务关闭、barrier完成后，完整识别WB、WP或WF；只接受9.6列出的结构和值。没有支持该journal/profile的恢复包即阻断，不用普通rw-open偷偷处理。
3. source若另有hot journal，再按Q5对应的source pager-only分支结束为B/A；仍不运行classifier/purge。witness和source各自未知不得相互推定成功。
4. 无journal但仍见半schema/孤立shadow/不完整控制槽，认为不变量破坏或不支持格式，不默认补完/回退DDL。没有一条合法“schema准备完成但pending未建”的分支。

原I_PREP中的未提交DDL可能被pager回滚；这是SQLite原事务恢复，不是第二次I_PREP。专用恢复所需写权限、目录barrier、原始副本保留和真实close/wait仍需独立批准及Q4/Q5平台runtime proof，本轮不执行。

### 9.8 决议与IMPORT_ABORTED桥态的精确定义

`T_DECIDE`只在已经完整WP下运行，**禁止DDL**。D1的Current/Pending/Outcome槽已在I_PREP耐久建立；在同一DML事务CAS后：

- source=A且C1完整认证：Current换C1；Outcome RESERVED→COMMITTED；Pending清空；main RP→WF_COMMITTED。
- source=B且旧C0完整验证：Current保持C0；Outcome RESERVED→ABORTED_BEFORE_SOURCE，并写`kind=IMPORT_V10, admissionDisposition=BRIDGE_RECOVERY_ONLY`；Pending清空；main→WF_ABORTED_BRIDGE。
- 第三像/未知close/缺副本按Q5保持阻断，不能把B/A分支当任选。

**IMPORT_ABORTED不是另造一个和Q5冲突的主decision枚举。** 它是现有ABORTED_BEFORE_SOURCE在`kind=IMPORT_V10`下的明确组合状态/展示名；新增的准入disposition区分业务能否READY。

| 情况 | authority | 物理layout | coordinator/入口 |
|---|---|---|---|
| 普通ONLINE中止 | 仍C0 | S1/W1均完整 | 满足全部收尾后可READY(C0) |
| FIRST_IMPORT中止 | 仍legacy C0 | source=B legacy，witness=D1/W1 | BRIDGE_RECOVERY_ONLY，不能READY、不启动旧或新业务 |
| I_PREP根本未提交 | 原legacy C0 | source=B、witness=WB | 不是IMPORT_ABORTED桥态；原op失败，不制造新Outcome；按原legacy合同另作管理 |

保留C0仅说明未选择C1，不证明物理两侧布局已适合普通Open。Bridge不会通过改state回裸`clean`、删除W1标记或启动旧generic helper退出。

明确桥态入口：

- `InspectImportBridge`：只读检查WF_ABORTED_BRIDGE/source B/旧op Outcome和完整原件，不授业务权限。
- `BeginNewImportFromBridge`：新的独立批准、新opID，`prepareVariant=BRIDGE_REIMPORT_DML_ONLY`，实际W1 schema必须完整，source重新证明B，重新验证/预测A及两副本；新r与counter=q CAS到r+1/q+1，在**无DDL的T_PREP**建立新Pending和新Outcome RESERVED，保留旧终态不覆盖。然后只按一次T_SOURCE/T_DECIDE；再次B分支仍桥态，不自动重试。
- `RestoreLegacyAdmissionFromBridge`：**本联合版本不提供执行变体，明确拒绝REVERSE_CODEC_PLAN_REQUIRED**。如用户选择回旧业务，必须另审完整逆codec两像/旧制品/审计保留计划，不允许把本次first-import票当反向许可。原v1所谓“可恢复旧准入”不在本v2中暗含已定义的写程序。

这是首次失败维护态的有限恢复政策；不改变成功S1/W1上的正常在线COW，也不把所有合法业务改成长期停写。重新IMPORT不产生新身份或重发消息，所有原始数据和旧Outcome保留。

### 9.9 首次导入崩溃/旧入口与schema时序矩阵

| 切点 | 可稳定识别内容 | 行为 |
|---|---|---|
| 预测/外部reserve之前或之后，I_PREP未开始 | WB+sourceB；孤儿Plan非authority | 原op停止；不根据Plan执行；原guard/lease合同仍在 |
| I_PREP内部shadow/控制DDL进行中 | 未提交事务/journal，不是已准入D1 | 原连接失败/结束后仅专用pager恢复；不得执行独立补表阶段 |
| I_PREP Commit未知 | WB或WP，或待pager状态 | 9.6判定；不重跑DDL、不自动T_SOURCE |
| WP耐久，T_SOURCE前 | W1 pending + sourceB | 老guarded/indexed/maintenance按W1拒绝；新只恢复；B可终结为桥态 |
| T_SOURCE内部/未知 | WP+source journal/B/A | 专用source pager后只选B/A |
| sourceA已知，T_DECIDE未完成 | WP+S1/A | 只前向C1；取消不退B |
| T_DECIDE Commit未知 | 完整WP或完整对应WF | 读相同op决议；不得DDL或source重放 |
| WF_COMMITTED durable | W1/S1、无pending、C1 | 完整新准入后业务；原v1双fence范围保持 |
| WF_ABORTED_BRIDGE durable | W1/legacy B、无pending、C0 | 只桥态入口，不普通READY |

M2→source提交期间的原guard/lease保护边界与v1相同：现有普通Open即使env缺required也读持久guard；如果guard被移除/替换且source仍旧B，未知旧入口不因一个陌生Plan就被神奇阻止。所支持制品/配置必须证明遵守该路径，缺失则阻断迁移；不能缩到只支持indexed入口。sourceA/S1之后仍由source+W1双fence分别覆盖。SQLite RW/目录scratch/早期listen不虚称zero-byte-write。

### 9.10 Q5同步整合映射（已落实于本次候选正文，旧稿保留）

| Joint patch | 已冻结Q5的精确位置/原约束 | 必须共同接受的变更 |
|---|---|---|
| JP1 | §3.3 Current/Pending/Outcome“预置”行，候选69–75/已发布+2行 | ONLINE/bridge必须预先有schema；FIRST_IMPORT则在**I_PREP同事务**建立并填满必需记录，提交前真实DB无预置要求 |
| JP2 | §3.4 Plan字段，候选78–94 | 新增9.2的IMPORT专用format、prepareVariant、schema/row preservation/alloc/counter/decoder字段；旧v1 plan不能取得DDL权能 |
| JP3 | §5 首次IMPORT，候选129–137、已发布133附近 | 首次明确调用I_PREP专用入口，WB→WP原子codec转换；不得笼统引用ONLINE O2 |
| JP4 | §6 O2“不新建/扩大schema”，候选156–167、已发布162–169附近 | 该禁令继续对ONLINE/BRIDGE生效；FIRST_IMPORT仅9.3有固定DDL例外，不是通用callback特权 |
| JP5 | §6 O4 / §10 outcome，候选181–190、274–298 | W1物理state映射；ABORTED_BEFORE_SOURCE增加kind/disposition，首次中止必须桥态而非READY(C0) |
| JP6 | §9.1“独立schema准备阶段预置”，候选246–250/已发布248–252 | 改为两分支：普通已W1预置；首次私有准备+物理预留但**真实schema仅I_PREP原子建立**；增DDL/shadow/journal峰值预算 |
| JP7 | §10 Commit未知、§11.1/11.2/11.4恢复 | 增双schema IMPORT decoder，WB/WP/WF识别；Commit错误不重跑DDL；hot journal仅pager恢复，不接普通open/generic recovery |
| JP8 | §11.3 B分支与§12接口 | B只保留authority，不隐含物理布局可READY；初次Bridge专用入口与新op重提；普通ONLINE unchanged |

以上规范性联合设计已由两份协议作者整合，并依据Dirac有限复审进入本次候选发布。旧Q5及其SOURCE_ONLY_PASS仍仅说明原基线范围，不被追溯扩张；本次正文修订的JP定位见q56-publication-proposed.json。具体codec/实现/runtime/用户批准仍需后续完成。

## 10. 升级、回退与不可无损降级

### 10.1 升级顺序

先提供并核定可读legacy+S1/W1、可处理Q5 pending的恢复包，再做首次迁移；不能先写未知格式再期待后来某个binary解救。新主程序替换/重启与layout迁移分开记录。尚未迁移的已支持legacy安装继续走其旧合同，不因新代码存在自动写S1。

### 10.2 回退不是“启动旧binary试试”

- 仅替换binary而保留S1/W1数据时，旧binary应拒绝；这是预期保护，不是恢复失败后应移除index/state的理由。
- 备份完整不等于可把它覆盖回当前source，尤其Q5 source=A或出现新业务后。不得删新代/重置计数/删provenance使旧版“能打开”。
- 当前源码旧累计边界包括32代、64MiB、262144行、每主体65536、每副本80pins（`clipboard_segment_append_log.go:17–21`）。实际旧release还需自身矩阵；新历史超过其完整可表示/资源边界时，不能承诺无损旧运行。
- 没超过数值也不自动可逆：必须有全部原字段/顺序/locator/活跃source/watermark/身份/旧schema的精确反向表示证明，不能仅counts相等。
- 本版默认不提供新写后的自动downgrade。若全数据确实可表示，可另提逆转换协议及Q5两像/独立用户批准；否则只支持匹配新恢复包继续运行/导出原件，不回退旧产品。
- “没有新增history”也不等于“source未变”：业务可能改变在途状态/分配watermark。首次abort只认精确B；已完成迁移后的逆向方案需单独完整证明，不能拿旧B覆盖这些变化。

### 10.3 数据与用户边界

Q7原件/副本/审计保留不因版本升级松动。Q4预算未冻结前不提供migration profile。真人确认、retire、console、自然窗口、24h等原业务许可不从版本兼容推导；升级不能模拟确认或补发原消息。使用既有身份/key和原证书语义；未知layout拒绝路径不生成新身份“救场”。

## 11. 实施时必须兑现的矩阵（本轮不运行）

以下是验收合同，不是新增测试用例/执行安排；本轮没有实现/运行它们。

| 维度 | 不能省略的情况 | 必须分别记录 |
|---|---|---|
| artifact | 完整SupportedArtifactSet，CLI/Server/direct library/maintenance/projector；同版本不同字节 | hash、源/依赖、真实入口、source-only vs runtime |
| config | indexed、required-only、runtime-only、全部env缺失、错误/旧投影、直接Options、错home/witness | 拒绝点、有效config；不fallback/new identity |
| layout | old/old、S1/W1 clean、pending B/A、bridge aborted、错schema/state/额外关键对象、缺guard | E0…E6先后，是否发生显式witness/source事务 |
| crash | M2/M3/M4每个提交/目录sync/close切点，热journal，回包/父wait未知 | Q5决议、原件、实际B/A、恢复包身份；不是只exit code |
| platform | Linux/macOS/Windows及实际FS/VFS/profile，目录/锁/SQLite自动恢复差异 | 不能用单Linux拒绝代表全平台 |
| downgrade | 新source超过旧表示上限、仅binary回退、错误旧备份、合法桥态恢复 | 拒绝不删数据；人工批准和反向证明独立 |
| activation | Server早期bind/日志与业务handler/发消息分开，CLI manager/relay开关 | 不虚称zero-byte-write或“没开端口” |

已知source路径可先据代码评审，但**真实拒绝矩阵没有完成就不授予首次迁移资格**。不能以“固定d7的一个入口已拒绝”替换全部受支持版本的要求。

## 12. 已定设计与仍需关闭的项目

已定的联合候选：保留S1/W1双拒绝面与全入口/token/配置范围；FIRST_IMPORT_ATOMIC_CODEC的WB→WP同事务DDL+控制槽；后续ONLINE/bridge无DDL；WB/WP/WF及pager未知判定；ABORTED_BEFORE_SOURCE的IMPORT桥态映射；JP1–JP8必须共同接受。未以本稿自行关闭独审B1或runtime门禁。

| 剩余项目 | 明确下一产物/条件 | 阻断范围 |
|---|---|---|
| ARTIFACT_SET_OPEN | owner给完整支持release/渠道/制品及入口清单，不靠本轮推测 | Q6全覆盖结论 |
| S1/W1_CODEC_RUNTIME_OPEN | 冻结完整DDL/typed codec和真实SQLite存储形式，逐支持制品验证两道拒绝 | 实施后发布/迁移 |
| ENTRYPOINT_PROJECTION_OPEN | 把本稿统一识别层接到所有实际维护/构造/投影路径；未知旧旁路必须处理 | 产品准入，不删入口范围 |
| Q5_JOINT_PUBLICATION_REVIEW | 第9节与JP1–JP8已获有限联合设计PASS并同步整合；最终两路径字节仍待publication复核。反向codec不属本联合写scope | 首次迁移/恢复及最终发布字节；不扩大执行许可 |
| PLATFORM_RUNTIME_OPEN | Q3路径/锁+Q5目录/DB耐久及恢复对应平台实证 | 各平台实际启用 |
| Q4/Q7 | 资源与保留策略仍原责任，不自动放大常数/丢历史 | 执行profile/长期运营 |

联合设计已获Dirac有限SOURCE_ONLY_PASS，当前两份发布字节尚待有限复核；不是Q6运行门禁关闭或全W7通过。v1/BLOCKED、原Q5候选和原发布基线记录保留，不改历史事实。

## 13. 限定引用与hash

仅本轮明确小目录/小文件读取、有限metadata与带大小/排除/timeout的源检索。未读活跃数据库、用户key或旧执行票；下面全文件hash只作字节绑定，不宣称每个源文件所有行为已独审。已发布旧reader分析的历史提交关系作为其来源记录引用，不伪称本轮重新运行git。

| 文件 | Bytes | SHA256 |
|---|---:|---|
| `docs/architecture/2026-12-27-clipboard-hierarchical-archive-adr.md` | 29143 | `b03cab4aa75b3bf5b3758276fb4402cd9e24528f3924b96f9a7fa9c94eebfe19` |
| `docs/architecture/2026-12-27-clipboard-old-reader-fences.md` | 33952 | `c15522953d5cce966c7729cacc9edb5e4046945fe47d699747e11434b358e73d` |
| `.test-artifacts/w7-archive-design-20261227/old-reader-fence-analysis.md` | 33709 | `db4acb9d54cf44c91f725929ace5d7a1cd1f815d2fd6f1b131d8cf7c15d77927` |
| `.test-artifacts/w7-archive-design-20261227/protocol-candidate-v2.md` | 49986 | `21d7b794fe0611e5f9b96fca003d14994c6ff44123490ac2410fc4113bc9bc48` |
| `.test-artifacts/w7-archive-design-20261227/protocol-candidate-v2-independent-review.json` | 14550 | `12c7190af1b84ad8fc9793a2559bc8b14f518335f4b9e491429075715df73bbb` |
| `.test-artifacts/w7-archive-design-20261227/stable-read-q3-candidate-v1.md` | 44268 | `0842f817eb62d7de61656ce5333014112ba87db97e891febadcaec037e3a3415` |
| `.test-artifacts/w7-archive-design-20261227/commit-recovery-q5-candidate-v1.md` | 48510 | `b6ae8c27aabd8612f87279662c8ce417b25292055c2ca5f3316512d1643db291` |
| `.test-artifacts/w7-archive-design-20261227/commit-recovery-q5-candidate-v1-independent-review.json` | 6947 | `9b158ad50ad7e343854ad552482f878b5b36770b6d7ed29f77391f2c6bf7f187` |
| `package.json` | 3134 | `b367cc0af0046dc40d262448a9ad167b42618f713eb5c28b0a03ff9c007aa439` |
| `cmd/aih/native_cli_info.go` | 3092 | `7916de0c0bf8ddfc5b0ac349d64a09e2ebcca9744018cf8e936796935608edec` |
| `cmd/aih/network_clipboard_witness.go` | 2981 | `0bfe23a343921e72133db79a3bd7260b4e8bbd44094178abf49efbda5ed05861` |
| `cmd/aih/network_clipboard_schema_fence.go` | 2673 | `358f89cd0d2da68b2e0fd53ee107e273a759689ef207181cda748b6fe822cf6d` |
| `cmd/aih/network_clipboard_segment_chain.go` | 3353 | `c63d3c5a9204705c46159789ec40479702d9923b9e9b5dc5429ed89facffd571` |
| `cmd/aih/network_clipboard_compaction.go` | 3510 | `f3e8667e0006af4ed803932261533a5b0776cde6794e1395002cd0546e515fbc` |
| `cmd/aih/network_clipboard_external_archive.go` | 2220 | `6edf29ed6eaf3374e4435b04984d9f262a7251e11f8f378d431935a15ad70b68` |
| `cmd/aih/network_clipboard_disposition_archive.go` | 1748 | `3b1d617f2dd1c38c2a5f8dcc170be23f8343cff04176d89ee3042f0d43b5ed00` |
| `cmd/aih/network_clipboard_e2ee.go` | 45992 | `1237bb6d2d2c6e4059ee9bd2a91d2868f6866c61fe4b475e3771c87efacd7d95` |
| `cmd/aih/proxy_serve_fabric.go` | 6267 | `1332a749a2de855fb741104899e9025b5807c88d2fdcbbc81aeab2dd9418a85d` |
| `cmd/aih-server/run.go` | 16371 | `512a1796c7aceb05ef3651e6b852386ccd127a4e1848a5b464509abb54dda047` |
| `internal/host/aihserver/network_fabric.go` | 13728 | `0885ea251fa7647b30638dd50adb97ee2c5db182341e583a300835a2eab7bdea` |
| `internal/host/aihserver/options.go` | 9843 | `b825506df35b6abca81508866cf13739dc042f1d14a074c737b8e8b3818d729f` |
| `internal/adapters/networkidentity/store.go` | 21832 | `21c3033b7bda5632722ce6929b73272f17be38c6f97618954fcad863af93ef17` |
| `internal/adapters/networkidentity/identity_schema_fence.go` | 10924 | `eb5f1e65abea777809a815a52769fd4ab4038571659313553ce14f8f7f2a0ce5` |
| `internal/adapters/networkidentity/identity_schema_fence_legacy.go` | 3089 | `ee7b796cec8bba0c212bbf2242298f5efef715076e5902fae7eb74de3714c3f8` |
| `internal/adapters/networkidentity/identity_schema_fence_maintenance.go` | 18955 | `2ffed94e643ca0b8fb801fb9e0d8cad27a5a9615d89a1bd0e33af8877735962b` |
| `internal/adapters/networkidentity/identity_schema_fence_witness.go` | 6408 | `c3426de9226b7b80468e3cd0db8d3d137475f802d3780a94dae62c6f672e098b` |
| `internal/adapters/networkidentity/identity_schema_fence_witness_open.go` | 5964 | `7a37b6535908d6ff4de63e4977a2561d39a3a63bc1da3967b274c1e37e29fbf7` |
| `internal/adapters/networkidentity/clipboard_receipt_binding.go` | 13619 | `1264b67e7b646476e88ac89a60242f38f92db1c57127796d63f75cb4fff95471` |
| `internal/adapters/networkidentity/clipboard_receipt_index.go` | 12801 | `1c90da1260c2d68be230058f844c065ec79202b7f732803f75c42d1731818be9` |
| `internal/adapters/networkidentity/clipboard_receipt_index_open.go` | 4159 | `fff7e937039e4dc5ba3f3f756bd967b555cfe2729a40c3f3587d64fc7540cb6d` |
| `internal/adapters/networkidentity/backup_witness.go` | 17302 | `4d4234b14d52cac05e43220c9e7b28ef1e26f960d69d2f3fb8dff8ef2d16237f` |
| `internal/adapters/networkidentity/backup_witness_admission.go` | 4656 | `bd50413c655a136e14b83de5d00b65647ff2f05abe801bffad657e74a3fadbae` |
| `internal/adapters/networkidentity/backup_witness_runtime.go` | 8374 | `705a5b7afb8a8177a914afdee5126cb1953d19814db81186a81cc2f1d2322f31` |
| `internal/adapters/networkidentity/backup_witness_inspect.go` | 2133 | `c26e4485ca86b7b953b708c6a6c6a8844acefc6e6cac7dc894b61fa108ef364b` |
| `internal/adapters/networkidentity/backup_checkpoint.go` | 7699 | `e2ced2b73e90bced00b79962f1a13a6e69a57f34589c6d2418f40dd986f92c72` |
| `internal/adapters/networkidentity/clipboard_external_archive.go` | 18256 | `0cc9625db7f314e4a6a2682837345738ba1d228971e2c85a4d326dcaac2ac1d8` |
| `internal/adapters/networkidentity/clipboard_segment_append_log.go` | 8365 | `ac669e690f36cfd2dfa1cc63620ea1f34a873560187a572a2107888d9f5e6260` |
| `internal/adapters/networkidentity/privacy_unix.go` | 517 | `21e7655cfe8785522f706b029444f23213b0dff93199842e3882adf42374649c` |
| `internal/adapters/networkidentity/privacy_windows.go` | 5766 | `7ee08a3e5201dfebf5b91fa697b4993451f59ef622e6da33f468ca43eb1a038b` |
| `internal/adapters/networkidentity/lease_unix.go` | 583 | `86b5d4e30485ad5d753a01ebf5ff7e9c09fa22b3d18cbbad99a6f2c1ad142e5d` |
| `internal/adapters/networkidentity/lease_windows.go` | 1155 | `0172c32cb3a2abe4f7c9a70e2e0d586f77613ed58069c2d4156ea6145839239a` |
| `internal/adapters/networkidentity/backup_witness_unix.go` | 351 | `1716e3961f732d68d713bc3789e122004fa43e65b91a0258d49fdf7dbfeb9b8b` |
| `internal/adapters/networkidentity/backup_witness_windows.go` | 328 | `e89aec615f6ca011cf44af906eb1877f7c97b338d3b5d798602cd3bf26fbc8e3` |
| `.test-artifacts/w7-archive-design-20261227/version-admission-q6-candidate-v1.md` | 39924 | `174b8ed067bc9b9c8de4c92f3a7b8d846cfa247a8ce0507dbf4bd2c248e7420c` |
| `.test-artifacts/w7-archive-design-20261227/version-admission-q6-candidate-v1-independent-review.json` | 6831 | `4c0fa72a08e5506ec013937037ca4a2a16f8ebbeac13e302f43a65ef37e3540a` |
| `docs/architecture/2026-12-27-clipboard-root-commit-recovery-candidate.md` | 58452 | `6d1a6e283bd862d99e87b4dc08595e11cee7af5781f1d59c6be02e4497b6f9d2` |
| `internal/adapters/networkidentity/clipboard_receipt_binding_recovery.go` | 7495 | `3ba57209ce4ee706122dd2684d4f4f4486b113f3d319fc8fb1c8235d91db499b` |
| `internal/adapters/networkidentity/clipboard_segment_repack_witness.go` | 7570 | `db8405904fedaf55ec75079d9a66b1b982d72ce32630e0db8f8ad5032c64ed40` |

交接：本次两路径的实际diff/hash供Dirac有限publication复核；通过后仅由主owner作一次两路径scoped commit/push。v1/BLOCKED、原候选/原发布基线记录保留；没有执行、恢复或迁移许可。


## 2026-12-28 Q7联合候选接点（仅设计，未实施）

本文件§5.1–5.3、§6.3、§8、§11涉及Q7保留/备份的接点，按[Q7联合修订候选](2026-12-28-clipboard-retention-joint-amendment.md)§1–7及其精确字段/状态约束在设计层整合。联合规范§4–5明确Q7控制codec、q7ControlFormats/feature和恢复包准入；未知格式或缺少对应validator/信任绑定必须拒绝。完整cut保留独立sourceMutationSeq并核对同次capture。原S1/W1及IMPORT合同不变；未验证安装/平台时保持BLOCKED或VERIFIED_COLD。

本接点不追溯修改原候选/旧审查，不改变无关协议；仅覆盖上述列定交集。联合候选v2的有限SOURCE_ONLY_PASS不等于产品实现或新格式注册，CODEC/TRUST、INTEGRATION、PLATFORM/BUDGET、支持制品及真实运行门禁均另验，未授权迁移、备份/恢复、GC或任何删除。
