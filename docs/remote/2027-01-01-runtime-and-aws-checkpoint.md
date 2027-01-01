# 2027-01-01：Darwin 构建、Windows 异常收尾与 AWS 重新发现

## 结论

原交接 `/Users/model/Downloads/AIH-remote-network-handoff-2026-12-06.md` **尚未整体完成**。仍有 **W4/W7/W8/W9 四包 OPEN**；W2 仅保留历史限定通过，W1/W3/W5/W6 保持各自已签收范围。原包定义只有 W1–W9，不补造 W10–W12。没有正在累计的 24/48h 验收，也不累计已中止任务的时长。

用户于 **2027-01-01** 明确有两台新 AWS，使用 `aws.pem`、`live.pem`。这个新信息覆盖旧的“AWS 不可用”基础设施假设；**已成功核验一台，另一台的当前地址尚未从本机记录确认**。不把 DNS 名称和同一 IP 算成两台，不擅自部署、替换服务或把本机编译改为 AWS 编译。

## 1. 本轮真实完成的有限事项

### Darwin 单目标构建

在原 clean 隔离 owner 合入 committed main `3f5c6b486e76c7ed29d776c4d280630c5ec966dd`，资格源码为 **`5b37075f92e419a751baa74f7b925b88f3399819`**。桥接 50 个 owned blobs 与前一已审候选逐 byte 不变，其余 main tracked blobs 全保留；主工作区及同伴 index 不动。

- Go `1.27.5`，`darwin/arm64`、`CGO_ENABLED=0`；`go build -p 1 -trimpath ... ./cmd/aih` 实际 **exit 0**。
- 原 compiler wait、stdout/stderr EOF/close 已收，无残留原编译进程组；owned 临时编译目录已移除。
- 二进制 **76,301,090 bytes**，SHA256 **`8039938b0c7eddcb6f1560e1bc46ab20e1d23b504e154343fc89d92aaedd1e25`**。
- 源码 tar 仅流式计算摘要，未保存或解包：SHA256 **`4eff015bac82432033625ae3f6506e0ff757868ebffb65e86b1618705205665b`**。产物附 `BUILD_INFO.json`。
- 单目标准入 `35030827008 B`、运行 floor `34628173824 B` 均未降低。构建收据 15 次采样中的最低空闲 `35148034048 B`，采样中的最高原进程组 RSS `728825856 B`，未清缓存或停同伴应用。

这是**构建通过**，不是应用运行、插件权限接受、Windows/Linux 通过、安装、签名发布或整包通过。首个 preflight 因 macOS `ps` 不支持 `pgrp` 在 compiler 启动前失败，原记录保留；新入口改用 `pgid` 后才产生上述真实构建。

### Windows 失败转运的异常收尾

原 `a9d33c13-6c87-4c2f-b9b5-e41462dec488` 转运仍失败，没有 verified Windows 工作树。原本机 pack/SSH 已收不等于远端原 owner release。

本轮依据用户既有“同意仅做异常收尾”授权，经独立 v3 SOURCE_ONLY_PASS 后，对精确旧任务单次执行：核验 SID、创建时间、父链、image、command SHA/decoded seal 并保持稳定进程句柄，只终止原 PowerShell `12344`；原 Git wrapper `32464` 与 indexer `30764` 自行退出 `128`，没有扩大终止集合。三份新观察者 handle 的 terminal wait/close、owner 终态后与最终的空子树复核、新 journal handle close 均有真实回执。bootstrap、SCP、原收尾 SSH 均 exit 0、原输出已收。

独立实际结果复核为 **`PASS_CONTAINMENT_SUBTASK_ONLY`**，报告 SHA256 `b6caa2b0e067236196c4c46a4752b543bd0752c131ebf375a24c7ced31ccf274`。其结论仅为 **`contained-not-original-release`**。旧远端原 wait/pipe 证据缺口永久保留 **`FAILED_UNCOLLECTED`**；新观察者 Wait 不补原 Wait，不签原 release、不启动 v3 源码转运或 Windows 构建。原 scope 和历史证据未删除。

## 2. AWS：用户报告两台，当前一台已实证

| 身份文件 | 当前核验结果 | 边界 |
| --- | --- | --- |
| `~/.ssh/live.pem` | `ubuntu@13.55.35.250`，Linux x86_64，hostname `ip-172-31-21-121`；约 100 GB 可用磁盘、4 GB RAM；strict 已存 host key 登录 exit 0 | 当前 PATH 无 AIH、Go、Node，两个候选源码目录不存在；未部署 AIH 服务或执行桥接业务 |
| `~/.ssh/aws.pem` | 当前第二台地址未证实；旧 `54.178.88.80`、`16.178.55.97` 均 SSH banner timeout；连接上述已证实的 live 主机返回 publickey denied | 不把历史地址当当前机器，不混用两把 key，不接受新 host key，不扩大网络扫描 |

