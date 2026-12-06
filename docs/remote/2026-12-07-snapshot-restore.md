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

Windows 端使用 WebUI 已登记的 Windows - MeaDeo 主机，仅在本次临时 NTFS 目录运行产物。正式服务的账号库和开机配置均未用于演练。此轮覆盖普通错误和进程退出时留下的 WAL。多文件替换期间的物理断电、恢复服务的运行验收及应用层数据的跨库一致性仍须单独测试。

三个 CLI 从同一干净提交构建，`go version -m` 均显示 `vcs.modified=false`。Mac arm64、Linux amd64 和 Windows amd64 的二进制 SHA-256 与源码归档摘要见本机 `.test-artifacts/r01-r18-resume-recovery/build.json`。同目录的 `baseline.json`、`offline-live.json`、`disk-full.json`、`rollback.json`、`wal.json`、`windows.json` 和 `uri-paths.json` 记录各次检验。AGY 原交接会话的最终独立复审为 APPROVE。
