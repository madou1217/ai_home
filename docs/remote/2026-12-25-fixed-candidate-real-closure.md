# 2026-12-25 固定候选、跨平台CLI与真实RemoteFS限定验收

## 结论与owner

本文为01:16文档checkpoint之前的阶段快照；之后的真实容量门禁、自然到期和写入失败续验单列于[W6五类历史续验](2026-12-25-five-history-natural-expiry.md)，不重写或冒充本阶段原始操作。

**本轮限定真实链已通过；完整W6、W7、R01–R18、R16/R17/R18及生产均未签收。** 这是12-24执行台账的延续，不以剪贴板、构建或局部RemoteFS替代全局门禁。

- owner：Codex `01a2a883-391b-7241-8b80-a81cd6cc89d4`。
- primary cwd：`/Users/model/projects/feature/ai_home`；隔离worktree：`/private/tmp/aih-remote-closure-20261224.tuJENB`。
- 实测源码候选：`d7f4e5f14d0b6b76cc9444d70d35f4a4549b39b8`；源码归档SHA256：`41f0e6759983718dd6ae99b1a791271da809a2f162702746779691feac37a30f`。后续文档checkpoint不代表另一轮新源码验收。
- 证据根：primary `.test-artifacts/remote-network-closure-20261224/`；只保存manifest、原始回执、日志与操作脚本，不提交这些文件、凭据、制品或整树副本。新建私有安装/权威项目属于运行数据，未复制现有identity到另一设备。
- 本文与台账、W6阶段记录、指南45为本次文档allowlist；经独立结论核对后显式pathspec提交/推送。不修改同伴账号/登录/UI源码；没有新增或执行单元测试用例。

## 1. 真实构建缺口与最小修复

`CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build ./cmd/aih-server`在公共`accountbrowserview/sources.go`报`undefined: accountbrowserhost.BrowserEdge`。两个浏览器ID原来只定义于`identity_darwin.go`，本轮实证Linux完整Server无法编译；Windows共享引用存在同样的缺符号条件，未另做修复前Windows失败重演。此前跨平台CLI成功不能证明Server成功。

独立native review先`APPROVE_SCOPE`、再核对实际两路径diff `APPROVE`。提交`d7f4e5f14`只把恒值`BrowserEdge/BrowserChrome`移到公共`types.go`，平台支持、签名、ACL、进程安全和浏览器发现不变。W6三份源码与原静态审查/c2 checkpoint字节相同，见`w6-network-logic-unchanged-on-portability.json`。

| 构建范围 | 真实命令/结果 | 不代表 |
|---|---|---|
| Darwin ARM64 | `go build -p 4 ./...`、browser host/view包`go vet`，均exit 0 | 生产签名/OS验收 |
| Linux AMD64 | 同上，`CGO_ENABLED=0 GOOS=linux GOARCH=amd64`，均exit 0 | AWS或实体Ubuntu真机 |
| Windows AMD64 | 同上，`CGO_ENABLED=0 GOOS=windows GOARCH=amd64`，均exit 0 | Windows Server真实业务/生产 |
| Linux ARM64 | clean固定候选CLI和Server分别`go build -trimpath`成功 | ARM64全仓矩阵或AWS运行 |

Go 1.27.5构建八个CLI/Server制品，均含正确`vcs.revision`和`vcs.modified=false`。完整SHA256与build info见`w6-portable-fixed-candidate-artifacts.json`。Mac原生Connector与WSL/Linux隔离Hub随后实际运行；Windows本轮运行CLI，不补称Windows Server已实测。

`c2cec391d`与`d7f4e5f14`均已进入本地主main并推送，另以远端refs读取核对。AWS候选租约仍HTTP 409 `proxy_unavailable`；Git只为本次子进程借用已启用代理池443租约，明确不是AWS出口，finally释放。未放开CONNECT 22、改全局节点/Git/SSH配置或绕过限制。主工作区非本人index entries、tracked diff及原untracked文件内容前后哈希一致。

## 2. W6真实历史与容量维护

Mac先前真实操作见12-24记录；本轮补完Windows 11原生CLI和Ubuntu-22.04/WSL2 Linux CLI。WSL内核为`6.6.87.2-microsoft-standard-WSL2 x86_64`，它不等于实体Ubuntu或AWS。