另使用上述新构建 Darwin CLI **真实执行 `aih ssh`**，在 live 主机读取实际 `/etc/os-release`：远端 hostname/架构/cwd 正确，410 bytes，SHA256 `cf72627ff81aef345d0a9f3807eb80f1035e0f80fe2932d12d94efc02fd68104`，原 native wait 0、输出收齐。远端写入0。操作入口误设了不受支持的 `AIH_HOME`（规范名称为 `AIH_HOME_DIR`）；所建临时目录已移除，但这不证明 CLI 使用了它，原收据的“Home 隔离/共享 Home 未改”声明已通过独立 erratum 撤回，原 bytes 保留。只签实际远端只读命令，不签本机状态隔离、RemoteFS/桥接应用字节/整包通过。

已按独立有限计划总共执行四次明确配对观察，原 wait/输出收齐。known_hosts 最新 Sydney DNS/IP 具有同一 host-key 指纹，只证明同一身份的别名。AIH `ssh_connections` 当前无 AWS 记录，不直接改库猜登记。

`aws.pem` 原 mode `0644` 经独立计划复核后，在同一 owner/dev/inode 的原文件 descriptor 上只收紧为 `0600`；owner、size、mtime 未变，未读取、复制、派生或输出私钥内容。未修改 SSH/系统代理/全局 Git 配置。

## 3. 仍未通过的出口

- **Linux 交叉构建**：本机下一次单目标准入仅有 `34605821952 B`，低于同一 `35030827008 B` 门槛，缺 `425005056 B`；该次 compiler 未启动。没有为继续编译降低 floor、扩大清理规则或改到 AWS 编译。
- **W4**：新 gather 两目标制品、Windows 单次实际 gather、完整 direct/relay/三节点矩阵仍需原条件及新实证。
- **W7**：C3 / IMPORT / journal / pager / authority 完整迁移门未由本次构建关闭。
- **W8**：无活跃 24/48h，不承诺已失效的旧 ETA；新机器可用不等于长期验收已开始。
- **W9**：新的可信制品、实际权限、Windows/Linux 隔离后端、真实应用字节/轮换/撤权/恢复、正式服务/开机/签名发布仍待验收。两组 HTTP 和服务/控制源码修复获限定独审通过，不替代这些出口。
- **清理**：未删除测试产物、旧 scope、分支或 worktree；不清 peer 热缓存或不可再生证据。既有已执行清理名单不能重算。独立盘点未确认直接可删项目；闭环不能由删证据制造。

## 4. 原始证据位置与交付状态

- 本轮：`.test-artifacts/closure-continuation-20270101/main/bridge-single-target/`（integration、原构建、BUILD_INFO、Linux 未准入、Windows 原收尾）。
- AWS：`.test-artifacts/closure-continuation-20270101/main/aws-rediscovery/`（独立计划、四次原 SSH、key mode-only 收据）。
- 旧 SOURCE 审查/异常脚本各 revision：`.test-artifacts/closure-continuation-20261231-r17/main/bridge-policy-owner-20261231/`；旧报告均保留。

桥接源码 checkpoint 仍在原 owner 分支，**尚未 main 落地/push、未安装启用**。本页记录有限实证，不是全交接完成签收；文档提交/远端核验另以本轮 Git 原收据为准。

## 5. 同轮后续：清理保护的源码缺口已修，不扩大旧构建资格

完整固定源码独审在旧 `5b37075` 发现 `FULL-SOURCE-001`：候选 ticket 被消费后，原 Dispose/retirement 仍 UNKNOWN；既有 `ArtifactInUse` 只查 pending/live snapshots，可能放行删除候选专属制品。结论来自源码调用链，**没有声称实际发生过误删**。旧 BLOCKED 报告保留。

Main 只在原隔离 owner 的 `internal/runtime/pluginhost/artifact_usage.go` 增加 `+6/-0`：沿用 `opMu.TryLock → r.mu.Lock`，查询既有本地 `retirementGateLocked`；原收尾未确认即保持“仍在使用”。不发 RPC、不等待原资源完成、不清除 UNKNOWN。扩展的 51-path 冻结清单证明原 50 blobs 不变。独立有限补审为 **SOURCE_ONLY_PASS / FULL-SOURCE-001 CLOSED_SOURCE_ONLY**，报告 SHA256 `606c43156042975735f1832ce3b85977edc30a40b66c93e59688b8410b4d45d2`。

该一文件修正已显式 scoped commit **`e4b410fb8495889acd778a55ef72f6237f67801b`**，原 owner clean、51 committed blobs 与冻结 pins 全匹配、主 index bytes 未变。**仍未 main 落地或 push 源码；新 51-path source 未编译/运行，旧 Darwin 构建仅资格旧 5b37075，不能替代本次修复的真实验收。**

11:25:52 CST 新物理样本空闲 `34409656320 B`，单目标准入仍为 `35030827008 B`，缺 `621170688 B`；原 ps wait0、Go 名进程样本为空但不等于未来 slot 准入。未启动新 compiler/runtime、未降低门槛、未清 peer 缓存/证据或停止应用。原文档交付 `2342429b3e239e626581c0d679291bdf2f325141` 已推送并由原 `ls-remote` 核同 SHA，仅含当时两份文档，不含桥接源码。四包 OPEN 等总边界不变。
