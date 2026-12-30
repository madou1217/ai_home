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
