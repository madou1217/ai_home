# W7 ADR 候选：复用 v10 的分层永久归档与可恢复迁移

- 日期：2026-12-27；design owner：Gauss。
- 状态：**PROPOSED / SOURCE_ONLY / 已通过提案存档审查 / 不可执行**。实施阻断仍全部保留；不是完整设计通过、W7 完成、W6 验收或产品迁移许可。
- 原始候选：`.test-artifacts/w7-archive-design-20261227/proposal.md`，SHA256 `63638db7cb19199530c261f372d37ab25f6503a2301f36417e04ffd53fe12724`；独立评审 `review.json`，SHA256 `bad51eb3373583ffe4ce9224ad8398cb8378b4fbba15cdbbfebbb958f15cdfff`。本持久文档只登记已审提案，不改产品、安全格式、测试、配置或原证据；不远端、不运行候选、不签执行票。
- 本轮授权只允许 W7 提前独立设计；**W6 的格式实施门禁保持不变**。后续实现/真实验收/生产迁移分别取得批准，不以本 ADR 自行启动。
- 本文中的 `Vnext`、页及根字段、预算参数都是待审设计，不是已注册版本号、DDL、线格式或新增 CLI。

## 1. 先复用什么：检索结论与边界

本地限定检索 `docs/remote`（79 文件，1,248,975 B）、`docs/architecture`（28 文件，987,334 B），以及定位到的 `internal/adapters/networkidentity`（101 文件，709,622 B，包括只计元数据的测试文件）。检索采用 10–20 秒期限、文档 1 MiB/源码 256 KiB 上限，排除 `.git/node_modules/vendor/.venv/venv/__pycache__/Library/Caches/Containers/snapshots`，不导入或运行源码，不读取测试内容。目录容量是检索时的逻辑长度，不是制品版本承诺。

**没有在以上范围发现完整覆盖“跨越 32 代、262144 行、64 MiB 的新权威存储协议”的同目的独立 ADR；已经有大量应直接复用的设计和实现。** 此结论不声称仓库其他范围或其他 owner 的未发布文件不存在相关工作。

| 已有依据 | 复用内容 | 尚非本题答案的原因 |
|---|---|---|
| `docs/remote/clipboard-e2ee-guide.md` §§31–44，特别是 §§43–44 | 容量报告、分段格式、链承诺、双副本、正式绑定/追加、无损 repack、专用恢复 | §44 明确每个活跃目录仍受 32 代/64 MiB/262144 行限制；32→1 后可追加不等于突破累计上限 |
| `docs/architecture/clipboard-e2ee-resident-operations.md` §§“v10 单基线持久分段权威”至“v10 无损目录换代与独立见证恢复” | 信任边界、固定句柄、独立 witness、running/clean 与前后像、旧版拒绝、错误与提交语义 | 已有可恢复换代不是无限目录，也没有长期全局索引/配额协议 |
| `docs/remote/2026-12-24-clipboard-streaming-generation.md` 与指南 §45 | W6 单代流式化、2048 行缓冲、逐代与链级归并 | 不改变累计格式/上限；限定成功不等于完整资源或生产验收 |
| `clipboard_segment_repack*.go` | 精确旧 head/计划摘要/新 head 绑定，双副本验证，独立见证事务，专用恢复 | 原包与整套目录仍受旧限额；不能把现有 repack 更名为 W7 扩容 |

已有文档关于“先 W6 再 W7”的实施顺序不被本提案改写；本轮只使用用户明确允许的前置 ADR 例外。交接完成度按最新原包口径理解，不沿用旧“0/9”概括。本文不重判 W1–W9。

## 2. 当前接口、格式和确切限制

下列行号及摘要是本地源码快照，不是发布版本认证。`wire` 类型只从 networkidentity 的调用点/已有指南引用；本轮**没有越界阅读 `core/clipboarde2ee`、CLI/Server 调用层、SQLite 适配层或部署代码**，这些是未来联审范围，不能据此声称端到端兼容已证明。

