# RemoteFS 断线恢复与租约退休

2026-12-03 · R04 / R17 · [PR #17](https://github.com/madou1217/ai_home/pull/17)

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


## 实体 Linux 内核 FUSE 验收（2026-12-03）

- 设备：实体 MacBookPro12,1，Ubuntu 26.04.1 LTS，Linux 7.0.0-28-generic x86_64；/dev/fuse 存在，fusermount3 可用。
- 使用已保存且已验证 host key 的 AIH SSH 连接传输并执行 Linux AMD64 测试二进制；没有复制 SSH 私钥。
- Linux AMD64 交叉编译、目标包 go vet 通过；完整 remotefsmount 测试包在实体 MacBook 上执行，所有测试通过，包括 opt-in 的真实内核 FUSE 挂载测试。
- FUSE 测试实际经过目录读取、lookup、open、fstat、分段 positional read、release；读取内容一致；写入被内核拒绝并返回 EROFS。
- **范围边界：** FUSE 测试使用内存 fake Client，验证 Linux 内核与 FUSE 适配层，不是 AWS ↔ MacBook 的真实 Workspace Connector 数据面验收。当前生产 Mount 仍为只读；MountExperimentalWritable 是实验入口，未注册为生产挂载路径。

复现命令（Linux 主机）：

```sh
CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go test -c -o remotefsmount.test ./internal/adapters/remotefsmount
AIH_TEST_FUSE_MOUNT=1 ./remotefsmount.test -test.v
```

- 测试二进制 SHA-256：310f4e4bfdcc320da47ab4d22dfce29871afedf428f6f2a83ba766552bc84ff6
- 实体 MacBook 完整测试日志 SHA-256：a6970fdfba65d0f05d5008970fad3c0ce1257208d808f6648c9dd468827eec4c
- AWS Linux ARM64 完整测试包（FUSE opt-in 未开启，故该单测按预期 SKIP）测试二进制 SHA-256：14492410326dafe04e0d68aaf222f07b70270e4725670a248702e6d0642174de
- AWS Linux ARM64 完整测试日志 SHA-256：3fe857019187bd2cac266a9d5f97b9d65ecf4d031dfe4f64e0ec02abf4b7bbf5

## 尚未通过的验收

- AWS ↔ 实体 MacBook 的真实 Workspace Connector/FUSE 数据面，以及活跃 FUSE 文件句柄在断线/恢复期间继续读取。
- 生产可写 FUSE 挂载尚未启用；实验写平面尚需安全审查、生产授权和真实写入验收。
- 断线期间关闭租约、远端退休确认和不确定写入恢复的真实故障注入。
- Hub 重启、掉电、Windows/WSL2 权威端及长时间稳定性。

真实端到端验收尚未完成；不把 Linux 主机执行的模拟传输测试称为跨设备真实挂载验证。


## 2026-12-04 AWS ARM64 实体 FUSE 复验

- 在 AWS Ubuntu ARM64 上对原 PR #17 精确提交 `798feeb2820111a27a6abe84d0dbd1dfa9ed0a9f`（该代码原样进入 PR #22）的隔离检出执行：`AIH_TEST_FUSE_MOUNT=1 go test -count=1 -timeout=5m -v ./internal/adapters/remotefsmount`，PASS（1.860 秒）。
- `TestReadOnlyFUSEMountRoundTrip` 实际通过 Linux `/dev/fuse` 内核边界：目录枚举、文件读取、只读写入返回 `EROFS` 均通过。
- `go vet ./internal/adapters/remotefsmount` PASS。
- 测试仍使用内存 fake Connector client；证明 AWS ARM64 内核/FUSE 适配器，不证明 AWS↔Mac 的真实 Workspace Connector 数据面。
- 测试在隔离临时检出中执行；测试结束后已删除临时检出和日志，未留下 FUSE 挂载或测试服务。


## 合并记录

- RemoteFS lease identity recovery 与 Linux FUSE 只读内核集成测试已通过 [PR #22](https://github.com/madou1217/ai_home/pull/22) 合并到主分支。
- 合并提交：`3663705381d6eff7716fc53973723c5c5db51287`。
- 合并不代表生产可写 FUSE、真实跨设备 Connector/FUSE 故障恢复或 Windows/WSL 权威端已完成；这些门禁继续保持开放。



## 2026-12-04 终止性错误的租约回收确认

- 发现旧行为在 `failTerminal` / `acquire` + `CodeStaleHandle` 或永久性错误路径中提前清空已确认的 Lease ID，并尝试在错误处理路径中回收；这样可能使最终挂载关闭路径拿不到 Lease ID，也可能丢失明确的回收失败结果。
- 修复后，终止性错误只停止该挂载并保留最后一次已确认的 Lease ID；唯一的挂载所有者在 `Close` 中执行有界退休 RPC。回收成功才确认关闭；回收失败返回给调用方，不把传输层成功或错误路径提前返回视为退休确认。
- 新增 `TestTerminalFailureDefersLeaseRetirementToManagedClose`，分别验证成功回收和回收回执失败；要求终止错误阶段不提前发出关闭 RPC，所有者关闭阶段只发出一次，并准确返回失败。
- AWS Ubuntu ARM64（`go1.27.3 linux/arm64`）：`go test -count=1 -timeout=5m ./internal/adapters/remotefsmount` PASS；`go test -race -count=1 -timeout=5m ./internal/adapters/remotefsmount` PASS；`go vet ./internal/adapters/remotefsmount` PASS；`AIH_TEST_FUSE_MOUNT=1 go test -count=1 -timeout=5m -run TestReadOnlyFUSEMountRoundTrip -v ./internal/adapters/remotefsmount` PASS。
- 测试在 AWS 临时检出中运行，结束后临时目录已删除；没有修改生产服务、生产挂载、网络规则或安全组。
- 代码分支：`fix/remotefs-lease-retirement-visibility-20261204`；实现提交 `9e282020`、回归测试提交 `ef45d1e7`，已通过 [PR #25](https://github.com/madou1217/ai_home/pull/25) 合并。最终验证 head：`c372f19362ab3f1b7152d5c0f5a6496fbe5d604e`。真实跨设备 Connector/FUSE 断线期间的回收故障注入仍未完成。


## PR #25 合并记录

- 合并提交：`3bc6ea0ec9590d9df9c45492641c69b778af8d12`。
- 合并后保留的边界：已证明终止性错误后由挂载所有者保留并回收租约、回收失败可被调用方观察；尚未证明 AWS↔Mac 真实 Connector/FUSE 断线期间的端到端退休确认，也未启用生产可写挂载。
