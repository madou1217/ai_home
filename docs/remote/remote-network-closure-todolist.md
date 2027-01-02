# 远程网络总交接 · 执行待办总账

更新时间：2027-01-03 03:20:29 CST。owner：Main。

**总交接未完成：W4 / W7 / W8 / W9 四包 OPEN。原件只有 W1–W9，没有 W10–W12。**

## 现在在做什么

**本机磁盘清理已完成并提交推送，现已转回项目推进**：冷 Go cache 已实际删 12.509 GiB；已合 clean 临时实体 worktree 清 3、失效登记清 16、已合临时 branch 清 17。yibi 第一段纯缓存/旧 Java 中间物实际删 1.536 GiB；用户随后明确本机 APK/HAP、截图、日志和验收包也可删，第二段已实际删 83.011 GiB（31,556 叶），另清生成报告 0.334 GiB（3,384 叶）；yibi 合计 84.882 GiB。删除前后 Git/dirty/index 不变，输入 fixture 保留；Data 盘样本可用约 125.09 GiB、使用率 72%。不是只盘点或待许可。明细及边界见 `docs/remote/local-disk-recovery-20270102.md`；不递归清空 `.runtime`、不把剩余源/数据库/SDK/Git 当垃圾、不动远端。

清盘后已实际执行已审29a原生入口：**W4-06/07/08 三个有限子项已独立实际 PASS**，Windows accept/Mac dial 两向各64KiB、同SHA/确认/EOF，Mac侧normal-close按冻结合同通过；原48213 wait0，17本地子工具含coordinator预期wait130，Windows两原owner release真实收齐。c85旧制品不重标最新Main或远端新构建；用户决定的后续构建只走remote，清盘后未在本机编译。当前推进 **W4-09 的 Mac dial→Linux accept 单方向**：既有原件保持；2027-01-03已fresh核Linux原制品SHA、HOME真实盘容量、wlp3s0源IP与物理描述，新私有Unix worker/driver f86e315f 已审后真实调用一次，原80503 wait1全收；stage-create因aih-build父目录0775在mkdir前拒绝，0Linux setup/probe，不给业务PASS。原件与claim保留，下一全新be219c18 scope已在HOME0750父目录实际运行，原91209 wait0全收、两端各64KiB/ACK/EOF/sameSocket，独立actual PASS（`a45be5b8…`）仅本格，已scoped commit/push `087b9b45f`；随后新3e4be92f Linuxdial→Macaccept原37566 wait0全收、独立actual PASS（`d753ca74…`），不降门槛或重放。不重放旧once、不在本机build。本轮Mac→Linux明细见 `docs/remote/2027-01-03-linux-native-pair-checkpoint.md`，Linux→Mac见 `docs/remote/2027-01-03-linux-native-reverse-checkpoint.md`。前一阶段Linux真机资格及两方向Mac/Windows结果如下：Linux真机已使用现有Go1.27.5完成c85精确源码远端资格构建，原compiler一次wait0/40.397s，Main原工具全收；独立actual PASS，未运行Linux网络或签矩阵；同一W4-09新scope已实际Windows dial→Mac accept，两端各64KiB、原工具全收，独立actual PASS（本reverse SHA `d454f7e35b895bf5e688bd3c16131af57ee6e5a1d8fdf07cc9b0a10d1a85c06e`）。明细见 `docs/remote/2027-01-02-native-windows-mac-actual-checkpoint.md`。W7原C3产品接入缺口、W4/W7/W8/W9仍OPEN，24/48h未开始。原37项现13完成/历史限定、24未完成，7Group保持；原临时Edge后来不可连，最新Linux备注未成功同步UI，常用Edge Default同步仍缺。

分组执行顺序：W4 → W7 → W8 → W9 → 环境/同步与历史边界复核 → 最终清理；环境硬依赖在对应任务前核实，不以顺序为由空等。每个子项完成后同步真实证据、WebUI任务和本总账。

本清单共 **37 项：13 项已完成或历史限定，24 项未完成**。这是可执行子项计数，不等于完成率或W包签收率。历史限定事项的勾选仅表示保留原签收范围，尤其W2不是本轮完整全平台/生产通过。META-01只有常用Edge配置实际可见并验证留存后才勾选；已连接临时配置窗口的通过不能代替它。

