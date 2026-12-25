# 2026-12-25 W6单代65536行边界：限定结果已独立签收，完整W6未通过

**本记录不是W6验收通过。** 15:26已收集到单代65536行原生终态，15:46:58该限定结果已获独立签收；原累计262144行任务因输出管道断开停止，不能再标为运行中。单代任务只补充单代边界，不能替换原目标，也不能把两个安装的行数相加充当通过。W6、W7、RemoteFS全矩阵、R16/R17/R18仍未签收。第2至5节保留当时的计划与观察，第6节为较新的终态。

## 1. 两类边界必须分开

当前v10新代/重打包单包仍受65536行、16MiB及每类每主体16384条限制；整链仍受32代、262144行、64MiB及每类每主体65536条限制。来源分别为`clipboard_rollover_preview.go`、`clipboard_segment_repack.go`及`clipboard_segment_append_log.go`，本轮未改动常量或产品源码。

原累计控制器只在需要时做32代换包；其最后达到262144行不能直接证明某一个合法代已达到65536行。重打包不拆分原代，不能用修改配额或强塞一个262144行包来替代单代证据。

## 2. Owner、原任务与新任务

owner：Codex `01a2a883-391b-7241-8b80-a81cd6cc89d4`；primary `/Users/model/projects/feature/ai_home`，文档由原隔离worktree提交。

2026-12-25 **06:26:51 +08:00**的独立只读观察：

| 工作负载 | 运行位置 | 目标 | 当时事实 |
|---|---|---|---|
| 原累计任务 | `/tmp/aih-w6-maxrows-bxak64g8`，PID101239 | 原262144行不变 | 同一PID及启动标识仍活着；第五批已原生归档，A30008/B30004行；第六批继续 |
| 新单代补充 | `/tmp/aih-w6-maxrows-single-generation-yq3i3kbe`，PID105351 | 形成一个合法65536行代 | 三个全新私有身份，引导后A8/B4/C4行；首批PID107320已真实完成11/3000次轮换，未归档、不算通过 |

两组身份的NodeID集合交集为0，运行目录不同。新增目录权限0700，没有复制identity或密钥、SQL填历史、改变生产配置、写单元测试，亦未重启原累计控制器。

## 3. 仍是原生来源，不改变产品行为

- 仍用冻结CLI SHA256 `776bf0e66c5d9571e947a741d838fd95a281b2982a951593581c1f35f3001267`及既有真实服务API构造器 SHA256 `5e41944d18559d645a5a068a40d316466dc13c41d5e14756927960e482558b4a`。
- CLI真实创建身份、配对、完成引导协商及v8/v9/v10绑定；随后每批至多3000次真实stage/confirm/commit。不是每个协议阶段都启动一个CLI进程，也没有手工构造协议报文。
- 每个peer从generation3推进至16385，即额外16382次轮换，分为5批3000和1批1382。每批结束都用CLI对A和该peer执行append与capacity，保留4096条未归档exchange限制。
- 目标累计计数为A`[0,32768,32768,0,0]`、B/C各`[0,16384,16384,0,0]`。这些目前**尚未达到**。
- 达到计数后仍必须通过原生repack-preview：恰好一个包，计数精确，包字节数包含header且不超过16MiB，每类每主体不超过16384。只有满足上述条件才可用同一checkpoint/preview digest正式repack到新私有目录。
- 正式结果还须原生capacity证明A `generation_count=1`、65536行及当前witness clean。达到单代行数也不等于字节上限、五类最高数量混合、最高资源、AWS或完整W6通过。

## 4. 审查与运行保护

首版计划遗漏4096条未归档限制，已被独立审查拒绝；修订为每批append后才获`APPROVE_PLAN`。计划批准不等于执行批准。

最终控制器SHA256为`4d90dce95f070ab28334340e390e18fc21d477450e75697bd2ae882549cdabc8`，launcher SHA256为`39e60973a9036c3187fbe618211a794221d82780b30d198f67bead82b6601ea8`。独立`APPROVE_SINGLE_GENERATION_OPERATION`只批准这一次私有工具上传和启动；未批准的控制器草案没有上传或运行。

保护措施包括独占owner/launch记录、PIDFD及subreaper所有权、回收后立即撤销PIDFD以避免PID复用、引导监听的非阻塞有界读取、取消/超时前置复查，以及不依赖状态文件写入成功的退出屏障。未知阶段、配额错误或repack结果不明均停止保留原始状态，不自动重放。launcher的检查是显式异常，不依赖可被优化移除的assert。

新增控制器以独立会话运行，仅降低自身及子进程优先级；不调整原任务。启动时实测可用内存32680333312字节、临时文件系统可用914693267456字节，均只代表当时资源前置，不是运行峰值或性能验收。

## 5. 继续观察入口与未完成项

