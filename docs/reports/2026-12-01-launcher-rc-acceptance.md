# AI Home Launcher — Release Candidate 验收报告

日期：2026-12-01（Asia/Shanghai）

## 结论

`release/aih-launcher-rc-20261201` 已完成一次不发布的 Release Candidate 验收。产品、打包和六架构原生验收锁定在提交 `e8aca6f189133a701c849913d56726727cd05380`；随后仅追加了验收报告文档提交 `4ace17dcf`。GitHub Actions 六个原生任务全部成功；本机 Apple Silicon 候选包使用产品提交重新生成，manifest、校验和、内置 Node/npm、无系统 Node 冒烟及全量 Go 测试全部通过。

本阶段没有创建公开 tag 或 GitHub Release，也没有重启或替换正在运行的生产 Server。本项目发行目标限定为 GitHub Release，不做 Microsoft Store、App Store 或其他商店发行，因此商店审核、商店专用安装包和商店公证不属于发布门槛。Windows Authenticode 与 macOS Developer ID/notarization 保留为降低 SmartScreen/Gatekeeper 首次警告的可选质量增强；GitHub 归档、校验和、Release notes 与多架构构建本身不依赖商店发行。

## RC 分支与原生六架构

- 分支：`release/aih-launcher-rc-20261201`
- 产品/验收提交：`e8aca6f189133a701c849913d56726727cd05380`
- 报告文档提交：`4ace17dcf`
- 远端分支：[release/aih-launcher-rc-20261201](https://github.com/madou1217/ai_home/tree/release/aih-launcher-rc-20261201)
- 验收流水线：[GitHub Actions run 46570340785](https://github.com/madou1217/ai_home/actions/runs/46570340785)

| 目标 | Job | 结果 |
| --- | ---: | --- |
| Linux x64 | 142379632822 | success |
| Linux ARM64 | 142379632780 | success |
| macOS Intel x64 | 142379632890 | success |
| macOS Apple Silicon ARM64 | 142379632946 | success |
| Windows x64 | 142379632940 | success |
| Windows ARM64 | 142379632583 | success |

每个任务均从该提交 checkout，并执行对应的原生生产构建、协议/生命周期检查及平台原生 UI 门禁；Windows ARM64 使用隔离交互桌面并验证恢复，macOS 同时验证进程与操作系统架构一致且没有 Rosetta 翻译，Linux 执行沙箱前置、渲染器就绪、GTK 托盘生命周期和退出清理。

## 本机 Apple Silicon 包

候选版本标识为 `1.0.16-rc.1`，仅用于内部 RC，不作为正式版本号提交。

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

## GitHub Release 剩余事项

本项目只通过 GitHub Release 分发，不做 Microsoft Store、App Store 或其他商店发行。当前代码、构建和六架构验收已经完成，剩余发布动作是：

1. 将版本提升为 `1.0.17-rc.1`，同步 `package.json` 与 `web/package.json`，让版本号与 GitHub tag 严格一致。
2. 在干净提交上创建匹配的 `v1.0.17-rc.1` tag。现有 `release-artifacts.yml` 会按 tag 构建 Linux、macOS、Windows 全部目标，执行 artifact checksum 校验，并自动附加到 GitHub Release。
3. Release notes 中发布各平台归档、`.sha256` 文件、运行要求、Windows/macOS 首次启动提示和升级/回滚说明。
4. Windows Authenticode、macOS Developer ID/notarization 可以作为后续降低首次启动警告的增强，不再作为 GitHub Release 的硬阻塞。