## 如何看

WebUI真实路由为 `/ui/studio/markdown-editor`，待办参数 `markdownView=tasks`。建议使用专用工作区“远程网络总交接 W1–W9”，不要与个人待办混在一起。

现有实现将任务保存在**当前浏览器配置+站点origin的IndexedDB**，不是服务端共享表；不同浏览器、配置、域名或端口不会自动同步。仓库这份文件是持久总账。若常用浏览器中没有清单，用待办页“导入 Markdown 清单”导入下方纯清单；导入是追加不是去重，已有同代码项目不要重复导入。

## 本次实际可见范围

- 已操作现有 `dictionary-preview` Edge会话的新标签页，不关闭或改动原原型标签。该会话的浏览器配置是in-memory，因此**不承诺关闭该浏览器进程后仍保留**；本轮验证的是页面刷新留存。
- 当前origin：`http://127.0.0.1:9527`。工作区ID：`d62cbc1a-bbe5-4f5b-b993-5fb616386525`。文档库ID：`980898bf-27fb-4db9-90cc-17a6a10039ad`。
- 同一浏览器配置中打开：`/ui/studio/markdown-editor?markdownView=tasks&markdownWorkspace=d62cbc1a-bbe5-4f5b-b993-5fb616386525`。W4-06详情ID：`85bbe226-e450-4686-984f-61b5e6cc75bf`。
- 常用Edge配置未同步：原扩展连接30s超时，remote-debugging9222连接拒绝。未启用隐私权限、复制用户profile、直接修改LevelDB或借系统自动化绕过。
- 在常用窗口看到空清单时，可用现有“导入 Markdown 清单”粘贴本文件清单区完成该配置首次导入；导入追加，不要对已有编号重复导入。本文件和小范围结构化导出确保临时窗口关闭后仍有可靠总账。
- 本轮浏览器证据与仅该工作区的数据导出保存在 `.test-artifacts/closure-todolist-20270102/`；不导出浏览器token/cookie或其它工作区数据。

## 执行清单（可直接导入 TodoList）

- [ ] META-01 · 待同步 · 将这份清单同步到常用 Edge 配置并验证留存
- [x] W4-01 · 已完成 · 五个已审源码文件集成并落 main
- [x] W4-02 · 已完成 · 本次源码 Darwin / Windows 串行资格构建
- [x] W4-03 · 限定完成 · Windows 单次 STUN 与公网 srflx 历史观测
- [x] W4-04 · 已完成 · 本次源码、文档推送及远端 ref 核验
- [x] W4-05 · 已完成 · 本次 Windows 私有 TEMP 精确清理并保留日志
- [x] W4-06 · 限定完成 · 29a 原生入口及原工具流/owner 收尾已实际独审
- [x] W4-07 · 限定完成 · c85 原绑定及本次严格资源准入，非最新 Main 资格
- [x] W4-08 · 限定完成 · Windows accept / Mac dial 双向64KiB原生QUIC实证
- [ ] W4-09 · 进行中 · 4/6发起方向已actual，余2方向及三物理/NAT待验
- [ ] W4-10 · 待处理 · 同一业务 direct → relay → direct 恢复和续传
- [ ] W4-11 · 待处理 · 统一产品入口、发现/身份与路径证据
- [ ] W4-12 · 待验收 · 按原退出条件签收完整 W4
- [ ] W7-01 · 已核缺口 · 待 C3 资格与 live IMPORT 产品接入
- [ ] W7-02 · 待处理 · 超过旧累计上限的容量与长期归档
- [ ] W7-03 · 待处理 · 迁移与掉电、前后像、崩溃恢复验收
- [ ] W7-04 · 待处理 · headless 自动采集/粘贴及证书维护
- [ ] W7-05 · 待验收 · 三节点生产候选接入并签收完整 W7
- [ ] W8-01 · 待处理 · 新三节点 READY 后重新开始独立时钟
- [ ] W8-02 · 待处理 · 连续真实运行满 24 小时
- [ ] W8-03 · 待处理 · 连续真实运行满 48 小时
- [ ] W8-04 · 待处理 · Wi-Fi、睡眠、IP变化、磁盘满及崩溃故障矩阵
- [ ] W8-05 · 待处理 · VS Code 同条件及四网络性能对照
- [ ] W8-06 · 待验收 · 独立审查性能、长期运行并签收完整 W8
- [ ] W9-01 · 待处理 · broker / bridge 正向真实业务、轮换与撤权
- [ ] W9-02 · 待处理 · retirement UNKNOWN 下 GC 保护真实异常分支
- [ ] W9-03 · 待处理 · Windows / Linux OS backend 与签名 helper
- [ ] W9-04 · 待处理 · 开机服务、正式发行制品、证书与回滚
- [ ] W9-05 · 待验收 · 独立安全审查、分批生产验收与最终交付
- [ ] CLEAN-01 · 已清本地历史产物 · Go12.51GiB＋yibi84.88GiB，最终清理仍待
- [ ] CLEAN-02 · 已清部分 · 3实体树/16失效登记/17已合分支，未合保留
- [ ] ENV-01 · 待核实 · 确认第二台新 AWS 的真实配置与身份
- [x] HIST-W1 · 历史限定 · W1 按已签收的当前设备替代范围保留完成
- [x] HIST-W2 · 历史限定 · W2 仅保留历史限定通过范围
- [x] HIST-W3 · 历史限定 · W3 按已签收的当前设备替代范围保留完成
- [x] HIST-W5 · 历史限定 · W5 按原退出条件与授权设备替代范围保留完成
- [x] HIST-W6 · 历史限定 · W6 剪贴板流式化按已签收范围保留完成

