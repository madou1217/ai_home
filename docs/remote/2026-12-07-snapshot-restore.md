# I06 · 离线灾备恢复、只读预演与写入失败回滚

在 Mac mini M4 上，旧 CLI 对手册中的 `--target-home` 返回「未知选项」，退出码 1。使用可识别的 `--target` 加 `--dry-run`，旧版却成功写入数据库，把独立目标中的 `original-target` 改成了 `source-snapshot`。这两次操作都在临时目录进行。

提交 `55ce205052500bf07205ac5ccc2f20ec856c7668` 修正了这两个行为。恢复前先验证快照，用与 Server 相同的目标目录写入锁排除并发访问，保存原始数据、日志并预置通过校验的新文件。实际替换时，先移除并刷盘旧 SQLite 日志，再发布新数据库。替换失败时倒序恢复原文件。源文件名或目录名里的 `?`、`#`、`%` 及中文能通过快照创建、校验和恢复。[操作手册](./user-guide.md)

| 实机操作 | 判定依据与结果 |
|---|---|
| Mac APFS 对已有目标及新目标预演 | 四个计划条目，零个已恢复条目。已有目标和源快照的文件树与内容不变。尚不存在的目标和默认 Home 均未创建。 |
| Mac 与 Windows 11 NTFS 离线恢复 | `--target`、`--target-home` 均可用。两台设备分别恢复 `aih.db`、`network-fabric/identity.db`、信任公钥 JSON 和安装记录 JSON。逐文件摘要与同一 manifest 一致。再次恢复后的原文件备份也逐项匹配。 |
| 目标已由隔离 Go Server 持有 | 正常 CLI 返回 `backup_core_writer_busy`，目标库原有 264 个 schema 对象保持可读，未生成恢复前目录。 |
| SQLite 进程在 WAL 事务提交后立即退出 | 保留的原库、WAL、SHM 摘要均匹配。独立打开备份可读出只存在于原 WAL 的已提交行。替换完成后，目标 SQLite 读出源快照的新值。 |
| 24 MiB 独立 HFS+ 卷仅剩 819,200 字节 | 预置第二个数据库时，真实写调用返回 ENOSPC。两个目标库均保留原值，未留临时文件和不完整备份目录。释放填充文件后重新执行成功，卷已卸载。 |
| 第一库已替换后，第二库因 APFS 文件不可变属性被拒 | 第一库的已打开旧 inode 证实替换已发生。回滚后，两个原库及原 WAL、SHM 的摘要匹配，第一库权限恢复为 0640。原 WAL 中的事务能读出，`PRAGMA quick_check` 返回 `ok`。尚未轮到的两个 JSON 文件没有写入。 |

Windows 端使用 WebUI 已登记的 Windows - MeaDeo 主机，仅在本次临时 NTFS 目录运行产物。此轮覆盖普通错误和进程退出时留下的 WAL。

三个 CLI 从同一干净提交构建，`go version -m` 均显示 `vcs.modified=false`。Mac arm64、Linux amd64 和 Windows amd64 的二进制 SHA-256 与源码归档摘要见本机 `.test-artifacts/r01-r18-resume-recovery/build.json`。同目录的 `baseline.json`、`offline-live.json`、`disk-full.json`、`rollback.json`、`wal.json`、`windows.json` 和 `uri-paths.json` 记录各次检验。AGY 原交接会话的最终独立复审为 APPROVE。

## 恢复中途强制关闭 Ubuntu 虚机

在专属 Ubuntu 24.04 ARM64 虚机中，先将源、旧目标和快照刷盘。内核通知显示第二个数据库已完成重命名时，暂停该恢复进程，核对可执行文件、进程状态和启动 ID 后强制关闭虚机。再次启动后由独立进程打开目标和原备份。此前一次没有刷盘的准备数据在关机后出现零长度 JSON，已单列为实验准备失败。

| 实际操作 | 观察结果 |
|---|---|
| 旧 CLI，已刷盘的四文件快照 | 冷启动后两个库为新版，两个 JSON 为旧版。原备份的四个文件均为旧版。重放源快照可恢复四个新版文件。该组合中的 Server 启动退出 1，没有取得健康响应。 |
| 修复 `bf59f645e`，两个库与一个信任配置 JSON | 暂停时两个库已显示新版。最后一轮冷启动后主库为新版，身份库和 JSON 为旧版，持久标记摘要与断电前相同。所有三个原备份文件仍为旧版。 |
| 现场保护与续跑 | Server、从混合目录创建快照、使用另一份有效快照恢复，三次均退出 1。对原快照预演显示三项计划、零项写入。用同一份快照实际恢复后，两库和 JSON 均为新版，仍只有第一次的备份目录，三项备份摘要不变。暂存文件清零，Server 返回 HTTP 200，在线 SQLite 快检通过，265 个 schema 对象与见证值可读。 |
| Mac APFS 与 Windows 11 NTFS | 在隔离目录分别恢复仅含合成记录的四文件现场。该现场来自 Linux 上的一次真实恢复进程中止。两平台均拒绝不同快照，预演写入零项，实际续跑四项，原备份摘要保留。Windows 另在同一目录上连续两次完成正常恢复。Mac 实测第二库不可变时第一库已经替换，回滚仍还原四项摘要及 0640 权限。 |

