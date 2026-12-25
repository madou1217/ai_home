# 2026-12-25 Windows 32代容量专项：原始终态已收集，旧查询接口假设失败

**这不是Windows容量拒绝或repack验收通过。** 第3、4节保留15:48断连时的未知状态；16:07连接恢复后，已读到原15:48:39终态并在16:08:48收集完整原始回执。原任务因`op-0377`的旧catalog查询返回`clipboard_metadata_archive_invalid`停止，实际尚未执行满额append或repack。源码与独立复核支持这是操作方案的接口适用范围假设错误，不能说成已证明的数据损坏。原35次轮换和31次append保留，不得重跑整项操作。

## 1. 有限范围

固定d7候选`d7f4e5f14d0b6b76cc9444d70d35f4a4549b39b8`，Windows amd64制品SHA256 `28f1b08ab03e063663ee558022e6c073280124d05fa4c7ad12874ab9fa8e931e`。仅使用新私有目录`C:\Users\madou\AppData\Local\Temp\aih-w6-generation-cap-20261225`及两个新身份；未授权使用旧Windows身份、WSL历史、生产服务或部署。

目标是原生构建32个归档代，在有效新增历史下验证一次满额拒绝及受保护图像不变，再32→1重打包，并将同一个退役pending exchange/confirmed增量追加为最终2代、counts `[0,34,34,0,0]`、原NodeID、clean witness。此目标尚未取得最终回执，不替代最大行数/字节/资源、AWS、RemoteFS或完整W6验收。

## 2. 修订与执行前审查

v2的四项阻断真实保留：原800文件上限不能容纳394次原生调用的788个stdout/stderr及其他证据；pending查询未分别验证两个kind；Resume前缺少截止复查；采集端未逐项绑定inventory且未拒绝重复名称。

v3仅修复真实操作器和证据采集，不修改产品源码、格式、算法或容量配额：

- 操作器/采集端一致最多1024个不同证据成员，仍限制单件2MiB、总计16MiB。
- pending结果要求恰好一个exchange和一个confirmed，summary按已验证kind集合计算。
- durable start登记后、恢复挂起进程之前再次检查操作/所有活跃子进程时限与输出界限。
- 本地采集逐件验证manifest与transport的名称、长度和SHA256，拒绝大小写重复名称；核对总字节，全部payload有效后才创建本地receipt目录。

独立reviewer_subagent于15:39:17给出`APPROVE_WINDOWS_GENERATION_CAP`，仅授权上述固定字节的一次性操作，不代表实际运行通过。

## 3. 实际发生的前置和中断

| 时间（+08:00） | 已取得的原始事实 |
|---|---|
| 15:42:33 | prepare退出0，创建新的task私有目录 |
| 15:42:39 | reviewed文件及批准记录上传退出0 |
| 15:42:42 | verify-upload退出0，原生PowerShell ParseFile及helper编译通过，明确nativeOperationsStarted=false |
| 15:43:06 | 只读观察owner PID451640存活，已进入fill-32-generations，记录到op-0062 native-complete事件 |
| 15:46:33 | 只读观察同owner PID451640仍存活，最近为op-0291 native-start、fill-32-generations；本次记录未采集terminal、summary、failure或retained-owner的存在性 |
| 15:48:25 | execute通道退出255；stdout为空，stderr记录远端关闭连接；此时业务终态未知 |
| 15:53:11 | 恢复连接的只读观察在SSH banner exchange阶段超时，exit255、stdout为空，未派发产品操作；未取得新的远端进程或业务终态证据，状态仍未知 |

另有一次执行前辅助的stdin式PowerShell解析观察超时，其专属解析进程PID488952经命令哈希及创建时间精确核对后已单独回收。它没有上传或执行产品脚本，也不替代随后成功的ParseFile前置；该超时与清理证据保留。

## 4. 重连后的唯一合理下一步