## W4-09：六个独立发起方向

此表是 W4-09 内部拆分，不增加 37 项总数。每格必须独立发起；一次连接内的双向收发不能算两格。**当前 4 / 6 格已有限独立实际 PASS，2 格未验收**，三物理与网络/NAT归属仍另有证据缺口。

| 发起 → 接收 | 状态 | 已有证据 / 下一动作 |
|---|---|---|
| Mac → Windows | 有限 actual PASS | 29a once；两端各 65536 B、ACK/EOF/sameSocket；Faraday `812261f3…`。 |
| Windows → Mac | 有限 actual PASS | 3a545374 once；两端各 65536 B、ACK/EOF/sameSocket；Faraday `d454f7e3…`。 |
| Mac → Linux | 有限 actual PASS | 新be219c18原91209 wait0；两端各65536B/ACK/EOF/sameSocket，17本地child/34raw、Linux5+1/12raw及两原owner release齐；Faraday `a45be5b8…`。首轮f86安全拒绝原件保留。 |
| Linux → Mac | 有限 actual PASS | 新3e4be92f原37566 wait0，Linux真实dial/Macaccept，各65536B/ACK/EOF/sameSocket、全部原工具和两Linux owner release齐；Ramanujan `d753ca74…`，不由前向双向payload推定。 |
| Windows → Linux | 待处理 | Linux 与 Windows 目前同 `192.168.3.x`；成功也不等于异 NAT 验收。 |
| Linux → Windows | 待处理 | 须独立发起，不能由 Windows → Linux 的双向 payload 推定通过。 |

新 Linux 运行 root 将放 `/home/model/aih-w4-linux-pair-<newUUID>`，父目录HOME已核uid1000/mode0750且实盘空间充足；`aih-build`共享父目录0775不满足guard，不chmod它，也不放容量不足的远端 `/tmp`；直接只读复用已核资格制品，不本机编译、不重标最新 Main。Mac loopback coordinator 和 SSH 反向隧道仅承载控制，不是第三物理节点或原生数据转发证明。当前 WebUI 无可连接浏览器会话，最新正文尚未同步到常用 Edge；未重复导入或直接写浏览器数据库。

下一 Windows→Linux 的source-only接线计划已留证（`next-windows-linux-source-plan.darwin.json`，SHA `9bf12024…`），**未实现/未运行**。两远端各需独立原setup身份bootstrap与控制route，Windows旧收尾/超时及raw返回仍需有限改造；不能直接拼接旧已消费脚本。Linux/Windows同LAN的srflx/hairpin与原distinct-public gate范围须明确，不静默删安全/验收门禁，也不把同LAN成功称作异NAT通过。

## 各项完成条件

