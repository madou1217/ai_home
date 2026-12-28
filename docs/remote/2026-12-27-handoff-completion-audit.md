# 2026-12-27 原始远程网络交接完成度核对

## 结论与计数口径

**原始交接整体没有完成。原文件只有 W1–W9：按原包退出条件，W2 已有历史限定通过；W5–W9 共 5 包有明确未完成项；W1/W3/W4 共 3 包已有重要成果但退出证据未齐。即 8 包尚不能宣布全部完成，不是 9 包全未完成，也不是 98 个子项全部没做。**

> 计数纠正（2026-12-27T15:08:10+08:00）：旧版“0/9”把整体生产门禁扩大套到了各分包，现予纠正。六条全局门禁未闭合，不等于九个原包都没有完成；W2 的历史原包通过也不等于当前 release 的全平台生产复验。旧审计 JSON 和原始回执保留为历史，不改写旧结论的产生事实。

- 用户指定原件：`/Users/model/Downloads/AIH-remote-network-handoff-2026-12-06.md`，334 行、45,789 字节。
- 原件 SHA256：`ff2235642a2803a51cf8524bef94057b55912fda38ad2cba5f793fd5b4ac408b`。
- 原件第 152–168 行定义 **W1–W9**，第 52–69 行定义 **R01–R18**，第 192–289 行定义 **98 个历史子项**。原件没有 W10/W11/W12，不能虚构三包后再报 12 包。
- 初次核对基点：`1cbc2e03076735e7869d06e6bc72fcf7bc84ebfc`；本次计数纠正基点：`d34620bd5bd0d8e858ae26d8a17e9ffbeaeab978`。初次基点不冒称当前 HEAD；远端送达以相应独立回执为准。
- owner：本 Codex 会话 `01a2b205-936e-72f1-9525-b715e18de0cd`。本阶段新增本报告及 ignored 核对证据，并仅同步 `implementation-checklist.md` 的 C08 行及两处导读说明；不修改产品、同伴路径或原交接文件，不运行测试用例、不重放业务/故障、不部署、不删除。
- 依据：原件、当前仓库文档和保留的原始结果。没有把已有“历史限定通过”清零，也没有将其升级为当前版本全平台生产签收。

## W1–W9：按原包退出条件分别计数

