# 2026-12-25 W6有节奏原生消息任务：首批完成，完整规模仍运行中

**这不是2160条/方向或整体W6验收通过。** 本任务不复用此前突发任务的身份、消息ID或未决操作，也不把旧失败改写为成功。原262144行累计任务、65536行单代任务、旧Disposition自然老化及RemoteFS/后续门禁保持独立。

## 1. Owner、固定候选与批准

- owner：Codex `01a2a883-391b-7241-8b80-a81cd6cc89d4`。
- 固定产品候选：`d7f4e5f14d0b6b76cc9444d70d35f4a4549b39b8`；Mac CLI SHA256 `db8d5a52d82ee15334661bbc38a80f6093a8b55d4eaa0a59c5cd56b0cc6775b2`。只把同一已核验可执行文件复制到新私有runtime root，再次核对hash；没有复制源码树、identity或witness，也没有修改产品。
- 计划和操作分别独立审查。v1实现审查要求补齐双时钟等待、关键证据文件/父目录持久化和精确plan/制品批准绑定；修正后的v2三脚本及计划hash获得`APPROVE_OPERATION_SCOPE`后才启动。
- 实测位置为本Mac回环链，三个新私有安装A/B/Relay；不是AWS、跨主机或OS剪贴板验收。任务CA仅被本任务显式使用，未加入系统信任。配对确认为agent操作，不声称真实人工手势。

## 2. 保持完整目标，不放大配额

目标为18个顺序批次，每批每方向120条，共**每方向2160条真实送达**。每条在唯一一次enqueue调用前持久记录ID与原文本hash，再验证Relay accepted、对端认证收件成员及实际解密hash。控制器不重发未决enqueue，不自动恢复失败角色；产品内部正常发送调度没有被修改。

每批停止并join原A/B console owner后，按**实际原生expiresAt+1秒与固定monotonic deadline同时满足**的条件等待，再执行原生过期清理。保持CLI的一小时TTL、Relay每sender/recipient 128条及原4096条活动元数据上限不变。最终仍须一次A原生append形成receipt/outbox各2160条的新delta、两副本与独立witness逐条对账，以及B原生归档；当前均未执行到该终态。

## 3. 首批实际结果

控制器PID54187于08:36后启动，独立进程核对确认其命令与本任务脚本匹配。首批原生回执写入后，08:44的独立只读归算核对如下：

| 方向 | 原生accepted | 对端认证inbox | 实际read/hash匹配 |
|---|---:|---:|---:|
| A→B | 120 | 120 | 120 |
| B→A | 120 | 120 | 120 |

240个ID互不重复；不是首/中/末抽样。原生expiry减去各自已记录enqueue意图时刻为3599.003–3599.997秒。A/B原console进程已退出，只有本任务Relay角色继续；控制器记录首批下一步不得早于**2026-12-25 09:37:11 +08:00**，且还必须满足monotonic deadline。到点前没有执行prune，不是24/48h soak。

### 字节字段的原始命名问题与纠正

首批原回执中`actual_wire_bytes_per_recipient`字段实际累加的是`InboxEntry.ciphertextBytes`，每端8880字节，**不能当作完整序列化信封大小**。冻结脚本与原回执均未事后改写；单独附加口径说明。

08:45在该任务A/B均已停写且距离prune超过两分钟的窗口，只读原生`capacity-status`确认每端`inbox.bytes`与`inbox.peakSenderBytes`均为**65160字节**；前者是总量指标，上限67108864（64 MiB），后者是单sender峰值指标，上限16777216（16 MiB）；`outbox.bytes`为0，inbox/outbox各120条。各端前后原生checkpoint相同。该原生值才是本次完整序列化信封字节的依据，不是物理磁盘/RSS峰值，也不代表其余17批已经通过。

## 4. 当前未完成与证据

仍缺余下17批、各批真实到期清理、最终A新delta及两副本/witness完整对账、B归档。任何失败或未知结果都按原状态停止，不缩小2160目标或重放旧请求。runtime-close、最高配额资源、旧Disposition老化、AWS、完整W6、W7、RemoteFS全矩阵及R16/R17/R18均未由首批关闭。

证据相对primary `.test-artifacts/remote-network-closure-20261224/w6-paced-native-mail-20261225/`：

- `plan.md`、`plan-review-receipt.json`：计划与原审查hash；后续仅二进制私有复制的增补由v2操作审查一并覆盖。
- `operation-candidate.json`、`operation-v1-review.json`、`operation-v1-to-v2.patch`、`operation-candidate-v2.json`、`execution-approval.json`：原拒绝、修正、精确操作批准；不是最终业务通过。
- `live-handle.json`、`owner.lock`、`native-events.jsonl`、`run.stdout`、`run.stderr`：原控制器及逐步意图/回执；可能继续增长，不能把某个旧snapshot当终态。
- `batch-01-delivery.json`、`batch-01-independent-readback.json`：首批完整240条原生证据及另行归算；后者不是重新执行网络请求。
- `batch-01-native-serialized-capacity.json`：字节字段附加纠正、真实原生capacity及前后checkpoint。
