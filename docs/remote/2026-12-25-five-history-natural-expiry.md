# 2026-12-25 W6真实容量门禁、自然到期与写入失败续验

**完整W6仍未签收；W7、RemoteFS全矩阵、R16/R17及生产均未关闭。** 本文是[固定候选限定验收](2026-12-25-fixed-candidate-real-closure.md)在01:16文档checkpoint之后的续验，不替换历史失败记录。

## 1. Owner、候选与边界

- owner：Codex `01a2a883-391b-7241-8b80-a81cd6cc89d4`；primary cwd `/Users/model/projects/feature/ai_home`，文档在原隔离worktree编辑。
- 实测源码仍为`d7f4e5f14d0b6b76cc9444d70d35f4a4549b39b8`。本轮没有修改产品源码、配额、认证、时钟、SQL历史或生产配置，没有新增/执行单元测试用例。
- 证据根：primary `.test-artifacts/remote-network-closure-20261224/w6-five-kind-live-20261225/`，下文文件名相对此根；只提交本文及两份关联台账文档，不提交证据、凭据、身份库、制品或整树副本。
- Mac真实消息使用新建私有A/B/Relay身份与原生CLI。WSL资源负例重开原有2266行真实协议历史，使用同一d7固定制品；WSL不等于AWS。
- `reviewer_subagent`不可用后使用同一固定`codex:44`、`gpt-6.1-sol`、`xhigh`的native独立review。操作脚本经修正后获得精确SHA256的`APPROVE_OPERATION_SCOPE`；这是静态安全范围批准，不是已执行或完整业务签收。

## 2. 双向2100条的原目标失败，门禁不放大

两端各原生enqueue 2100条任务自有文本，原同步角色实际send/pull。Relay对每个收件人最多保留128条未过期信封；A已有3条旧信封。因此A→B仅128条获得Relay accepted且进入对端认证inbox，B→A仅125条；随后发送重试预算耗尽，两个原同步进程以`clipboard_e2ee_device_watch_stopped / clipboard_e2ee_outbox_blocked`结束。

| 原始记录 | A发送 | B发送 |
|---|---:|---:|
| 本轮enqueue | 2100 | 2100 |
| 本轮accepted / 对端认证inbox | 128 / 128 | 125 / 125 |
| 原始pending / blocked | 1971 / 1 | 1974 / 1 |
| 包括旧信封的本地outbox总数 | 2100 | 2103 |

**每向2100条全部送达的操作目标未通过。** 上述128门禁符合既有配额，不凭本次突发工作负载失败反推单代流式化缺陷；也不把后续expired/归档算成补送达。不重发、重排或复用这些ID，不启动重复原角色，不放大配额。原始进程终态、stderr和三方clean见证均保留。

独立只读审计重新分页取得原outbox/inbox，核对全部原enqueue ID；真实解密读取每端首/中/末各3条，6/6样本SHA256匹配原文本。这不是所有253条逐一明文核验。

## 3. 自然到期续接

原信封最晚`expiresAt=1798137742`，即**2026-12-25 02:42:22 +08:00**。经独立批准的续接只在**02:42:23之后**且墙钟/单调钟连续、原handle/脚本hash未变、重新加载的root/identity/binding/phase/pending/role handles一致、原角色均不存活时执行。

原操作在真实到期后只执行一次原生`capacity-prune-expired`与A的`history-segment-authority-append`，收到以下成功回执：

| 原生到期结果 | A | B（含3条旧outbox） |
|---|---:|---:|
| 清除到期inbox密文 | 125 | 128 |
| pending/blocked→expired | 1972 | 1975 |
| 到期后accepted / expired | 128 / 1972 | 128 / 1975 |

没有删除或重发原ID；只读SQL在前后比较完整元数据，除了原生到期转换，seq、issuer epoch、digest、cursor等保持。A随后成功生成revision **475** 的真实delta：`[0,1,1,125,2100]`，**2227行跨2048批次**；累计五类计数`[0,3,3,125,2100]`、2231行、2代。新checkpoint为`093c640517862fba03401f774ee60dab058f7c553b2ace4d7445d3c3f806dc7b`，原生capacity reconciled。disposition仍为0，不能说五类均已非空。