| 包 | 已有成果（保留其范围） | 原包尚缺条件或证据边界 | 当前判定 |
|---|---|---|---|
| W1 RemoteFS 并发恢复 | 六写者同时 open、1200 唯一追加及同六 FD 跨 Server/session 重启继续到1320、外部写拒绝与原子替换已有历史实证；12-27 原生 FUSE 真实构建通过 | 尚未定位原件指定 Mac↔AWS 真 FUSE 链路上“实际在途写入响应丢失后不重复写”的完整退出证据；不以额外生产全矩阵否定已有成果 | 部分完成，退出证据未齐 |
| W2 Windows/WSL/Ubuntu | 真实 Windows 11 NTFS authority、WSL2 Debian 双角色、实体 Ubuntu 文件/Watch/恢复/权限隔离及链接支持或安全拒绝，已有五环境18/18历史报告 | 历史限定通过，不冒称当前 release 重新全验或全平台生产放行；Windows 原生 FUSE 不支持是明确能力边界，不否定已验 NTFS authority | 原包已有历史限定通过 |
| W3 远程工具/多 Harness | AGY/Codex/Pi/DSH 跨机 Mac 项目真实读写、命令、审批及退出/恢复已有记录；Claude/OpenCode 亦有真实本地工具成果 | Claude/OpenCode 的完整远程 marker→编辑→Mac命令→回读→退休循环尚未全证实；R03 的6个场景不等于6个Harness各通过，不额外要求所有账号/模型笛卡尔积 | 部分完成，退出证据未齐 |
| W4 P2P/发现/Fabric | 后续原生 IPv4 QUIC、Rendezvous 及双向内容已有成果；旧协调器持续不可用的说法已过期 | Windows↔Mac或物理LAN QUIC不能替代原定Mac mini↔Ubuntu Book真公网direct、三节点/不同NAT、fallback/resume的整条证据；公网IPv6仍为可选 | 部分完成，退出证据未齐 |
| W5 Overlay/Proxy | WireGuard真实握手、重启恢复及双向业务已有报告，受管Git出口可用 | 原范围内LAN真实路径仍欠缺；经WG路由的私网地址不等于LAN直连；原定撤销/断链无直出、凭据保护及回收边界仍须按实证结清 | 明确未完成 |
| W6 单代流式化 | 实现c2cec391d及前置d7f4e5f14已审查进主线；多平台专项、写满/取消及V7 Close-only通过；2204行同源22次CLI/18份capacity已限定独审；[容量路由预算与耗时评估](2026-12-28-w6-capacity-budget-and-timing.md)已结清，保留小负载耗时增加事实 | 原件5.3(3)所需AWS同版32代互补及完整W6签收/交接仍缺；限定路由的预算解释不外推为全进程RSS或FD硬上限，不把W7迁移或W8生产长跑倒灌为本包唯一门禁 | 明确仍有具体欠账 |
| W7 长期容量/产品接入 | 既有认证归档/换代机制保留；已存档ADR提案、旧版读取防护分析与Q1/Q2协议候选，均未升级为实施批准 | 整体设计/迁移审查、突破旧累计上限并保留全部认证历史、旧版拒绝/崩溃回退及三节点宿主/证书链；262144旧上限目标本身不等于突破上限 | 明确未完成 |
| W8 性能/长期可靠性 | 局部路径/流量/延迟及短期恢复已有证据 | 原定同条件网络/VS Code对照、完整指标、三节点真实24h/48h及切网/睡眠/盘满/崩溃矩阵仍未完成 | 明确未完成 |
| W9 安全生产交付 | 本业务切片源码/文档交付及部分权限/签名/服务已有成果 | 固定release各平台制品/签名/证书/OS隔离、独立安全审查、授权部署/迁移回滚/开机恢复及安全清理仍未结清 | 明确未完成 |

计数为 **1包已有原包退出覆盖 + 5包明确有欠账 + 3包退出证据未齐 = 9包**。待补证不是实现失败，历史限定通过也不是当前全局生产验收。

按原门禁核对的关键来源：W1见`2026-12-05-mac-aws-native-workspace-e2e.md:169–184`及`2026-12-25-fixed-candidate-real-closure.md:67–79`；W2见`2026-12-08-cross-platform-5env-r08.md:43–85`与`2026-12-08-remotefs-r04.md:40–52`；W3见`2026-12-08-aws-agent-mac-dev-r03.md:66–90`、`2026-12-08-multi-harness-r07.md:34–66`及`2026-12-07-harness-matrix.md:105–107`；W4/W5见`../reports/2026-12-12-device-routing-acceptance.md:27–45,73`及`../reports/2026-12-12-wireguard-recovery.md:23–42`。后续增量以`2026-12-24-closure-execution-ledger.md`的具体检查点为准，不由较早索引或旧memory覆盖。

## R01–R18 与全部 98 子项的覆盖

原 R 和历史子项都保留；不是只检查九个 W 名称。原件 98 个 ID 与当前 `implementation-checklist.md` 的 98 个 ID 完全一致，无缺号、额外项或重号。每个原始行/当前索引行已保存在核对 JSON 中。**这证明跟踪未漏项，不证明 98 项已经重新验收。**

