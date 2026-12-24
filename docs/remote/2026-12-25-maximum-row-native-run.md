# 2026-12-25 W6最高行数真实历史构造：运行中检查点

**目标仍为262144行，尚未达到；本记录不签收最高配额或完整W6。** 截至2026-12-25 04:53:23 +08:00，前两批已完成并经固定CLI归档对账，A累计12008行、B累计12004行，第三批运行中。W7、RemoteFS全矩阵、R16/R17/R18与生产仍保留原退出门禁。

## 1. Owner、冻结源码与构造来源

- owner：Codex `01a2a883-391b-7241-8b80-a81cd6cc89d4`，primary `/Users/model/projects/feature/ai_home`，使用原隔离worktree编辑文档。
- 产品源码仍为d7候选`d7f4e5f14d0b6b76cc9444d70d35f4a4549b39b8`；三份W6源码与该提交字节相同。固定Linux CLI SHA256 `776bf0e66c5d9571e947a741d838fd95a281b2982a951593581c1f35f3001267`未变。
- 单独的操作构造器在干净worktree `d0c20d7a8` 上构建，源字节和二进制单列hash，不冒称它是生产CLI或已提交产品功能。没有新增单元测试、修改产品协议/常数、SQL填历史或复制身份。
- 新建三个WSL私有安装A/B/C，真实CLI创建身份、配对、原生前三轮协商、独立witness、v8/v9迁移及v10双副本绑定。旧W6与RemoteFS运行数据未被改写。
- 后续每批最多3000次轮换：操作构造器复用产品公开的Store/Manager与stage/confirm/commit方法，每个阶段都建立新的真实互认证TCP通道，重查trust/service/epoch/generation，两端回执一致且实际代数提交后才推进。没有自行构造密码学报文或伪造数据库行。**这是原生服务API生成，不是每一次轮换都启动CLI进程。**
- 每批结束关闭两端服务和lease，再用未修改CLI进行append、容量与checkpoint核验；达到32代时计划调用原生preview/repack到新目录。此检查点尚未到达该新批次的32代/repack阶段，不预报成功。

## 2. 最高行数目标未缩小

A与B、C各持有65536条历史exchange及对应confirmed，可形成A的目标五类计数`[0,131072,131072,0,0]`，即262144行。每个peer的单类历史目标仍为65536，不靠放大上限通过。B/C各自目标131072行。

这是**行数上限的构造路径**，不等于64MiB字节上限、五类在最高数量下的混合矩阵、最高outbox二级索引量或全平台/AWS验收；这些仍须分别实测。任何阶段失败即保存真实结果并停止，不回放未知协议阶段。

## 3. 已经发生的原生结果

初始三个安装均完成原生v10 capacity对账：A `[0,4,4,0,0]`，B/C各`[0,2,2,0,0]`。

首批A↔B实际完成3000次新轮换，两端都确认generation 3003，构造器退出0；随后两端原生CLI append及capacity退出0：

| 安装 | 累计五类计数 | 总行数 | 范围 |
|---|---|---:|---|
| A | `[0,3004,3004,0,0]` | 6008 | 新delta 6000行，跨2048输入批次；固定CLI归档、重开与对账 |
| B | `[0,3002,3002,0,0]` | 6004 | 同一真实协议另一端独立归档与对账 |
| C | `[0,2,2,0,0]` | 4 | 原始bootstrap仍有效，本检查点尚未开始C的大批次 |

首批构造器测得1751.68秒；这是该实际运行的墙钟耗时，不据此外推完整工作负载完成时间，也不作跨OS性能优劣结论。

04:24:18的只读检查验证原控制进程PID101239、当前第二批构造器和资源观察进程均存在，命令行与原工具匹配，而非仅相信状态文件。后续必须继续观察同一原始进程/批次；不得因一次观察超时重启构造器、重新配对或重跑bootstrap。

### 3.1 第二批原任务归档结果（04:53:23复核）

原第二批PID103474完成3000次真实轮换，回执`state=complete`、`lastCommittedGeneration=6003`；之后固定CLI在A/B各执行append与capacity成功，原native事件与回执共同核验如下：

