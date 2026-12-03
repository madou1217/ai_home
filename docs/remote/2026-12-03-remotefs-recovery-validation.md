# RemoteFS 断线恢复与租约退休

2026-12-03 · R04 / R17 · [PR #16](https://github.com/madou1217/ai_home/pull/16)

## 用户需要知道什么

- 短时断线后，读取和查询类操作可在有限恢复预算内重试；租约身份和目录身份仍需校验。
- 不确定是否已经写入的操作不会直接重放；保留原有 journal/outcome 对账边界。
- 关闭工作区时必须请求已知远端租约退休。未得到确认不得把它当成已确认关闭。
- 本次是恢复代码的阶段交付，不代表真实跨机断线、写入恢复或长时运行全部通过。

## 恢复流程（示意图）

```mermaid
flowchart TD
  A[读取请求发生断线] --> B[保留 Lease ID 和 Request ID]
  B --> C{恢复还是关闭}
  C -->|恢复| D[重验租约及目录身份]
  D --> E[必要时重新绑定旧文件句柄]
  E --> F[读取并返回数据]
  C -->|关闭| G[请求租约退休]
  G --> H{已获确认?}
  H -->|是| I[确认关闭]
  H -->|否| J[报告未确认]
```

## 工程变更

`88ab90b0` 保留已确认租约 ID，避免断线恢复途中卸载时因本地 ID 已清空而跳过关闭请求。重验成功才更新 ID；权威端明确报告过期后才放弃该 ID。仅对已定义为只读/幂等的操作进行传输失败重试。

## 已执行的验证

| 环境与命令 | 结果 |
|---|---|
| Mac mini：Linux ARM64 `go vet` 与 `go test -c` | 通过 |
| AWS Linux ARM64：执行重新构建的 `remotefsmount` 测试二进制 | 退出码 0 |
| 三类错误 `workspace_offline`、`connector_disconnected`、`request_timeout` | 三项均通过，每项约 0.60 秒 |
| 旧文件句柄重新绑定及实际返回字节检查 | 通过 |
| 不确定 open/write 不重放、既有 ACL/替换策略回归 | 通过 |
| 上一版本 AWS 五包 race 和 vet | 通过；不是最新修复的 race 结论 |

最新日志（Mac mini 独立 worktree）：`.test-artifacts/recovery-20261203/aws-lease-revalidation.log`，SHA-256 `54ee5c788dd00ec3610946958bd953099bd31e44419e1e2437d5ee8f3cf673db`。

## 尚未通过的验收

- 物理设备之间的活跃 FUSE 文件句柄在断线/恢复期间继续读取。
- 断线期间关闭租约、远端退休确认和不确定写入恢复的真实故障注入。
- Hub 重启、掉电、Windows/WSL2 权威端及长时间稳定性。

真实端到端验收尚未完成；不把 Linux 主机执行的模拟传输测试称为跨设备真实挂载验证。
