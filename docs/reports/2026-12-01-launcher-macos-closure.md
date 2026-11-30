# macOS Launcher 托盘闭环验收（2026-12-01）

## 结论与验收对象

截至第三轮原生 CI，集成候选 `26336046a09d8dbbdb5564ddd562430e5d063d6f` 已在 macOS Intel x64 与 ARM64 runner 上完成完整生产 helper 构建、无外部 PATH 的协议就绪校验和真实 AppKit 窗口验收，两个 job 均为 `completed / success`。第二轮修复候选 `1221e540…` 的双架构通过记录也完整保留。第一轮 Intel 实际暴露的 Swift 类型推导兼容性缺陷已经修复，并连续两轮在原生运行中验证通过。

本报告严格区分三个对象：先前仅更新本机 helper 的生产兼容部署、集成之前的本机发行包构建、保留 origin V15 功能的新集成分支 CI 候选。它们的源码基线、plist/版本标识及二进制哈希不同。CI 通过不表示已将 CI 候选部署到当前生产 Server；下文生产 PID 只记录该次实际部署与回归时的观察值。

本机混合 DPI 验收使用一台物理 1x 屏和一个临时 WindowServer 2x 虚拟屏。两个 CI runner 各为单屏 1x；原生 CPU 架构覆盖与 Retina / 多屏覆盖分别记录，不混用结论。

## 本轮发现与修复

上一版只监视外部左右鼠标点击，原生非激活面板在没有鼠标点击的窗口/应用焦点切换后仍保持可见。在生产 helper PID 15858 上用独立原生 probe 窗口复现，证据为 `.test-artifacts/launcher-porcelain/vm/macos-focus-before.log`：`FAIL live focus did not dismiss panel`。

`native/launcher/LauncherPanelViews.swift` 的 LauncherTrayPopover 补上窗口失去 key、其他应用激活、Space/会话/显示参数变化及屏幕休眠的关闭监听；关闭时先移除观察者，再隐藏窗口，避免递归和监听残留。左右及中键外点均纳入监听，补 Tab/Shift-Tab 导航。呈现逻辑提为 `present(anchor:screen:)`，托盘点击适配器与实际原生验收使用同一实现，未引入另一个模拟菜单。

生产完整回归另发现一个组件测试覆盖不到的集成问题：`native/translation/main.swift` 的通用 Escape 监控先消费键盘事件，托盘自身 `keyDown` 收不到。真实进程定向键盘事件和经全局 AX 确认焦点后的 HID 事件都复现了这一问题，日志保留。新增 `launcherTray.handleEscape()` 并把它放到通用 Escape 分发第一项，仅在托盘可见且持有 key 时处理；不影响其他面板的输入规则。

`internal/runtime/desktopbuild/mac.go` 的 Swift 完整编译超时由 2 分钟延长到 5 分钟；本轮实际并行负载曾触发 2 分钟截止，日志 `macos-focus-build.log`。后续完整构建成功，不能把该超时误记为源码编译通过。

## 本机真实原生验收

固定入口：

```sh
bash scripts/package/launcher-acceptance/macos/run.sh .test-artifacts/launcher-ci
```

该脚本运行时提取生产 Swift 类，编译并显示真实 NSPanel，不使用 mock。它不申请新的辅助功能/录屏权限，不向全局桌面发送键盘输入；快捷键事件仅发送到自己的 AppKit 进程。录屏授权可用时保存真实窗口截图，否则仅保存明确标记的原生 backing 图像。

本机 ARM64 的结果：

| 场景 | 结果与证据 |
| --- | --- |
| 1x 主屏四角定位 | 四角窗口均完整位于可用屏幕内，260×184pt |
| 2x 副屏四角定位 | 四角完整可见，负坐标侧屏归属正确 |
| 混合缩放 | 1x 为260×184像素；2x为520×368像素；逻辑尺寸一致 |
| Escape | 实际原生事件关闭窗口 |
| 失去 key 窗口 | 激活本进程另一原生窗口后关闭 |
| Enter | 打开回调一次并关闭 |
| Tab / Shift-Tab + Enter | 正向/反向导航到退出项，回调次数与动作一致 |