### 查询接口假设失败，先停再只读核验

原脚本随后第一次批量`history-segment-lookup ... 475`即返回**`clipboard_metadata_archive_invalid`**并停止，B归档尚未执行；原失败stderr/state保留，不重跑prune/append。源码与真实`metadata-archive-list`交叉证明：该旧历史查询调用`findArchive`，只认legacy catalog中的25/45；append 475属于独立witness authority head，不登记于该旧catalog。**这是本次操作对接口适用范围的错误假设，不把查询失败说成成功，也不据此认定已提交记录丢失。** 没有扩大API、伪造catalog或重新提交append来绕过拒绝。

另一次纯只读核验在同一已提交checkpoint上完成：原生capacity前后均通过，读取独立witness head所承诺的source/manifest摘要，核对两个真实副本manifest与全部part字节；每副本**2225条**receipt/outbox规范原始行全部匹配归档前真实SQL字段，含seq/epoch/digest/reason和规定的归档revision +1，两副本一致。没有只凭自声明manifest建立信任；native capacity另外验证完整已提交authority和两副本。该独立核验不是“原生逐条历史查询2225条通过”，也没有实际重发ID来测试重放拒绝分支。

B剩余归档采用新的、独立批准且严格验证“原脚本停在B之前”的窄续接，不重放旧脚本。实际原生receipt归档1批、outbox归档9批，分别保留**128条receipt、2103条outbox**；全部完整SQL元数据前后相同，仅归档标记和outbox规定的revision +1改变。新旧原记录均未重发，A checkpoint不变，最终A/B/Relay三方见证均clean。

## 4. WSL真实parser/streamer写入失败与恢复

独立审查先修正了操作方案的目录flock、信号安全的子进程句柄登记、无条件后代清理、失败后盘面对账和无法证明退出时保留原目录锁等问题。最终操作脚本SHA256为`5c9f947b3388d78466ed9fc569781736f7f12390c71b759070f085c4977561cc`，批准后才执行。

父进程持有原identity目录的真实flock；子进程分别创建私有user/mount namespace并将传播设为private。只在子命名空间用受限tmpfs覆盖spool根，将**同一原identity.db inode** bind回原路径，仅调用只读capacity。bind本身不提供写入隔离，故原目录锁、精确命令allowlist和失败后对账均不可省略；没有复制身份库或修改全局挂载、权限、sysctl、进程隐私。确认tmpfs后才以O_EXCL建占位文件；原始副本和见证位置不变。

| 实际资源条件 | 真实系统调用与产品结果 | 证明边界 |
|---|---|---|
| tmpfs 65536B，填充后余8192B | parser scratch FD12成功`ftruncate(1179648)`，144B `pwrite64`返回ENOSPC；原生capacity exit 1 | parser-spool实际写入失败，不是只让open失败 |
| tmpfs 1572864B | parser FD12之后新开streaming FD13，连续232B记录写入；在offset 393008写232B仅返回208B，剩余24B在393216返回ENOSPC；原生capacity exit 1 | 根据新spool FD、232B固定记录及冻结源码归因runtime/streamer写入路径；没有函数栈回溯 |
| 子进程退出后原环境重开 | 原生checkpoint/capacity/witness均成功，capacity reconciled、witness clean | 恢复与盘面不变的限定结果 |

两次原生命令均正确拒绝，外层操作脚本验证预期失败与恢复后exit 0，不能混写成两次capacity exit 0。原identity、guard、witness和两副本全部既有文件hash/dev/inode/size前后一致，checkpoint始终`f63d07f922a3c4109b096935ed714c831ff74880e9f548814cebbc18cf921869`。父命名空间未变，所有本操作后代均退出，没有保留故障挂载或运行子进程。

raw-address-only strace没有记录write缓冲内容或关闭隐私。原始trace显示相关close返回0，因此**没有覆盖close失败**；实际短写伴随ENOSPC，也**没有覆盖nil-error短写分支**。这不是最高配额资源验收、实体Linux/AWS实测或性能改善证据。

## 5. 真实24h老化与外部阻塞