先以只读方式检查原私有目录中的owner、terminal、summary、failure、retained-owner、events及inventory，结合原PID及创建身份核对真实进程。若已完成，收集原始字节并独立验收；若尚在运行，只观察同一owner；若失败/状态不明，保留旧身份和全部记录，单独审查接续方案。不得因SSH或平台连接丢失而假定事务未执行、假定owner已结束、重跑原操作或删除目录。

证据根为primary `.test-artifacts/remote-network-closure-20261224/w6-windows-generation-cap-20261225/`：`operation-candidate-v3.json`、`review-v3.json`、`approval.json`、`prepare-transport.json`、`upload-transport.json`、`verify-upload-transport.json`、`verify-upload.stdout`、`live-observation-*.json`、`execute-transport.json`、`execute.stderr`及`post-disconnect-observation.json`。它们只证明各自上述边界；原始证据不入Git。

## 5. 16:07连接恢复后的原始终态及独立归因

- 原terminal为15:48:39 +08:00、`success=false`、`ownedJobsQuiescent=true`；16:08:48收集时原owner PID451640不存在。原15:48:25传输退出在前，不能将两者混作同一时刻或同一种错误。
- inventory内762件文件逐件长度/SHA256与transport一致，共496314字节；inventory本身另176673字节，总计672987字节。377个native-start与377个native-complete按label/参数/PID/输出匹配，前376个exit0，op377 exit1。
- 35次真实轮换、31次authority append已完成。最后一次成功的原生capacity（`op-0376.stdout`，不是rotation35前的`full32-capacity.json`）证明32代、66行、counts `[0,33,33,0,0]`，17112归档数据字节。绑定为291/`33bb02cadf75a1a522d1d32d81620fcde92dc924f4e9207ffaadf2bf4f064b3d`。
- 原操作最后确认的checkpoint是`b1bf0d10e7750f83612b78448506607e6d7e28919117dfcb588fc39fdcfdbe17`；任何接续前仍须重新核验原身份、当前状态及该锚点。待归档的是rotation34 ID `605c690830708119096ec8a914bf2ef5`，当前replacement35 ID `de1e487ddd08b532aef0c9b96a312221`。