| R | 当前可接受的结论 | 尚不能宣称的部分 |
|---|---|---|
| R01 统一目标 | 历史目标选择/实际启动分项存在 | 全 Server/Workspace/Harness/Provider/账号/模型组合 |
| R02 Connector | 历史文件/Job/审批/受控工具成立 | 所有原生 Harness 的权限/取消/恢复/退休 |
| R03 AWS 开发 Mac 项目 | 有历史 AWS Agent 非 Mirror 证据；本次 WSL 消费真实 Mac 源码 | 本次构建不是新的 AWS Agent 真实推理/全部工具验收 |
| R04 RemoteFS | 主线实现与限定并发/恢复成立 | 全客户端/平台/在途写入/生产故障矩阵 |
| R05 Watch | 有真实双向事件和历史多平台报告 | 所有 Harness watcher、跨平台重连重扫/缓存组合 |
| R06 Exec/PTY | 有历史正确设备/命令/PTY报告 | 所有审批/attach/取消/进程族及组件崩溃组合 |
| R07 多 Agent/Harness | 六类适配器与历史真实工具流程存在 | 全账号/模型/协议/协作/恢复组合 |
| R08 全平台 | 有五环境专项；本次是 Mac authority→WSL consumer | 每个平台所有 authority/consumer/权限/故障角色 |
| R09 SSH | 原件“限定通过”保留；本次交付经受管出口成功 | 全方向/认证/quoting/常驻/长期恢复 |
| R10 Fabric 安全 | 有身份/路径/指定业务证据 | 全 transport 生命周期、全业务撤销/失效拒绝 |
| R11 原生 P2P | 后续公网 IPv4 QUIC/协调路径成果保留 | 原定多节点/NAT/换网/回退恢复完整矩阵 |
| R12 双栈 | 双栈及限定择优报告存在；公网 IPv6 为可选 | 完整质量择优/重探测/故障组合 |
| R13 适配与回退 | WG/Tailscale/relay 等已有真实专项 | LAN/全部方向/跨插件自动切换与恢复 |
| R14 代理借用 | 原件“限定通过”保留；本次 Git 租约交付为专项 | 所有出口的断链无直出、权限/撤销/租约矩阵 |
| R15 Clipboard | W6 实现与多项真实故障子门禁已有增量 | 剩余 W6、W7 累计容量及宿主/证书/生产 |
| R16 性能/QoS | 历史局部测量保留 | 同条件完整 A/B、独立多出口与全部资源指标 |
| R17 可靠恢复 | 限定恢复及本次 journal 无未决成立 | 真实完整 24h/48h、生产组件/断网/睡眠/盘满/掉电 |
| R18 安全生产化 | 已有局部实现和本次源码/文档送达 | 固定发行与真实生产部署/迁移/回滚/开机/安全评审 |

原件第 327–332 行的 **6 条全局门禁仍均未完全关闭**：① AWS Agent 全平台/多 Harness 原生业务；② 三节点 Fabric/P2P 自动恢复；③ Proxy/Clipboard 及宿主完整链；④ 故障/性能/24h–48h/独立安全；⑤ 固定 release、真实设备与授权生产；⑥ 全量可追溯交付/清理。第⑥已有本切片的可追溯记录，但不是整个交接所有要求的最终交付。

## 最新成功与失败边界

1. 12-26 21:53 的 V7 **产品 Close-only 已限定通过**，不是仍停在旧 v2 的源码 BLOCKED。具体为固定 WSL/Linux 版本和 2204 行源、原生 close 出错、完整线程终态/源保护的单次验收，见台账 595–607 行。它不关闭最大容量、时钟与 AWS 等其他 W6 项。
2. 12-26 22:47 的原 pending/自然窗口只读观察有真实结果：active 32813、pending 32814、peer confirmed，旧 owner 属于不同 boot；完整已归档签收仍为 A60008/B60004。自然窗口虽已过日历下界，但原观察此前已失败，不能计为有效 24h。它们都是历史快照，不是现在仍活跃的进程证明。没有重放旧票、把旧 boot monotonic 跨启动折算，或以短观察代替 24h/48h。
3. 12-27 07:01 完成的是**异常辅助链收尾**；原停服时钟对照没有执行成功。不能将恢复收尾写成系统时间根因已查明，也不能为“完成”再停全局服务。
4. 12-27 08:29 成功范围：固定 `bf8fe3655` Mac authority→原生 Connector→WSL FUSE→Linux CLI/Server 构建→回写 Mac→双端摘要一致→自有链路收尾。两目标 exit 0；无执行新产物/生产部署。见 [真实业务构建](2026-12-27-remotefs-native-business-build.md)。这不满足原文要求的 AWS Agent 和 Mac 统一生产制品构建。
5. 本次重新核验业务 76/76、交付 34/34 清单项及两件 Mac 侧产物的全字节摘要，均与保留记录一致。交付结果原文为 `PASS_SCOPED_BUSINESS_DELIVERY_CLOSED_AFTER_LATER_EXIT_OBSERVATION`；其 `whole_W6_W7_RemoteFS_accepted=false`、`production_deployed=false`。
6. 原交付 helper 外层 exit 1、V1/V2 构建失败、各旧实验负结果均保留。后续独立复核不把原非零退出改写成零，也不把未确认清理/租约情况写成全局为空。
7. 12-27 13:25 完成一次2204行保留源资源仪器校准，原生capacity、前后源像/历史/claim、4条真实资源样本及两层wait/EOF均独立签收；结论仅为`PASS_SCOPED_SINGLE_SOURCE_RESOURCE_CALIBRATION`。满262144行资源预算、全生命周期峰值、A/B、自然24h和完整W6均未因此通过。原件与review见`.test-artifacts/w6-resource-calibration-20261227/`。


