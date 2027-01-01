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

## 6. 2027-01-01 逐项收口：源码检查点已落 Main，非全目标放行

按用户“一个一个收，打碎了”推进，本节替代 §5 中“尚未 main 落地、尚未新编译”的当前状态描述；历史原件不改写。

### 6.1 资源维护与审查边界

新候选严格保留原 Go cache 根、mtime/atime 双 24h、最多 4096 叶 / 1GiB、44 个编译器排除项及历史 consumed 名字/原 inode 排除规则。Main 非作者独审后实际 unlink **41 个冻结 hash-d 叶**，分配空间估计 **1,065,398,272 B**；原全机 free **34,969,686,016 → 36,035,203,072 B**，不是保证独占回收量。没有删除源码、测试证据、运行数据、worktree、分支或热缓存。

v1 因 exact lsof 输出非空而停止，删除 0；其 1802B 输出未保留，不能追认当时具体占用者。另起 v2 原观察在持有本 owner 目录 FD 前完成 exact lsof（wait1、双流0），原规则不降低，失败原件保留。独立实际复核确认精确 41 叶及 journal 一致，但指出 **CACHE-ACTUAL-001：consumer 分类证明不足**；因此不能把整份维护称作“所有原 guard 已独立通过”，也未发现越名单删除、实际热缓存引用或误删。41 名字/身份自此已 consumed，不重放。

### 6.2 最新源码与三平台真实构建

隔离 owner 先合入 committed Main `f897ceef8`、`d5d0e2a8a`，保留所有同伴提交；原 51 pins 不变。真实 CLI 暴露了 `ValidateManifest` 的 typed permissions 与 trial-load 宿主 JSON-map 边界不一致。Main 仅在 `cmd/aih/plugin.go` 添加 12 行 JSON materialization，独立 **SOURCE_ONLY_PASS**，显式路径提交：

`65e76e893836ef5f3084efadcf7aa336a9d7c898` — `fix(plugin-cli): materialize canonical manifest before trial load`

新的 52-path 源码已在 Mac 串行构建，各原 compiler wait0、双 EOF/close 齐、全部 helper 收齐、原组无残留，自有 scratch 已移除；没有新增测试用例：

| 实际目标 | SHA256 |
|---|---|
| Darwin arm64 | `7ea3cb2988ed1cae8d6254ce999f02d84a44d67e0d0e38cec079b79bd707935e` |
| Linux amd64 | `357d65d287e0221f994bfecf21b0da189927aa695466e34f53b96ef1881c81ea` |
| Windows amd64 | `b4f398fbeddc6eaaf6892717487c08299dc31549965f603e717c8f2c79436538` |

编译入口 v2 的正常路径实证保留；后到的独审仍指出 terminal journal、helper 异常 ownership 和缺失产物判据的异常路径问题，不能拿正常构建通过替代异常安全通过。v3 补上共享 helper 账、final save 失败降级、独立 log close、NOFOLLOW/正大小/稳定 fstat/实际 hash 判据；最新三构建使用 v3，**compiler-entry 审查为明确 SELF_REVIEW fallback，不宣称独立 entry PASS**（原 native reviewer 新轮429）。源码52独立审查与该入口边界分开。

### 6.3 已发生的真实运行及保留失败