CLI 在替换前写入并刷盘 `run/snapshot-restore-pending.json`，其中记录最初的备份目录和已校验 manifest 的摘要。续跑重新从快照准备替换文件。最后一次目录刷盘后，CLI 将标记原子地移到 `run/snapshot-restore-generation.json`。快照与 Server 启动都检查这个记录，处理两个不同时间点之间已完成的恢复。[操作手册](./user-guide.md)

## 整次恢复与在线读取重叠

| 操作与暂停点 | 修复前 | 修复后 |
|---|---|---|
| 在线快照打开第二个源库时暂停，完成一次正常离线恢复后继续读取 | 发布的快照中两个数据库为旧版，JSON 为新版，命令退出 0 | 命令退出 1，报告 `backup_snapshot_source_restored`，输出目录不存在 |
| 独立 Server 读完持久配置、打开启动日志时暂停，恢复一份含不同监听端口的库后再继续 | 库中端口已为 19826，进程仍在旧端口 19820 返回 HTTP 200 | 进程退出 1，新旧端口均没有开始服务。正常重启后在恢复的端口 19838 返回 200，运行期间再次恢复被写入锁拒绝 |

Server 在分发安装的激活预检结束后、第一次业务写入之前取得写入锁，在锁内校验配置所属的恢复记录，并持锁至服务关闭。生成缺失启动密钥时也在写入锁内重新核对。独立复审核对了启动与恢复重叠的旧端口问题，并在上述实机对照后给出 APPROVE。

证据位于本机 `.test-artifacts/r01-r18-resume-recovery/`。未刷盘的对照见 `guest-cut-initial-disk.json`，可重复的旧版结果见 `guest-cut-durable-*.json`。最终候选同时在修正工作树及干净提交上重复演练。干净构建的 CLI 和 Server 均标记 `vcs.modified=false`，源码归档和二进制摘要见 `interrupt-build.json`。实机回执见 `guest-cut-release-*.json`、`guest-cut-fence-*.json`、`overlapping-snapshot-{before,fence}.json`、`server-start-restore-overlap-{before,after}.json`、`mac-interrupted.json` 和 `windows-interrupted.json`。虚机实验覆盖其虚拟磁盘的强制断电。生产物理设备断电、应用写入事务的跨库一致性和整站灾备切换仍待现场验收。

## 快照成功回执后的断电

在同一专属 Ubuntu 虚机中，先把两个 SQLite 库和两个 JSON 源文件刷盘，再用干净提交 `bf59f645e` 分别向四个新目录创建快照。四次 CLI 均退出 0。随即强制关闭并冷启动虚机，前三份可在指定路径校验，第四份的父目录里只剩 `.aih-dr-snapshot-523380793`。此前核对的 manifest 摘要也无法从第四份的正式路径取得。

发布流程现在显式刷盘 SQLite 副本、快照内的各级目录和新建的输出父目录。每创建一级目录就刷盘其上级，随后才创建下一层。两个进程同时遇见同一个新目录时，后到者也确认其目录项已写入。最终重命名后再次刷盘输出父目录。如最后一步失败，CLI 保留可见目录并返回错误。[发布实现](../../internal/runtime/drbackup/publish.go)

| 实际操作 | 结果 |
|---|---|
| 专属 Ubuntu 虚机，并发创建、强停、冷启动 | 先让一次空源备份失败，再启动八个独立 CLI。四份共用失败后留下的多层父路径，四份共用另一条全新的多层父路径。最后一份成功回执到主机发出强停指令相隔约 20 毫秒。启动 ID 改变，八份均能按原路径取得，各 manifest 的 SHA-256 与断电前一致，独立 CLI 共校验 32 个文件。 |
| Mac mini APFS、Windows 11 NTFS | 两端分别向新建的三级目录创建四文件快照，正式校验命令各通过四项。再从该快照恢复到空目标，两端的四个文件摘要分别匹配各自 manifest，输出父目录仅有正式快照。 |

原始记录在同一证据目录。旧版见 `snapshot-publication-{before,after}.json` 和 `snapshot-publication-baseline-path.json`，并发重试与冷启动见 `snapshot-publication-nested-{before,after}.json`，物理机发布及还原见 `mac-publication.json`、`windows-publication.json`。合并后用干净提交 `66b4113c3` 重新编译了三平台 CLI，均记录 `vcs.modified=false`。相同八进程演练中，主机在最后回执后约 11 毫秒发出强停，重启后再验 32 项。Mac 和 Windows 再次分别发布、校验并还原四项。见 `publication-build.json`、`snapshot-publication-release-{before,after}.json`、`mac-publication-release.json` 和 `windows-publication-release.json`。