| 编号 | Owner | 当前状态 | 完成条件 / 真实边界 |
|---|---|---|---|
| META-01 | Main | 待同步 | 已连接Edge窗口37项和刷新留存已核；常用Default配置扩展连接超时、CDP拒绝，未同步，保持open。不能把浏览器本地保存当服务端或跨配置同步。 |
| W4-01 | Main | 已完成 | 精确5paths +179/-2；已交付f46daeda源码，main交付点4f8a17082。原088b/0452报告保持。 |
| W4-02 | Main | 已完成 | 两目标原wait0、双EOF/close、组空、scratch齐；绑定f46daeda，不拿旧65e产物替代。 |
| W4-03 | Main | 限定完成 | native wait0，STUN1尝试/1成功；外层driver编码失败exit1保持。不是QUIC/direct PASS，候选已过期。 |
| W4-04 | Main | 已完成 | 4f8a17082交付点已push及原ls-remote核对；后续同伴提交另计。 |
| W4-05 | Main | 已完成 | 原41909/a72ed4 wait0；3个已核SHA文件+2空子目录+空root；本地原件保留。 |
| W4-06 | Main | 限定完成 | 29a原native48213 wait0，17原子工具双EOF/close与34raw pins核齐；其中coordinator预期SIGINT wait130不改为0；Windows两原owner release/journal close均收齐。原b154失败不升级、不重放。 |
| W4-07 | Main | 限定完成 | 原c85两制品/source/bound保持，freshfree134344028160B/final134342205440B满足35836133376B gate/34628173824B floor；本次无新build，不签最新Main或远端新资格，不承诺未来容量。 |
| W4-08 | Main | 限定完成 | Windows accept/Mac dial同一原生认证QUIC两端各收发65536B，同SHA、32B确认/EOF；Mac dial正常关闭true，Windows accept该字段false原值保留，符合冻结合同。812261f3独审PASS仅此once，非反向角色/完整三节点矩阵。 |
| W4-09 | Main | 进行中，未完成 | Mac↔Windows两个独立发起cell已实际独审；Linux c85真机build资格已签。当前Mac dial→Linux accept新HOME私有root scope原91209 exit0、两端字节与原工具已收齐，独立actual PASS；首轮共享parent0775拒绝原件保持；Linux→Mac新3e亦独立actual PASS；还缺Windows→Linux、Linux→Windows两方向及三物理与网络/NAT归属完整证据，不把不同私网或公网出口直接视为不同NAT。 |
| W4-10 | Main | 待处理 | 限定同操作故障/恢复，保留身份/路径/应用字节与生命周期证据，不用分开的成功拼成连续恢复。 |
| W4-11 | Main | 待处理 | 让真实业务使用Fabric统一调用及身份/授权边界，不把独立探针等同完整产品接入。 |
| W4-12 | Main | 待验收 | 前序真实矩阵和异常收尾全部通过并审查，代码提交/push、文档和资源清单一致；目前W4 OPEN。 |
| W7-01 | Main | 已核缺口，未完成 | 当前Main仍为C2私有bundle/预测；C3提交2d996c61及十pin/两独审存在但未入Main，原owner临时树已不存在、旧once未消费。I_PREP/live authority/journal/runtime pager仍缺实际接入；先fresh C3整合资格及七CLI，再推进live事务，不能重复实现或偷升业务状态。 |
| W7-02 | Main | 待处理 | 证明历史完整认证、旧版本明确拒绝、索引/归档策略真实可用；既有批次成绩只在原范围内有效。 |
| W7-03 | Main | 待处理 | 用真实CLI及运行数据验证一致性、回滚与恢复，保留失败和原件，不新增测试用例。 |
| W7-04 | Main | 待处理 | 落实真实自动路径、长期运维/证书轮换，不把静态配置或手动执行当自动接入完成。 |
| W7-05 | Main | 待验收 | 前序容量、恢复和产品接入满足原退出条件后独立审查；目前W7 OPEN。 |
| W8-01 | Main | 待处理 | 真实mount/source/身份/版本/资源全就绪才启动，旧中止48h信用0；当前没有活跃24/48h运行。 |
| W8-02 | Main | 待处理 | 记录真实起止、持续负载、异常和资源；中止不得拼接补时，不提前勾选。 |
| W8-03 | Main | 待处理 | 按该轮独立时钟真正到时长，全部原收据和样本审查通过；不能用24h或运行中代替。 |
| W8-04 | Main | 待处理 | 真实物理条件、fail-closed与恢复，不能只用模拟响应或相同网络多次跑充数。 |
| W8-05 | Main | 待处理 | 给完整p50/p95/p99、CPU/内存/流量/错误率和比较条件，不用短窗吞吐签长期可靠性。 |
| W8-06 | Main | 待验收 | 原时长/矩阵/基准/日志及资源收尾齐备；目前W8 OPEN。 |
| W9-01 | Main | 待处理 | 源码52paths及最小运行已做；仍须真实应用字节、proxy/文件/process业务与轮换撤权，不把拒绝当正向通过。 |
| W9-02 | Main | 待处理 | FULL-SOURCE-001源修已closed source-only；真实UNKNOWN-GC分支验收仍缺，不能由正常释放推定。 |
| W9-03 | Main | 待处理 | 完成真实系统隔离、helper签名/权限、跨平台完整业务；版本启动不等同backend验收。 |
| W9-04 | Main | 待处理 | 真实服务注册/启动和升级回滚；既有K02限定成果不自动关闭全部发布/运维需求。 |
| W9-05 | Main | 待验收 | 按原授权范围实际部署验收，源码/本地/部署/生产分开；目前W9 OPEN。 |
| CLEAN-01 | Main | 本机子集已清，最终仍待 | 冷Go12.509GiB＋yibi纯缓存1.536GiB＋用户明确可弃的本机安装包/截图/log/验收归档83.011GiB＋生成验收报告0.334GiB已精确删；非授权源/输入数据/keys/活跃进程保留，不批量清.test-artifacts；总交接最终清理仍OPEN。 |
| CLEAN-02 | Main | 已清部分，未合保留 | 已精确清3实体树/16失效登记/17已合临时分支；原未合Curie/Halley refs及无法clean证明的relay树保留，无force/prune/reset/rebase；最终清理不勾完成。 |
| ENV-01 | Main | 待核实 | 用户提供aws.pem/live.pem；目前只实证live一台，第二台地址尚无可靠绑定，不猜IP/扫描或重放旧认证矩阵。 |
| HIST-W1 | Main | 历史限定 | 引用12-31累计签收；不扩成全平台生产复验，也不重复实现。 |
| HIST-W2 | Main | 历史限定 | 不代表本轮完整全平台/生产通过；如范围变化必须重开明确子项，不偷升为完整复验。 |
| HIST-W3 | Main | 历史限定 | 引用12-31累计签收，不把缺失provider/账号模型冒称真实验证。 |
| HIST-W5 | Main | 历史限定 | 包含真实正常/异常释放限定业务签收；不扩成W4 QUIC或整产品生产PASS。 |
| HIST-W6 | Main | 历史限定 | 原专项与提交交付保留；W7长期容量/产品接入继续独立待办。 |