### 2.1 可复用接口

| 当前接口/实现 | 当前作用 | W7 需要的有限扩展 |
|---|---|---|
| `StageHistorySegments` / `VerifyHistorySegments`，`clipboard_history_segments.go:312,391` | 把已认证历史分段、双侧完整验证 | 保留单元验证与规范原行，不替换为仅保留摘要的导出 |
| `LookupHistorySegments`，`clipboard_segment_index.go:197` | 有界批量精确查询 | 在分页根下定位分片；全局查询不能只查询当前 epoch |
| `ApplySegmentAuthority` / `RecoverSegmentAuthority`，`clipboard_segment_authority.go` | v10 绑定与专用恢复 | 仅复用状态机约束；Vnext 要有独立版本、根与恢复契约 |
| `AppendSegmentAuthority`，`clipboard_segment_append_apply.go:276` | 精确 checkpoint 下的增量归档 | 用分页目录承载长期成员，增量同时更新全局去重/查询索引 |
| `SegmentAuthorityCapacity`，`clipboard_segment_maintenance.go:59` | 字节、行、代数、成员、witness/源库、主体峰值 | 报告跨所有 epoch 的逻辑总量、双副本物理量、暂存/回退保留与配额余量 |
| `PreviewSegmentRepack` / `ApplySegmentRepack` 与专用 repack recover | 无损重包、原始行摘要、计划绑定、前后像恢复 | 不重写这一套；用作旧格式导入/维护的参考，不能原样用于无界全局集合 |
| `loadStreamingGeneration` / `loadRuntimeRuns` / `mergeGenerationRuns` | 单代与链级认证归并，五类对账及辅助索引 | 保留验证语义；把“一次持有所有代的 runs/成员”改为有界窗口/多趟归并 |
| `OpenWithRuntimeReceiptIndex`，`store.go:208` | 见证及绑定驱动的运行准入 | 增加明确版本分派；Vnext 失败不得回落到旧 catalog 或未经认证的缓存 |

### 2.2 现有约束不是一个可随手调大的常数

- `clipboard_segment_append_log.go:17–21`：32 代、累计 **67,108,864 B**、**262,144 行**、每类主体峰值 **65,536**、每份副本最多 **80** 个 pinned 成员。
- `clipboard_rollover_preview.go:23–27`：单包 **16,777,216 B / 65,536 行**，revision 为有限 int64 并预留恢复推进空间。当前 v10 的单包/单主体校验不变；Vnext 若提高全局主体配额必须另审，不能在 v10 中把全局限制偷换成每 epoch 限制。
- `clipboard_history_segments.go:18–22`：`aih-clipboard-history-segments/1`，单段 2 MiB/8192 行，最多 2048 段，manifest 512 KiB。普通离线分段的上限不能误认成运行期已支持的累计上限。
- `clipboard_segment_chain.go:18–21`：离线 `aih-clipboard-history-chain/1`，32 代、每副本 512 MiB、索引 scratch 640 MiB；**不是**运行期 64 MiB 已被解除。
- `clipboard_segment_directory.go:18–21`：前 15 个 append 保留 JSON；更长的 `v2:` 固定 197 B 记录使用 canonical raw base64。appendLog 上限 16,384 B，仍总共至多 32 代，不是可伸缩目录树。
- `clipboard_segment_authority.go:20–49,96–156`：独立 `witness_segment_authority` 保存单行 canonical head（32,768 B），字段包括 revision、archive/chain digest、旧/新主副目录、appendLog、repackFrom/repackBase；DDL、语义及重编码严格核对。
- `clipboard_external_archive.go:18–23`：旧 catalog 至多 512 条，单 record 至多 4096 B；旧归档读取的 1 GiB 限制同样不是运行扩容许可。见证自身另有 1 MiB 预算及写入预留。
- `clipboard_runtime_disk_index.go:19–25`：256 MiB 进程私有排序索引；104 B key + 96 B payload + 32 B HMAC = 232 B/记录。HMAC 同时绑定偏移。该投影**不保存所有原始历史字段**，不能拿它替代永久原行。
- `clipboard_runtime_streaming_generation.go:17–18`：2048 输入行、32 合并层；指南给出的最多 6144×200 B 编码载荷不包括 Go 对象、排序、parser、SQLite、两个副本和全链归并。
- `clipboard_runtime_generation_runs.go:199–250` 当前收集所有代 runs 再归并；持久验证还保留双侧 pins。扩大代数会同时扩大句柄、scratch 与工作量，不是只改解析器的事情。
- `clipboard_receipt_binding.go:16–23` 与 `identity_schema_fence.go:88–131` 使用精确兼容索引/DDL识别版本，v10 不是一个可随意复用给新语义的标签。

