# 2026-12-24 Clipboard单代流式索引：源码阶段与真实CLI记录

## 状态和需求边界

- 归属：原handoff W6 / R15 / C08，完整目标仍为R01–R18、98子项及六条全局门禁，RemoteFS仍必须独立真实验收。
- **已完成源码实现、静态独立审查与下列限定真实业务链；尚未关闭W6或全项目。** W7安全格式设计、RemoteFS固定候选联验、R16/R17/R18按执行台账顺序继续。
- 基线：`294402af6bbf531a6dbf25341ef05b235740a1b7`。本阶段仅三份networkidentity源码、Clipboard指南和两份阶段文档；不触碰同伴账号/登录/UI文件。
- 原旧稿未恢复：30,346棵不可达tree及18,622个受限候选blob检索无原新文件/helper，不把本候选冒充12-06原稿。Git既有无效ref/commit-graph诊断保留，未修复共享Git元数据。

## 实现

1. `clipboard_segment_authority.go`：`loadGenerationWithSink`的流式模式为两个副本分别提供既有私有磁盘join/唯一性检查，保持规范编码、清单/原始行、承诺、固定成员验证及close/ctx错误。空scratchRoot沿用原map行为。
2. `clipboard_runtime_streaming_generation.go`：2048输入行、最多6144条固定编码记录，生成既有进程私有认证run；有界二路归并不提前检查未到达的确认父项，最终复用既有全代检查。
3. `clipboard_runtime_generation_runs.go`：运行期和相应离线链验证逐代调用流式入口；保留全链验证和旧预测delta调用。

未改变算法、密钥、线格式或上限；不把private scratch称为认证权威。固定缓冲不等于全进程常量RSS；初次绑定/换代分包等旧map路径仍在，累计容量扩展属于W7。

## 独立审查

reviewer_subagent首次返回503，随后走native_review。固定Codex账号44，模型`gpt-6.1-sol`、effort `xhigh`，会话`01a2a8a9-4fe5-79e2-b5e4-c6ad801315c6`，同一会话续接后退出0、结论**APPROVE**：未发现具体P0/P1/P2功能缺陷，未改源码、运行测试或做设备操作。审查明确不证明真机业务通过。

初轮150秒外层timeout的退出124与launcher签名告警保留；它们不能证明源码缺陷或二进制签名损坏。续接前核实原进程已终止，未重复启动仍活的审查任务。

## 构建 / 静态检查（不是业务验收）

- `go build ./internal/adapters/networkidentity`：exit 0。
- `go vet ./internal/adapters/networkidentity`：exit 0。
- `go build ./...`：exit 0。
- Mac ARM64 CLI构建、`GOOS=linux GOARCH=arm64 CGO_ENABLED=0`及`GOOS=windows GOARCH=amd64 CGO_ENABLED=0`交叉CLI构建：exit 0。
- 未新增/执行测试用例；构建本身不证明Linux/AWS真机或全量发行验收。

## Mac真实CLI（全新私有安装，无SQL历史注入）

| 实际操作 | 结果 / 范围 |
|---|---|
| 两独立新安装原生key stage/confirm/commit | 完成1100次连续新轮换及后续真实增量；每步保留双端原生回执，未知结果不重放 |
| 真实exchange/confirmed归档及v2→v10迁移 | 先后完成schema fence、收件/处置/交换/发件迁移、v9轮换、双副本分段stage/chain和v10正式绑定 |
| 单次2200行新增历史 | 跨2048缓冲边界成功；全链2204行，class counts `[0,1102,1102,0,0]`，完整capacity对账 |
| 累积32代 | 2264行，capacity generation_count=32；额外append非零退出且源checkpoint未变 |
| 32→1换代、随后追加 | 换代后2264行/1代，随后2266行/2代，历史不截断，真实运行期identity启动通过 |
| 一副本清单暂不可用 | capacity安全拒绝；恢复同一原文件后成功，文件哈希及源checkpoint不变 |
| 操作员SIGINT取消离线capacity | exit 130，源checkpoint不变；仅证明进程取消，不冒称所有库内取消/close失败路径已实测 |

## Windows真机（12-24首批）

Windows 11 `10.0.26300.0` AMD64，通过既有Windows SSH认证连接，专属Temp目录接收同源码交叉制品；本机/远端SHA256均为`283339c915c44df1aa180014b3e7e8fc7158e12210be14eecb1e5eca546609b0`。

