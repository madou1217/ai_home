# Scheduled Task capability V1 — 2026-12-01 验收

基线：origin/main 3adfc9b4d。独立 worktree 开发和测试，未修改共享工作区或现有服务。

## 原生运行矩阵

| 平台 | Node | 真实 IPC | 执行结果 |
|---|---|---|---|
| macOS arm64 | 26.13.1 | Unix socket | PASS，含 Go race detector |
| Windows amd64 | 22.22.2 | Windows named pipe | PASS |
| Debian WSL2 linux/amd64 | 24.12.0 | Unix socket | PASS |

Windows、Linux 使用当前源码交叉构建的 Go 原生测试二进制，在对应系统中实际运行；没有以交叉编译代替执行。两端使用同一套 Plugin Host JS 与示例插件，隔离的临时状态目录，不使用生产插件配置。

测试资产：
- `internal/runtime/pluginhost/scheduled_task_test.go`：真实 Node Host 生命周期、动态发现、管理 HTTP 授权和列表、参数校验、脚本子进程、停用/恢复、无效候选拒绝、重建宿主与调度器、到期触发、暂停、超时/异常/结果校验、超时恢复、贡献身份绑定。
- `internal/runtime/scheduledtasks/plugin_test.go`：runId 与历史记录关联、同任务防重入、同事件同参数防重入。
- 原有 scheduledtasks、pluginhost、webuischeduledtasksapi、pluginartifact 全包测试和 aihserver 相关装配测试均通过（macOS）；Windows/Linux 同时运行原有 scheduledtasks 测试。
- Go/Node 生成契约一致，Server/CLI macOS 构建、Windows/Linux amd64 交叉构建、WebUI 生产构建通过。
- macOS 上真实 CLI `plugin validate ... --load` 成功，`plugin pack` 成功，生成 3 文件的 unsigned 示例制品，SHA-256 d1c0664e009367bed57a9e4e9d77beca21e852c248ccdc3af3998f285b4bf673。

## 可重复运行

在已安装仓库 Node 运行时依赖的 Windows、macOS、Linux 环境执行：

```sh
node scripts/generate-plugin-contract.js --check
go test -count=1 -v ./internal/runtime/pluginhost -run '^TestScheduledTask'
go test -count=1 -v ./internal/runtime/scheduledtasks
go test -count=1 ./internal/transport/http/webuischeduledtasksapi ./internal/adapters/pluginartifact
```

证据保存在独立工作区的 `.test-artifacts/scheduled-task/`：
`native-mac-race.log`、`native-windows.log`、`native-linux.log`、`package-validate.log`、`package-pack.log`、`web-build.log`。

边界：本轮真实运行验证通过 Runtime.Publish 装载测试插件，未对生产 Server 进行安装、部署或重启；上一轮完整 CLI 安装/启停的独立服务验收调用仍需工具审批。未进行三平台浏览器 GUI 逐项点击验收，WebUI 已通过生产构建且管理 HTTP 发现和执行已通过测试。