## 3. 候选决定：旧验证单元 + 有界分页目录 + 独立小根

**建议复用旧叶子/规范行验证，新增有限的目录与全局索引层；不新造密码算法、不新造通用数据库/网络框架。** 不在本轮冻结新格式的具体字节或版本号。

概念结构：

    独立 witness 的小型 Vnext root / transition
       ├─ 原始历史目录根 → 有界目录页 → epoch/代描述 → 双副本规范历史段
       ├─ 全局类型化查询索引根 → 有界目录页 → 有界排序索引分片
       └─ 来源/迁移记录与配额策略摘要

- 活跃 epoch 可以沿用当前 32 代内的工作单元；封存后仍是**同一个安装、同一个受见证根**可达的永久历史，不另建身份、复制 DB 或分摊统计绕过上限。全局行/字节不随封存归零。
- 目录页具有确定的编码、类型、层级、条目数与大小上限；内部页只列孩子摘要、范围、计数，叶页只列有限描述符。以 copy-on-write 更新受影响的页，witness 仅保存根摘要/版本/计数/来源锚，不保存随历史增长的完整 appendLog。
- 原规范 archive/manifest/原行继续保存；新增页只是可达性和查询结构。旧 chain tip、完整旧 head 与 checkpoint、每次迁移计划、来源 generation 均可追溯，禁止把换代后的新根当作从零开始的历史。
- 当前逻辑权威成员与迁移前像/重复容器分域：同一逻辑记录在当前计数中只算一次，保留旧物理副本不再次追加为业务历史；不同来源的认证记录不能仅因摘要相同而被删。来源目录和回退像保留，但不冒充新的可见业务成员。
- 分片沿用现有类型化 key、全局排序和五类语义；保留发件 seq/page 两类辅助索引，不仅保存五个计数。分片边界支持主体跨页、确认父项跨 epoch、较早分配 seq 后到达的合法终态，不假定 generation 顺序就是 seq 顺序。
- 初版 Vnext 默认仍在启动/迁移准入前**完整流式验证所有受保护历史及全局索引一致性**，只是内存/FD有界，不改成“未访问的旧页无需验证”。按需认证或快速启动可另立性能提案，不能悄悄降低现有准入语义。
- 迁移/重建以有限 fan-in、多趟磁盘归并输出有界排序分片；普通增量只重写受影响分片/目录路径，验证其与旧受信根、canonical delta 的精确差异。全量审计/最坏复杂度仍可能 O(N)；**不承诺启动/迁移恒定耗时**。
- 为避免一次新建大型框架，只引入：有界页读取器/验证器、目录遍历器、有界归并调度、根 transition 适配。现有分类器、单元 parser、规范行编码、双副本验证、schema fence、见证事务与精确镜像工具保持复用。

不采用：①直接放大旧常数；②仅循环 repack 并宣称累计无限；③删旧行/旧身份或只留摘要；④上传外部云存储作为本阶段先决；⑤把普通 SQLite 缓存或历史 HMAC scratch 直接升级为认证权威。

## 4. 必须保留的安全/语义不变量