两端各由native key stage/confirm/commit产生1100次新轮换，形成2200行delta；原生日志、版本屏障、双副本归档、见证、append/repack均由产品执行，无SQL填历史、回拨时钟或盲重放。

| Windows与WSL共同阶段 | 五类计数 | 总行数/代数 |
|---|---|---|
| 大delta追加后 | `[0,1102,1102,0,0]` | 2204 / 2 |
| 填满32代 | `[0,1132,1132,0,0]` | 2264 / 32 |
| 正式repack | 同上 | 2264 / 1 |
| 下一次追加 | `[0,1133,1133,0,0]` | 2266 / 2 |

五类顺序为disposition/exchange/confirmed/receipt/outbox，因此disposition/receipt/outbox的非空覆盖不能由本表推出。每端原始生命周期exit 0；Mac/Windows/WSL又用d7固定候选CLI重开各自同一真实历史，均`reconciled=true`且NodeID/checkpoint不变。历史生成的旧制品来源与新固定候选重开分开保留，不冒称又执行了一轮1100次。

Windows/WSL在原生命周期完全结束后，各暂移一份本任务副本manifest，容量命令拒绝；finally恢复同一文件后成功，manifest SHA256和checkpoint均未变。Mac相同边界有先前实证。**只有Mac先前脚本实证了满32代第33代拒绝**；Windows/WSL脚本没有该额外拒绝调用，不能由repack成功反推。

### 资源与测量限制

- Windows五轮真实capacity：采样最大working set **42,881,024B**、句柄**215**、spool apparent **2,359,296B**。这是采样值，不是系统峰值/磁盘已分配块或最高配额上界。
- WSL五轮`wait4`最大RSS **54,218,752B**。产品进程隐私使部分`/proc/<pid>/fd`读取拒绝；早期启动窗口仍有样本，不能据raw available=true声称全阶段FD/临时盘高水位完整。没有关闭该保护或提权绕过。
- Windows raw资源scope误写2268行；所有原生capacity计数实为2266。本报告按原生计数，不篡改raw回执。Linux首次观察脚本因`PermissionError`退出，原capacity进程已确认结束后才续只读观察；失败stderr保留。
- Mac旧五轮交替基线/候选的中位66.2/105.4ms与RSS约52.8/53.6MB结论不变。不同OS样本不可直接比较，亦不能声称流式化已改善小样本性能、达到最高配额或满足p95/p99/全局300ms。

## 3. RemoteFS真实跨主机链（限定）

新的私有Mac APFS权威Git目录 → native Connector → 既有Windows SSH认证的本次回环转发 → 隔离WSL loopback Hub → Linux `fuse.aih-remotefs`。挂载为`rw,nosuid,nodev,noexec`、WSL uid/gid 1000，**不是Mirror**。未启动Provider、AWS Agent、RemoteExec或PTY，未改变all-command审批或模拟人工批准。它不是对现有大型业务项目或全部Harness的替代验收。

| 实际操作 | 原始结果/独立核验 |
|---|---|
| 随机pwrite/pread、truncate、chmod、fsync | 字节与权限结果留存；Mac直接盘面hash一致 |
| 新建0444对象后使用原创建写FD写入 | 写入与fsync成功；最终0444 |
| 30次连续原子替换和目录fsync | 最终4112B，Mac独立hash一致 |
| APFS仅大小写改名、相对软链 | 目录条目与相对读取成功 |
| 跨工作区软链 | 创建返回EACCES 13；目录外Mac哨兵hash不变 |
| 6并发O_APPEND写者×200 | 1200/1200行、1200唯一、内容集合精确匹配；21,600B且Mac盘面hash一致 |
| 真实隔离Hub SIGKILL并重启 | Hub PID 99609→99895；原操作进程99833的read FD3/write FD4未关闭重开，同一挂载视图inode续读/追加成功 |
| 原生Watch | `darwin-fsnotify-v1`；初始generation reset后分页续游标；重启后直接Mac创建的文件以`external_unmanaged`事件被捕获（sequence 1370） |
| 独立盘面对账 | 挂载侧7文件与直接Mac APFS读取7/7 SHA256相同；退出后再读仍一致 |

同FD场景先完成已知写入、保持描述符等待，再仅杀本任务私有Hub，重建同一配置、等原权威端重新online后继续原描述符；未重开FD、重放写入、杀生产Server或模拟整机掉电。它不证明在途mutation的所有不确定窗口已覆盖。