主要日志与截图在 `.test-artifacts/launcher-porcelain/vm/macos-native-two-screen/`：`native-appkit.log`、`native-appkit-screens.json`、`screen-0-top-right-window.png`、`screen-1-top-right-window.png`。2x截图已目视检查，文字、图标、快捷键、圆角均完整清晰。

### 多屏环境与恢复

原有物理屏只有 PHL 272M8，1920×1080，backingScaleFactor=1。验收时用进程生命周期限定的 WindowServer 虚拟屏增加 1280×720pt / 2560×1440px / 2x 副屏，屏幕框为 `(-1280,360,1280,720)`。仅该临时进程持有显示器，不安装驱动、不改变持久显示设置。结束后自动释放，`macos-screen-restored.log` 确认仅剩原有主屏且几何未变；`macos-two-display-lifecycle.log` 记录创建和回收。

这是实际 WindowServer 的多屏/混合 DPI 原生窗口验收。当前用户配置在虚拟副屏上没有菜单栏，副屏呈现通过同一生产函数调用；**不声称已点击物理第二台显示器上的托盘图标**。主屏完整托盘点击路径另由生产 helper 回归覆盖。

## 本机生产兼容 helper 部署与完整回归（历史操作快照）

该次 helper 更新没有重启生产 Server，记录的 Server PID 为 **74492**；回归采用的 native helper PID 为 **56180**，SHA-256 `ed9d7109dc5b35938ad11bacf5f041a4e7e0ac73efff4c31e90e80129a74c195`。仅更新 helper，旧 app 与旧缓存清单保存在 `/Users/model/projects/feature/ai_home/.test-artifacts/launcher-porcelain/vm/mac-focus-deploy-backup-20261201-010445`，部署前后严格 codesign 与全部缓存文件哈希均通过。

旧 Server 的构建缓存逻辑与新版不同，因此使用临时目录中的旧 desktopbuild 小包（固定基线源码，只有编译超时调整），针对当前真实 Swift 源码产生兼容签名 app 和缓存，再完成原子替换。没有复制整棵仓库，没有伪造编译结果；Server 正常监督启动新 helper，缓存命中，未重新编译。正式发行产物由当前完整构建器单独生成。

**该次生产完整回归通过**：

- 激活精确自建外部窗口后关闭卡片；
- 鼠标命中确认属于自建外部窗口后点击，卡片关闭；
- 核实焦点窗口 PID、260×184大小后投递 Escape，卡片关闭；
- 实际右键托盘显示、再次点击隐藏；
- 点击实际“打开启动器”无障碍按钮后，主 Launcher 真实出现；
- 实际增加及移除临时显示器，卡片都自动关闭，helper继续存活；
- 最后卡片隐藏、只剩原有物理主屏，Server/helper仍健康。

证据为 `macos-live-escape-final.log`、`macos-live-display-closure.log`、`macos-live-display-lifecycle.log`、`macos-screen-restored-final.log` 与 `macos-escape-deployment.json`，均位于 `.test-artifacts/launcher-porcelain/vm/`。首次紧接进程启动的 probe 曾因托盘尚未初始化而停止且未发送任何输入；后续先确认真实 AX 图标存在后整条回归运行完成，进程退出码 0。该早期记录保留在原日志中，没有把启动就绪前的尝试算作通过。

这次验收没有点击生产“退出助手”来干扰原有翻译/剪贴板服务。退出回调与键盘导航在真实独立 AppKit 进程验证；旧生产 Server 的退出后暂停监督策略仍应与整体服务升级一并单独验证，不能由本轮UI验收替代。

## 架构范围

本机真实进程架构为 ARM64。先前 Rosetta 的 `arch -x86_64 uname -m` 返回 x86_64，只说明转译执行可用，不作为 Intel 原生验收证据。后续 Intel 与 ARM64 已分别在 GitHub 原生 runner 完整执行，准确提交、job、artifact 及哈希见下文。当前本机 Apple Command Line Tools 的 Swift 兼容库缺少完整 x86_64 链接支持，之前的本机交叉链接失败不作为 Intel 产品结论；最终结论来自实际 Intel runner。未为本轮创建大型容器镜像或启动收费资源。

## API依据