- 原生创建并显式退役了3条本任务自有旧代消息，动作由agent逐条确认，并非声称真实人工手势。当前cursor的记录不能归档；被取代记录至少自然老化24h后才可能成为候选。
- 保守观察阈值为**2026-12-26 01:33:39.660667 +08:00**。已有只读观察进程按墙钟/单调钟记录漂移；到点仍须原生status确认，没有自动授权归档。没有改SQL或回拨/快进时钟。
- 这只是disposition年龄观察，不是R17合格24/48h稳定性运行。W6不能由该观察进程的启动关闭。
- **12-25 02:17:27**经现有authenticated本机管理入口复查注册AWS连接`conn_d05358604a4ee45b`：候选`available=false`，任务租约HTTP 409 `proxy_unavailable`。没有取得租约，无需释放；没有直接fallback、修改代理池/全局代理或把服务端localhost误当客户端。它证明当前受管入口不可用，不证明AWS主机本身已停机。

## 6. 顺序、尚未关闭与交付

| 阶段 | 当前边界 |
|---|---|
| W6 | 原失败工作负载保留；真实到期/提交与双副本不可变元数据核验、写入失败/恢复有限通过；B窄续接归档与完整元数据比较通过，旧catalog查询不支持append的边界保留，disposition年龄/AWS/最高配额/close及更广矩阵仍开 |
| W7 | 不在W6未签收时声称已推进；累计容量仍需先ADR、独立设计审查，再做永久历史/迁移/旧版拒绝/回退及宿主接入 |
| RemoteFS | 既有Mac APFS→WSL FUSE限定核心文件链证据不变；AWS Agent、全Harness/平台、RemoteExec/PTY、在途mutation及未逐次归因的4次Watch失败仍开 |
| R16/R17 | 独立第二出口同条件A/B、完整分位/QoS、真实24/48h与故障矩阵仍开 |
| R18/生产 | 独立最终审查、签名/OS、授权部署、迁移回滚与开机恢复仍开；本轮未部署 |

本逻辑阶段只提交三份文档的本人hunk；不提交操作脚本、测试用例或同伴源码。提交/远端main校验与peer-index保护的最终回执另存证据；没有擅自删除worktree/branch。

### 证据索引

- `current-traffic-{state.json,stdout,stderr}`、`current-enqueue-{intents,receipts}.jsonl`、`current-traffic-terminal-participant-inspection.json`：原真实流量失败与终态。
- `saturation-native-audit.json`：全部ID、两端原生分页、6个解密样本、见证与实际到期时间。
- `expiry-prune-plan-review-receipt.json`、`w6-real-operations-corrected-review.log`：Mac精确hash的独立操作批准，不是执行成功。
- `natural-expiry-finalization-{state.json,stdout,stderr}`：同一原操作停在旧历史查询失败的终态，不可盲重放。
- `natural-expiry-{pre-prune-records.json,after-prune-records.json,native-v10-append.json}`：原始完整元数据、真实到期与成功append回执。
- `committed-append-readonly-verification.json`：独立witness锚定、两副本2225条与原SQL逐字段/规范行比较；保留native point lookup未通过的边界。
- `committed-append-and-B-scope-review.log`、`legacy-b-{final-precondition-review.log,finish-approval.json,finalization-state.json,finalization.stdout}`：独立确认catalog-only归因、B精确原记录预检、批准及实际1/9批归档终态。
- `wsl-operation-{approval.json,final-safety-review.log}`、`wsl-resource-fault-native-attribution.json`：最终操作批准与trace逐项归因。
- `wsl-native-resource-fault-receipts/`：35份原始JSON/trace、传输SHA256清单；原始35文件共225352B，未复制身份库或源码树。`receipt.json`保留每次native exit与恢复命令，`*-syscalls.*`保留短写/ENOSPC/close原行。
- `stale-records-native-finalization.json`、`aging-monitor-{state.json,heartbeats.jsonl}`：真实退役、自然年龄与时钟漂移，非长跑签收。
- `aws-managed-readiness-20261225.json`：本次当前受管AWS阻塞的只读状态及409原始原因。

后续parser内核关闭拒绝和实际spool后CLI取消单列于[原生关闭/取消续验](2026-12-25-native-close-cancel.md)；本记录未覆盖的runtime关闭/硬件故障等边界不因此关闭。