## 当前证据与交付

- 总交接原件：`/Users/model/Downloads/AIH-remote-network-handoff-2026-12-06.md`；只追加，不覆盖历史。
- 累计W包状态：`docs/remote/2026-12-31-remaining-goals-runtime-checkpoint.md`。
- 1月1日跨平台/业务限定检查点：`docs/remote/2027-01-01-runtime-and-aws-checkpoint.md`。
- 1月2日W4真实结果：`docs/remote/2027-01-02-w4-gather-checkpoint.md`。
- 原本轮证据：`.test-artifacts/closure-continuation-20270102/main/w4-gather/`。其中 `continuation-final-real-state.main.json`、`serial-build-receipt.main.json`、`actual-windows-once/offline-recovery.main.json`、`actual-and-landing-review.faraday.json`、`actual-windows-once/scope-cleanup.actual.main.json`、`final-doc-push-and-ref.main.json`分别记录状态、构建、原字节恢复、独审、清理与远端ref。
- W4制品资格源码 `f46daeda7e444092c107dd8cd76ba909ae9aee0f`；已核远端交付点 `4f8a17082bd71fa0733a12ceb93f1619a481b4b0`。并行Main后续前进不重标这些制品。
- Windows单次CLI原native0 / STUN1/1 / 公网srflx成立，但原聚合driver outer1保持，候选过期，不签QUIC/direct/全W4。

### 本轮分组推进的实际状态（1月2日）