1. 五类历史——disposition、exchange、confirmed、receipt、outbox——保留全部规范字段及来源，不只保留计数/NodeID/digest。原 approval、时间、cursor、epoch/generation、终态与理由等不因投影未使用而丢失。
2. confirmed 与其 exchange 父项匹配；拒绝孤立/中止确认；全局主键、发件 seq 唯一；高水位、分页、重放保护、旧 receipt/cursor 和本地活跃账本对账跨全部 epoch 生效。缺页、校验错、取消、I/O 错均不是 miss。
3. 目录根同时绑定原始历史树和完整查询索引树。初始全量构建/增量验证必须证明两者的精确成员关系；**哈希一致或计数相同本身不证明索引完整性**。不能用索引遗漏记录绕过去重。
4. 使用既有 SHA-256（规范内容与域分隔）、HMAC-SHA256（进程私有 scratch）及现有身份/协议所用 Ed25519 等成熟原语和库；不改算法/密钥/消息认证/证书规则，不做密码弱点或安全强度研究。新容器编码及根绑定仍需独立格式/安全审查，不宣称自动继承全部安全性。
5. 双副本需要不同、非重叠的受控目录，防软链/硬链别名；双副本一致不代替独立 witness。读时验证页摘要及原绑定，路径不能由未经验证的页任意逃逸。
6. 不把全量历史装入 map/slice，不用 `ReadAll` 读整棵树，不在内存累积全部路径/页清单；遍历也必须分页/限深。逐页关闭后重新打开时，重新核验当前页摘要/身份，不能继续使用先前 stat 作为授权。
7. 所有 owner/源库/副本/witness 锁与原生子进程责任沿用既有边界。未知提交、close、wait、目录同步结果不可当成功，也不可凭旧 PID 重发操作。密钥/token/native 私有输出不进普通报告。
8. 不变更真实 retire 所需消息级人工确认及自然老化前提；不通过时间、SQL 或替代身份制造输入。归档容量设计不能替自然窗口补验。

## 5. 资源模型与配额：有限机器，不承诺无限物理历史

### 5.1 算法边界与待审参数

本节数字是**建议的待审上限**，不是已证明的现机资源预算：目录页 P≤64 KiB、fan-out≤128、深度 D≤8、合并 fan-in K≤8；原始历史段仍≤2 MiB；输入行缓冲继续≤2048，输出分片单文件建议≤16 MiB。计数、revision、offset 采用明确范围与溢出前拒绝，不把当前叶子 uint32 编码静默改宽。

- 活跃目录工作集目标 O(D×P)，流式合并 O(K×head + 固定排序块)，原行校验按有限单元执行；源规模 N 增大不增加常驻全局 map/打开全树的 FD 数。
- **新分页路径目标任务 FD 上限 64**（含目录/副本读窗口、runs、临时输出及本任务 DB/witness 等）；实现必须用统一额度统计/拒绝，不能只数 archive FD。进程继承/运行时基线另计后纳入总 nofile 准入。
- 旧 v10 导入桥接仍可能需要 2×80 个成员 pins。它不能冒称符合上面的 64：需独立维护 profile，建议任务 FD 上限 192，其中余量是否覆盖所有源/DB/临时句柄待完整调用图核对。若不成立，停止并修改设计，不自动调高 nofile 或上限。
- Go runtime/SQLite/上下文等 RSS 不能由缓冲公式推出。`rss_task_budget`、时间预算、总进程 FD 预算必须在后续批准前填入，实际采样只给测量结果，不冒充硬上界；未填即不可执行。
- 旧 `runtimeHistoryDisk` 每文件 256 MiB、旧 scratch/pins 预算保持；新分片不能靠增加这些常数落地。临时文件数同样计配额，不留无限小文件规避字节限制。

### 5.2 容量和预留

