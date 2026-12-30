# J05 · 真实发行包升级后的回滚点

在 WebUI 登记的 Ubuntu Desktop x86_64 上，使用专属用户目录、独立端口和真实发行包，完成 1.0.6 → 1.0.16 → 1.0.6。正式服务的 PID、运行状态与启动时间在操作前后相同。

## 旧版为何没有回滚点

用 1.0.16 随包安装器按默认参数先后安装两个发行包，均返回成功，升级前写入的数据库记录也保留下来。第二次安装的收据指向事务的 `journal.json`，但磁盘上的安装历史目录已空。用当前 CLI 执行 `aih install rollback --list --json` 返回零项。代码把收据中的日志文件名与每个事务的目录名直接比较，默认清理因而删掉了刚完成的事务。

候选修复将收据的日志定位到当前事务目录，核对目录类型、日志版本、所属 Home、事务 ID 与完成状态。清理器在取得安装锁后读取收据；未完成的安装留给恢复流程。保留完整历史的安装选项也用于后续服务清理。[安装与清理实现](../../internal/runtime/distributioninstall/gc.go)

## 真实升级、清理和回滚

| 阶段 | 实际结果 |
|---|---|
| 安装与迁移 | 真实 1.0.16 安装器依次安装 1.0.6 和 1.0.16。两个包均缺少当前 Linux 发行格式要求的原生桌面启动器。为保留真实历史供后续复验，只对旧安装器设置其支持的 `AIH_INSTALL_PRUNE_COMPLETED_BACKUPS=0`。1.0.6 写入的标记在升级后仍可读，随后另写升级后标记。 |
| 候选 Server 的启动清理 | 真实回环 Server 使用规范数据路径启动并返回 HTTP 200，执行默认清理。两个已验证事务变为一个，旧事务消失，活动收据引用的升级事务及其数据库备份仍在。另一次以符号链接作为 Home 的启动被既有模型设置监视器拒绝，保留原限制。 |
| 还原 | 停止专属 Server 后执行 `aih install rollback --id <id> --restore-data --no-service --json`，退出码 0。启动器、包绑定和安装收据三份文件的摘要逐项恢复至 1.0.6；原库的升级前标记可读，回滚前留存的库仍能读出升级后标记。SQLite 快检返回 `ok`。 |

旧包的发布提交分别为 `162207bdb3b8` 和 `297096020949`。最终候选 Server SHA-256 为 `3910342fd285c43342f4fb2b5959a5dbd0184cdcf64d5d54b7d7a3eae2d0cd3f`。两次实机演练和基线、构建信息分别见本机 `.test-artifacts/r01-r18-resume-recovery/upgrade-rollback*.json`。本轮覆盖服务启动清理、旧版安装收据、离线数据迁移及回滚。新版 Linux 发行格式、正式服务停机切换与多版本历史仍须各自验收。

## Mac mini 上的完整发行包

在实体 Mac mini 的专属 APFS 目录，从两个固定源码提交重新构建 Darwin ARM64 自解压发行包。1.0.16 使用 `297096020949`，包 SHA-256 为 `7f8e8a9d1dab919ad9281774b1933bae02057c0b001a6919a095ad5dd04aa92d`。1.0.17-rc.1 使用 `bf59f645e`，包 SHA-256 为 `21c04e212bd4e52da2a0d9c6bf583dce0f511c3315afb8e12327fd1647ad79f2`。两个包内的 Server 摘要分别与各自的 `BUILD_INFO.json` 一致。新版包含按发行流程构建的 WebUI 与原生 Mac 桌面应用。桌面应用的本地 ad hoc 签名通过 `codesign --verify --strict`。这两份样本均为本次重建制品，正式分发签名和公证另需核验。

| 操作 | 实机结果 |
|---|---|
| 首次安装与升级 | 用各包自带的安装器，指定私有数据目录、启动器目录及 `--no-service`。从 1.0.16 升级到 1.0.17-rc.1 后，SQLite 中的升级前标记仍在。新版启动前后都保留一个可校验的活动回滚点。 |
| 指定事务回滚 | 执行 `aih install rollback --id <id> --restore-data --no-service` 后，启动器、包绑定和安装收据的 SHA-256 均与首次安装逐项相同。数据库只保留升级前标记。回滚前留存的副本同时包含升级前和升级后标记，两个库的快检均通过。 |
| 再次正向升级 | 回滚后已安装的 `aih --version` 返回 1.0.16。直接运行新版自解压包的 `install --no-service`，已安装启动器再次返回 1.0.17-rc.1。升级前数据可读，仍有一个已验证的活动回滚点。 |
| 各阶段的 Server | 初次把前台服务限制在测试目录内写入时，系统拒绝执行 `/bin/ps`，进程身份登记失败。随后用正常前台入口、独立数据目录和回环端口运行。旧版、升级版、回滚后旧版、再升级的新版均返回 HTTP 200。每轮核对了宿主 Codex 配置摘要。正式服务的 PID 与启动时间在演练前后相同。 |

本机原始回执为 `.test-artifacts/r01-r18-resume-recovery/darwin-package-lifecycle.json` 与 `darwin-package-forward.json`。演练使用普通用户且未注册系统服务。生产停机切换、登录前启动和正式发布制品仍需分别验收。

## 原生 CLI 的安装完整性准入（2026-12-30）