- 证据根：`.test-artifacts/grouped-closure-20270102/w4/`。
- 首次pair `.test-artifacts/grouped-closure-20270102/w4/first-pair-original-failure.main.json` 保留 outer exit1、原生Windows流和缺失Mac/coordinator原始流事实；后续只读 `.test-artifacts/grouped-closure-20270102/w4/first-scope-retirement.actual.main.json` 只证明当前原owner PID不存在/无scope PE/原journal可独占读取，不补原wait或把失败改成PASS。
- 新source `native-pair-29a817fe-3217-4d42-81d9-698725d96f34/manifest.json` SHA `ef17476c332c7bdf490a86d56d9e227f4e230e09a5cf5f0d80a842e33d4ddcf6`；独审 `source-review.faraday.json` SHA `d810c911c4270d188113b02fc989b67293288b643dd6f90b6401158aa61a357a`，SOURCE_ONLY_PASS/blockers[]。
- `bound-manifest.json` SHA `9ea19f9f4e01615ac0f360b03279d5ce5a96f525d485abf81f3c742a5f2e9eb5`；绑定原c85两制品和BUILD_INFO，不把后来Main资格加在旧产物上；绑定独审 `bound-review.faraday.json` SHA `49677491032ef359e96d1344d3bdf2adce05d1bd4a644a0c45c390238e71d165`，SOURCE_ONLY_PASS/blockers[]，Main已逐pin复核。资源准入不是新许可层。
- 资源未达gate不run；Faraday独立有限资源盘点完成：`.test-artifacts/grouped-closure-20270102/resources/current-feasibility.faraday.json` SHA `d6286e936d998ba6595d989f5081ae1b3267fb6c35db0d3bdf082b3eb78d1c63`，指定范围合格可清0B，原制品/BUILD_INFO/两scope仍被引用、共享Go cache缺精确owner释放证明；不是全磁盘永不可清。14:52:44样本32702967808B，缺3133165568B。Darwin/Ramanujan原派发均实际503（无报告），不算已审；Main已接续W7只读核查。没有删除证据、peer cache、运行数据、worktree或branch。W4/W7/W8/W9仍OPEN，24/48h未开始。
- W7静态核查：`.test-artifacts/grouped-closure-20270102/w7/source-gap-inventory.main.json`。十个C3 Git blobs与原已审manifest完全一致；当前Main仅有其中五路径且都不是C3字节，另五新路径未落地。原C3 source和runner独审均SOURCE_ONLY_PASS，但不包含新build/CLI或live IMPORT。没有丢弃旧commit或按缺失临时目录推断可清。
- 本轮通过产品UI同步任务名称和原总账文档正文，刷新后核原37任务ID/分组/完成状态/引用及正文哈希；同步原收据 `.test-artifacts/grouped-closure-20270102/actual-grouped-progress-and-ledger-final-v2.main.json`（原保存/刷新/只读回读，正文SHA与当时版本一致，不绑定后续更新正文）；已核37原ID、7原group、10/27状态、所有引用保持及卡片最多4项。不同浏览器配置/服务端同步仍不在已交付范围内。

## 1月2日本机清盘追加（不替代原业务验收）

- 维护证据根：`.test-artifacts/disk-recovery-20270102/`；原 Go 三段 r5/stage2 边界 stop 与 stage3 exit0 均保留，没有重放 pending 或删除同伴新 inode。
- 用户后续明确允许删除 yibi 本机安装包、截图、日志与历史验收归档；此前“保留原包”是旧授权阶段边界，不能当成当前禁令。已审精确名单逐叶删除，不复制备份继续占本机容量。
- 本轮纯缓存 native14501、扩展历史产物 native27880、生成报告 native9531 均 exit0 且原 wait 已收；没有源码/测试/未提交代码改变，没有 build 或远端操作。旧 c85 两 binary/BUILD_INFO 与 driver 输入仍保留，未合 Curie/Halley refs 不清。
- CLEAN-01/02 只记实际完成子集，仍不勾最终清理；W4/W7/W8/W9 继续 OPEN。新增完整检查点见 `docs/remote/local-disk-recovery-20270102.md`。
- 当前连接的 Edge 原标签已被外部关闭；Main 只重新打开 Todo 路由，核原 37 项/7 Group 仍存在，未重新导入或创建重复任务。常用 Default 及服务端同步仍不冒称完成。