配额策略必须为固定版本并与本次计划摘要绑定：`logical_history_rows/bytes`、主体/各类型上限、可达对象数、目录深度、每副本物理字节、index/scratch/staging 字节与文件数、回退保留量、最小可用盘、FD/RSS/耗时预算。新全局配额允许高于旧总量，但必须是有限且明确批准的值；不再把旧总量重复当作每个 epoch 的独立免费额度。

磁盘准入按**同时在场**的旧双副本 + 新/改写双副本 + 不可共享的索引/scratch + 源库预测/回退镜像 + DB journal/WAL/目录同步预留 + 安全余量计算；不可假设 reflink、去重、删除旧对象或压缩一定节省空间。历史 logical bytes、两个副本 allocated bytes、日志/网络传输字节分栏报告，不相加伪造逻辑容量。

达配额或缺少预留时：在受保护提交前明确拒绝新的归档/需占配额的写入；保留原历史、原 witness 和可恢复状态。配额拒绝的产品反馈/背压必须明确，不能自动 prune 认证历史、重置计数或影响另一任务。正文不授权任何 GC；将来即使回收重写的重复容器，也须另审可达性、审计保留、备份/恢复依赖与 owner 释放，不删除认证历史语义。

## 6. 原子见证切换与崩溃/回退契约

### 6.1 一次迁移/归档的最小事务边界

1. 精确准入旧 clean witness、源 checkpoint、安装身份、双副本/目录身份、工具/源码版本和资源策略；锁住原 owner。已有 pending/running 未恢复时拒绝新计划。
2. 在任务私有 staging 中构建双份候选页/索引并流式完整核验。独占创建、完整写入、fsync 文件与父链、同 FD/摘要复读；只发布确切合格对象。保留原源/旧根/旧目录，不覆盖。
3. 计划摘要绑定完整旧 head+checkpoint、旧/新格式、双根与 counts、源身份、精确后像、策略和操作 ID。未来真实批准须绑定该摘要；本 ADR 不生成批准。
4. 复用 `repackWitnessTx` 的独立连接、上下文、busy_timeout=0 和提交语义：一个 witness 事务写入 pending 新根、完整恢复所需旧根/计划及受识别 transition。witness 内只放有界摘要/定位信息，大型来源清单在双份受根绑定的页中，不让 witness 随 N 膨胀。
5. 源事务以原 checkpoint/binding CAS 切换新根引用、版本 fence 与确定后像；不能分别提交 fence 与绑定造成半升级窗口。
6. 核对源精确后像、双侧可达性、根/计数/全局语义及所有必须关闭/同步结果，再用独立 witness 事务转 clean。临提交重复核验原窗口/boot/取消及根绑定；超时不补签成功。
7. 产品只在 clean、新格式支持、完整准入及 owner 收尾确定时重新 admission。新旧两套对象均保留；配置投影不得脱离 witness 自选旧路径启动。

**这不是把两个 SQLite 数据库宣称成同一个原子事务**；对外不可用的 pending 与精确恢复协议覆盖间隙。Windows 目录同步能力仍须按平台真实证明，不能把现有 `...windows-directory-sync-unproven` 标记升级为断电耐久保证。

### 6.2 故障像矩阵

| 落点 | 唯一允许解释/处理 | 禁止行为 |
|---|---|---|
| 候选生成失败、短写、磁盘满、第一/第二副本或目录同步失败，尚未提交 witness | 旧 clean 仍权威；失败/partial 受 owner 管理保留，是否清理另批 | 用单副本或未封口候选切换 |
| 两副本已发布，witness 仍旧 clean | 仍用旧根；候选不因存在而成为权威 | 自动选择“最新文件” |
| witness pending，源为精确前像 | 专用恢复验证计划与所需旧/新材料，再按协议恢复旧 clean；不靠改名或猜 revision | 直接运行旧/新产品、另发迁移 |
| witness pending，源为精确后像 | 专用恢复完整验证并完成新 clean；不再次执行源变更 | 把已提交误判为没发生 |
| 源非精确前像/后像、候选缺失、身份变化、提交结果未知 | 阻断产品准入并保留原 owner/全部证据，人工调查或专用恢复；未知不能洗成成功 | 删 marker、重置 witness、用近似逻辑等价像覆盖原像 |
| 已 clean，但 close/同步/外层 wait 未知或报错 | 报告“已提交且清理失败/责任未闭合”，保留责任；先观察核对 | 将异常当退出、无条件重试或回滚 |
| 新 clean 后已有新归档/业务写入 | 不允许直接降级回旧格式/旧库；使用支持 Vnext 的恢复版本或另审无损迁移 | 用老快照启动从而遗失新历史 |

