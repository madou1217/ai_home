# 2026-12-25 W6真实原生文件生命周期校准

**限定结论：同一次无故障原生调用的最终trace与文件生命周期已完成校准。不是关闭故障验收，也不是W6、RemoteFS或生产签收。**

## 1. 版本、范围与执行方式

- owner：Codex `01a2a883-391b-7241-8b80-a81cd6cc89d4`；主工作区 `/Users/model/projects/feature/ai_home`。
- 真实执行端：原有Windows物理机上的WSL Ubuntu；使用已经停止的私有安装 `/tmp/aih-w6-20261224.AN33Ze`，不调用三个正在运行的容量/消息任务。
- 固定产品候选：`d7f4e5f14d0b6b76cc9444d70d35f4a4549b39b8`；Linux CLI SHA256 `776bf0e66c5d9571e947a741d838fd95a281b2982a951593581c1f35f3001267`。产品源码、格式、配额与身份不变。
- 唯一被跟踪的产品命令是 `network clipboard-e2ee history-segment-authority-capacity`，另做规定的只读checkpoint/witness前后核查。没有挂载FUSE、杀daemon、注入返回值、写SQL、伪造trace或新增测试用例。
- 执行前固定home/witness/index的规范路径、revision `6895`和binding摘要；原身份目录锁对应的FD、路径与快照须一致。最终比较期间持有原目录锁；无法确认原像时保留保护，不回滚数据。
- 采集只记录文件调用元数据；`pwrite64`使用原始指针/长度格式，不记录写入buffer。操作及后续离线解析分别经过独立代码审查。

## 2. 原始执行与保留的失败

2026-12-25 **11:33:43–11:33:54 +08:00**执行一次。时间为外层SSH操作窗口，不是性能基准。

| 项目 | 实际结果 |
|---|---|
| 原生capacity命令 | exit **0**；reconciled=true；计数`[0,1133,1133,0,0]` |
| 原checkpoint | `f63d07f922a3c4109b096935ed714c831ff74880e9f548814cebbc18cf921869`，前后相同 |
| witness | 原生后置检查`state=clean`，digest同checkpoint |
| 受保护目录和文件 | 前后快照完全相同；原inode、权限、owner、成员与文件内容摘要未变 |
| 子进程与最终检查 | cleanup及时，无超时标记、无未回收句柄；最终保护下的快照比较相同；采集回执时原校准owner已不存在 |
| 验收封装 | **exit 1**；原始状态`stopped-inconclusive-calibration`保留，未改成成功 |

封装失败原因是观测工具把Go创建spool后正常的`fcntl(F_GETFL/F_SETFL)`标志操作也归类为FD复制。真实trace第155–161行给出了open、这些标志操作和unlink；原解析只报告`potential replacement/alias of tracked FD`。这是**观测分类错误，不是产品capacity失败**。

原操作不重跑；原始源码、审批记录、封装exit 1、trace和失败JSON全部保留。19份回执共 **4,566,849字节**已逐文件校验远端与本地SHA256；其中trace为 **1,115,884字节**，SHA256：

`2554c9e36c448b1b209a9c27d0c7e6c320f73f7f1b63a6b3999b9270640e2c8c`

## 3. 同一真实trace的独立离线校准

另存新的解析器，仅纠正`fcntl`分类：`F_GETFD/F_SETFD/F_GETFL/F_SETFL`不被当成分配别名；跟踪FD上的未知或复制命令继续拒绝；`F_DUPFD/F_DUPFD_CLOEXEC`仍作为分配操作核验。未放宽`close_range`、namespace切换、exec、线程/FD生命周期、未完成调用、重复FD或最终trace封存检查。

新解析器SHA256为`6e2e491b95bee9c61dc1ac37b82284fd3db5960448fdea843af0fa105a9f54f4`。独立review允许仅离线分析该原始trace后，于11:36:53 +08:00实际解析得到：

- `ready=true`、`evidence_complete=true`、`problems=[]`；原始11个spool生命周期全部可追溯。
- 其中 **7个**满足同一严格条件：exclusive open完成 → unlink完成 → 同一未关闭生命周期的**232字节**runtime记录写入成功。
- 这7个runtime生命周期均真实`close=0`。例如第2270行打开的FD13在第2276行开始合格runtime写入，第9477行成功关闭。
- 第155行开始的spool写入是144字节，不算作232字节runtime校准样本。没有把所有临时文件混算为runtime记录。
- 离线结果另存，不覆盖原始exit 1或失败JSON，不新增或改写任何trace事件。

上述证据只校准了**最终完整trace与无故障生命周期**。`live_trigger_readiness_verified=false`保持不变；没有实证实时触发延迟，也没有向产品施加关闭故障。

## 4. 同时运行的原始任务与后续门禁

11:35:22 +08:00按原PID、启动tick和命令核验：累计任务仍为PID101239，第11批归档后 **66,008/262,144行**；单代构造任务仍为PID105351，第7批后 **38,772/65,536行**。两批原生回执已分别收集，源hash核对一致；单代构造仍未完成最终repack和generation_count=1核验，不称已通过单代最高值。

下一步仍是已记录的产品runtime关闭错误集成：先完成明确实现与独立审查，再按原计划做一次真实操作。 后续12:00的一次集成在runtime spool创建前退出，未触发故障，见[关闭记录第10节](2026-12-25-native-close-cancel.md)；本节无故障校准不因此升级为关闭错误通过。当前无故障校准不代替该步骤。[旧bindfs关闭返回0、stock unionfs OS关闭返回ENOTCONN](2026-12-25-native-close-cancel.md)的两份历史结论均保持原范围。

完整W6仍欠真实runtime关闭错误、其余最高容量/资源、自然老化和AWS等证据；W7、RemoteFS全矩阵、R16、真实24/48小时R17与R18生产门禁均未由本轮关闭。仍按[顺序台账](2026-12-24-closure-execution-ledger.md)推进，不能用观测工具修正代替产品最终验收。

## 5. 证据索引

以下均相对主工作区`.test-artifacts/remote-network-closure-20261224/`；辅助脚本、trace和回执不提交：

- `w6-runtime-close-integration-20261225/calibration-candidate.json`、`calibration-approval.json`：原执行的精确源码摘要与限定操作审查。
- 同目录`calibration-transport-result.json`、`calibration-transfer-manifest.json`、`calibration-receipts/`：原封装exit 1、逐文件传输摘要、原生输出、前后快照、原trace及其owner封存证明。
- 同目录`offline-reader-candidate.json`、`offline-reader-review-receipt.json`、`offline-attribution.json`、`offline-no-fault-calibration.json`：独立的新解析器及同一真实trace的离线结果。
- `w6-maxrows-20261225/native-batch-0011-collection.json`、`w6-single-generation-20261225/native-batch-0007-collection.json`、`w6-real-wait-20261225/manual-observation-20261225T113522.json`：原长任务回执与当前进程身份。