- Apple `NSWindow.didResignKeyNotification`：https://developer.apple.com/documentation/AppKit/NSWindow/didResignKeyNotification
- Apple `NSWorkspace.didActivateApplicationNotification`（须使用 workspace notificationCenter）：https://developer.apple.com/documentation/appkit/nsworkspace/didactivateapplicationnotification
- Apple 进程范围显示配置： https://developer.apple.com/documentation/coregraphics/cgconfigureoption/forapponly
- 测试专用虚拟屏接口参考 Chromium 原生显示验收工具：https://chromium.googlesource.com/chromium/src/+/HEAD/ui/display/mac/test/virtual_display_util_mac.mm

## 历史本机发行包构建（集成分支之前）

按冻结后的包装定义执行 `node scripts/package/launcher-native.js darwin-arm64`，完成耗时258.21秒，退出码0。构建前后源码一致性guard、最新fingerprint验证、严格codesign、manifest文件哈希均通过。该次发行构建 helper SHA-256：`c3548b8c7e0104cb059fb28742a3ac0b4d0aef991db387a50e47fbfda7162ea4`。主日志为 `.test-artifacts/launcher-porcelain/vm/macos-frozen-release-final.log`。

随后在 `PATH=/nonexistent` 环境运行该次构建包的 `--protocol-only`，实际hello/ready/shutdown退出0，证明该入口不依赖外部SDK/编译器；日志 `macos-frozen-protocol.log`。这不等同于未经测试的其他CPU或macOS版本。

新包装定义把包装脚本和target定义本身加入fingerprint，并增加构建前后source一致性校验；此前guard正确把旧manifest判定为stale，因此进行了这一轮真正重建，没有手工改写stamp。

生产 helper 56180 与本节历史发行包采用该阶段的 Swift 修复；生产部署保留兼容旧 Server 的 plist/cache 布局，因此二进制签名哈希不同。两者均早于下文 origin V15 集成和 Intel 类型推导表达式拆分，不能标记为新集成提交的已部署产物。未因后续包装定义或 CI 修复而重复重启生产服务。临时旧 builder 源码目录已清理，源码文件摘要保存在 `macos-legacy-builder-source-manifest.json`。

## Intel 原生构建缺陷与等价修复