恢复必须幂等于同一计划与实际状态，不是重跑原业务。恢复完成保留历史前后像/票据/失败，不用恢复成功改写原退出码。

## 7. 旧版拒绝与产品非破坏迁移

- 新格式分派、根及 source fence 一起设计，不能继续写 `v10` 标记却改变语义。当前 canonical head 重编码/精确 DDL 可以复用为拒绝机制，但**添加一个旧代码不看的新表或字段不够**。
- 实施前逐一验证保留的真实旧 CLI/Server 版本及其 `Open`、required/runtime witness、带/不带索引配置等所有写入入口：在 source/witness/网络 admission 改动前明确拒绝不支持的新布局；禁止吞错误后新建身份或退回单文件 catalog。旧只读管理能力也要显式界定，不能由此获得写权限。
- 旧版仅阅读原样保留的旧格式归档（非当前权威）与“旧版可运行迁移后产品”是不同概念。后者默认不支持；历史读取不能变成写入 fallback。
- 发布先提供 dual-reader/new-writer 禁用的恢复能力，再对新私有安装验证，再独立批准停写迁移；绝不自动对当前 Book/原 pending/新自然源升级。原身份、peer/证书、消息与全部认证历史不重新生成。
- 若尚未产生 Vnext 新写入且状态满足精确反向迁移条件，可另批使用同等见证协议回到完整旧像；一旦旧格式装不下全部新历史，就不能承诺旧二进制可回退运行。“保留老备份”不等于允许丢弃新增历史。
- W7 产品接入还包含宿主自动采集/粘贴、三节点真实业务及证书运维。本文只沿用已有常驻/证书设计，不修改这些机制；其独立验收仍是欠账，不由本 ADR 关闭。

## 8. 需独立审定的问题 / 实施阻断

| ID | 必须补齐的决定或证据 | 阻断范围 |
|---|---|---|
| Q1 | 新格式版本/精确 canonical 编码、页范围与根描述、跨层溢出和恶意长度的拒绝规则；审阅 `wire` 类型/CLI/Server/SQLite 调用层 | 任何格式实施 |
| Q2 | 完整原始行与全局索引的一一对应验证，主体跨分片、seq 分配顺序、confirmed 父项、空集/边界/恢复后的增量语义 | 新索引准入 |
| Q3 | 稳定 root 的每次重新打开验证、双副本路径身份、维护时所有旧 pins 的替代证明；不能只宣称页 immutable | 缩减持有 FD/新读路径 |
| Q4 | 实际 FD 调用图、最大同时存活文件、RSS/时间/磁盘预留、全局/单主体配额值与产品背压策略 | 可执行计划及迁移 |
| Q5 | witness 1 MiB/恢复 marker 写入预留是否足够，source 精确前后像与未知 Commit/close 的结果模型；Windows/macOS/Linux 的发布耐久语义 | 跨库切换、平台签收 |
| Q6 | 全部支持旧版本/全部准入入口的拒绝矩阵，支持新格式的恢复发布包、配置投影及不可无损降级时的运维动作 | 产品发布/真实迁移 |
| Q7 | 审计/备份/来源容器保留要求与 GC 是否永久禁用；空间用尽时怎样保留历史并安全暂停 | 容量运营；本提案不授权 GC |
| Q8 | 与 W6 最终格式/资源门禁的基线关系，当前并行 owner 是否已有相同新设计；宿主/证书接入单独责任人与验收 | 排期与 W7 总体验收 |

