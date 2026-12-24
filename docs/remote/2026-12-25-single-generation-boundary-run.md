# 2026-12-25 W6单代65536行边界：独立原生构造运行中

**本记录不是边界验收通过。** 原累计262144行任务继续；新增任务只补充单代边界，不能替换原目标，也不能把两个安装的行数相加充当通过。W6、W7、RemoteFS全矩阵、R16/R17/R18仍未签收。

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