发行打包器已有 `go_core.cli.binary` 和 `go_core.cli.sha256`，新版安装校验现在实际消费两者：路径必须对应当前目标的 `bin/native/<target>/aih-go[.exe]`，CLI 必须是常规文件，完整 SHA256 必须匹配。缺少 CLI pin、路径错误、文件缺失、非普通文件或摘要不符均拒绝，不从待安装文件反推可信 pin。缺少这些字段的历史包须取得带完整元数据的发行包，不能静默兼容。

本轮只在私有 Mac ARM64 目录中，以已构建的可信候选 CLI，通过正式 `install --package-root ... --no-service --json` 入口验收：有效包安装实际 wait0；CLI 字节不符、文件缺失、声明路径错误、缺少 CLI 元数据、FIFO 五类无效输入分别实际 wait1，均未超时。每次拒绝后，已有安装的收据、启动器/包绑定、受管包原生组件、数据库及既有 sidecar、合成数据见证和安装事务 journal 的记录摘要保持不变。最后仅执行有效已装入口的 `--version`，实际 wait0，精确返回包版本 `1.0.0`。没有执行任何无效包内的 CLI，也没有用旧验证器安装坏包。

实际结果位于 `.test-artifacts/closure-continuation-20261230-r15/w9/actual-install-v2/result.dirac.json`，SHA256 为 `bb03817c934ef5c9ce825e8709a51a61dce7139fa0ab665a98f46d7bb63a7dee`；原工具及七个子进程真实 wait 见 `.test-artifacts/closure-continuation-20261230-r15/w9/actual-original-tool-collection-v2.dirac.json`。capture 是已关闭的普通文件，不声称 pipe EOF。

这是可信安装器对候选包的内部完整性门禁，不是在执行不可信下载程序之前认证发布者；攻击者同时替换 manifest 不在本修复保证内。现有 normalize 仍可能先创建私有 Home/run，不能宣称拒绝前文件系统零写入。未注册服务、未验证重启或生产切换，也未取得 Developer ID、公证或 Windows 签名资格；Linux/Windows 本轮只有构建，不据此签收这些平台的运行或整个 W9。历史升级/回滚、备份恢复和失败证据保持原范围。


## 回滚旧包的启动前完整性准入（2026-12-31）

回滚点原先只核对启动器、包绑定、收据及服务配置的备份摘要；恢复旧收据会重新引用旧包，因此现在还通过旧收据指向的 `PackageRoot` 调用既有 `ReadBuild()`，核对包内 Server/CLI 等既有完整性条件，并将版本、平台、Server SHA256、source 字段与备份收据逐项关联。不合格的回滚点标记为未验证，显式回滚在停止服务、改数据或恢复入口之前拒绝。

中断安装的恢复也使用同一校验，且校验在 `prepared` 分支清除 pending gate 之前。即使该分支尚未发布新文件，`restoreService` 仍可能 restart/bootstrap/Run 旧 payload，不能把启动后的健康检查当成启动前完整性门禁。首次安装没有旧收据的兼容路径保留。新增的旧收据读取最多 65,537B，超过 64KiB 拒绝，核对打开后常规文件身份并处理读取、关闭错误；这沿用既有私有安装 journal 的信任边界，不声称防御恶意重写 journal，也不新增发布者认证。

本轮在新的私有 Mac ARM64 Home/HostHome/Bin 中，通过外部可信候选 CLI 执行正式 `--no-service` 入口：有效安装、同包重应用、列出并核验实际回滚点、指定本轮真实事务回滚、有效已装入口 `--version` 五个原进程均实际 wait0。回滚点保留了数据库快照，因此实际使用 `--restore-data`；第一轮收据、启动器、包绑定、受管包摘要以及数据库和既有 sidecar 摘要在回滚后逐项恢复。所有 capture 为已 fsync/关闭的普通文件，不称 pipe EOF；本轮观测磁盘最低约 33.796GiB，未修改 W8 的 32GiB guard。

复用的是上一切片已验证、未改标的原私有 bundle：元数据版本仍为 `1.0.0`、source 为 `1e2d9c5d9e6eb729eb1de0be7895527447411941`，已装入口也实际返回 `1.0.0`。新候选只是外部安装/回滚执行器，binary SHA256 为 `e5f054c07efed8ea1d8f3d60753a59311168ccfc8506c07d1f62d1aab0239f73`；不把旧包称作新发行，也不把同包重应用称作跨版本升级。

首个附加的外部候选 `--version` 预检因其无包目录祖先而实际退出 1，未派发安装；源码 `native_cli_info.go` 明确从可执行文件祖先的 `package.json` 读取版本，不能用该额外探测替代构建 pins。原失败及私有目录已保全，之后保持源和 binary 不变，在新私有目录执行上述正式链；不将旧失败改成成功。

实际结果为 `.test-artifacts/closure-continuation-20261230-r15/w9/rollback-target-4bbfa649-3aba-49c4-82f9-748857d34e78/revision2/actual-private-rollback-r2/result.dirac.json`，SHA256 `a03e78c9ad87684c5eac8faa52af730bbb824cd93bcbf66bb46d4e1cab08fd7d`；原构建、失败预检、最终正向批次及五个子进程的终态见同级 `actual-original-tool-collection.dirac.json`，SHA256 `80a046812639e8b3059bfb2153db01076bebe4e5912b580d8206e17f8948d6c7`。

本轮未运行真实服务恢复，`prepared` 服务激活路径只有源码审查；也未实跑“损坏 inactive 旧包、同时另一有效新版保持不变”的负向场景。跨版本升级、开机恢复、发布者签名/公证、其他平台运行与整个 W9 仍保持各自证据边界。未新增测试用例、未请求模型、未改共享服务，旧证据和私有运行目录均保留。