Q1–Q6 未解，不可将本候选写成“可执行/可迁移/资源有保证”。没有将未决参数默认填为机器当前余量，也未把抽样资源峰值当硬隔离。

## 9. 分阶段真实验收计划（计划，不是本轮测试）

不新增测试用例，不用 SQL 注入历史、替代身份、修改时钟或重放旧请求。未来每阶段由主 owner 固定实际制品/源码/对象、许可范围、预留预算、原始输出与父/子 wait/EOF，取得独立批准后才执行。故障类仅限另批隔离任务，不能影响现有任务/系统服务。

| 阶段 | 真实操作与判据 | 不得升级为 |
|---|---|---|
| D0（当前） | 独立 ADR 审查；确认复用、未决项与冻结候选摘要 | 实现通过、W6/W7 通过 |
| D1 | W6 相关实施门禁满足后，审查有限新模块/新格式/恢复矩阵，固定 dual-reader/旧版制品和各平台预算；未执行仍只 SOURCE_ONLY | 运行/迁移许可 |
| D2 | 另批新私有安装，以原生流程产生五类真实历史；对全部原始字段、全局查重/父项/seq/page/本地账本做同一根下的完整对账。retire 需要的真人确认逐条真实取得 | 原业务恢复或自然 24h 已验 |
| D3 | 同一安装/根下同时保留并可查询 **至少 33 个独立代描述**（不是 repack 后计数重置）、**至少 262145 条唯一认证历史行**、**超过 67108864 B 的规范归档逻辑内容**；各维度分别留原生与独立复算证据，不能算双副本/日志/填充字节或多个安装相加。若新策略放开全局主体上限，还须越过 65536 旧主体边界 | 仅达到旧上限的 Book 任务通过即 W7 突破 |
| D4 | 在 N、2N 规模及边界重启/追加/查询/分页/重建/原地维护，覆盖两副本、归并、镜像及回退保留的同时峰值；记录 RSS/FD/磁盘/耗时、缺额拒绝及拒绝前后根不变 | 少量样本证明硬上界、速度必然改善 |
| D5 | 每个真实发布/见证/源提交/clean/close 断点，分别验证精确前像与后像；隔离验证磁盘不足、不可读/缺失副本、路径身份变更、取消、commit/close 未知。只用当次自有资源并保留失败原件，恢复后全历史一致 | 全局服务故障注入许可或自动重派 |
| D6 | 实际支持平台的新/旧 CLI 与 Server、旧配置/新配置全入口兼容；旧版在任何写入/admission 前拒绝；验证新版本冷恢复与有条件回退，明确平台耐久性未证项 | 单平台拒绝代表全平台 |
| D7 | 独立批准非生产用户迁移演练，再经生产部署/备份/运维批准才产品迁移；另外完成 W7 宿主三节点/证书链与其余包门禁 | 设计或实验迁移等同 W7/全 handoff 签收 |

验收账本必须分别列 `design_reviewed`、`implementation_reviewed`、`migration_validated`、`resource_budget_accepted`、`old_reader_rejected`、`production_authorized`、`whole_W7_accepted`，默认均不得由上一项推导。当前只交付 D0 候选，所有真实操作仍未执行。

## 10. 本地依据快照

以下仅为本提案读取的关键依据，SHA-256 是本地整文件摘要，不是独立签名或运行验收。列表不复制源码树/私钥/数据库。后续 source review 应检查是否漂移，不能把本表当执行许可。

