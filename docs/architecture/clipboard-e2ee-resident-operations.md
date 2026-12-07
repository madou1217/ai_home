# C03 显式常驻运行与证书运维

第一次使用？先看 [跨设备加密文本新手指南](../remote/clipboard-e2ee-guide.md)。

本文件是实验性产品能力的操作契约及上线门禁，不是生产安装授权。当前不自动注册系统服务、不切换现有Fabric owner、不触碰操作系统剪贴板。

## 角色与所有权

- Relay：独立安装identity及数据目录，只持有opaque mailbox，无设备pair key。使用既有relay或relay-tailnet命令、明确私有地址和双端口。
- Device：使用已授权的本机identity及成对注册HTTPS/token路径。sync-watch-path同时发送已持久入队的密文并pull到独立密文收件箱。命令参数见aih network clipboard-e2ee help。send-watch-path仍为仅出站模式。
- 同一安装的identity/store是排他的；常驻运行时不能另起同一owner执行enqueue、管理或console。需在线交互时选择同一owner的sync-console-path。先通过正常停止确认原进程已退出，再执行本地离线管理，然后明确重启。不得删除lease、绕过owner、重复启动或复制identity来规避独占。
- Worker终止错误会取消另一worker并等待退出。恢复前检查阻塞原因，尤其是旧世代head、授权变化、队列或receipt容量；不自动跳过或重置。
- 前台终止使用宿主可验证的正常取消机制（POSIX SIGINT/SIGTERM；Windows原生交互console Ctrl+C）。超时不等于已释放owner。不要将Windows TerminateProcess、SSH断开或非交互ConPTY的退出能力视作已验证的优雅停止。

## 证书与状态

设备/relay使用既有identity生成CSR，明确IP、正确用途，由独立受信CA签发。CA私钥留在签发方；本机只部署公开CA与leaf链。验证签发身份、用途、IP、有效期、chain及相同identity，准备同目录临时文件并原子替换leaf PEM；禁止先截断在线文件。保持目录与文件权限，禁止链接/共享可写目录。

常驻角色向本地stderr发JSON事件clipboard_e2ee_certificate；role区分relay/sync-watch/send-watch。初次、变化及每5分钟heartbeat，检查间隔30秒。字段：

- state：valid（剩余有效期超过7日）、expiring（不超过7日）、critical（不超过24小时）、invalid（不通过本地验证）。
- leafSha256、leafExpiresAt、chainExpiresAt：公开证书摘要、Unix秒有效期。本地当前可用最长验证路径的最早到期时间；不是peer验证或业务成功证明。
- rootFile：unchanged、restart_required（磁盘集合不同）、invalid（磁盘文件无法读取或不满足根检查）。当前已加载根集合仍固定，不能依靠修改磁盘立即撤销CA。
- reason：固定错误类别，不输出证书文件路径、消息、token或私钥。

建议运维系统对critical/invalid/rootFile不为unchanged及heartbeat超过10分钟未到达告警；此为外部运维配置建议，尚未部署。不能只依靠进程存在或单一证书日志判断可用性，另需经授权真实业务probe验证端到端。

leaf续期不改变identity、不需要主动重启relay；验证新指纹、有效期和实际授权业务。relay异常leaf拒绝新认证，保持进程以便合法替换恢复；device发现无效本地证书停止，检查持久队列及阻塞后明确恢复。CA集合变更需独立审核停机重启：先审查预期根及双方兼容性、停止owner并确认退出，再替换批准的根、必要leaf和显式重启；拒绝未知CA的负向验证与原信任撤销确认不可省略。没有自动签发、CA reload或自动撤销运维。

## 宿主上线门禁