8. 12-27 13:58已收回Book首批3000代原件，21,000行协议日志获限定独审；6008仍是handle自报归档量，不能直接升级为总容量签收。14:11:28的最后一次保留只读快照显示原supervisor/controller/第二批仍live，不作为本报告时刻仍存活的证明；没有完整262144终态。
9. 12-27新Linux自然源实际生成三条消息后，prepare因权限冲突以exit1 / SETUP_STOPPED_NO_REPLAY结束。14:55同源补救只对批准的219文件执行0664→0600；243文件内容不变，264项manifest补证通过。原prepare失败不改写，没有重跑、替代消息或产品退休。补救独审SHA为`7308a6a6982074433c59259d3b79d416737e6f927ac2c9927dbd51b8fd9c8804`，本次重算其39件证据均匹配。
10. 三条原消息的`retirement-consent.pending.json`仍为`human_confirmation_received=false`、`native_dispatch_authorized=false`、`natural_24h_started=false`。原WSL pending与新Linux源是不同支线；不能使用历史总体同意伪造新三条消息级损失确认，不能用日历流逝替代有效24h窗口。这些属于后续执行真实进度，不改变上述按原包划分的计数。

## 2026-12-27 16:10 增量复核：不改变原包完成计数

- **独立计数复核仍为1包历史限定通过、5包明确欠账、3包退出证据未齐。** W1/W3/W4 的原指定闭环未找到新增完整证据（NOT_LOCATED，不等于实现不存在）；没有把全局生产门禁套成每个原包的额外条件。复核：`.test-artifacts/w7-archive-design-20261227/package-exit-count-independent-review.json`，SHA256 `1d3b45a032009840abadf1fdd22ac8567d9f28b6f19d67f0a2cb5d6a63e6e0bb`。
- Book原任务 `6e5c2520-ae8b-4b37-a890-bb8cb0c2f9ba` 的新只读样本是 **2026-12-27 15:54:28.623781 +08:00**：原boot及supervisor743374/controller743376/第三批1380273的身份匹配，当次均live，未见supervisor-final。**2137/12008只为handle自报**，不是第三批完成、数据库容量或本报告时刻存活。25件原证据/保护参考摘要复核一致；原wait/EOF/claim释放经独审，review SHA256 `51888a75de76c4db087546388730c3bf81d8e28e029f4f7d183489d37b491bb5`。保存旧指针后更新latest观察索引，未远端重跑、重启或重放。
- W7 [旧版读取防护分析](../architecture/2026-12-27-clipboard-old-reader-fences.md)在`441551e5abe80605223d187066056b5f6feb8938`送达远端，仅SOURCE_ONLY；[Q1/Q2协议候选](../architecture/2026-12-27-clipboard-hierarchical-protocol-candidate.md)的v1因outbox watermark规则被挡回，v2改为`W >= max(H,L)`后有限复审通过。v1失败原件保留，v2仅可按PROPOSED存档，**Q1/Q2未关闭，Q3–Q8仍OPEN**；没有产品格式注册、迁移或真实容量验收。
- 自然源三条测试消息仍未收到该消息级永久退役确认，`natural_24h_started=false`；现存AWS入口的真实SSH失败及`remote_result_unknown=true`继续保留。不能把一般推进授权当作消息损失确认，也没有把源码/文档交付写成AWS或自然窗口通过。