| 文件 | 字节 | SHA-256 |
|---|---:|---|
| `docs/remote/clipboard-e2ee-guide.md` | 77981 | `2d4ca1afa4be4b776beff6faec637ffb8c2310f8a01264a8b8eb577118ececa5` |
| `docs/architecture/clipboard-e2ee-resident-operations.md` | 49122 | `339b2cc63e3274c775377ffe0f9d3d2b8b3be93e92ff3bbaee7152c30def33aa` |
| `docs/remote/2026-12-24-clipboard-streaming-generation.md` | 8364 | `8f8eb59e30666acc65dbb748c58cb52232b76fb97dfdd00f9a99d5c4b649ae3a` |
| `docs/remote/2026-12-27-handoff-completion-audit.md` | 17141 | `8cd50a53b9f9ae734e68db6b70f391ccc71314acf8725b047443cc43888a54ae` |
| `internal/adapters/networkidentity/clipboard_segment_append_log.go` | 8365 | `ac669e690f36cfd2dfa1cc63620ea1f34a873560187a572a2107888d9f5e6260` |
| `internal/adapters/networkidentity/clipboard_segment_directory.go` | 4564 | `a09b66de022f8a1106f428456d80308ccab0d8af1ab0d7da179131b4eef00eb8` |
| `internal/adapters/networkidentity/clipboard_history_segments.go` | 13446 | `118a7aa5ab504d139c8ddb8faa90c50de70193e2b21abdf1d7f2ca51973270b9` |
| `internal/adapters/networkidentity/clipboard_segment_chain.go` | 8081 | `900fbec4a0efd63379129be587fa1435e0d9118b8ec5698196c038aa04ec47ee` |
| `internal/adapters/networkidentity/clipboard_segment_authority.go` | 33046 | `4f3d2693a08b87e8eaac0809aea36fdabdf74191190c118635a1535d8a75a86e` |
| `internal/adapters/networkidentity/clipboard_segment_repack.go` | 10974 | `b19af7525b9a0c508081be6aa3b0426a04b9a8195c5eba908f0764aa1a060b26` |
| `internal/adapters/networkidentity/clipboard_segment_repack_apply.go` | 14463 | `7814782264c8f0f67ed5aa79022664b643ebcb0e2c785ec9ef5dd450f88cdea4` |
| `internal/adapters/networkidentity/clipboard_segment_repack_witness.go` | 7570 | `db8405904fedaf55ec75079d9a66b1b982d72ce32630e0db8f8ad5032c64ed40` |
| `internal/adapters/networkidentity/clipboard_segment_maintenance.go` | 6235 | `9b17ca20ec0b409c89d3f426fed61ab36339d6b8df6cd83281b85aa3a310d4b4` |
| `internal/adapters/networkidentity/clipboard_runtime_streaming_generation.go` | 7006 | `7bd69307da74d23b315d352c9200bc379da38ad670324b98974b5e9f3ee64109` |
| `internal/adapters/networkidentity/clipboard_runtime_generation_runs.go` | 8533 | `d3b229311e3eb66b40d56f7f450aba563d2af752d3e86b124ae852c326d9c86c` |
| `internal/adapters/networkidentity/clipboard_runtime_disk_index.go` | 12707 | `37498fc9b9b5ae1181721c114d43c3dbe0be8bd74408d6d22d103424e45e3f4b` |
| `internal/adapters/networkidentity/clipboard_external_archive.go` | 18256 | `0cc9625db7f314e4a6a2682837345738ba1d228971e2c85a4d326dcaac2ac1d8` |
| `internal/adapters/networkidentity/clipboard_history_index_schema.go` | 7055 | `9dd12eb94fe6dc331f8ec7c74df4cd8039c4aed695e1f089344cecd59a232dc7` |
| `internal/adapters/networkidentity/clipboard_receipt_binding.go` | 13619 | `1264b67e7b646476e88ac89a60242f38f92db1c57127796d63f75cb4fff95471` |
| `internal/adapters/networkidentity/identity_schema_fence.go` | 10924 | `eb5f1e65abea777809a815a52769fd4ab4038571659313553ce14f8f7f2a0ce5` |

本轮收束：仅登记上述已审 PROPOSED 提案；未新增模块、测试、执行票据或运行结果。原始 ignored 候选和审查原件保留；本持久提案不等于冻结格式或实施批准，不改变忽略规则。