| 安装 | 累计五类计数 | 总行数 | 原生checkpoint |
|---|---|---:|---|
| A | `[0,6004,6004,0,0]` | 12008 | `a6b016c8d3c9b61a6d2bb933bed84448c4c0fc3c3d62652c8ae86e56e3e3e00d` |
| B | `[0,6002,6002,0,0]` | 12004 | `11b9dac04c884123b0f92538cdb1f9267567fa67986a18233ee6bc38ed8faa89` |

原控制器PID101239与资源观察器PID103211仍存活且命令匹配；控制器已自行进入第三批PID103787，观察时完成166/3000次轮换。没有重启、重放原批次或将第三批未归档进度加入已验证行数。当前运行中的gzip journal尾尚未封口，读取完整已刷新事件，不把缺少最终trailer误报为原任务终止。

## 4. 资源证据校正

控制器的原始`wait4.max_rss_bytes`在多次子进程中均出现129622016B，与父控制器观测到的历史VmHWM相同。fork/exec前阶段贡献未被排除，**这些原值保留但不能用作Go构造器或固定CLI自身的峰值证明**。

另在不被当前B批次占用的C安装上作一次只读资源来源校验：原生CLI经GNU time退出0，4行capacity reconciled，前后checkpoint相同；GNU time报告`max_rss_kib=40020`。它仅是4行校验，不替代最高配额资源测量或构成同条件性能A/B。

只读资源观察器持续保留/proc的VmHWM/VmRSS/FD采样和已链接identity/witness文件大小/分配块。采样不等于全程最高值；已链接文件不包含unlink-on-open scratch，不能用这些文件大小冒充scratch峰值。不得关闭进程隐私来补观察缺口。目标数量达到后仍需独立固定CLI资源测量和完整证据审查。

既有2266行原生capacity的14份成功syscall trace另作只读归算并通过独立复核：11个scratch文件生命周期均见成功close，观察到最多3个同时打开的scratch FD，`ftruncate/pwrite64`支持的合计逻辑长度峰值为2834432字节。这是**旧2266行、逻辑长度和scratch FD的限定证据**，不是本次12008行或262144行测量；不代表物理分配块、RSS、进程总FD峰值或未跟踪的unlink。原trace保持原样，独立归算没有重跑产品命令来替换历史。详见下述独立资源证据目录。

## 5. 运行位置与未完成边界

- 原始工作负载：WSL `/tmp/aih-w6-maxrows-bxak64g8`。
- 唯一控制记录：`/tmp/aih-w6-maxrows-tooling-20261225/live-handle.json`；同目录`owner.lock`以O_EXCL领取，防止重复控制器。
- 当前批次记录位于该工作负载的`.test-artifacts/operations/batch-*/`。有pending阶段时不得以重新启动代替核验。
- 这些路径是运行时数据，不是可清理的源码副本。原角色退出、lease释放和结果核验之前，不得删除或重建它们。
- 当前只证明前两批12008/12004行的真实结果与原任务在跑；262144目标、最大资源、超限负例、runtime关闭故障及完整W6均未通过。
- Disposition真实24h年龄观察与本任务不同，不是R17 soak。AWS仍须恢复真实入口，不能拿WSL替代；不因此提前关闭W7/RemoteFS或生产门禁。

### 证据索引

相对primary `.test-artifacts/remote-network-closure-20261224/w6-maxrows-20261225/`：

- `candidate-corrected.json`、`review-corrections.log`、`approval.json`：冻结操作源/二进制hash及独立`APPROVE_OPERATION_SCOPE`，并非完整验收通过。
- `batch-build-info.txt`、`unchanged-product-source.json`：构造器构建来源与未修改W6源码的字节核验。
- `batch1-real-acceptance.json`、`checkpoint-summary.json`：首批两端原生服务回执、固定CLI append/capacity结果与存活核验。
- `resource-measurement-correction.json`、`exec-resource-probe.json`：原始RSS范围问题及独立4行CLI度量，未抹掉原数值。
- `run.stdout`、`run.stderr`、`running-handles.json`：当前原始执行进度与继续观察入口；不是正式最高配额签收。

- `batch2-real-acceptance.json`：第二批原始回执hash、两端append/capacity已刷新事件、12008/12004行及第三批真实存活核验。
- 同级`../w6-resource-trace-analysis-20261225/successful-2266-row-logical-scratch.json`与`review-receipt.json`：旧成功trace的限定逻辑长度/句柄归算及独立批准，非最高资源验收。