Linux 可用 `aih server autostart install --role clipboard -- resident-run <角色> <参数...>` 安装用户服务。独立 Ubuntu 虚机已验中继冷启动、异常重启、停止和无头接收。生产部署及 macOS、Windows 的登录前恢复需另验。[Ubuntu 驻留角色实测](../remote/2026-12-07-autostart.md#ubuntu-clipboard-中继和接收服务)

生产supervisor必须单实例、固定安装identity与绝对制品路径、最小权限、明确日志保留及健康/告警渠道、正常停止等待join；阻塞或证书失败不允许无限自动重启。需实测各宿主的受限重试、正常停机、崩溃和重启恢复、文件权限及真正业务可达。禁止自动回退旧协议或破坏持久队列。完整三平台前台CLI及交互本地业务、逻辑容量查询与清理已验；生产环境中的 headless 在线操作、历史安全轮换、备份回退防护、全链路审查及生产迁移仍为未完成门禁。

## 持久常驻启动审批

使用明确的安装目录（AIH_HOME_DIR）和绝对制品路径，在同一设备及同一owner账户下离线管理。先确认旧服务已正常停止，再读取当前receipt：

```text
aih network clipboard-e2ee resident-status
aih network clipboard-e2ee resident-approve <当前revision> <role> <该role原始参数...>
aih network clipboard-e2ee resident-run <role> <完全相同的原始参数...>
aih network clipboard-e2ee resident-disarm <当前revision>
```

role仅支持relay、relay-tailnet、sync-watch-path、sync-console-path和send-watch-path；初次revision为0，后续必须使用status返回的精确十进制revision（JSON字符串）。审批只允许原安装身份、同目录、同参数、原注册路径版本/issuer epoch及已批准CA集合。leaf同identity同CA合法续期保持审批。路径删除重建、issuer世代或CA集合变更不能沿用审批；重新确认后才能显式approve。状态absent表示未批准，armed表示允许启动，running表示已提交启动receipt（离线看到running只表示上次启动未提交干净finish，不是当前PID健康证明），blocked表示终止错误，disarmed表示明确撤销。连续未干净结束最多三次start（含首次）；starts=3时不能再运行，检查原因后按最新revision明确重新批准。正常取消且依赖全部join无错误才重置starts。业务失败或错误收尾不能自动清除blocked。活动owner期间status/approve/disarm均无法另开同一store，先通过宿主停止及确认租约释放；不要删除锁、改DB或换身份。

宿主应只运行resident-run，不使用直接前台命令作为自动恢复入口（它们仍是独立显式人工操作，未受该审批限制）。宿主还必须防止**预检拒绝**的无限非零退出重启：不能把Restart=always/on-failure或launchd SuccessfulExit=false直接作为生产策略；只允许已核验的异常退出分类、有限重试与明确停止，并验证正常停止/异常退出/审批耗尽/阻塞后不反复启动。不得把应用门禁代替宿主rate limit。Linux 的 Clipboard 用户服务采用 `Restart=on-abnormal`，重启间隔 5 秒，60 秒内限制 3 次启动。Mac 的 Clipboard LaunchAgent 用完整的 CLI 路径和已保存的角色参数启动。同一已登录的 GUI 会话中，正常停止服务后可以按原标签再次启动。每次驻留批准允许最多三次连续启动，前两次运行期间的私有文件向 launchd 请求异常退出后的恢复，第三次启动耗尽额度。普通预检错误直接返回。更新或回滚时用对应版本重新安装作业，确保 plist 与工作进程遵守同一规则。实体主机的生产开机恢复仍待验。[Mac 和 Ubuntu 服务验收](../remote/2026-12-07-autostart.md)

从 `6d7013bbb` 起，无头控制台的凭据输出位置、自动采集和粘贴的选择、收件人集合、轮询间隔及容量上限纳入批准指纹。升级后，已有普通中继和无附加能力的角色可继续使用原批准。对原先使用这些可选能力的角色，先核对实际设置，再按当前 revision 批准。文件路径取命令最终使用的操作数，凭据内容不会进入指纹。

## 2026-12-03 原生产品验收边界

持久审批命令及常驻组合已在同一干净9b5b33c4完整产品制品上通过Mac49、Linux49、Windows44核心原生运行检查；四次Win32 Ctrl+C130、Linux/macOS SIGINT130与持久预算释放均有记录。Windows的此次完整CLI检查不包含独立端口冲突和正向console解密（前序验收范围分开记录）。

上述早期前台验收中，执行环境拒绝了宿主服务注册请求。12 月 7 日另在隔离 Ubuntu 用户服务和 Mac 临时用户作业中完成了受管恢复验收。不要将前台CLI正常退出、人工重新运行或durable crash budget等同于systemd、launchd、SCM自动启动/异常恢复，更不能等同于实际整机重启。生产宿主设计仍需明确启动身份与绝对制品、有限异常重启与普通拒绝不重试、日志健康、受控停止和重启后真正业务可达等门禁，不能用仅文档或静态配置替代现场验收。

## 显式在线交互同步角色

`sync-console-path` 使用与 `sync-watch-path` 相同的注册双路径及证书参数，另提供同一owner内的本机在线控制台。可人工直接启动，或明确按角色使用resident-approve / resident-run（审批角色不同，不能沿用旧sync-watch-path批准）。批准可在离线时进行；实际启动需真实本地交互stdin/stderr，控制台地址/随机凭据只显示在该私有终端，不能用重定向日志的headless服务安装代替，不转发端口。没有新增持久凭据文件或远程管理API。证书状态仍按现有机制输出公开元数据。

通过本地认证页面人工输入已经配对并授权的设备NodeID和UTF-8文本（不超过1 MiB），确认入队；原durable sender处理，按返回message ID查询状态。accepted只说明中继已接收，不代表对端读取；若没收到入队响应，可能已经提交，不直接自动重复发送。现已支持预分配消息ID及持久回执列表恢复（见下节）；不保证按文本内容幂等。收件箱由同owner的pull scheduler自动更新，手动刷新列表/明确解密；不允许在线手动拉取、旧密文处置、信任或路径变更。发生阻塞须正常停止、确认owner释放后离线检查并明确恢复/重新审批。Ctrl+C停止整个在线角色，等待控制台、发送和接收退出；清除页面显示或注销不等同于安全内存擦除或撤销整个运行中console的凭据。

本轮完整Mac/Linux/Windows原生在线CLI 42+42+32核心PASS，真实隔离Chrome24 PASS及既有284回归。当前支持显式本地交互在线操作，不等于已完成headless生产在线接口或宿主服务/开机恢复。仍保留正式发布门禁。

## 回执恢复与逻辑容量维护

在线交互控制台在提交前生成独立随机消息ID。若请求结果未知，保留该ID，使用查询状态或持久回执列表确认；不要直接重复发送。显式ID重复且密文不同会被原持久队列拒绝；不是按文本内容去重或跨中继幂等。列表32条分页、倒序显示所有保留终态，在线游标仅为同一中继可见消息ID（不能输入SQLite全局序号），容量仅展示当前中继三项限额及可清理过期发送密文。accepted仍仅表示中继接收。

停止常驻owner并确认租约释放后，本机离线操作者可使用：

```text
aih network clipboard-e2ee capacity-status
aih network clipboard-e2ee outbox-list <issuer-node-id> [<before-local-sequence>]
aih network clipboard-e2ee capacity-prune-expired
```

离线列表可以明确选择任一保留issuer；仅离线游标为本地十进制seq。全局容量报告包括13项record/serialized ciphertext byte指标及可清理的过期密文；建议在80%预警、95%临近耗尽时规划维护。清理是显式操作，单事务仅释放过期inbox及无live lease的过期outbox密文，保留全部receipt、cursor、digest、disposition、exchange history与approval；不承诺缩小SQLite文件、擦除历史备份或恢复已耗尽的metadata行预算。不要删除DB/历史或换身份来规避限制。安全长期metadata轮换/归档与备份回退防护仍为上线门禁。

## 离线备份指纹（人工核对，不是自动防回退）

见 [新手操作步骤](../remote/clipboard-e2ee-guide.md#5-备份恢复前先核对指纹)。正常停止后，在私有原安装运行 `backup-checkpoint`，将最新可信digest独立保管；在隔离恢复候选运行 `backup-verify <可信digest>`。固定哈希identity.db及可选clipboard-mailbox.db（含存在性），每文件最多1 GiB，无任何SQLite sidecar才允许，使用原排他租约，不打开或迁移数据库。Unix需当前owner、单链接、无额外ACL；Windows沿用私有DACL并可能创建owner.lock。不得删除sidecar以获得匹配。只检查SQLite文件头与精确字节，不保证数据库语义有效、Windows DPAPI可迁移、指纹最新或运行安全。外部指纹与备份一同回退会失去保护；verify不安装、不恢复、不启动。不能对同一身份的两个副本同时运行。

后续安全轮换必须先落实独立、不可随DB回退的可信见证：绑定安装身份与所有安全相关状态，定义状态提交/见证持久化的崩溃恢复和歧义拒绝，再将校验纳入启动门禁。历史归档须保持旧ID/世代/游标拒绝能力，验证跨归档查重和容量耗尽；无证明前不得删除永久防重放历史。需要真实旧备份、见证不可用、共同回退和中途崩溃负向验收。此为待实现门禁，非现有能力。

## 独立见证启动门禁（实验）

操作见 [新手指南](../remote/clipboard-e2ee-guide.md#6-自动拒绝旧数据库实验门禁)。独立保管 `AIH_NETWORK_WITNESS_DIR` 启动配置与外部私有见证目录；目录路径不同并不证明独立故障域。一次性 witness-init 使用可信离线digest，创建 sibling policy 和外部 witness.db；不允许覆盖既有登记。Store.Open 在排他租约下校验clean精确指纹，外部SQLite FULL事务先写running，再打开本机数据库；正常释放全部store连接后，在同一租约内更新指纹和clean。失败不自动重建见证。强制配置缺失policy/路径不符拒绝，不回退旧无保护模式；未登记且未指定配置的旧安装仍允许原行为。

witness-status只显示离线记录，不代表实际数据库已通过比对。running状态禁止自动恢复，不能删除policy、重建见证或重新登记绕过。保护范围限同一安装路径、遵守租约的进程和独立保留且未回退的配置/见证；不保护共同回退、同权限恶意写入、挂载别名迁移、整机断电或所有文件系统的持久性。Windows未承诺目录项断电持久化；每个数据库精确hash仍有1GiB上限。没有自动灾难恢复或安全历史归档，生产发布门禁保留。


#### 收件处置归档（实验、离线）

使用独立见证的安装，先停止全部 owner，再用 `disposition-archive-status` 查询和 `disposition-archive` 显式分批移动已退役历史审批。每批最多256条；独立归档容量每 issuer 16,384、全安装262,144，有限、非自动删除。原审批及摘要逐字节保留在 identity.db，同事务复制并核验后移出活跃表，cursor、回执和交换历史不改。候选仅为年龄/游标匹配，未过期有效审批延期、满额 issuer 保留；容量不足、历史冲突或校验失败拒绝；仅明确业务错误且确认回滚可 clean，意外SQL/事务/见证异常保留阻断。CLI 关闭见证成功才报告移动结果。离线维护无运行期恢复保证，不承诺物理缩容或其他 metadata 类型的轮换。参见[使用指南](../remote/clipboard-e2ee-guide.md#10-安全释放历史收件处置容量离线实验功能)。


#### Exchange History 逻辑归档（实验、离线）

`exchange-archive-status` / `exchange-archive` 使用与收件处置归档相同的独立见证离线事务门禁。原 replay ledger 增加默认0的 archived 分类及活跃部分索引，原PK与 aborted_epoch 永久保留。原有 active cap 4096/peer、65536/安装；archive cap 16384/peer、262144/安装，每批最多256条。排除当前 key/stage/commit/recovery 引用（含可读的旧BLOB ID），保留 confirmed history 和全部重放/abort/recovery 查询语义。只统计活跃容量，不保证磁盘缩小；老版本仍查询全部历史、可能拒绝新交换。旧版本兼容仅指本账本防重放，非全产品降级许可。见[使用指南](../remote/clipboard-e2ee-guide.md#11-安全释放历史交换-id-容量离线实验功能)。


#### Confirmed History 共享逻辑归档（实验、离线）

`confirmed-archive-status` / `confirmed-archive` 在同一 Exchange ledger 上做已确认子集投影/归档，无新列、新表、独立配额。全部确认元组必须精确关联非aborted永久ID，原字段类型与协议边界有效；缺失/异常含已归档记录拒绝。确认写入前复核永久ID。候选沿用当前四类引用排除，只修改Exchange archived分类；两端epoch/generation/expiry、旧审批查询和防重放不变。每批最多256，共享归档16384/peer、262144/安装；既有Exchange归档即时可见。参见[使用指南](../remote/clipboard-e2ee-guide.md#12-已确认历史confirmed-history安全归档离线实验功能)。


#### Inbox Receipts 永久去重逻辑归档（实验、离线）

`receipt-archive-status` / `receipt-archive` 复用独立见证离线维护门禁。原表增加默认0的archived分类及活跃部分索引，CHECK要求已归档密文NULL；原sender/message_id、digest、expiry、issuer cursor、全量去重查询不变。仅分类已经清除密文的回执；按sender余量最多256条，归档16384/sender、262144/安装。活跃行数准入/统计过滤archived=0，字节计数始终覆盖全部密文；旧版仍读全部永久回执，可能触发旧容量限制。不能用于恢复密文、物理缩容、外部历史轮换或产品降级。参见[使用指南](../remote/clipboard-e2ee-guide.md#13-收件回执inbox-receipts长期去重治理离线实验功能)。


#### Outbox 终态逻辑归档（实验、离线）

`outbox-archive-status` / `outbox-archive` 复用独立见证离线维护门禁。原表新增默认0的archived分类、活跃部分索引及归档终态无密文、空lease、零lease_until和next_attempt的CHECK。仅accepted/expired/retired且字段有效可归档；保留原seq、issuer/message_id、digest、expiry、epoch、attempts、cursor、reason，原Revision触发器不变，每次分类Revision+1，溢出拒绝。所有发送去重/claim/CAS/状态及线上线下分页仍查原表；只有活跃行数容量过滤分类，字节数不变。每批256，归档16384/issuer、262144/安装，满额拒绝。见[使用指南](../remote/clipboard-e2ee-guide.md#14-发件终态outbox安全归档离线实验功能)。


#### 外部历史元数据副本与恢复（实验、离线）

`metadata-export` / `metadata-archive-list` / `metadata-archive-verify` / `metadata-archive-replicate`。独立见证和安装双租约；export要求clean且精确源指纹相同，使用已核验原identity文件句柄的只读VFS、固定字段及历史元组校验，前后核对精确镜像。私有JSONL文件先同步与核验，再在原独立见证SQLite目录中登记revision/source digest/file SHA/bytes/五类counts；最多512、每份1GiB，原见证1MiB界限。登记采用专用SQLite EXTRA连接；Unix提交后额外同步见证目录，失败返回发布不确定；Windows的publicationMode明确目录项断电持久性未获证明。不可覆盖、不自动删除。验证和复制只认可独立历史目录记录，能在源DB缺失时恢复历史副本，但不建立源DB freshness、不给启动授权。原账本与去重/防重放/分页不变，无私钥、密钥、密文导出；元数据仍敏感。文件/目录丢失与发布不确定先list/verify，不接受孤立文件。尚无跨存储权威迁移/物理缩容。参见[使用指南](../remote/clipboard-e2ee-guide.md#15-外部历史元数据副本与恢复离线实验功能)。

#### 外部历史点查与收件回执对账（实验、离线）

`metadata-archive-lookup` 使用独立登记、私有目录租约及原文件完整SHA，对同一字节流做有界 canonical JSONL 解析，校验安装绑定、revision、counts、五类表的顺序、唯一键、元组、每主体配额及 confirmed 对非 aborted exchange 的关联。只返回精确历史命中/缺失与 rowDigest，不输出元数据原行。 `metadata-receipt-compare` 在同一安装/见证租约下进一步要求当前 clean 精确镜像，固定 identity 文件句柄只读 VFS，验证主表结构、默认值、BINARY主键和 table-scoped integrity_check，再比对唯一 archived/NULL payload 的 receipt digest/expiry；前后精确指纹必须相同。历史命中但本地矛盾拒绝。两命令从不授权新ID、启动、迁移或删除；无在线接入、物理缩容或全部历史覆盖保证。参见使用指南第16节。

#### 旧版本冷启动屏障（实验、显式不可逆）

`schema-fence-status` / `schema-fence-enable <trusted-current-sha256>`。同一安装与独立见证双租约；固定只读 VFS 验证源库与见证的 DELETE 格式、全库完整性、精确绑定、可支持的表/触发器/标记、页数/revision 余量和既存身份；启用才检查实际写访问并提升见证连接。过期审批、已有屏障、预检错误不改变双库。专用 SQLite DELETE/EXTRA 事务只将 device_identity 原表改名为 device_identity_v2，并创建占用旧表名的唯一索引；精确密封密钥摘要和 NodeID 不变。历史源码从初始 Fabric 版本起先执行旧名 CREATE TABLE IF NOT EXISTS，因索引冲突而失败。新 Store 明确识别完整布局、要求见证、拒绝创建替代身份。同步 rollback/专用连接关闭先于固定句柄及双租约释放。已知提交才复验精确镜像、独立登记运行时检查点、发布 clean；登记前未知结果继续 running；结果输出失败单独分类。保留全部原永久账本，不覆盖在线旧进程或恶意整库回滚，不承诺断电原子性。详见使用指南第17节。

#### 外部收件回执索引（可选在线第二 veto）

`AIH_NETWORK_RECEIPT_INDEX_DIR` 与 `AIH_NETWORK_RECEIPT_INDEX_REVISION` 成对配置，要求运行时见证及已启用 schema fence；CLI/Server 显式进入 indexed open。安装/见证双租约内，固定只读 VFS 预检 clean 精确源镜像、严格见证及目录登记 schema、完整归档流、原始回执 DDL/索引、完整性及全部 active/archived 键；262144 条上限的不可变内存 map 与每条 archived 本地回执一一匹配。拒绝不完整、损坏或不支持的 schema 后才允许 admission；不回退。收件事务在原 AEAD/信任/确认密钥及 cursor 检查后，使用 O(1) map 查询并在原本地 predicate 中聚合至多2条，要求精确唯一的 typed row；命中必须 archived/NULL payload/相同digest/expiry；缺失或矛盾拒绝，miss 仍由本地账本处理。INSERT OR ABORT 防止替换策略丢失旧回执；异常 SQL 继续由运行时见证阻断。已索引 Store 禁止重新分类回执，维护后需新归档。会话内快照不依赖原文件再次读取；重启重新验证。无删除、无强制配置持久化、无外部权威切换。详见使用指南第18节。

#### v3 收件回执强制索引绑定

`receipt-index-bind <absolute-private-directory> <revision> <trusted-current-sha256>`；`receipt-index-recover <running-revision>`；`schema-fence-status`。v2 clean 双租约内全量验证登记归档和当前回执集合。专用事务在原 device_identity_v2 不变的前提下创建 exact typed 单行 clipboard_receipt_index_binding，并将旧名唯一索引精确改成 id DESC（v3）；旧 v2 reader 不识别该 DDL。新版普通 guarded open 在 admission 前从固定只读无 sidecar 镜像拒绝 v3；兼容历史非运行时 WAL v1/v2。索引模式核对绑定目录、revision、归档 digest，并在普通 SQL DDL 前再次核对。未启用安装保持可选；v3 无 unbind/rotation，不改变本地历史。

私有精确副本预演同一 SQLite 事务，复制完整身份与可选 mailbox 并核对前镜像，计算完整目标 digest 后先清理副本。独立 witness_receipt_binding typed 单行与 running revision 同事务提交，绑定安装和前/后 digest，无普通 admission/runtime marker。实际提交必须精确匹配预演；恢复在双租约及 pinned RO 完整性检查下只接受无 sidecar 的预登记 v2/v3 镜像，原子消费 marker 并 clean CAS。拒绝其他摘要/版本/旧 revision/混合标记。预演期间强制终止可能留下私有敏感副本，需停 owner 后核查清理；任意 journal、未知实际结果、断电持久性不宣称可恢复。详见指南第19节。

#### 五类历史在线第二重防护

沿用 v2 可选/v3 强制 receipt index 配置及独立见证，canonical 完整流构建 bounded immutable 五类索引（各类原归档上限，处置只保留 typed tuple SHA）。在启动/绑定预检中严格校验原历史、cursor 与 outbox DDL（含历史 revision ALTER 顺序）、索引及触发器；收件完整集合不变，其余四类流式对账快照正向子集，允许后续合法本地成员。归档交换不得有现用 key/stage/commit 引用。运行时 identityTx 持有不可变索引；交换 reserve、live read、旧 active CAS 与历史 aborted/confirmed 精确校验；历史交换无确认成员不得虚构确认；处置 cursor 在 preview/retire/import 二次 veto；outbox enqueue 在 trust/AEAD 后严格核对 terminal tuple，claim/check/finish/resolve 拒绝历史命中。未命中继续原本地逻辑。无本地删除、无外部主权威、无新版兼容屏障；原 v3 predecessor 仅具备收件索引功能。参见指南第20节。

#### v4 五类完整归档强制兼容屏障

`history-index-enforce <bound-absolute-directory> <bound-revision> <trusted-current-sha256>` 仅接受已绑定 v3、同一完整归档与精确 clean checkpoint。双租约、固定只读预检要求五类 archived 投影逐条完全匹配；非归档本地活跃历史保留。复用私有精确预演、旧/新完整 digest 独立见证及单 SQLite 事务，将原 id DESC 兼容索引改成精确 id ASC；原绑定行和身份及其余表值不变。v4 启动强制完整集合对账，五类归档分类冻结，常规活跃业务及原双重 veto 保持。原 v3 不识别 v4。既有 recovery 仅消费预先登记且无 sidecar 的精确 v2->v3 或 v3->v4 两镜像；未知结果保持阻断。未实现轮换、物理迁移及外部唯一权威，详见指南第21节。

#### 安全绑定归档轮换

`history-index-rotate <new-absolute-directory> <strictly-newer-revision> <trusted-current-sha256>` 在 clean 双租约及固定精确源镜像下，先按原绑定认证旧归档并对账（v3 子集/回执完整，v4 五类完整），再认证新登记并要求五类已归档集合完全相等。由同一源证明旧成员全部保留；旧、新索引不必同时持有。复用私有预演及独立双摘要见证，原子 CAS 更新精确旧绑定行和 v4 屏障。无原始账本/旧归档/目录登记删除；所有 v4 分类继续冻结。恢复允许精确预登记 v3/v4 前镜像或 v4 后镜像，仍拒绝未知摘要、sidecar、普通恢复误消费。先前 v4 可打开完成换绑后的新配置，但不能恢复 v4 轮换前镜像，故须用支持轮换的新版执行恢复。参见指南第22节。

#### v5 收件回执外部权威迁移

显式 `receipt-index-migrate <bound-directory> <bound-revision> <trusted-current-sha256> <replica-directory>`；仅完整 v4，同一精确绑定、非空已归档回执。双租约、固定源镜像、全量五类对账，两个规范私有目录租约与不同 pinned RDWR 文件身份，重新完整 hash、file.Sync、目录及父目录链同步后才允许 admission。独立见证 running/双摘要 marker 同事务添加严格 receipt_migration_catalog_fence 触发器禁止旧 exporter 登记残缺归档；前镜像恢复原子撤销，后镜像保留。原库相同预演/实际事务添加静态 receipt_authority 列（旧六列诊断拒绝）、DELETE 仅 archived=1 AND envelope IS NULL、精确 id COLLATE BINARY ASC v5 兼容索引。原绑定/其余表及活跃六列原值保持。v5 启动强制校验独立发布门禁、七列精确 schema、零本地 archived、与外部永久回执无 active 重叠；其余四类保持全量本地一致。真实收件先原信任/AEAD/cursor 验证，再允许外部 hit+本地 absent 返回永久摘要，任何本地重叠拒绝；miss 走原本地账本。状态统计区分 externalArchived，旧本地 comparison、新导出及轮换拒绝，独立历史验证及副本恢复保留。只允许精确 sidecar-free 双镜像恢复。无其余四类迁移、持续归档或物理缩容，Windows 目录同步未证明；详见指南第23节。

#### 物理缩容预演

identity-compact-preview 要求 v5 精确 clean 检查点与两层租约，校验绑定归档及独立发布门禁，只对原完整检查点的私有副本执行 SQLite VACUUM，复验身份、绑定及历史对账，即使零 freelist 仍重建，返回 identity+未变 mailbox 的完整预演摘要（同一 SQLite 构建/配置下可重复）和实际文件大小，无节省时 reclaimableBytes=0。identity 64 MiB、合计 128 MiB 输入限制，专用连接 temp_store=MEMORY，需足够内存及私有磁盘空间；不是 OS 资源配额。原库和独立见证不写入，无恢复授权或真实缩容入口。参见指南第24节。

#### 正式可恢复物理缩容

`identity-compact <trusted-current-sha256> <approved-preview-sha256> <verified-replica-directory>`：双租约、v5、64/128 MiB 输入上限；重新私有预演并对比 schema、所有已知表的类型/值多重集及 sqlite_sequence、identity proof、绑定和完整五类对账。无节省不写。原/副本归档同步，独立见证专用 witness_identity_compaction 双摘要 running 事务；原库相同 DELETE/EXTRA/MEMORY VACUUM，关闭 SQL、同步文件/目录、复验完整后镜像与逻辑证明，清除专用 marker 与 clean 同事务；不改变 v5 发布屏障。只允许专用 `identity-compact-recover <running-revision> <verified-replica-directory>` 消费精确无 sidecar 前/后镜像，不修改 identity/mailbox 内容；普通/旧恢复拒绝。详见指南第25节。未承诺任意断电或未知 sidecar 自动修复。

#### v6 退休处置外部权威

`disposition-index-migrate <trusted-current-sha256> <verified-replica-directory>` 仅在 v5 完整归档及独立副本同步后，原子删除本地退休处置表记录并加入独立 schema 兼容屏障。预演和实际同一事务；独立 witness_disposition_migration 双摘要，精确前后镜像恢复，保留 v5 发布屏障。启动验证本地归档空、活跃处置无外部键重叠、每个签发方当前游标严格大于外部最大退休游标，外部成员仍否决在线重放。独立恢复命令见指南第26节；其余三类历史仍本地，冻结分类与轮换不变。

#### v7 交换与确认历史外部权威

`exchange-index-migrate` 原子迁移完整绑定归档中的交换及确认子集；新兼容 index、两表 authority 列、独立 witness_exchange_migration 精确双摘要；双归档 lease/handle 跨删除和 clean。活跃交换及确认严格有界、无外部碰撞、确认须关联未中止本地交换；当前 key/stage/commit 不得关联外部历史，恢复回执只允许精确外部已中止 epoch。外部交换查找支持原精确中止/恢复语义，确认只用于旧信封判断，当前密钥/阶段仍否决历史。专用 exchange-index-recover 不消费其他 marker。发件历史仍本地；见指南第27节。

#### v8 发件终态外部权威

`outbox-index-migrate` 完成第五类已归档历史迁移；独立兼容 index、outbox_authority 列、witness_outbox_migration 前后精确摘要；两份绑定归档 lease/handle 跨删除和 clean。外部历史不得与本地 issuer/message_id 或全局 seq 碰撞，保留 AUTOINCREMENT 高水位并检查类型/唯一性。认证后精确终态重试不入队，历史状态及有界合并分页保留原值，在线只用同 issuer message ID continuation；claim/check/finish/resolve 继续否决归档历史。空 v5/v6 集合允许迁移。恢复见指南第28节；新分类和安全轮换仍需单独授权协议。

#### v8 累积轮换预演

`history-rollover-preview` 固定可信完整镜像、独立见证及双归档租约。复用原分类批次（处置单一时刻、交换含确认子集、已剪除回执、无负载/租约终态发件），只在隔离私有副本执行。严格五类顺序合并前代及 delta，等键拒绝，完整生产 parser 再验证跨类 join/发件唯一性；模拟迁出按实际分类数量逐类核对，再对账全部候选与剩余本地活跃记录，身份与旧绑定不变。16 MiB/65536行候选边界和64/128 MiB 输入界限，当前代 catalog revision/容量预检。只返回计数及摘要；未发布候选或登记 catalog、未切换绑定，simulatedPurgeDigest 不是恢复授权。正式发布必须另行设计，不删除永久旧 catalog trigger。见指南第29节。

#### v9 正式累积轮换

`history-rollover` 要求可信当前完整摘要、批准候选摘要、预演分类时刻；私有复制使用同一事务预测精确最终绑定后镜像。先持有前代双归档 lease/handle，再在同两目录排他创建/验证新双归档（精确 orphan 可复用，不匹配不覆盖）。独立 witness_history_rollover 记录前后摘要、前代 revision/digest、候选 digest；旧 catalog trigger 只在独立见证登记单条候选的事务内撤销并原样恢复，与 running marker 同时提交，绝无已提交无屏障状态。分类、完整增量重导出/批准摘要、迁出与 v9 binding CAS 同一事务；核对精确后像、五类对账及四份归档，clean 删除 marker。专用恢复只接受精确前/后镜像，两代各两份，前像恢复保留已登记未绑定候选。旧 runtime 不能识别 v9 兼容 index；旧发布仍禁用。有限容量、无自动淘汰、未证明任意断电/Windows 目录持久性。见指南第30节。

#### 累积历史容量及精确写入

`history-rollover-capacity` 以独立 clean witness、可信完整检查点、绑定 catalog 和双归档 lease/handle 验证为前置。预算内完成五类全量对账，统计各类匿名主体峰值、累计字节/行、登记数量/长度、witness 含64 KiB写入预留、identity/合计预算；80%/达到限制预警。超轮换预算的既有镜像只在通用 backup 有界条件内验证精确字节，明确 reconciled=false，不计算主体峰值。旧归档不裁剪，报告不代表下一次候选必然可发布。长期超边界需新权威存储方案。精确迁移及 rollover 的 SQLite 连接显式 secure_delete(ON) 并核对 pragma，消除大批删除产生的残留空闲单元字节差异；不承诺物理介质安全擦除，既有精确 recovery 承诺不修改。

#### 累积轮换的单主体独立调度

原有离线 classifier API 保持原语义；累积预演与实际写入共用 predecessor-aware quota，来自已验证的完整前代行，逐类按二进制主体顺序读取有界候选分组（原本地活跃行上限、严格 NodeID 和计数检查），每次仅消费该主体剩余额度，逐条原始验证、原始迁出及前后计数条件不变。确认跟随交换 quota；处置 deferred 仍使用原过期检查。满额仅跳过该主体，不能将其本地记录视为已归档；前代及增量合并后的生产 parser 和完整对账、批准摘要、独立见证及四文件持有协议不变。新增 principalQuotaBlockedCandidates 是分类后满额主体的剩余筛选匹配数，不是全部未分类/已验证过期行；全局预算仍严格拒绝，无自动清理。见指南32。

#### 分段候选格式（非运行期权威）

history-segment-stage/verify：基于独立见证已登记 v1 JSONL 的原始字节，无重写；固定2 MiB/8192行分段，最多2048段、manifest512 KiB。先完整源解析+SHA，预检所有目标路径，排他创建私有文件、同步并逐段验证；最后写规范 manifest 再验证。验证重新拼接计算独立 catalog 原 SHA、全流生产 parser、重新切分对比规范 manifest，防止自签伪造、丢行、乱序、非规范分段。无需原 JSONL 才能校验，但只证明历史副本，不能授权当前身份或启动。源/目标租约是协作式；失败可能留候选，不自动删除，不承诺任意断电。旧解析器总量、全局唯一性 map 和原绑定容量不变，后续需新跨段索引及见证协议。见指南33。

#### 分段磁盘索引（离线历史查询）

history-segment-lookup 从完整原 catalog 校验的分段流建立进程私有 scratch 哈希表，144字节槽，类型/71字节主体/固定32字节ID区（游标规范十进制）、行 SHA256、交换中止 epoch 或发件主体计数；容量根据可信各类 count 及最坏发件计数槽计算、2的幂、装载率≤1/2、逻辑文件≤640 MiB、随机 maphash seed、每次至多128探测，任何 I/O/冲突/取消失败整体拒绝。生产 parser 保留全流规范顺序、行语义、计数及全流SHA，磁盘路径替代交换/发件内存 map，额外核验跨段主键、发件主体计数、确认与非中止交换的关联；发件 seq 全流严格单调。查询最多128组，先验证完整分段及规范 manifest，再返回精确行摘要或历史未命中；关闭 scratch/租约失败也不返回结果。其他旧 parser 路径不变。scratch 无持久信任、不接受外部索引、协作式租约下使用；不是新运行期权威、RSS保证或任意硬件故障证明。见指南34。

#### 分段多代候选承诺

history-segment-chain-preview/verify 选取1–32个严格递增的已登记累计快照，每份归档及清单总扫描预算512 MiB（每代额外预留1 MiB及1字节越界探测），双 scratch 逻辑≤640 MiB（先按可信 catalog 预检）。只读固定 witness 镜像及最终指纹核验，两独立目录 lease，逐代在完整生产 parser 和 catalog SHA/规范重分段验证中从前代 scratch 查精确键及行 SHA，已见旧行计数必须等于前代各类全量，新增行按规范原字节（含LF）域分隔 SHA256，第二代起不允许空增长，新 outbox seq 必须超过前代高水位。每代 digest 绑定安装标识、完整原 catalog record、规范 manifest SHA、delta counts/bytes/SHA 与前代 digest；初始前代为64个0。独立副本以相同 disk parser 全流验证、规范 manifest 一致；取消/缺失/错误批准/清理失败无部分结果。只证明选定历史累计关系及候选摘要，**不新增 witness 表或运行期权威**，不把同一份历史重复相加，不声称目录完整当前状态。下一步为真正独立 head 承诺与绑定切换、增量实体格式和 typed runtime authority；现有容量边界不变。见指南35。

#### v10 单基线持久分段权威

显式 bind 基于精确 clean checkpoint + 当前 v9 bound catalog，旧主/副单文件与新主/副分段四独立目录租约。单基线批准链头绑定原全量 SHA、规范 manifest、安装标识及增量；类型化 parser 与原运行期一致。原新副本全量验证/同步、固定文件描述符同步并从相同句柄重新读取 manifest/全部分段验 SHA、临提交核验路径绑定、目录/祖先同步，预演精确身份镜像，仅改变绑定目录/摘要和 v10 兼容性 index；独立 witness 单行 head 与专用 running marker 在同一事务建立。实际精确后像匹配且复验双组副本后删除 marker、保留 head、clean。恢复只接受 marker 精确前/后像；前像原子移除 head，后像保留。区分未确认事务结果（先检查 witness）与已提交后的清理错误（检查 clean，不盲目恢复）。旧目录发布 trigger 始终存在。启动以 witness head/源绑定/配置一致为前提，双分段重建五类完整类型化索引并与本地账本对账，之后才消耗 admission；运行期 immutable map 不读外部文件，原单文件不作为 fallback。旧 v9 reader 受 v10 schema barrier 拒绝。原普通 checkpoint 恢复不改 head，下一次启动重新验证。旧迁移/轮换/缩容拒绝 v10。当前限额不变，不能追加 v10 代，需在实际生产启用前完成长期增长、typed disk lookup 与追加恢复、端到端验收。见指南36。

#### v10 有界增量追加

基线 catalog 不变，新域分隔 append commitment 绑定安装标识、完整新增 record、规范 manifest SHA、原行增量及前链头；独立单行 head 的规范 appendLog（空时与旧版字节一致）保留有界代目录，旧读者规范重编码拒绝额外字段。append 在精确可信 clean checkpoint 的私有副本内用原分类器有限轮次（处置4×256、交换/收件/发件各16×256、确认跟随交换），仅导出本代，逐类精确 purge 并预测新绑定后的完整 checkpoint。预检两份所有新成员，排他写入/复用精确候选、manifest最后；两份全链固定句柄同步及重验，独立 witness 同一事务替换 head 并建立专用 running marker，然后真实分类必须复现预测的每个字节及绑定，精确后像对账/复验后 clean。前像恢复原 head（不删除基线），后像保留新 head。旧 catalog trigger 不变。全链类型化合并拒绝跨代重复主键、全局重复发件seq、孤立/中止确认；序列由现有 SQLite watermark 和全局唯一性约束，较早分配但较晚终态的合法记录仍可追加，分页全局按seq。累计≤64 MiB/262144行、每类主体≤65536、32代（紧凑目录见下）、每份80固定句柄、head≤32768字节；原单代限制保留。不是磁盘常驻查询或无限增长；容量监测/缩容见下，生产仍需长链目录及实际部署验收。


#### v10 容量报告及精确物理缩容

capacity 在安装/独立见证/两分段目录租约内以可信 checkpoint 验证全链、重建有界类型化索引并对账（超源镜像维护输入预算时明确不对账），报告累计、每类主体峰值、代/成员/见证/文件预算与80%告警，见证保持 immutable；不需要旧单文件，不写候选。compact-preview 和 compact 复用相同 SQLite VACUUM 及精确私有镜像预测；逻辑全量摘要和 fence proof、v10 binding 及完整类型化对账前后一致、freelist 为0、仅缩小时提交。实际写持原/新全部分段固定句柄，同步并重验全链；独立专用 witness_segment_compaction running marker 预承诺精确前/后像，实际重建、同步、精确后像与逻辑摘要验证、双副本复验后 clean；链头字节不变。专用恢复在 running revision、全链和精确前后像满足时仅完成见证，不重写源。任何缺失/篡改代拒绝，旧命令不恢复新 marker。预览和 no-op 不消耗 revision。仍不是长期目录换代、无限增长、物理磁盘安全擦除或生产验收。

#### v10 运行期磁盘类型化索引

完整双分段验证与原有严格 source reconciliation 后、见证 admission 前，生成不可复用的进程私有 spool（Unix unlink-on-open / Windows exclusive delete-on-close），每条232字节固定记录（104 key、96 typed payload、32 HMAC-SHA256）；进程随机 key 对偏移和完整记录认证，逐条读回校验与严格排序后释放 receipt、disposition、exchange、confirmed、outbox 五类 map、全局 seq map、issuer page map。运行期二分查找/有界倒序分页只读所需认证记录，miss 必须经过认证比较，任何 I/O/认证错误按 error 传播到事务，不许解释为不存在；状态保留可信计数/主体峰值与 outbox watermark，不依赖磁盘无验证统计。所有读取/writer结束后关闭并清除 key，启动失败也关闭；不可信缓存从不重用。原 v5–v9 map 路径不变。256 MiB disk budget，启动及离线维护仍有界全量 map，原代数/归档/主体限制不变，非启动流式索引或长期无限增长。

#### v10 紧凑代目录

前15个追加代保持原 JSON 字节；第16个追加代（含基线第17代）自动采用 v2: + canonical raw base64 固定197字节记录（revision、bytes、5 counts、deltaBytes、publicationMode、5 SHA256），隐含 PreviousDigest 由前链头重建、DeltaCounts 由 Source.Counts 重建。编码前校验原始前链头，解码后严格规范重编码、完整语义及逐代承诺验证；历史代承诺不变，旧读者拒绝非JSON。前像回退跨格式边界恢复原 JSON，后像保留紧凑目录。独立见证 head DDL、32768字节/16384 appendLog 预算、80成员/副本、64MiB/262144累计行等预算不变；实际可容纳≤32代。每代仍双副本全量验收，不是长期无限目录换代或启动/离线流式化。

#### v10 启动逐代认证有序归并

逐代以现有双副本 parser 验证源/catalog/承诺，分别构建私有认证固定记录 run，释放单代 map；k-way merge 保留每代一个 head，严格全局排序、五类计数与主体峰值、跨代主键及 seq 唯一、确认父项与 outbox 两辅助项交叉匹配；最终索引逐条读回验证。启动在同一独立见证 clean checkpoint 准入前，以认证磁盘查询完成 local receipt、disposition cursor、exchange key/stage/commit/recovery、outbox seq/高水位对账；错误不解释为 miss。失败关闭所有 run、最终索引和双目录租约，成功仅保留最终索引。输入 run 与输出各受256MiB预算（原累计行数与归档字节限制不变）；单代解析与活跃账本仍有界使用内存，不主张严格常量RSS。离线维护已改用下节逐代磁盘归并。

#### v10 离线维护逐代认证归并

capacity、append 预测/执行/恢复、compact preview/执行/恢复复用 loadRuntimeRuns；durable=true 使用原同步且固定的两个独立副本成员句柄，逐代校验并在最终见证提交前重复认证。追加预测把已验证 predecessor disk 与 canonical delta run 归并，验证全局成员、序列、主体计数/父项及 predicted image，关闭全部预测索引后才发布候选。恢复先认证全部 pending chain，精确前像时关闭后像索引再加载 prior，保留全链 pins，最终验证 pending chain。capacity 的峰值直接取已认证全局 counts/peaks；不创建累计map。关闭、取消和磁盘错误传播，已提交清理错误保持原明确语义。维护可同时持有输入run和两个输出索引，各≤256MiB，额外私有镜像空间仍按原预算；需要临时写权限，不改变受保护字节。单代map与v9→v10初始绑定不变，容量预算及权威格式不变。

#### 长期目录重组计划

以独立见证 clean checkpoint 和双分段当前 head 为锚，逐代验证全局成员和本地源库，再按原承诺读取每代主副本规范原始行（包括运行索引不保存的字段），贪心合并连续完整代；保持每包原字节、行、主体预算，不拆分确认/父项原子源代。按规范序排序、重新生成候选header、原始行摘要、archive SHA及分段manifest，使用独立磁盘parser再次验证；计划摘要绑定完整旧head、安装binding、checkpoint、所有包。预览本身仅私有计算；实际授权切换见下节。


#### v10 无损目录换代与独立见证恢复

实际 repack 重新生成批准计划并绑定原权威、checkpoint、原始行和每包规范manifest/增量摘要；先在私有副本预测精确绑定后像，再预检两个新目录全部成员、排他发布/复用精确候选并认证固定句柄。新基线 record 嵌入独立见证 head，首包承诺以上一权威 tip 为前驱，后续包继续同域链；规范旧读者拒绝新字段。见证同一事务替换 head、登记 prior+plan marker 及已有 authority transition marker；源事务 CAS 切换目录/revision/digest，完整精确后像及双链复验后清除两 marker。专用恢复用旧 head 重建批准计划与新 head，仅允许精确前/后像，恢复原 head 或保留新 head；旧入口拒绝 repack marker。见证写事务固定 SQLite connection，busy_timeout=0，原 context 执行 begin/检查/提交前取消检查；nil Commit 才视为已提交，清理错误保留已提交语义。无自动旧目录删除、无生产升级。每套目录原有累计和单代限制不变，四份成员每份80句柄，spool每包16MiB/累计64MiB；临时磁盘需为旧/新验证及预测预留空间。成功后可脱离旧路径真实运行并再次追加/换代。不可合并的容量上限、单代流式化和生产验收仍需解决。