失败命令为`history-segment-lookup <segments-a> 291 exchange <peer> <retired-id> confirmed <peer> <retired-id>`。固定d7源码中，`runClipboardMetadataLookup`调用`LookupHistorySegments`，后者先`findArchive(rev)`；`findArchive`只在`metadata_archive_catalog`登记项中寻找revision，而v10的append revision由独立witness authority head承诺，不登记为旧catalog快照。原生capacity走当前authority head/实际副本验证路径，因此可以成功而该旧接口失败。类似边界此前已记录在[五类历史记录第42–46行附近](2026-12-25-five-history-natural-expiry.md#查询接口假设失败先停再只读核验)。

这也是v3方案和执行前审查漏掉的接口范围问题。不得改查一个旧revision来假装验证当前数据，不补造catalog、不修改产品API，也不省略同一pending delta证明来掩盖它。这里没有失败调用的函数级trace，归因依据是原始调用/输出和冻结源码，不冒称已跟踪内部执行。

## 6. 尚未执行的新接续方案

新候选只允许在原A/B安装和原状态上完成剩余步骤：当前checkpoint/schema/capacity/witness复核；只读完整pending字段与current/stage/commit引用复核；native capacity加独立witness锚定的双副本完整规范行验证；一次真实full32 append拒绝及前后受保护字节/fileID/ACL不变；repack32→1后再次证明旧行及未消费pending不变；追加原pending一次后验证2代、`[0,34,34,0,0]`、原NodeID及clean witness。

新的只读Windows helper与接续脚本放在primary `.test-artifacts/remote-network-closure-20261224/w6-windows-generation-resume-20261225/`，当前仅完成编译/候选准备，独立审查已提出7项修订要求，尚未获执行批准；未上传、未执行。旧失败及全部旧回执保持原样，新的helper不冒称旧native point lookup通过，整个W6仍未签收。

原始终态与只读诊断新增索引：`native-receipts/`、`collection-result.json`、`offline-recheck-20261225T160712.json`、`v10-readonly-head-diagnostic.json`、`v10-readonly-pending-diagnostic-v2.json`。最初的pending诊断因B的旧schema没有`exchange_authority`列而停止，失败文件另保留；没有写库。

## 7. 16:53原状态接续：业务限定结果已独立签收，汇总封装仍失败

v4按独立审查的7项要求修订后取得一次接续批准，未改固定产品。首次prepare仅因Windows命令行长度超过限制而失败，后续只读确认capsule与source lock均未创建；launcher-v2去掉重复内嵌claim并加长度门禁，经补充独立批准后才再次prepare。原失败输出不覆盖。

接续使用原A/B身份与原checkpoint，在`resume-v1`独占capsule持有原root共享锁，**未执行任何新轮换、bootstrap或配对**。实际落地的原生/helper回执如下（不是对最终汇总字段的信任）：

| 阶段 | 原生与只读证明 | 行数 / 归档代数 |
|---|---|---|
| before | 原checkpoint `b1bf0d…be17`；独立witness锚定双副本66条历史，原pending2行仍在live元数据 | 66 / 32 |
| after-refusal | 原生op0008退出1、`clipboard_history_segments_invalid`；checkpoint、131份受保护文件记录及Windows前后内容/fileID/ACL快照均不变 | 66 / 32 |
| after-repack | 原生repack退出0；全部旧历史规范行不变，pending2行未消费，B数据库原像未变 | 66 / 1 |
| after-append | 只追加原pending两行，旧历史不变；A live pending为0，A/B原current/stage/commit引用不变 | 68 / 2 |

四阶段的helper前后均有原生capacity，checkpoint、binding、counts、唯一generation_count/cumulative_rows指标一致。最终counts `[0,34,34,0,0]`，原A NodeID不变；最后原生witness为clean，checkpoint `3c7dd0069e0361cfd802765a4a5b4de36b314a734e4781514e78b14854b540dd`。

**封装仍是失败终态。** 业务检查之后构建summary时，`noRotationsOrBootstrap=true`漏写PowerShell的`$`，导致“`The term 'true' is not recognized`”；`terminal.success=false`、进程exit1与失败文件全部保留，不回写成成功，不重跑任何已提交业务。此次30个native/helper调用中，只有预期满额拒绝为exit1，另外29个exit0；失败发生于最终summary构造而非这些调用。

已批准的只读collector随后收集83件文件，共727709字节；inventory本身另20089字节。收集时owner PID32324不存在，terminal记录ownedJobsQuiescent=true。16:57:57的独立复核给出`APPROVE_WINDOWS_ORIGINAL_GENERATION_CAP_RESULT_ONLY`：仅签收上述三个业务结果，汇总封装仍失败，完整W6未签收。复核另按冻结d7规范核对原始行、manifest及authority承诺，不依赖失败的summary。

证据位于`.test-artifacts/remote-network-closure-20261224/w6-windows-generation-resume-20261225/`：`candidate-v4.json`、`review-v4.json`、`launcher-v2-review.json`、`prepare-v2-transport.json`、`execute-v2-transport.json`、`collection-result.json`、`native-receipts/{events.jsonl,proof-*.json,cap-*.json,before-overflow-snapshot.json,after-overflow-snapshot.json,overflow-attempt.json,terminal.json,failure.json}`。`owner-business-result-audit.json`仅为owner对已有证据的逐项核对，非独立签收；独立签收原文为同目录`independent-result-review-20261225.json`（SHA256 `017f6a4d9cdb28a36008b0bb5e0f3cee76fed1d9326532bbdf19bde813944a52`）。原terminal/transport/failure均未改写。
