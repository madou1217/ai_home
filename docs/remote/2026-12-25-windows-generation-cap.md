# 2026-12-25 Windows 32代容量专项：执行通道中断，最终结果待取证

**这不是Windows专项通过或产品失败结论。** 固定候选已通过执行前独立审查和Windows原生语法/辅助模块编译前置，并实际进入原生业务调用；15:48:25 SSH返回255，原始错误为`Connection to www.desired.cn closed by remote host.`。随后连接被标为offline。尚无本地采集的最终terminal、summary、inventory或受保护前后像，因此不能判定最终业务结果，也不能证明远端owner/子进程已回收。不得重新启动或重放。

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
