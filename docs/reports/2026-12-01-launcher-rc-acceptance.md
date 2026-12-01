# AI Home Launcher — Release Candidate 验收报告

日期：2026-12-01（Asia/Shanghai）

## 结论

`release/aih-launcher-rc-20261201` 已完成 Release Candidate 验收并发布。产品 tag 源码锁定在 `409f1fd6653b2d7858c3592d6a496b644f0995e1`；发布 workflow 修复提交为 `b37bdac1b1661125290340aafa0d69cc6b291844`，随后补充了 prerelease 标记逻辑提交 `7af2fd715`。GitHub Actions 六个原生任务、六目标 launcher 构建、release-check、Linux smoke 和 GitHub Release 上传全部成功；每个平台 manifest、校验和、内置 Node/npm 均已生成。

本阶段已完成公开 GitHub Release：`v1.0.17-rc.1` 已创建并标记为 prerelease，六架构发行制品、服务器兼容资产、manifest 和校验文件均已上传。发布过程没有重启或替换正在运行的生产 Server。本项目发行目标限定为 GitHub Release，不做 Microsoft Store、App Store 或其他商店发行，因此商店审核、商店专用安装包和商店公证不属于发布门槛。Windows Authenticode 与 macOS Developer ID/notarization 保留为降低 SmartScreen/Gatekeeper 首次警告的可选质量增强；GitHub 归档、校验和、Release notes 与多架构构建本身不依赖商店发行。

## RC 分支与原生六架构

- 分支：`release/aih-launcher-rc-20261201`
- 产品/发布 tag 源码：`409f1fd6653b2d7858c3592d6a496b644f0995e1`
- 发布 workflow 修复：`b37bdac1b1661125290340aafa0d69cc6b291844`
- Release 流程标记修复：`7af2fd715`
- 远端分支：[release/aih-launcher-rc-20261201](https://github.com/madou1217/ai_home/tree/release/aih-launcher-rc-20261201)
- 原生验收流水线：[GitHub Actions run 46570340785](https://github.com/madou1217/ai_home/actions/runs/46570340785)
- 最终发布流水线：[GitHub Actions run 46578268505](https://github.com/madou1217/ai_home/actions/runs/46578268505)
- GitHub Release：[AI Home v1.0.17-rc.1](https://github.com/madou1217/ai_home/releases/tag/v1.0.17-rc.1)

| 目标 | Job | 结果 |
| --- | ---: | --- |
| Linux x64 | 142379632822 | success |
| Linux ARM64 | 142379632780 | success |
| macOS Intel x64 | 142379632890 | success |
| macOS Apple Silicon ARM64 | 142379632946 | success |
| Windows x64 | 142379632940 | success |
| Windows ARM64 | 142379632583 | success |

每个任务均从该提交 checkout，并执行对应的原生生产构建、协议/生命周期检查及平台原生 UI 门禁；Windows ARM64 使用隔离交互桌面并验证恢复，macOS 同时验证进程与操作系统架构一致且没有 Rosetta 翻译，Linux 执行沙箱前置、渲染器就绪、GTK 托盘生命周期和退出清理。

## 本机 Apple Silicon 包（早期验收证据）

以下 `1.0.16-rc.1` 归档是早期本机验收证据，不是公开 `v1.0.17-rc.1` Release 的下载资产；公开资产以本报告末尾的 GitHub Release 为准。

- 归档：`aih-1.0.16-rc.1-darwin-arm64.tar.gz`
- SHA-256：`cfc408e24165c25f63afccc6ac469975b196428c89440ecc61400f916e2cbfbc`
- 文件大小：140,265,773 bytes
- manifest：`aih-1.0.16-rc.1-manifest.json`
- manifest `source_sha`：`e8aca6f189133a701c849913d56726727cd05380`
- 内置 Node：`22.21.0`
- 内置 npm：`10.9.4`

归档内包含 `runtime/bin/node`、`runtime/bin/npm`、`runtime/lib/node_modules/npm/bin/npm-cli.js`、原生 `aih-go`、`aih-server` 以及 macOS 桌面 bundle。归档的 `.sha256` 文件与实际 SHA-256 完全一致。

## 冒烟结果

使用候选归档执行：

```bash
node scripts/package/smoke.js \
  --artifact dist/release-rc1-final4/aih-1.0.16-rc.1-darwin-arm64.tar.gz \
  --timeout-ms 60000
```

结果：

- CLI 在 `PATH=/usr/bin:/bin`、无系统 Node 的环境下启动成功
- WebUI 从归档内提供服务，3 个资源请求均为 200
- 网关使用归档内置 runtime 启动成功
- 最终结果：`[smoke] PASS`

## 全量 Go 测试

在产品/验收提交 `e8aca6f189133a701c849913d56726727cd05380` 上执行：

```bash
go test ./...
```

结果：`GO_TEST_ALL_EXIT=0`。其中 egress 直连出口断言已显式绕过宿主机注入的环境代理，插件路由与异步 `pricing_apply` 审计断言已按当前正式契约验证；没有遗留失败测试。

## 本轮修复

发行打包器原先默认沿用宿主机 Node 版本；在本机宿主为 Node 26、项目契约为 `>=22 <23` 时，首次构建发现 host runtime 缺少 npm，可能生成不完整或引擎不匹配的包。本轮已修复：

1. 默认发行 runtime 固定为项目锁定的 Node `22.21.0`，仍可通过 `--node-version` 或 `AIH_PKG_NODE_VERSION` 显式覆盖。
2. 同平台构建时，生产依赖安装使用将被打进包内的同一 Node 22 npm；跨平台构建继续使用 CI 的宿主 Node 22。
3. 若 runtime 缺少 npm，打包器继续拒绝产出，不允许静默生成残缺发行包。

## GitHub Release 已闭环

本项目只通过 GitHub Release 分发，不做 Microsoft Store、App Store 或其他商店发行。最终公开候选为 [`AI Home v1.0.17-rc.1`](https://github.com/madou1217/ai_home/releases/tag/v1.0.17-rc.1)，状态为 prerelease，Release 页面共 35 个资产（六目标 launcher 包、服务器兼容资产、manifest 与 `.sha256` sidecar）。

- 发布 workflow：[run 46578268505](https://github.com/madou1217/ai_home/actions/runs/46578268505)，结论 `success`
- 以该 tag 的干净 worktree、发布内置 Node `22.21.0` 和锁定根依赖执行 `go test -p=1 ./...`，结果 `go_test_exit=0`
- tag：`v1.0.17-rc.1`，产品源提交：`409f1fd6653b2d7858c3592d6a496b644f0995e1`
- Linux ARM64 的真实 WebKit/Bubblewrap/AppArmor 前置已在发布 workflow 中调用生产 `EnsureLauncherSandbox` 入口；此前的 `dbus-proxy` 崩溃已复现、修复并在重跑中通过。
- 17 个 `.sha256` sidecar 已与 GitHub API 对应资产 digest 逐项核对；manifest 的六个目标、每个 artifact hash、版本和 source commit 均已核对。
- Release notes 已写入 GitHub-only 分发说明、校验方式、平台清单和可选签名提示。

Windows Authenticode、macOS Developer ID/notarization 仍可作为降低 SmartScreen/Gatekeeper 首次警告的后续增强，但不属于本 GitHub Release 的发行门槛。