## `.test-artifacts/` 清理边界

用户原要求为“在所有闭环后清理”。目前未达到这一条件，本次**删除/移动 0 个文件**。13 GiB 量级占用不等于都是垃圾。原件第 303 行明确：历史部署包不是认证归档/生产数据/唯一未提交源码。

| 对象 | 本次处置 |
|---|---|
| 两个 `mail-1217/.../swift-cache/` 编译缓存叶子 | 可再生缓存优先候选；只评估叶子，不能扩大到 `tmp*` 或 `.ai_home` 全树。仍需归属/无写入和引用核对 |
| `network-review-1217/host/.npm/_cacache/` | 可再生 npm 内容缓存候选；不得连同配置/日志/运行目录删除 |
| mail/network-review/remote-plugin 的二进制和旧压缩包 | 需要逐文件证明版本、归属、当前运行/唯一回退或验收依赖；不是现成删除白名单 |
| W6 累计/自然历史/Close-only 目录、原件与 journal | W6 未闭合，保留；不能清空以腾空间或“重来” |
| 本次两件业务构建产物 | 位于 `/private/tmp/...` 独立 worktree，不在本次约 13 GiB 统计中；不能以清 `.test-artifacts` 的授权删除 worktree |
| 授权/已消费票、原始失败、日志/截图/清单、身份/见证/认证数据 | 必须保留；哈希不能还原已经删除的原字节 |

独立只读复核给出的精确**条件候选**如下，路径均相对 `.test-artifacts/`：

| 编号 | 只允许评估的缓存叶子 | 文件数 | 逻辑容量 |
|---|---|---:|---:|
| C1 | `mail-1217/tmpd9a6y34c/.ai_home/run/desktop-translation/.mac-build-1339459999/swift-cache` | 357 | 367,287,160 B |
| C2 | `mail-1217/tmpvrh1c2qc/.ai_home/run/desktop-translation/.mac-build-3160572794/swift-cache` | 357 | 367,287,160 B |
| C3 | `network-review-1217/host/.npm/_cacache` | 1,314 | 278,829,735 B |
| 合计 | 仅三个叶子，不包括父目录 | 2,028 | **1,013,404,055 B = 966.457 MiB，约 0.944 GiB** |

C1/C2 各为 304 个 PCM、52 个 Swift module 和 1 个时间戳；C3 为 657 个内容项及 657 个索引项。检查到的叶子/祖先非软链，叶子中未见特殊文件或多硬链接，二次元数据稳定；没有读取约 1 GiB 的缓存载荷。这些是缓存形态证据，不是文件内容的完整审查。

精确 lsof 和可见进程参数未命中这些叶子，只能表示观察时未见占用，不能证明原 owner 终结或不存在后续引用。真正清理还需全部闭环条件/删除许可、原 owner 无在用或待恢复任务的确认、C3 不是唯一离线重建来源，以及删除前的新鲜身份/内容范围/占用复核。逻辑容量不等于保证可回收的磁盘空间。 12-27 13:17独立metadata复核确认上述2,028文件/1,013,404,055B未变；58个一级项仅作分类，不扩展删除白名单。当前仍为0项可立即删除，报告见`.test-artifacts/w6-artifact-cleanup-inventory-20261227/cleanup-audit.md`。该历史报告中的0/9完成度文字已由本次计数纠正替代；其缓存metadata与清理边界不受此纠正影响。


本轮独立复核三个叶子仍是2,028文件/1,013,404,055逻辑字节；`st_blocks×512`合计1,018,585,088字节（非保证回收量）。三次逐叶限时lsof未返回匹配，仍不能证明owner退休、无待恢复引用或可离线重建。这三项依旧UNKNOWN，**立即可删仍为0项/0B**。复核仅metadata与占用观察，没有读取全部缓存载荷或执行重建；报告`.test-artifacts/w7-archive-design-20261227/cleanup-three-leaves-review.json`，SHA256 `a86fdce34bcbc8e9816212d7c81f8f4fb14d7481f0f03a19eeca4e0b9f7cd23f`。未删除、移动或清空任何文件。