同一Windows上的两个新私有身份原生key阶段完成，依次完成v2→v10、独立双副本绑定与真实启动，NodeID保持一致，capacity `reconciled=true`、4条exchange/confirmed历史。**这不是Windows大容量/32代验收。** 未修改正式Server、计划任务、已有身份或全局权限。

操作脚本初版的HOME只读变量、重定向读取共享模式及Start-Process ExitCode丢失均保留原错误。一个通过PowerShell预建的见证目录因owner/DACL不私有被产品拒绝；没有放宽校验或修复已有目录，而是为本任务另建用户所有、仅用户/SYSTEM、受保护DACL的新目录。双方stage回执一致后只续confirm/commit，不重放stage。

## 资源与耗时边界

五轮交替运行基线/候选的同一真实2266行离线capacity：

| 源码 | 中位wall | 五轮最大RSS |
|---|---:|---:|
| 基线，两源文件compiler overlay | 66.2ms | 52,756,480B |
| 流式候选 | 105.4ms | 53,624,832B |

缓冲编码名义载荷1,228,800B不是RSS上限。此样本候选约多39ms，不能声称性能改善。磁盘scratch、全链run、源成员固定句柄和数据库另计；最高配额/大量outbox/page场景未量化，不外推p95/p99或全局300ms通过。baseline只用两个临时源文件的Go compiler overlay，不创建/保留整棵树副本。

## 证据和剩余门禁

主工作区`.test-artifacts/remote-network-closure-20261224/`只保留日志、命令记录、哈希和回执：

- `w6-review-receipt.json`、`w6-codex-native-review-resume.log`：独立审查。
- `w6-real-operation-candidate.json`：源码及三平台二进制SHA256。
- `runtime-rotation-events.jsonl`、`runtime-batch-append-events.json`、`runtime-generation-lifecycle-events.jsonl`：真实协议和维护操作。
- `runtime-full32-capacity.json`、`runtime-repacked-capacity.json`、`runtime-after33-capacity.json`：完整链状态。
- `w6-live-failure-recovery-events.json`、`w6-real-capacity-resource-comparison.json`：拒绝/恢复/取消与实测资源。
- `w6-windows-live-operations-v5.stdout`及各失败版本stderr：真实Windows边界。

本首批记录时仍需：Windows大容量和32代、AWS当前可达入口/完整真机、receipt/outbox/disposition三类更广覆盖、资源上界/取消/写入与close失败矩阵，以及固定最终候选的跨平台回归。现有SSH记录的AWS悉尼节点连接失败；registry还存在日本节点线索，必须继续刷新，不把旧失败直接当作永久外部阻塞。

长期归档上限仍是32代/64MiB/262144行；W7必须先设计及独立评审，不能简单放大常数。RemoteFS全平台/六写者/同FD/在途mutation恢复、性能对照、24/48h与生产门禁尚未完成，不在本阶段关闭。

## 2026-12-25后续实证更新

本节补充当前结果，不抹掉12-24首批及失败原始回执。Windows和WSL的大批次、32代、正式repack及下次追加已通过；最终均2266行，五类计数`[0,1133,1133,0,0]`，其余三类仍为空。两端真实缺副本拒绝/原样恢复也已完成，checkpoint不变。三份W6源码在原审查、c2源码checkpoint和d7构建前置之间SHA256完全相同。

完整Server交叉构建另发现公共代码引用Darwin-only浏览器ID常量，已以两文件恒值移动修复并独立审查、提交和推送`d7f4e5f14`。该固定候选的八个CLI/Server制品保留clean VCS身份；Mac/Windows/WSL又各用新CLI重开同一真实历史，NodeID/checkpoint保持且reconciled。真实历史生成的原制品与新候选重开分别记录，不把它们混成一轮重新轮换。

Windows五轮容量命令采样最大working set 42,881,024B、句柄215、spool apparent 2,359,296B；WSL `wait4`最大RSS 54,218,752B，FD高水位因内核进程隐私限制未完整观察。不是最大配额/RSS上限或跨OS性能对比。旧Mac五轮基线/候选对照结论不变，不能声称性能改善。

AWS、非空receipt/outbox/disposition更广覆盖、最大配额与完整故障矩阵仍未完成；不能关闭W6/R15。Disposition归档真实24h老化未开始，不能通过时钟或SQL造旧数据。RemoteFS核心链的独立实证、退出码和watch失败计数亦保持限定边界，见[12-25记录](2026-12-25-fixed-candidate-real-closure.md)及执行台账。