- 新 CLI 桥接清单校验 exit0。raw `--load` 对 bridge / processSnapshot 仍因缺实际受信制品与真实确认绑定 exit1；原 canonical 类型错误消失，**不是 broker 正向可用**。
- 仓库现有 LibreTranslate 插件在真实一次性 Node 宿主内返回 `prepared`、CLI wait0；先前缺 `@deepseek-ai/cordis` 的失败保留。仅临时复用现有 main `node_modules` 链接，无复制/安装，验证后只移除本 owner 链接。未请求外部翻译、未自签或补造权限，宿主子进程原 Wait 没由 CLI 单独公开，不额外宣称。
- 新 native `aih ssh` 在 `live.pem → ubuntu@13.55.35.250` 严格已有 host key 下真实读取 `/etc/os-release`，410B / SHA `cf72627ff81aef345d0a9f3807eb80f1035e0f80fe2932d12d94efc02fd68104`，原 transport wait0；使用正确 `AIH_HOME_DIR`，不恢复旧 Home 未改声明。
- Linux 新制品仅上传私有0700 TEMP，远端核对上述 SHA。首次裸 `--version` 因缺安装包 metadata exit1，保留原件；随后在同一已核 dev/inode scope 补上本 exact source 的单个 `package.json`（非源码树复制），原应用 wait0 / 输出 `1.0.0`，双流收齐，私有目录实际移除。**仅 package-metadata-complete binary smoke，不是完整发行包、插件 backend 或生产部署验收**。AWS 未编译、未安装常驻服务。

### 6.4 源码交付及剩余退出项

独立 `PASS_LIMITED_SOURCE_CHECKPOINT_LANDING_PLAN` 后，Main 从 `d5d0e2a8a` 安全 FF 至 **`65e76e893836ef5f3084efadcf7aa336a9d7c898`**，精确52paths；主 index 前后空，6个同伴 dirty 源码及未跟踪文件 SHA 不变。原 push exit0，远端 main SHA 以同目录 `remote-main-verification.main.json` 的真实结果为准；本节文档提交另核。

仍 **W4/W7/W8/W9 OPEN**：没有 broker 正向实际应用字节/轮换/撤权完整业务，没有 retirement UNKNOWN 下候选 GC 分支真实验收；尚无完整 native Windows 业务/backend/gather；无新活跃24/48h；OS backend/服务/签名/生产门未通过。第二台 AWS 当前地址仍未由本机记录确认，已证 live 一台不算两台。保留所有未完成证据，不批量清 `.test-artifacts/`；已合入 owner worktree 仍保留，未删 branch/worktree。原定义仅 W1–W9，未凭空新增 W10–W12。

本节原件根：`.test-artifacts/closure-continuation-20270101/main/one-by-one-closure/`（各 target `BUILD_INFO.json` / 原收据、实际 CLI、Linux TEMP、Main landing/push/ref、独审与失败原件）。


### 6.5 后续最小项：Windows 私有制品启动，不等同完整业务

同一 `65e76e893836ef5f3084efadcf7aa336a9d7c898` 的 Windows PE 已在现有 DB Windows 连接的私有受保护 TEMP 中核对精确 SHA，实际输出 `1.0.0`，原生 SSH 命令 exit0。v1 自写监督计划被独审 BLOCKED，未执行；改为原生 exec 工具持有 SSH/SCP session、PowerShell 原生继承流。v2 在 PE 启动前因 `$HOME` 只读变量碰撞失败，原件保留；独审后的最小 v3 仅改 `$privateHome` 并保留旧脚本，同 scope 新动作恢复成功，未重放原 bootstrap。

验收仅为 native SSH exit/output + 受保护私有 PE 版本执行；不声称单独公开 Windows child 原 Wait/pipe/handle 收据、不修复旧永久 Wait 缺口、不关闭 W4 gather 或 OS/backend 门。stderr 的 222B 原 OpenSSH 服务端升级/协商提示完整保留，未静音，不作生产安全通过。

私有 TEMP 清理：独立限定源码审查后，仅精确4个已核SHA文件、empty home、empty root非递归清理，原生session18132 / terminal a052b7 exit0。cleanup stdout明确scopeRemoved；stderr保留OpenSSH提示及3条CLIXML模块初始化progress记录，经有界XML解析无Error流；初次本地parser拒绝额外progress的原失败保留，未重放远端cleanup。仅本次本地空carrier Home另行移除。所有本地原日志/制品/失败和独审原件保留；没有生产安装、服务重启或全局配置变更。§6.4 的 Windows 未完成项现在特指完整业务/backend/gather，而不是声称从未做过这个有限启动。W4/W7/W8/W9 仍 OPEN。原件 `one-by-one-closure/actual-windows-private/`。