`mail-1217`、`network-review-1217`、`remote-plugin-closure-20261211` 是二进制、发布/回退包与原始证据的混合目录；`meadeo-1217` 存在 holds/live/restore，其他目录有数据库、回退制品或页面截图。它们均不在删除白名单。没有“可删 13 GiB”或“所有二进制都是重复”的结论。

## 下一工程入口与交付

- 完整目标仍按当前台账的 **W6 → W7 → 完整 RemoteFS 联验 → R16 → R17 → R18** 推进；正常 SSH 业务及已有组件不因 P2P/W6 尚未闭合而停用。
- 后续容量与自然窗口执行须分别保留原Book任务、旧WSL pending和新Linux源身份。新Linux源下一门禁为三条原消息的真实损失确认，以及独立审查后的同源退役新许可；不得执行未审草稿或重用旧票。执行前仍需刷新源像/boot/owner与时钟资格，不降配额、不缩短窗口、不关闭认证、保护或全局时间服务来“过关”。
- 本文和本次原始核对 JSON、C08 索引纠偏是审计交付，不是业务/生产验收。审查通过后按显式 pathspec scoped commit；提交/推送结果另存本次证据，不循环追加“最后一次提交”。

证据目录：`.test-artifacts/handoff-completion-audit-20261227/`。`source-and-evidence-verification.json` 保留原件所有要求/历史索引、当前对应行、基点、暂存区/同伴路径及上述摘要核验；`cleanup-conditional-candidates.json` 保留三个条件候选和独立检查的明确限制。该目录整体 ignored，不提交证据文件。


## 2026-12-28 再核：8包未完整闭环；清理只列精确候选

**回答“这个完成了吗”：没有。** 原件SHA256本日重核仍为`ff2235642a2803a51cf8524bef94057b55912fda38ad2cba5f793fd5b4ac408b`。原158–166行只定义W1–W9，325–334行为全局退出门禁；W10/W11/W12未定义，不能算成三个未完成包。独立范围复核见`.test-artifacts/w6-cli-ab-20261227/handoff-scope-audit.arendt-20261228.json`，SHA256 `61d85f182e505f3f039a25fee58eca98ece51c7b3191f393a8c29ace141d4686`。

| 当前计数 | 包 | 口径 |
|---|---|---|
| 1包历史限定通过 | W2 | 保留2026-12-08五环境18/18历史结果，不冒称当前release全平台生产复验 |
| 3包退出证据未齐 | W1、W3、W4 | 分别欠指定在途丢响应不重复、Claude/OpenCode完整远程循环、公网三节点/NAT/fallback-resume完整证据；不是判定已有实现全失败 |
| 5包明确有未完成项 | W5、W6、W7、W8、W9 | LAN/撤销fail-closed，AWS同版32代互补与完整W6签收，长期容量/迁移产品接入，真实长期与故障矩阵，正式安全发布/部署回滚；W6限定容量路由预算与耗时评估已结清 |
| **合计8包未完整闭环** | **W1、W3–W9** | 不把98个历史子项全部计为未完成，也不把全局生产门禁回填为W2失败 |

### W6最新真实增量，不改变上述计数

run6现已取得22次原生命令、18份capacity和38源像，原runner及后续collection均有wait0/双EOF；171成员重组经Dirac实际完整性独审，Curie独审通过18份完整capacity与contract相等、38源像及前后anchor一致、收尾与锁释放，结论仅为同源业务/资源观测通过。六对非采样小负载CLI中A(map)wall中位80ms、B(streaming)110ms，配对差中位35ms，不能报告性能提升。GNU-time原始RSS继承floor未知，采样存在partial，原预算/完整W6判定仍false。业务独审及完整数据边界见[资源账本run6节](2026-12-27-w6-resource-accounting.md)与[执行台账](2026-12-24-closure-execution-ledger.md)。Book原任务终态、有效自然24h/48h与全局交付不能由本次测量替代。

### `.test-artifacts/`清理分流