## 清盘后 W4 实际推进追加

- 原29a入口已实际执行并收原native48213 wait0；原result SHA `489ff2a0c398e2b61e29c8dc6e8965934b3a7a1d9b117f7fd0ac2693f10f09cc`；独立实际review `812261f335fd9b85a866bfcdd3d1a10a4ec138c8f025493fdaadee2f3ade1c7e` PASS/blockers[]，明确映射W4-06/07/08三个有限子项。
- 此次只将原37项中的这3项转为done；原ID/Group/引用不重建，现13/24。先前10/27是清盘检查点当时事实，不回写旧收据。该次WebUI保存与刷新回读仅绑定当时正文和13/24状态；后续Linux追加不重标该旧回读，也不声称当前UI正文等于新文件。
- 运行事实、原始收尾与正常关闭的非对称值见 `docs/remote/2027-01-02-native-windows-mac-actual-checkpoint.md`。下一项W4-09仍OPEN；Linux实际远端构建已完成、独立actual PASS，详见新检查点，没有本机compile或全W4签收。

## Linux 远端构建实际追加（不勾 W4-09）

- 新检查点 `docs/remote/2027-01-02-linux-remote-qualification-checkpoint.md`：r2 因独立 `/tmp` 容量门槛、r3 因真实 peer producer 均拒绝且0 compiler；两原失败保留，新 HOME r4 在 fresh Go0 后只执行一次 compiler，原5185 wait0及全部原流收齐。
- c85 Linux/amd64 产物 SHA `e993367ec11d92f6f7b753f3e9fbcf939142bbc1e8d4593e79561ab286ef2b23`；不重标最新Main、不把build升级成Linux runtime或三节点通过。独立actual PASS（SHA `6d15006f52d832640792affd90cbe47c05369fd39dbd4ce7f5efe29cd1baadb8`），临时源回收实际在 `/proc` 保护检查 PermissionError13 时删除前安全停止，原76438 exit1；actions/removed均空，0删除，保留待办，不绕权限。
- 角色反转 Windows dial→Mac accept 新scope已source/bound独审且实际原79514 exit0、各64KiB、两原owner release全收，独立actual PASS（本reverse SHA `d454f7e35b895bf5e688bd3c16131af57ee6e5a1d8fdf07cc9b0a10d1a85c06e`）；原source runtime_binding=null仍冻结不改，新bound与原实际另存，不勾矩阵。原37项/7组/13/24不变。原Edge临时连接已不可用、Default扩展式attach原30s超时；本轮最新Linux备注只先写仓库总账，未成功更新UI，不伪称已完成永久留存或同步。

## Windows 发起 / Mac 接收实际追加

- 新检查点 `docs/remote/2027-01-02-native-reverse-actual-checkpoint.md`：原3a545374 once原79514 exit0，Windows dial/Mac accept各65536B、同SHA/ACK32/EOF、sameSocket原生QUIC；normal-close仅Windowsdial true、Macaccept false。17本地原child为16wait0+coord预期130，两Windows原owner release均收齐。
- 已有Mac→Windows及Windows→Mac两个独立发起方向证据，不把双向payload补格或把Mac coordinator当第三物理机。当前独立actual PASS（本reverse SHA `d454f7e35b895bf5e688bd3c16131af57ee6e5a1d8fdf07cc9b0a10d1a85c06e`），W4-09及全部四包仍OPEN，任务计数不变；本轮最新内容未成功同步当前UI。

## 后续维护纪律

1. 接续先读本表和最新证据，不重新实现已签收的小项；同一编号持续更新，不反复新增同名任务。
2. 每次实际推进先更新“现在在做什么”、时间、owner；完成时更新对应待办、完成条件结果和证据。还没运行/只有source或build的项目不得勾成业务完成。
3. 遇到失败/阻塞保留原结果，写具体原因和下一动作。不要只有“处理中”，也不为了进度百分比减少验收范围。
4. WebUI任务与这份总账同轮更新；浏览器暂时不可连时先更新总账，明确显示尚未同步，不冒称自动实时同步。
5. 提交使用显式路径，保护并行dirty/index/untracked；不新增测试用例。旧scope、claim和过期候选不重放。
6. `.test-artifacts/`清理以CLEAN-01条件为准；运行数据、未合提交、活跃owner证据不删。