- 原累计入口仍为`/tmp/aih-w6-maxrows-tooling-20261225/live-handle.json`；原工具会话不变。
- 新单代入口为`/tmp/aih-w6-single-generation-tooling-20261225/live-handle.json`，同目录`controller.stdout`、`controller.stderr`和launch记录；不得因观察超时再启动一次。
- 新身份和归档是活跃运行数据，不得当作证据副本清理。完成、回收并独立核验前不移除。
- 两条任务均仍需实际终态、原生回执、数据核验和最高规模资源测量；小样本校准不替代它们。AWS、runtime关闭错误与其他W6矩阵仍开，后续按W7及RemoteFS原顺序推进。

### 证据索引

相对primary `.test-artifacts/remote-network-closure-20261224/w6-single-generation-20261225/`：

- `operation-plan*.md`、`plan-review*.log`、`plan-review-receipt.json`：被拒计划、修订及计划范围。
- `operation-candidate-v3.json`、`operation-review-v3.log`、`operation-approval.json`：实际控制器/launcher哈希及单独执行批准；先前拒绝意见保留。
- `launch-result.json`：一次启动、原任务前置、资源和独立会话回执。
- `bootstrap-evidence.json`、`bootstrap-native-capacity-events.jsonl`及其manifest：原生初始capacity、原始回执字节哈希、身份无重合、两组控制器及新批次PID的实际存活核验。
- 原第五批完整原始回执在同级`../w6-maxrows-20261225/native-batch-0005-{receipt.json,events.jsonl,collection.json}`；本记录不修改历史证据。

## 6. 15:26原生终态、15:33现场复核与15:46独立签收

原单代控制器已自然结束，未重启。原生最终回执显示A实际累计65536行；repack-preview恰好1包，随后正式repack完成。原生capacity显示`generation_count=1`、counts `[0,32768,32768,0,0]`、published bytes 10179412，witness为clean。最终checkpoint为`aa8104d417a435d7d91e35b270bd73d81a4cadccbe5259f169492d37a98e47a2`。这些是该安装的真实计数，不是B/C计数相加替代A。

- 原12批实际receipt连续：B、C各6批，分别从generation3推进至16385；各批完成数均与requested及结束代号一致。最后一批为1382次，不重放已完成轮换。
- `final-native-collection/collection.json`记录的controller、live-handle、final-native-events原始字节数与SHA256，已由owner重新逐一核对。最终native事件全部exit0；preview、正式repack、capacity和witness链路一致。
- 原生preview的manifest与发布manifest完全相同。两副本各10个成员，其名称、字节数与SHA256对应相同；9个数据段总计10179412字节、65537物理行（含1行header），对应65536条历史记录。归档成员不是10个历史代。
- 15:33经既有SSH只读查询，原单代PID105351和原累计PID101239均不存在；不再根据旧handle声称仍在运行。独立审查者亦确认相同时间段的原控制器/批次进程缺席；15:45:37直接只读核对两个归档目录的20个原文件，文件集合/长度/SHA256/device/inode与采集一致，均为0600普通文件、nlink=1，对应副本具有不同文件身份。15:46:58给出`APPROVE_SINGLE_GENERATION_BOUNDARY_RESULT`，仅签收本次单代限定结果。

原累计另行保留：实际归档90008/262144行；第16批原receipt记载2164次轮换已commit至47167，下一次47168在stage取消。控制器错误为`BrokenPipeError: [Errno 32] Broken pipe`。两端已保存的只读元数据均在47167、同一exchange ID，数据库采集前后哈希不变。2164不是新增归档行数；未获独立审查的接续方案前不得从旧起点重放或重启原控制器。页面内容提示与该进程错误的因果关系未证实。

新增证据仍位于primary `.test-artifacts/remote-network-closure-20261224/`，不提交原始证据：

- `w6-single-generation-20261225/final-native-collection/{collection.json,live-handle.json,final-native-events.jsonl}`：原始终态、回执与两副本成员采集清单。
- `w6-single-generation-20261225/final-boundary-readback.json`：15:26边界摘要，明确review pending及whole_W6_accepted=false。
- `w6-single-generation-20261225/owner-final-evidence-audit-20261225.json`：本轮owner逐批/逐文件核对，不冒充独立验收。
- `w6-single-generation-20261225/independent-final-review-20261225.json`：15:46:58独立结果及两文档限定提交批准；原始证据内的历史review_pending保留，不回写成已批准。
- `w6-interruption-audit-20261225/{cumulative-original,cumulative-inspection.json,cumulative-key-metadata-readonly.json,live-owner-refresh-20261225T153316+0800.json}`：原中断回执、只读现场与进程复核。

单代边界不证明累计262144行、最高字节数、五种历史混合、Windows/AWS全部场景、资源峰值或完整W6。上述门禁以及W7、RemoteFS、R16/R17/R18继续保留。