本日有界`du`快照为 **14,064,500,736B，约13.10GiB**，70个顶层目录；这是分配块快照，不是保证可回收量。18个目录按证据/活跃支线保留，52个其他owner/用途尚未闭合。独立盘点：`.test-artifacts/w6-cli-ab-20261227/artifact-cleanup-inventory.laplace-20261228.json`，SHA256 `5bae3ab81d5e64d792773ef7520ceb2a20272933268e9ddabf38ad907119ed2c`。

下表路径均相对`.test-artifacts/`，**仅是条件候选，不是已批准删除清单**：

| 精确缓存叶子 | 分配块大小 | 删除前剩余条件 |
|---|---:|---|
| `mail-1217/tmpd9a6y34c/.ai_home/run/desktop-translation/.mac-build-1339459999/swift-cache` | 368,119,808B | 原owner确认无active/pending/recovery引用；只删此叶子，不扩大父目录 |
| `mail-1217/tmpvrh1c2qc/.ai_home/run/desktop-translation/.mac-build-3160572794/swift-cache` | 368,119,808B | 同上 |
| `network-review-1217/host/.npm/_cacache` | 282,345,472B | 同上，且确认不是唯一可用的离线依赖副本 |
| 上述三处合计 | **1,018,585,088B，约971.4MiB** | 精确叶子本地lsof未见可见打开句柄，不等于owner退休或无恢复依赖 |

另有六处`__pycache__`共176,128B（172KiB），位于`flow-plugin-1217`、`actions-1219`、`remote-network-closure-20261224`、`browser-verify-us`、`network-review-1217`、`mail-1217`；`.pyc`对应普通源码存在，但同样未取得owner释放确认。九处条件候选合计约971.57MiB，不与父目录重复相加。

**立即删除白名单为空；本轮实际删除0文件、0B。** “所有闭环后清理”的前提尚未满足。W6/Book/natural/RemoteFS的原wire、许可、失败、journal、源合同、wait/EOF和独审必须保留；`mail-1217`、`network-review-1217`、`remote-plugin-closure-20261211`均为混合目录，不可整目录删除。不能仅按旧日期或`tmp/build/release`名字判断；两个prunable worktree元数据不是13GiB数据，未执行prune，不纳入本次空间收益。


## 2026-12-28 后续进展：不是新增未完成包，也不是整包签收

- W6已有单capacity路由的预算解释与耗时评估限定签收；详见[路由预算及耗时专页](2026-12-28-w6-capacity-budget-and-timing.md)。此前“耗时解释未结清”的描述对应当时状态：本次已确认并保留小负载+20–40ms成本，不称性能提升。AWS完整32代和超出该限定范围的全包合并验收仍未完成，故8包未完整闭环计数不变。
- 当前固定提交c9a7f398d在Mac完成Linux x64、Darwin arm64、Windows x64官方构建，三条命令真实exit0；手册明确跳过，未运行新产物、安装或部署。不是当前release全平台生产验收。
- Book最新已独审观察为2026-12-28 10:43:20 +08:00：原supervisor/controller/batch19当次live；handle自报108008行、851/3000，非已验容量。四批12000轮/84000事件的已签收量未变；没有重启原任务。自然确认/有效24h及清理条件也未因此满足，仍未删除任何文件。


## 2026-12-28 第5–18批原件及AWS新准入增量

Book已收回并独立核验至第18批：**54,000轮、378,000 events、54,000跨批唯一ID**，替代此前“仅四批日志已签收”的当前进度，但不是262144数据库容量签收。采集器本机claim变量遮蔽导致原外层exit1，失败原件保留；一次新本机postflight独审通过，仅关闭该异常，不倒改exit。AWS新一次合法入口探测仍SSH255、无metadata，管理面仍无AWS候选；不推断实例不存在/离线，也不擅自换路。详见[原件、异常和AWS边界](2026-12-28-book-batches-and-aws-entry.md)。**8包未完整闭环、自然确认与清理前提均未改变。**


## 2026-12-28 15:00 原包计数与清理现况刷新