### 退出、journal与不能隐藏的计数

- 原FUSE进程与重启后Hub正常SIGTERM停止，执行层exit 0；Mac Connector受控取消exit **130**，不是0。故障中旧Hub执行外层exit 247对应所记录的SIGKILL，不冒称正常退出。
- FUSE卸载已确认`still_mounted=false`；本任务Connector/Hub/SSH回环转发进程及监听均已停止。没有安装服务、计划任务或改生产配置；私有运行数据保留，未擅自删工作树/branch。
- 停写后只用真实CLI `workspace recovery inspect`、`writers`和`journal stats`：前两项均`[]`；journal **1314 operations / 1314 terminal / uncertain=0**。没有ack、adopt、压缩、清空或重放来使结果变绿。
- mount最终计数：**watchEvents=1363、watchResets=3、watchFailures=4**。只有汇总，没有逐次失败日志，不能把4次全部归因某一时刻，也不能签“Watch无失败”或全恢复门禁。成功外部事件/续游标和这些失败计数同时保留。

## 4. 证据索引

所有以下路径均相对primary证据根：

- `fixed-candidate-closure-summary-20261225.json`：机器可读边界；`whole_goal_complete=false`、`w6_fully_accepted=false`。
- `w6-server-build-prerequisite-review.log`、`w6-server-portability-final-review.log`：独立前置及实际diff审查；`w6-server-portability-build-matrix.json`：完整build/vet退出码。
- `w6-scoped-delivery.json`、`w6-server-portability-scoped-delivery.json`：两个源码checkpoint推送、远端读取及租约释放；`portability-primary-before/after-integration.json`：同伴内容/index保护。
- `windows-final-receipts/`：原生轮换/维护日志、32代/repack/追加、资源及d7重开；`windows-final-receipt-local-hashes.json`保留本地摘要。
- `wsl-*.json`、`wsl-native-operations-events.jsonl.gz`、`mac-portable-fixed-reopen-receipt.json`：真实WSL生命周期、失败观察、资源、三端重开。
- `remotefs-file-operations-{summary.json,events.jsonl,state.json}`、`remotefs-independent-mac-disk-reconciliation.json`：原始文件操作和独立盘面。
- `remotefs-wsl-hub-after-sigkill.stdout`、`remotefs-original-fd-continuation.json`、`remotefs-external-native-watch-after-restart.json`：真实故障、原FD与外部Watch。
- `remotefs-native-mount-teardown.json`、`remotefs-offline-native-journal-inspection.json`、`remotefs-final-owned-runtime-teardown.json`、`owned-runtime-exit-observations.json`：退出、非零码、watch计数与journal。

初版隔离Hub启动缺少单独Server制品、Mac临时路径含`/var`软链、观察脚本的proc拒绝均保留原错误。修正的是任务启动方式/规范路径/观察边界，未放宽产品隐私、owner或路径校验；未把失败包装成产品通过。

## 5. 未完成门禁与推荐顺序

1. **W6仍开**：非空receipt/outbox/disposition更广历史、真实AWS、最高配额/取消/磁盘写与close失败矩阵。Disposition候选必须cursor已被取代且`retired_at <= now - MaxLifetime`（24h）；不能改时钟/SQL造旧数据，也没有启动该老化批次。
2. **W7未实施**：累计32代/64MiB/262144行未扩大；先ADR与独立设计审查，永久历史/迁移前后像/旧版拒绝/回退及宿主/证书真实接入不能用放大常数或本轮repack代替。
3. **RemoteFS全矩阵仍开**：当前是Mac→WSL文件链；AWS Agent、全部平台/Harness、RemoteExec/PTY、六写者更长跑、在途mutation/整机网络和断电矩阵尚未完成。
4. **R16/R17未闭环**：没有独立第二出口同条件A/B及完整p50/p95/p99/QoS；没有启动符合门禁的24/48h连续观察，不将39秒并发追加或旧历史时间折算成长跑。
5. **R18未闭环**：签名、OS/证书、授权生产窗口、部署/迁移/回滚/开机恢复未完成，没有生产升级。

AWS在本轮管理API刷新仍未就绪，旧registry online标记不是当前真机证据。恢复合规现有入口后才续AWS验收，不改安全限制或把WSL/非AWS代理冒称AWS。未完成项保持未完成；本文不是最终全局签收。