第一轮集成候选为 `145250602b25a0d511898beb5ad5622c42d6d539`，运行 [46474984943](https://github.com/madou1217/ai_home/actions/runs/46474984943)。Intel job `142046609114` 在完整生产 helper 构建时失败，实际诊断定位到 `native/launcher/LauncherPanelViews.swift` 的 `renderArtwork`：包含三元表达式、`enumerated().map`、数值重载与舍入的颜色计算超过 Swift 编译器的类型推导复杂度限制。该阶段在约 258 秒内结束，错误是编译器诊断，不是 5 分钟构建 timeout；未通过继续延长超时掩盖它。失败证据保留在 [artifact 15403919429](https://github.com/madou1217/ai_home/actions/runs/46474984943/artifacts/15403919429)。

修复仅把颜色推导拆成显式 `[Double]` / `[Int]`、`if weight > 1.0` 分支和逐通道 `normalized` / `blended` / `clamped` 中间值。计算仍是通道加权均值乘 255、按 0.72 与默认色 0.28 混合、夹到 48–215、最后舍入；低权重仍返回 `[99, 132, 185]`。未改变颜色公式、默认值、舍入顺序或产品交互。

本机先对完整生产 `LauncherPanelModel.swift` 与 `LauncherPanelViews.swift` 执行 `swiftc -typecheck -target x86_64-apple-macosx12.0`，41.20 秒 exit 0；日志 `.test-artifacts/launcher-porcelain/vm/macos-intel-typecheck-fix/typecheck-x86_64.log`。既有真实 AppKit gate 也在 8.15 秒内全部通过。此 type-check 是本机交叉检查，独立于后续真正的 Intel 原生编译与执行。

第一轮已经明确失败后，取消了尚未提供有效结果的旧 ARM job，释放同分支 CI 并发门禁；该 job 记录为 cancelled，不计通过。第二轮两个原生架构重新构建同一个修复后的集成提交。

## 第二轮双架构原生 CI 验收

- 源码提交：[`1221e540d2ec8d5097f7a125a17a010fde531474`](https://github.com/madou1217/ai_home/commit/1221e540d2ec8d5097f7a125a17a010fde531474)。
- CI run：[46477405980](https://github.com/madou1217/ai_home/actions/runs/46477405980)。
- 集成关系：以 origin/main `be554991912e664d4db04010a43d579a02cdc02e` 为基线，只整合 launcher 变更及必要依赖修复，保留 origin 的 V15 clipboard UI、用户热键与条目选择逻辑；没有将本机与 origin 的无关分叉历史整体合并。
- 两份 artifact 的 `source.txt` 均逐字等于上述提交；`runner.json` 分别记录 `darwin/x64`、`darwin/arm64`，AppKit 探针分别报告 `x86_64`、`arm64`。

| 架构 | Job ID | 完整生产构建 | production protocol + AppKit | 结果 |
| --- | --- | --- | --- | --- |
| Intel x64 | `142055171835` | PASS | 2026-11-30 17:54:29–17:54:51 UTC，PASS | completed / success |
| ARM64 | `142055171837` | PASS | 2026-11-30 17:50:52–17:51:05 UTC，PASS | completed / success |

生产 bundle 经严格 codesign 校验、构建前后源码 guard 和文件哈希 manifest 检查；`PATH=/nonexistent` 下的真实 helper `--protocol-only` 发出 ready 并完成 shutdown。随后编译生产托盘类，在实际 AppKit/WindowServer 上逐项验证四角定位、260×184pt 尺寸、Escape 关闭、另一真实窗口取得 key 后关闭、Enter 打开一次并关闭、Tab/Shift-Tab 导航到退出项及回调次数。日志终态分别为 `PASS_COMPLETE native AppKit architecture=x86_64` 和 `PASS_COMPLETE native AppKit architecture=arm64`。

### CI 屏幕与截图边界

| 架构 | 实际枚举屏幕 | 缩放 | 实际窗口截图 |
| --- | --- | --- | --- |
| Intel x64 | Built-in Display，1920×1080pt | 1x | 260×184px，screencapture status 0 |
| ARM64 | Apple Virtual，1024×768pt | 1x | 260×184px，screencapture status 0 |

两张图均为真实 WindowServer 窗口截图，不是静态设计图；已逐张目视确认文字、图标、快捷键、行分隔和圆角没有裁切。CI 覆盖原生架构与真实窗口行为；这两项单屏 1x 记录不补写成物理 Retina 或双物理显示器结果。此前本机临时 2x 副屏的混合 DPI / 多屏测试仍按其独立环境与日志引用。

### Artifact、源码指纹与二进制身份

| 项目 | Intel x64 | ARM64 |
| --- | --- | --- |
| Artifact | [15405428442](https://github.com/madou1217/ai_home/actions/runs/46477405980/artifacts/15405428442) | [15405388093](https://github.com/madou1217/ai_home/actions/runs/46477405980/artifacts/15405388093) |
| Artifact zip SHA256 | `55350a2f2b149180304cc75586d3cd9ef5aba1a9d0d85d80a25fcd3ea8c3fbce` | `34fa22d55bf4cdfe006a3322e781dd5f894c6298320344d2e9bf1c80371b49c6` |
| 构建 source fingerprint | `89c7eb230af529a84eae234f55378120db31fc11a63cf46d9105c8e1b86eab9e` | `70796681d159308a8ac8f7b5ca3876b5255240a1e0545ad450407e61d7bdd686` |
| 完整 helper SHA256 | `8e37bd8a4163327d86f429d23f9ba3eefaa4b23675c4cc58c934977a60091c73` | `8c6ddc40c76a5ad9eae9e6566e33ff509793f48650d647b2a7bf27cda070799f` |
| 实际窗口 PNG SHA256 | `cb7777251b8590a2a972e9cbfadb3c7d8c362bb074713b34525ab21cb4c0d068` | `7cbdedf50b9624c2373f2271f8866141de8a8ac2de9a58e27cb7b9cdb805840a` |

本机证据副本位于 `.test-artifacts/launcher-porcelain/vm/macos-ci-1221e540/launcher-acceptance-darwin-x64/` 和 `launcher-acceptance-darwin-arm64/`。每份包含 `source.txt`、`runner.json`、`build.log`、`protocol.log`、`native-appkit.log`、`native-appkit-screens.json`、`mac-desktop.launcher.json` 以及 native backing / 实际窗口 PNG；副本与下载 artifact 文件逐字核对。

这些哈希只标识提交 `1221e540…` 的第二轮 CI 构建。它们不是已部署的 helper 56180，不替代本机历史兼容包 `ed9d7109…` 或历史发行构建 `c3548b8c…` 的身份。后续候选需要引用自己的 run、source、job 和构建哈希，不能沿用旧二进制身份作为新源码部署证据。

## 第三轮同源候选复验

第三候选 [`26336046a09d8dbbdb5564ddd562430e5d063d6f`](https://github.com/madou1217/ai_home/commit/26336046a09d8dbbdb5564ddd562430e5d063d6f) 的 [CI run 46480272008](https://github.com/madou1217/ai_home/actions/runs/46480272008) 已完成。它与第二候选相比没有修改 Mac 生产 Swift；本轮仍从新提交分别完整构建两个原生架构，并重新执行 production protocol 与真实 AppKit gate，没有复用第二轮 job 的通过状态。

| 架构 | Job ID | 完整构建与协议 | AppKit 时间（2026-11-30 UTC） | 最终结果 |
| --- | --- | --- | --- | --- |
| Intel x64 | `142065393456` | PASS | 18:07:59–18:08:18，PASS | completed / success |
| ARM64 | `142065393490` | PASS | 18:11:57–18:12:10，PASS | completed / success |

第三轮两份 `source.txt` 精确等于 `26336046a09d8dbbdb5564ddd562430e5d063d6f`；runner 分别为原生 `darwin/x64`、`darwin/arm64`。两份 AppKit 日志均包含各自架构的 PASS_COMPLETE，四角定位、Escape、真实窗口失焦、Open、Tab/Shift-Tab 退出回调均通过；`PATH=/nonexistent` 下的实际 helper 均发出 protocol-only ready。Intel 屏为 1920×1080@1x，ARM 屏为 Apple Virtual 1024×768@1x，真实窗口截图均为 260×184px、screencapture status 0。两张截图分别与已目视检查的第二轮对应截图逐字相同。

| 第三轮身份 | Intel x64 | ARM64 |
| --- | --- | --- |
| Artifact | [15407581473](https://github.com/madou1217/ai_home/actions/runs/46480272008/artifacts/15407581473) | [15407283288](https://github.com/madou1217/ai_home/actions/runs/46480272008/artifacts/15407283288) |
| Artifact zip SHA256 | `cec0a797f25d5bdb82e6bfdb9aa90af9b5b63fff60bcddc7070772f22b6301d6` | `0a989767c44e0bb3655b7a42edf33e73e123ea85793a426725cd4eab12bfc6c0` |
| source fingerprint | `89c7eb230af529a84eae234f55378120db31fc11a63cf46d9105c8e1b86eab9e` | `70796681d159308a8ac8f7b5ca3876b5255240a1e0545ad450407e61d7bdd686` |
| 完整 helper SHA256 | `6360f771268c0381ba9bf8d4ea993e5d621e3b7ec1a2da6d86bc3a805011e93f` | `5eb71915d4581e33fcbe3944d060f2f39baab90cd4b4c02bfa7362bcefe8a00f` |
| 实际窗口 PNG SHA256 | `cb7777251b8590a2a972e9cbfadb3c7d8c362bb074713b34525ab21cb4c0d068` | `7cbdedf50b9624c2373f2271f8866141de8a8ac2de9a58e27cb7b9cdb805840a` |

证据副本位于 `.test-artifacts/launcher-porcelain/vm/macos-ci-26336046/launcher-acceptance-darwin-x64/` 和 `launcher-acceptance-darwin-arm64/`，同级 `receipt.json` 汇总 source、run、job、artifact、runner、屏幕和哈希。已核对日志终态、source、原生架构、实际截图尺寸及 helper manifest；第三轮 helper 哈希均从本轮 artifact 独立读取。

本节是新集成候选的构建与原生执行验收。生产 Server/helper 没有因这些 CI 运行或报告更新而重启或替换；本机历史生产兼容部署仍只引用其自己的记录和哈希。第三轮 CI 单屏 1x 结论与此前本机临时 2x 多屏结论保持分列。


## 最终候选 879aaac2 的 macOS 原生复验

候选 `879aaac2d1c069ca61208253dd1d4375a874176f` 的 run [46495421567](https://github.com/madou1217/ai_home/actions/runs/46495421567) 在 Intel 原生 runner 上完成了从生产 bundle 构建到协议和 AppKit 真实窗口验收的完整链路。Intel job `142118900816` 为 `completed / success`；构建耗时 332 秒（19:28:56–19:34:28 UTC），AppKit gate 耗时 30 秒（19:34:28–19:34:58 UTC）。本轮延长 Swift 编译单步上限后，实际编译超过旧 5 分钟预算但在工作流 45 分钟总上限内完成；没有跳过任何 gate。

| 项目 | Intel x64 结果 |
| --- | --- |
| artifact | `15413878040`，zip digest `3ba56021014c17c2e1e9ec1341cb2d42d8a913250f626455f542c24f8abf18d1` |
| runner | GitHub Actions `1000010226`，`darwin/x64` |
| source fingerprint | `6f3cbe58c10fcceef514aafa486f28daa8afa137daed2cd43e470a7d420a7a9b` |
| helper SHA-256 | `dd592b4ec46f4658bd6d6a00fb42adab1f38144812f779e40dd882863f62152e` |
| 屏幕 | Built-in Display，1920×1080pt，1x；实际窗口 260×184px |
| 架构断言 | process 与 OS `x86_64`，`translated=0`；`sysctl.proc_translated` 的 `ENOENT`（errno 2）按原生 Intel 语义处理 |
| 协议 | `ready → status → shutdown`，`protocolOnly=true`，退出成功 |

AppKit 日志包含四角定位、Escape、真实窗口失焦关闭、Enter 单次打开并关闭、Tab/Shift-Tab 导航退出和 `PASS_COMPLETE native AppKit architecture=x86_64`。生产 bundle manifest 的 69 个输入逐字对应本候选 source fingerprint；10 个 `lingua/src` quick 资源和 5 个 Porcelain 资源的 bundle 哈希均独立核对。真实窗口 PNG 为 `260×184`、SHA-256 `cb7777251b8590a2a972e9cbfadb3c7d8c362bb074713b34525ab21cb4c0d068`。

同一 run 的 ARM64 job `142118900578` 在 queued 等待原生 runner 后于 19:42:32 UTC 被取消，没有执行构建、协议或 AppKit 步骤，也没有可下载的 ARM artifact。该取消是 runner 容量结果，不是产品测试失败；因此本候选的 ARM64 不计为通过。此前第二、三轮 ARM 结果仍保留在各自源码与二进制指纹下，不能作为 `879aaac2` 的 ARM 证据。

### 同一冻结源码的 Apple Silicon 补偿性原生 job

独立 workflow run `46501003020` 使用 `source_ref=879aaac2d1c069ca61208253dd1d4375a874176f`，ARM64 job `142138686488` 实际在原生 runner 上完成。`source.txt` 精确匹配该提交；runner 为 `darwin/arm64`，Node 与 Swift 进程为 `arm64`，`uname` 为 `arm64`，`sysctl.proc_translated=0`。生产 bundle 构建、无外部 PATH 的 `ready → status → shutdown` 协议、四角窗口定位、Escape、失焦、Enter、Tab/Shift-Tab 和 `PASS_COMPLETE native AppKit architecture=arm64` 全部通过。Artifact `15417527625`，上传 zip digest `7325ab37bda8d55fd99a5fc000efd4681bc61aa2828bdb7b867bc6c19a2a5b15`；此 job 是本冻结源码的有效 ARM64 证据，不使用早期不同指纹候选。

本轮证据保存在 `.test-artifacts/launcher-porcelain/vm/macos-ci-879aaac2/`，包括 `darwin-x64-receipt.json`、`launcher-acceptance-darwin-x64/`、`run-jobs.json` 和原始 job 日志。生产 Server/helper 未因 CI 运行重启或替换。