本次重新核对指定原件（SHA256仍为`ff2235642a2803a51cf8524bef94057b55912fda38ad2cba5f793fd5b4ac408b`）与当前本地交付，**原文仍只有W1–W9：W2历史限定通过，W1/W3/W4三包退出证据未齐，W5–W9五包有明确欠账，合计8包未完整闭环**。W10–W12未在这份原文定义，不列为完成，也不虚构成三个新欠账。

| 未闭环包 | 当前最小欠账；不否定已完成的局部成果 |
|---|---|
| W1 | Mac↔AWS真实FUSE在途写入响应丢失后的不重复写退出证据 |
| W3 | Claude/OpenCode完整远程marker→编辑→Mac命令→回读→退休；真实模型身份及跨机链路 |
| W4 | 原定Mac mini↔Ubuntu Book公网direct、三节点/不同NAT及fallback/resume整链证据 |
| W5 | 原范围LAN真实路径、撤销/断链无直出、凭据保护及租约回收 |
| W6 | AWS同版完整32代互补、整包签收与交接；已通过的局部容量路由预算不重列为未完成 |
| W7 | 新长期分层/迁移实现、超旧累计上限完整历史、旧版拒绝/崩溃回退及三节点产品接入 |
| W8 | 同条件性能对照、完整指标、真实三节点24h/48h及切网/睡眠/盘满/崩溃矩阵 |
| W9 | 固定release跨平台制品/签名/安全审查、授权生产部署、回滚/开机恢复与安全清理 |

W3已审八文件提交`bb7da47a5ae5681628fa6133bd29e64934137f88`已在主工作区安全快进，候选tree与独审一致；主线合入前后两条登录源码及同伴未跟踪测试文件的内容hash、非owned索引项均保持不变。Darwin隔离验收为**16个全新HTTP请求、3个进程分支**，不含有效模型生成，不据此关闭W3或全交接。详见[推理入口限定交付](2026-12-28-authenticated-inference-ingress.md)。本轮未写或执行测试用例、未重跑业务、未部署或改动运行中的共享Server。

### 新鲜清理快照（不是删除许可）

- 独立有界盘点时间：`2026-12-28T14:59:34.615614+08:00`；`.test-artifacts/`为**15,130,865,664B，约14.09GiB**，106个一层目录。该数为当次分配块，不是全部可回收量。
- 再次确认两处`mail-1217/.../swift-cache`各368,119,808B，`network-review-1217/host/.npm/_cacache`为282,345,472B；三处合计**1,018,585,088B，约971.40MiB**。精确叶子本次lsof无可见句柄，但原owner退休/无恢复依赖和删除许可仍缺，**仅列条件候选**。旧六处字节码候选本轮未重新核验，不把旧值加进本次合计。
- 两个先前prunable路径现为不存在且不在当前worktree清单，当前清单无prunable标志；本轮没有prune，不再把旧prunable状态当作当前事实。
- W3新入口原始运行/失败/独审、W6/Book/natural/RemoteFS原wire与许可/回执/日志/源合同继续保留；`mail-1217`、`network-review-1217`、`remote-plugin-closure-20261211`不得按顶层目录整删。
- **立即删除白名单仍为空，本轮删除0文件/0B。**这不是要求永久保留全部缓存，而是逐路径满足owner释放、无占用/恢复引用及相应授权后再删；不能以本轮局部PASS冒充“所有闭环后清理”。

另有仓库外构建worktree `/private/tmp/aih-w6-current-release-8j2fw52t`约3.7GiB，本次`git status --short`和`git log main..HEAD`均为空；构建owner确认本会话没有在途/待恢复依赖。它仍仅是条件清理候选：先确认并保全`bin/native`可能仅存于此的三平台制品、BUILD_INFO/哈希，再核实其他进程/会话占用并取得明确worktree删除许可。此空间不计入上述`.test-artifacts/`或三缓存合计；本轮未删除。

清理原件：`.test-artifacts/w6-artifact-cleanup-inventory-20261227/cleanup-refresh-20261228.json`；SHA256`8a4ba72f002aff8d9ce65ba8491f0103e4d0704964d8f754bf51ea07b4e74223`。计数与主线保护回执：`.test-artifacts/w3-inference-ingress-20261228/handoff-checkpoint-20261228/`。
