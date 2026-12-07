# K05 Windows 原子替换初始化的实机复核 · 2026-12-07

**修复 `2e5ae7c7d` 在 Windows 11 真机通过。** 原提交在正常的同级文件创建和删除期间，30 次有 10 次在 `NewAuthorityWithState` 返回 `stale_handle`。修复后同机空闲 30/30，三个独立的同级写入批次各 30/30。另有 14 项既有的 NTFS、journal 和 ACL 回归全部通过。

原 GitHub Windows job 在 `atomic_replace_windows_test.go:78` 报告相同错误，当时尚未取得目标文件的读句柄，也尚未开始替换。该次工作流的重跑被取消。[原提交的 Windows job](https://github.com/madou1217/ai_home/actions/runs/47675474385/job/146164390895)

## 同机对照

通过 AIH WebUI 的既有 `Windows - MeaDeo` SSH 连接运行，系统为 Windows 11 Pro for Workstations 10.0.26300，固定本机卷为 NTFS。基线来自完整提交 `55732c0c781968013864c6a38e120b6066fbcd17`，用 Go 1.27.4 构建。每组使用同一测试程序连续执行 `TestWindowsAtomicReplaceKeepsReadersAndBackup` 30 次。任务临时目录继承的访问主体为当前用户、SYSTEM 和 Administrators。测试使用已有的创建操作，为每轮的 `workspace` 和 `state` 设置当前用户所有者与受保护 DACL，接着创建 `target.txt`、`source.txt` 并建立原生文件访问权限。

| 二进制与目录状态 | 实际通过 | 同级文件创建并删除的对数 |
| --- | --- | --- |
| 原基线，空闲 | 30/30 | 0 |
| 同一原基线，同级写入 | 20/30 | 1031 |
| 原基线加内部错误路径，同级写入 | 23/30 | 1037 |
| 修复，空闲 | 30/30 | 0 |
| 同一修复，同级写入，三组各自独立执行 | 30/30、30/30、30/30 | 1177、1166、1215 |

后台进程仅在该轮专属的 `scratch` 目录内反复创建、删除一个 1 字节文件。原基线第 1 次失败，Go 自身的文件操作日志记录了 `baseline-busy-30\scratch\TestWindowsAtomicReplaceKeepsReadersAndBackup4238967477\001` 下的两个种子文件。10 次失败均在初始化的同一行。为了取得内部操作与路径，另编译了仅为祖先检查返回值附加 `os.PathError` 的诊断程序。它的 7 次失败全部指出 `observe state ancestor …\diagnostic-busy-30\scratch: stale_handle`。各轮的完整原始路径、操作、输出和退出码保存在本机证据中。

## 修复范围与复核

`NewAuthorityWithState` 会把 state 各层祖先的 NTFS 身份与导出工作区身份对照。读取完整元数据期间，同级目录项变化可以更新该祖先的 Change 或 Write 时间。现在只有这次祖先读取遇到 `stale_handle` 时，才在同一已打开的句柄上重取完整的 `winMeta` 观测，最多八次。其他错误立即返回，八次均不一致仍然拒绝初始化。[Windows 实现](../../internal/adapters/remotefs/authority_windows.go)

同一候选程序还完成了 14 项既有回归，包括原子替换 journal 阶段和保留备份、首次写绑定的接受与拒绝、目录刷盘的写句柄要求、NTFS ACL 身份、私有 DACL、只读属性修改后的 DACL 以及恢复判断。14/14，零跳过。`GOOS=windows GOARCH=amd64 CGO_ENABLED=0 go vet ./internal/adapters/remotefs` 使用同一候选源文件，退出 0。

正式 CLI 也在该 Windows 主机新建的工作区和独立 state 目录上完成登记。两者直接继承任务临时目录的原有权限。`aih workspace storage` 返回 `windows / native-windows / ntfs`。独立的回环 Server 使用端口 55098 和临时数据根，管理 API 登记任务 profile 后，`aih workspace enroll --native` 和 `aih workspace connect --native --no-command --approval=all` 建立连接。`aih workspace ls` 返回工作区 `wc-30fb24da606f433cc5`、Connector `cn-907783e7302fca50ac`、`online`、`mountWrite=true`。随后 `workspace revoke` 退出 0，Server 和 Connector 均已退出。回执为 `candidate-product-registration-product-66a1cf51db.json`，两端程序摘要见 `candidate-product-binaries.json`。

独立复核时，可用 `GOOS=windows GOARCH=amd64 CGO_ENABLED=0 go test -c -trimpath -o remotefs.test.exe ./internal/adapters/remotefs` 构建原提交，在测试进程的 `TMP`、`TEMP` 指定新的用户临时目录后，执行 `remotefs.test.exe -test.run=^TestWindowsAtomicReplaceKeepsReadersAndBackup$ -test.count=30 -test.v`。候选在原提交上只覆盖 `internal/adapters/remotefs/authority_windows.go` 为修复内容。基线程序 SHA-256 为 `88ddaf11f7db82df45072d309bcb6d1d4c20054d69668c8e4aacfeee1f002dc2`，候选为 `10bc8512a5b85c114dbc34135b9dff865cb4ab71b87214378a303df520f0a4c5`。两者均核对本机与 Windows 端的摘要。

本机证据目录为 `.test-artifacts/r01-r18-k05-windows-native/`。`candidate-provenance.json` 记录基线归档与候选源文件 SHA、诊断差异和 vet 结果。`baseline-busy-30.json` 与 `diagnostic-busy-30.json` 含原始失败路径，`candidate-*.json` 含逐轮输出和 14 项回归名称。本轮覆盖任务私有目录里的 NTFS 文件访问与替换。修复提交的 GitHub `go-tests` 运行显示 `cancelled`。完整 Windows CI、部署版和跨机挂载仍需各自的验收记录。[修复提交的工作流](https://github.com/madou1217/ai_home/actions/runs/47677521327)
