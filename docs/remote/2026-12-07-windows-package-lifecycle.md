# J05 · Windows x64 普通权限安装与回滚

Windows x64 已完成 1.0.0 安装、升级至 1.0.17-rc.1、带数据回滚至 1.0.0 和再次正向升级。当前安装器默认保留了一个经过验证、可实际还原的升级事务。公开 RC 包自带安装器成功前滚后，默认清理使当次回滚点数归零。

验收使用 WebUI 登记的 Windows 11 工作站 `Windows - MeaDeo`，系统版本为 `10.0.26300`。当前用户在 `%LOCALAPPDATA%\Temp` 下创建了一个独立目录，目录 ACL 仅授予该用户访问权。安装数据、命令目录、私有用户配置目录和临时文件均置于其中。正式服务在演练开始前由 PID 6272 运行，启动时间为 `2026-12-06T15:58:46.0971530Z`。

## 发布资产与运行身份

| 官方 Windows x64 自解压包 | 字节 | 发布的 SHA-256 |
| --- | ---: | --- |
| 1.0.0 稳定版 | 96,262,144 | `191fceeba49db88850760ac6f4f42a436ef8b56cea6d3f8870be0a282d083baa` |
| 1.0.17-rc.1 预发布版 | 458,547,712 | `267749e2c06ce8bc71b8089b22aa59cc0a37026048d5019924da9fc9f7121662` |

Windows 直连发布站两次均超时。Mac 直接下载两包均遇到 `unexpected EOF`，随后从官方资产按 HTTP 字节区间续取，逐段检查 `Content-Range`。两个完整 SFX 在 Mac 和 Windows 上计算的摘要均与官方 Release API 和各自的 `.sha256` 校验文件一致。[1.0.0 发布页](https://github.com/madou1217/ai_home/releases/tag/v1.0.0) · [1.0.17-rc.1 发布页](https://github.com/madou1217/ai_home/releases/tag/v1.0.17-rc.1)

登记的 SSH 会话实际具有管理员权限。Windows `runas /trustlevel:0x20000` 启动同一账号的受限子进程后，管理员角色已禁用，完整性仍为 High。该子进程在自身令牌内将完整性降低为 Medium。验收进程回读 `S-1-16-8192`、管理员角色为假，保留 1 项令牌特权。机器上已有 WebView2 `158.0.4370.61`。

## 安装和数据基线

Windows 原生 `Get-FileHash` 对 1.0.0 SFX 得到上表摘要，与发布清单和独立校验文件一致。直接运行该 SFX 的 `install --home <私有数据目录> --host-home <私有用户目录> --bin-dir <私有命令目录> --no-service --json` 后，收据的 `state` 为 `installed`，`service` 为 `false`。已安装的 `aih.exe --version` 返回 `1.0.0`。Windows 原生 `sqlite3.exe` 在该收据的数据目录内写入 `j05:marker`，独立读出 `marker-before-upgrade`，`PRAGMA quick_check` 返回 `ok`。

| 1.0.0 初装文件 | SHA-256 |
| --- | --- |
| `aih.exe` | `191fceeba49db88850760ac6f4f42a436ef8b56cea6d3f8870be0a282d083baa` |
| `aih.exe.package.json` | `08f81904f4b702a0934c525a8737626f1e21a9c7d9929111d4f033ae6ce36a04` |
| `distribution-install.json` | `e3305ba44c3226a0948e2b5407f723a3003d2bd266a8de6758fa4cff029b4df0` |

## 升级、回滚和再次正向升级

| 在私有目录执行的产品操作 | Windows 实际回执 |
| --- | --- |
| 以发布包支持的 `AIH_PKG_EXTRACT_ONLY=1` 解出 RC。当前 CLI 指定 `install --package-root <解包目录> --launcher <RC SFX> --no-service --json`，使用初装的私有路径和默认保留策略。 | 已安装命令返回 `1.0.17-rc.1`，先读到 `marker-before-upgrade`，随后在升级库中写入并读回 `marker-after-upgrade`。`install rollback --list --no-service --json` 列出 1 项，前一版本 `1.0.0`，`hasDataBackup=true`、`verified=true`。 |
| 当前 CLI 执行 `install rollback --id 20261206T190215Z-055a693321a7d183e0b51a4e --restore-data --no-service --json`。 | 返回 `restoredData=true`、`serviceRestored=false`。已安装命令重新返回 `1.0.0`，启动器、绑定和收据与上表三份 SHA 逐项相同。主库读回 `marker-before-upgrade`，回滚前留存的副本仍含 `marker-after-upgrade`，两处 SQLite 快检均为 `ok`。恢复的初装收据引用的首装日志已在上次升级时清理。 |
| 直接运行公开 RC SFX 自带的 `install --no-service --json`，在同一组私有路径按发布时的默认值再次升级。 | 启动器返回 `1.0.17-rc.1`，主库保留 `marker-before-upgrade`。启动器、绑定和 Server 三份 SHA 与首次升级到 RC 时分别一致。此次发布版收据仍写有事务路径，文件已不存在，当前 CLI 列出 0 个回滚点。 |

本轮当前 CLI 由主线 `33c30865eff6f14ca3b254a76d2c1749b531c504` 交叉构建，Windows 核得 SHA-256 `4e85fd34d1648ba37e0b049336f9cb6c80489ae0c1d05a60ff5473a03c36b3c5`。其安装历史清理包含 `b4c406f5f` 的修复。两份公开 SFX 的应用收据分别指向 `6a9715c09989b31c49e760caccf86731edefbd44`、`409f1fd6653b2d7858c3592d6a496b644f0995e1`。四阶段都直接核对了实际运行身份、收据的 `service=false` 和 SQLite 快检。[安装历史清理](../../internal/runtime/distributioninstall/gc.go)

正式 Server 的 PID、启动时间、映像和安装收据摘要在演练前后相同。初装后与再次正向升级后，9527 的 `/healthz` 都返回 200。原计划任务 `com.meadeo.ai_home` 保持启用、状态 `Ready`；这两次读取的任务 XML 摘要、上次运行时间与退出码相同。收尾时实验专属进程数为 0，已移除包含临时包、数据和命令目录的 Windows 私有根。

原始记录位于本机 `.test-artifacts/r01-r18-j05-windows-package/`。`official-assets.json`、`official-sha256-sidecars.json` 和 `windows-verified-*.json` 对应发行字节；`phase-{initial,upgrade,rollback,forward}.json` 保留每个产品入口的退出码、账号权限、收据与数据；`lifecycle-summary.json` 汇总三份文件的回滚摘要比对及正式服务复核。`windows-cleanup.json` 记录目录清理。
