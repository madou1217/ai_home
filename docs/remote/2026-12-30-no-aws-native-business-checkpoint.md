# 2026-12-30 无 AWS 原生业务实跑与正常收尾

> 后续实跑见 [2026-12-31 检查点](2026-12-31-remaining-goals-runtime-checkpoint.md)。本页下列“尚未启动”等句子仍保留其12-30历史时点，不能覆盖12-31的全新48h实际开跑记录。

## 结论

**23:02 CST 续行实证：W5 新 LAN 已完成实际独审；代理释放确认、W7 七 lane 索引审计、W9 安装 CLI 完整性三段源码已入 main 并推送。三机原生文件系统单次基线已完成，48h Remote Workspace owner 已冻结但尚未启动；新代理完整生命周期和 W7 后续集成仍在推进。此增量不改变第26.4节的整包计数，也不启动全闭环后的清理。见第27节。**

**21:15 CST 当前原包累计：W1、W3、W6 已在各自原退出条件和当前无AWS设备替代范围内闭环；W2仍为历史限定通过。尚未完整闭环的是 W4/W5/W7/W8/W9，共5包；原文未定义W10–W12。见第24–26节。下文8→7→6均保留其对应历史时点，不重写旧结论；整个handoff和生产仍未完成。**

**20:32 CST 最新累计范围：W1 与原W6流式化工作包已按各自原退出条件及无AWS设备替代范围结清；W2保持历史限定通过，仍有 W3/W4/W5/W7/W8/W9 共6包未完整闭环。W10–W12原件未定义。见第24–25节；下文7包/8包均保留其历史时点含义，不倒改旧签收。**

**20:00 CST 最新累计签收：W1 在用户已授权的无 AWS 设备替代范围内闭环；W2 保持历史限定通过，仍有 W3–W9 共 7 包未完整关闭。原件未定义 W10–W12。见第24节。以下“8包”均为其对应历史 checkpoint 的当时口径，不倒改历史。**

**R9续行：用户已授权继续至全部需求完成，并指定 `gpt-6.1-sol / xhigh`。该路线已有全新实际HTTP200及精确用量记录；TCC全仓构建阻塞已修复、全仓构建通过并推送，见第18节。原Claude业务失败及8包未完整closed的事实不因此改写。**

**14:30 CST 后续：R7 Claude 仍失败；参数错误误报500的两行修复已提交主线 `4c0becf09` 并推送。原 R7 Tunnel/Connector/临时服务已实际收取，task key已撤销；Tunnel异常非零和Native consumer/lease UNKNOWN均保留。详见第15–17节；不是整体闭环或部署验收。**

**原交接未全部完成。** 原件仅定义 W1–W9；W2 保持历史限定通过，其余8包未完整关闭。 **新增实证（第12节）：OpenCode 已在无 AWS 的 M4↔实体 Ubuntu Book 路线上完成跨机读写、两层委托审批、权威命令、回读、同一 SessionID 恢复及两次 clean checkpoint；独审仅签该候选业务生命周期 PASS，不签整个 W3。**此次没有因 AWS 退役减少业务门禁，也尚未取得全 W3 工作包 PASS。设备替换基线已提交推送：`c5a17a202`、`2c8020021`，见[无 AWS 设备基线](2026-12-29-device-baseline-without-aws.md)。

第2–8节记录的 R2 历史阶段不是仅源码审查：在实际 M4 Mac mini 和实体 Ubuntu MacBook 上，曾运行原生 Hub/Connector/Gateway/Tunnel、完整 Stage 和 OpenCode 持久会话。**R2业务第一回合未完成：实际 read 调用后 end_turn，Mac 权威目录未产生 task-result.md，当时具体失败原因仍 UNKNOWN；后续原会话投影与固定版本源码取证已实证旧overlay的权限resource匹配缺陷，与原read拒绝一致；未证明它是该历史调用的唯一原因，原实际agent/mode与完整生效权限仍未重建（见第8节）。该R2阶段没有命令审批请求或实际权威命令效果证据。** 不把返回提示符、模型请求200、Stage成功或正常退出当作业务通过。

第2节所述 **R2 生命周期**的原工具均已终态收取；该旧 session checkpoint 为2轮、Closed=true、Dirty=false，四个旧依赖已经退役。此句不涵盖第10节之后的 R4：R4 的真实终态和未收尾项见第11节；不得跨生命周期混用“无 live 句柄”或 clean checkpoint 结论。

## 1. 实际设备与输入

- 本机：Mac mini Apple M4 / Darwin arm64 / macOS27.2.1。
- 配置 Book 的一次严格 SSH 身份观察：Apple Inc. / MacBookPro12,1 / Ubuntu26.04.1 / Linux x86_64 / uid-gid1000。Arendt 仅身份限定通过。
- 两设备路线不需要 AWS 节点；不据此推断模型 Provider 的外部部署位置。Windows 和可选 Intel Mini 本轮没有真机验收，不扫描 LAN、不唤醒设备。
- Mac 权威目录中独占生成65B私有 marker，文件及目录实际 fsync。内容只在权威端，不进入 prompt/argv/env/公开日志；没有预建 task-result.md。创建输入本身不是业务测试结果。
- 新私有模型入口仅允许 gpt-6.1-sol、provider codex、并发1、rpm6、tpm16384、日token65536；不用已下架 gpt-5.4。

## 2. 原始执行与明确边界

assembly：`.test-artifacts/w3-native-business-r2-20261229/assembly-c8968499-fbed-4d87-b614-e47ff2f42d92/`（下称 B）。

| 环节 | 实际结果 | 不覆盖 |
|---|---|---|
| Hub request `71f95c90-1dec-48ec-ac3c-bd9b468210b6` | Book新私有Hub与Mac转发实际READY、双端serverID一致；原工具16332最后正常exit0 | 非全部W3、多Harness或生产放行 |
| Connector `bafe10ec-1ee2-4c71-8bb6-dbbc77ab6d56` | enroll原wait0；Darwin structured-approved READY；原工具77492最后正常exit0 | connect正常owned SIGINT后wait130，不伪写其子进程exit0；未发生真实命令批准 |
| 私有Gateway `6da78e36-6122-4123-b241-f4b40dfcfc48` | 一次provision；初次catalog空保留，随后原owner status实际单模型ready；原工具34090最终exit0、key disable/readback确认 | catalog不是推理或未来模型可用保证；未改共享9527服务 |
| 推理Tunnel `8c2180fe-8c6f-471f-8e57-53ae7379cfcc` | 原工具41105实际established，Book loopback listener；最终原SSH/observer wait0、EOF/seals/close及移除观察 | SSH转发不是P2P，listener快照不是端到端challenge或sshd身份证明 |
| 新Stage `88f98945-b29a-4931-b6c1-6fe59334cf7c` | 新watch43864 exit0；Stage原工具32376 exit0；parent/transport complete、errors[]、wait0、EOF/close、claim release，四次现场listener/boot检查；远端staged=true/auth_config_created=true/executed=false | 不等于Agent业务成功；仅新独占root的真实制品/配置准备 |
| 原生OpenCode `e41341fd-49cc-4af7-8f5a-3732b1847280` | 原TTY16555真正进入持久会话，发送固定业务prompt及一次不调用工具的诊断prompt；最后/exit实际exit0 | 第一回合read后无结果文件；没有实际命令ask/APPROVE、Start/Stream/Release效果证据，不签业务PASS |

### 新模型真实请求与精确归因

单次Chat SSE请求取得HTTP200、精确model/nonce、stop、DONE、body EOF、close[]。首次一次精确trace GET虽然HTTP200，组合检查失败；保留原 `FAILED_OR_UNKNOWN`、原工具67953/子wait1和2.616秒，不倒填为成功。

之后另行新授权的**只读GET**仅查询原响应的实际 `x-request-id`，没有重发模型或模糊时间扫描：得到唯一 `codex / acct_4a833dc13a62526ef5ab / /v1/chat/completions / gpt-6.1-sol / 200 / succeeded` 行，实际output14。Dirac签 `PASS_HISTORICAL_CHAT_ACCOUNT_BINDING_ONLY`；上游协议/endpoint仍UNKNOWN，不能推断未来native每次使用同一账号。

证据：`.test-artifacts/w3-chat-trace-preflight-20261230/` 的原结果、原工具收取、Arendt限定结果审、`exact-trace-observation.main.json`、`actual-account-protocol-binding.dirac.json`。没有raw SSE独立重解析，报告如实保持该证据限制。

## 3. 实跑中暴露并处理的准备链问题

1. **Tunnel coordinator字段不兼容**：实际Hub报告字段为 `candidate_manifest_sha256`，旧读取为 `manifest_sha256`。修正一处字典键、直接pins后，Halley真实有限重审；原r4完整保留。另一次CLI遗漏必需参数在消费前直接失败，随后用正确入口启动；不隐去该操作失误。
2. **首次Stage binding错误引用observer dispatch**：materializer取最新dispatched，误选 `child=listener-observer` 而非真实tunnel child。watch35202正确exit1拒绝。保留全部原件后，新binding-only watch30648及精确child/pid/owner过滤通过；没有放宽lineage guard。
3. **首次Stage执行拒绝**：temporal改动后，transport和bootstrap内部仍固定旧input SHA，虽外部manifest映射一致仍会拒绝。parent实际子wait1、FIFO writer已写完并关闭；原stdout152B按隐私协议withheld，不能冒充看过原traceback。静态精确pin矛盾已独审。旧Stage单次request/permit/once保留，不重跑。
4. **新Stage独立请求**：只派生 `05-stage-r2`、新request/root/watch和immutable `plan.stage-r2.curie.json`，完整更新 input→bootstrap→transport 及下游Native引用。Main、Laplace和Dirac分别核内外引用；不重开四个活态owner。新Stage实际通过，见上表。

上述是本轮准备材料和实际操作结果，不是新增永久测试用例；`.test-artifacts/`材料没有提交到Git。

## 4. 实际业务失败及取证边界

同一原Native会话的首个业务prompt只要求通过正式原生文件链读取Mac-only marker、写结果、请求结构化 `stat -f %z task-result.md`（cwd `.`、pathArgs `[2]`）并回读；未注入marker内容，也未手工SSH读写替代业务。

- 实际输出3次非authority工具的脱敏标签 `unrecognized`，随后end_turn返回prompt；该标签覆盖所有非精确authority-exec工具，**不能据此判断MCP注册失败或权限根因**。
- 一次诊断prompt要求不调用工具，只复述已有工具名/固定code；模型报告工具read，status/code UNKNOWN。它是模型陈述，不替代typed runtime error。
- authority结果文件不存在；没有实际命令审批、批准或效果。正常关闭时mount统计lookupRPCs38、verifiedReadHits0、watchEvents0；不把统计扩展成完整文件语义证明。
- 私有PTY为普通文件，远端TTY合流；原工具exit0不能写成该PTY“两个pipe EOF”。Native正常退出与后续typed checkpoint合看，仅证明记录的clean-close资格，不证明全部OS子进程或业务已成功。

### 有限只读取证

一次checkpoint读取确认原实际SessionID `ses_d3d36e942ffeMiHID7TIYK4UkR`、Turns2、Dirty=false、Closed=true、原controller和policyv4；原childwait0、双EOF/close。Arendt签 `PASS_CLEAN_CHECKPOINT_RESUME_ELIGIBILITY_ONLY`，不是恢复许可。

为了确定实际工具错误，只检查专用profile：固定目录最多64项元数据，不读auth.json；实际发现opencode.db。首次SQL只读DDL观察wait1、固定拒绝标签，没有取得DDL。后续四固定文件lstat实际观察到WAL0B/SHM32768B；不归因具体创建者、不删除sidecar，不声称SQL只读等于文件系统绝对零写。

新一次mode=ro/query_only的精确SessionID投影，现场证实session_id索引、assistant消息3条；最终因 `post_metadata / FILES_CHANGED` wait1而失败。`rows=[]`不能解释为没有工具，拒绝结果不能升级为根因证据。未查credential表、未输出原始消息/输入输出/任意error正文，不用immutable忽略WAL。**停止继续盲开DB；失败原因仍UNKNOWN。** 后续应在产品层增加受限可观测字段，而不是扩大秘密采集或放开权限。

## 5. 正常收尾与交付

实际顺序：**Native → Tunnel → Gateway → Connector → Hub**。均在原期限内完成原工具收取：16555、41105、34090、77492、16332全部terminal0。四owner正常收尾记录在2026-12-30 01:25前后；Gateway本次key被disable并读回确认，Hub本地/远端claim释放。正常owner SIGTERM/SIGINT如实保留，不能写成“没有任何信号”；没有异常数字PID补杀、重启或消费票重用。

正常收尾独审：`.test-artifacts/device-baseline-20261229/normal-retirement-result-review.gauss.json`，`PASS_NORMAL_RETIREMENT_ONLY`，SHA256 `b87d2f03498e3c3338c04d21092490b12da6c5b934488eac2e7875d868f8bceb`。checkpoint独审：`checkpoint-observation-result-review.arendt.json`，SHA256 `4d42719c05b4a22ad1fd985204f80907b103dcb9df77ea269f526fac960f3b2e`。

**未提交产品候选仍保留**：`/private/tmp/aih-acp-trusted-mcp-curie-0vqofb2s/source` 中的四个OpenCode文件（linux/session-state/bridge/mcp）。源码R2独审与Darwin/Linux构建通过，不等于此次业务通过；因核心业务门禁未过，不把候选冒充已落main完成。原owner Curie保留修复责任，后续真实通过后按精确路径scoped提交、合main/push。不得删未提交worktree、覆盖主线或混入同伴源码。

## 6. R01–R18与下一步

| 原始要求 | 本轮后状态 |
|---|---|
| R01 统一目标 | 部分完成；本次真实两设备目标链运行，不是所有组合通过 |
| R02 Connector | 部分完成；新私有Connector READY/正常退役，业务工具链缺口保留 |
| R03 跨设备权威项目开发 | 部分完成；无AWS路线实跑，但首业务未完成，不替换为本地helper |
| R04 RemoteFS | 部分完成；此次只有有限mount/lookup迹象，不关闭协作写/丢响应门禁 |
| R05 RemoteWatch | 部分完成；本轮watch0不作完整Watch验收 |
| R06 Exec/PTY | 部分完成；真实命令ask/批准/执行仍缺，本次没有伪造APPROVE |
| R07 多Harness | 部分完成；OpenCode单次仍失败，其余Harness不能顺带签收 |
| R08 全平台 | 部分完成；本轮M4 macOS+实体Ubuntu，Windows/WSL/IntelMini未复验 |
| R09 SSH | 历史限定通过；本次新链实际可达/正常退役，不证明全方向长期矩阵 |
| R10 Fabric安全 | 部分完成，无新增全矩阵证据 |
| R11 原生P2P/NAT | 部分完成，无新增公网direct/NAT证据，SSH不计P2P |
| R12 IPv6 | 部分完成，本轮未复验；公网双机IPv6仍原定可选 |
| R13 多路径/恢复 | 部分完成，未关闭自动择优/fallback门禁 |
| R14 代理借用 | 历史安全路径限定通过，完整矩阵未完成；本次推送不用AWS代理 |
| R15 Clipboard | 部分完成；此前30批原件/有界写批处理限定证据保持，未新增完整容量/产品PASS |
| R16 性能/QoS | 部分实现、待完整验收；本次耗时不是性能对照 |
| R17 可靠恢复 | 部分完成；此次正常退役及clean checkpoint不是实际resume/故障/24-48h证明 |
| R18 安全生产 | 部分实现、待完整验收；没有生产部署、安全最终放行或回滚演练 |

下一实质工程是精确定位同一session的read失败：在专用adapter/观测层输出白名单tool身份、kind/status及固定错误类别，保留默认拒绝和真实审批，不输出title/rawInput/rawOutput/文件内容/凭据。该修复需独立审查、构建和真实业务；恢复必须保持实际session/controller/home/journal，采用新的依赖owner/许可，不把已退役票装成仍活。此建议尚未实现，不当作完成项。

**清理仍未执行：立即删除白名单没有因本轮增加。** `.test-artifacts/`包含未闭合业务证据、消费票、失败、runtime配置及唯一候选；不能整目录清空。用户“全部闭环后清理”的条件尚未满足；worktree/branch删除另需明确许可、合并与占用核验。本轮报告独审后仅scoped文档提交/push，原需求与98个历史子项保留，目标保持active。


## 7. 后续诊断候选的实际源码与构建结果（02:11前）

为定位实际read失败，Curie在原隔离候选中新增 `opencode_diagnostics_linux.go`，并仅修改 `opencode_linux.go` 的事件显示/turn委托与 `opencode_mcp_linux.go` 的三个真实MCP阶段观察hook。session-state、bridge与R2字节不变，不改默认拒绝、权限/审批或持久化规则。

- 只输出白名单Name/Kind/Status、固定阶段和本地序号；同call的PRIOR关联仅用于显示，绝不补给授权判定。每turn最多128call/256record；不打印Title、RawInput/Output、marker、凭据或会话标识。typed error无依据仍为UNKNOWN。
- 同步writer可能阻塞；不承诺诊断写入/收尾时延。MCP reply attempted只代表实际对应分支尝试回复，不等于客户端收到或完成注册。
- r3 manifest `6012c1f51463a92472cbf0cf9bc580d16c460135f80c7020d3e973432ea778e7`；Dirac源码独审 `SOURCE_ONLY_PASS` SHA256 `97d4e1eb34e2c11c48d41928f5a8400e1adcb7f468be294b5cfa482c9fe7c3a7`。
- Main在Mac使用官方 `scripts/build-go-cli` 构建Linux x64与Darwin arm64，原工具27929实际terminal0、两build原wait0，构建前后五源pin不变，旧R2两产物先保存。Linux新产物77447328B/SHA `468780c5b6da669ca18af67272d8cb778843d06bfb98fc247acbaa2a940986bc`；Darwin51604402B/SHA `c3e4e8a192731d1400dcd33f24f4de9aaeaea1914e0530428853fd8899962871`。
- Dirac逐产物有界流式hash及格式复核签 `PASS_BUILD_RESULT_ONLY`，报告SHA `3161488b3e64024880dc6e18165fb3758c8c9f821cbec2b0ebc34085d6043303`。以上**不是新runtime、业务、resume或生产PASS**，五源仍未提交或部署。

证据：`.test-artifacts/w3-opencode-authority-http-20261229/revision3-diagnostics/`，含原R2源码/构建保留、精确delta、source review、两原build回执、original-build-tool-wait与build-result-review。

### Same-session恢复的新实质缺口

只读追踪确认checkpoint `RuntimeDigest`绑定的是OpenCode binary而非aih CLI，所以单独更换诊断CLI不会直接改变此字段；但恢复仍要求原Scope、Workspace/Connector/RootIdentity/Journal和原account/state/config/OpenCode session。

产品有不重新enroll、复用原Mac state的Connector重连入口；仍必须保留原Hub持久DB、Mac connector凭据索引/exec-intents journal、Book account/state/mount及controller。**这些是代码入口与约束，不是当前已恢复的证明。**

原 `ConfigDigest`还绑定配置原始字节，其中包括已正常退休的临时Gateway URL/key。直接新建Gateway换URL/key会改变该摘要；重新启用旧key、忽略任意配置或修改旧checkpoint都不能用来“恢复成功”。现有安全凭据轮换兼容路径尚未闭合，原clean checkpoint保持不变。下一步先明确这一真实产品缺口，不重跑旧owner、不另开空profile/controller冒充原session恢复。


## 8. 权限resource匹配缺陷已实证；R4完成源审与构建，历史唯一根因未证明

本节是后续取证，不回写原业务失败为通过。原session `ses_d3d36e942ffeMiHID7TIYK4UkR` 的实际 `session_part` 记录显示唯一工具名为read、status=error、input.path分类为RELATIVE_MARKER；持久化错误精确为 `Permission denied: read`。保存的session permission为SQL NULL，不能据此推断错mode。只读SQLite事务取得DB/WAL稳定检查；SHM的mtime变化单列，未宣称文件系统绝对零写。

固定OpenCode v2.4.3 commit `4e517ca4987fd57daffef1b47dd16c31c165b114` 的官方read/FileAccess/Wildcard源码已逐件核Git blob：read在读取前先authorizeRead，内部target把cwd内路径转为相对resource，再做read权限判断。旧AIH overlay只放行绝对root与root/*。按固定源码对该in-root输入的推导，resource应为task-marker.txt，无法匹配上述允许规则而会落入blanket deny；这是已实证的源码匹配缺陷，与实际持久化拒绝一致。但原投影没有记录winning rule、完整历史生效policy或回调路径，实际agent/mode也未重建，因此没有证明它是该历史调用的唯一原因；SQL NULL不等于空的有效策略。没有因此修改ACP host路径解析或把未知transport错误当根因。

R4仅对原R3 `opencode_bridge_linux.go` 做13行新增/7行删除：policy v1→v2；read/edit允许cwd-relative resource后，以last-match-wins拒绝绝对路径、父级段与colon/machine路径；external_directory明确全拒绝；`aih_authority_exec`仍ask。其余四源逐字不变，无默认批准、本地exec fallback或checkpoint改写。

- R4 manifest SHA256 `20d56b6425e0d7041a750fcb39dc2e61a459d8ada25df0b1278729c5d1faba19`。
- Dirac独立 `SOURCE_ONLY_PASS`，报告SHA `4dea9b4c6b4bbddca6dc05c799ad6aac5615fef4b5a2f2800f9436a3e720b173`。
- Main使用官方 `scripts/build-go-cli` 构建：原工具24558实际terminal0；Linux/Darwin各原build wait0、双EOF、clean close，五源pin前后不变，原R3二进制先保全。最初manifest key检查失败发生在任何构建前，亦保留记录。
- Linux x64：77447328B，SHA `fec6cecf64f25e6d7418a6a22a8b9a6e183dffceb4568d998005a81d8477e20f`。
- Darwin arm64：51604402B，SHA `2a0f2d9254f3353883bcd960bb85616feddfce7b87fb7f24be764c75b59f3091`。
- Dirac结果独审 `PASS_BUILD_RESULT_ONLY`，报告SHA `1850f765625d5944dc5fdc4e8176a2ad3b3d48a2a95dcdd55565c143b21325be`。

证据：`.test-artifacts/native-read-rootcause-20261230/`、`.test-artifacts/w3-opencode-authority-http-20261229/revision4-resource-policy/`。构建不是业务、部署或恢复PASS。R4策略digest变化会拒绝跨策略恢复旧v1 checkpoint；旧checkpoint保持不变，新的候选只能标记为全新生命周期，不能冒充原session恢复。

## 9. 当前局域网元数据与Windows严格门禁结果

本机M4的en1为192.168.31.8/24；Book的wlp3s0为192.168.3.8/24、default192.168.3.1。它们不是同一IPv4网段前缀，此观察不证明不可达；没有peer probe或LAN扫描。

2026-12-30 02:56:35 CST，对已配置Windows `conn_fae2629609264aa7` 进行一次精确只读SSH/PowerShell元数据观察：实际Windows 11专业工作站版10.0.26300 / 64-bit，有线物理网卡Up、192.168.3.76/24、default192.168.3.1；WLAN2为Disconnected，其169.254地址不作为可用peer路线。Windows与Book仅能确认观察时同网段前缀，不证明peer互通或原生LAN/P2P成功。

原工具69255已terminal0，原SSH wait0、双EOF、clean close、4.563秒；严格JSON/schema/数组上限均通过。但stderr有222B的固定OpenSSH后量子密钥交换警告，违反预先empty-stderr条件，所以最终仍为 **NOT_PASSED_METADATA_OBSERVATION**。未抑制警告、未事后豁免、未重试、未启动WSL。仅保留结构化元数据事实，不升级为Windows新版验收或运行预检通过。原stdout未单独保留，结果审明确此证据边界。

证据：`.test-artifacts/native-lan-readiness-20261230/windows-network-observation.main.json`，SHA `ca6c517f5e2f0a03ad2031b5af11120db1124e6084e786ea5a81fab2c29fa2b3`；Gauss离线结果审SHA `d7b3f7b8bc75fc0c2ed10796e10bc99a55cd34a8b84b3cd50cdf4a6900c8fd24`。Intel Mini未探测、未唤醒。

下一条真实业务链采用M4单个私有aih-server合并Hub/Gateway，Book仍使用实体Linux native入口，最少依赖为新grant→M4 Connector→单strictSSH反向转发→fresh Book native session；在新server/grant/ports仍有效期间验证同session Close/Resume，避免先禁用grant再伪装可恢复。当前只完成路线源码可行性核对及候选准备，尚未据此宣称新业务执行或通过。

## 10. R4新生命周期真实跨机读写成功，等待实际人工审批（03:52 CST）

此处是**全新**候选生命周期，不冒充旧session恢复。新M4合并服务request `3f7bfad5-9fa4-4859-9dbd-c7a43baba9ed`，实际management52611/inference52612/grpc52613；新client key仅gpt-6.1-sol/codex、并发1和既有限额。实际私有catalog从空目录变为该模型ready；GET目录并非推理PASS。M4原生Connector实际连接workspace `wc-4ff639a2b4e1d399f7` / connector `cn-76a1d759d511a33ce4`，全新权威root/state/profile，marker仅在权威Mac生成，没有预建结果。

### 准备失败与收尾未被覆盖

- tunnel首次owner在公共PTY输出短写后拒绝，源码及实际两行journal证明尚未调用SSH Popen。Arendt核定后只向原PTY63457发送一次VQUIT，原工具exit1；仅异常终止/OS回收FD，不记clean close、不虚构SSH wait，旧claim保留。
- 第二候选原工具12526也在SSH Popen前公共输出失败；未记录errno，EAGAIN只是推断，不报确切运行原因。新known-nochild控制正常fsync/close后exit1；首次控制因误用未来issued_at被拒绝，随后实际时间控制才执行。两票均不复用。
- 新tunnel-r3在源审PASS后实际启动原SSH，动态反向分配Book management46821/inference39963，分别绑定M4目标52611/52612。原工具24523持有原SSH；此时仅分配/存活，不是退役wait或P2P通过。
- Stage前本地wrapper的匿名pipe fchmod在macOS返回EINVAL，发生在exec Stage与stage.once前。保留失败及尚未消费的输入/许可，独审后使用新私有0600 named FIFO作本地pre-exec续接；没有重放远端执行。
- 实际Stage仅一次SSH，原工具44059 terminal0、原SSH wait0/双EOF/clean close，helper wait0/双EOF/close、stderr0；Book全新root `[64512,8292201]`，CLI/OpenCode哈希匹配，staged=true/native_executed=false。Dirac `PASS_STAGE_ONLY`，报告SHA `d5ec6674b70621fde7f4b64f43c312d85445d69f2182f92f330f6ffc19fde3a1`。
- 首次Native SSH入口报 `FRESH_ADMISSION`并exit1。该guard在once前后均有，错误本身不能证明once未消费。Main随后独立一次只读lstat实际确认原root身份一致、native-start.once不存在，原wait0/双EOF/close；保留旧票/日志后另签155秒新票，再进入相同未消费start request/controller/profile。Book时钟稍慢只是可能原因，不认定唯一根因，不删除once、不放宽guard。

### 当前已经发生的业务与未发生的部分

真实Native原工具73642；controller `be0c185e-bb1c-493e-9954-8cf9124e250c`。固定模型入口实际产生read completed、edit completed事件。**Mac权威端task-result.md真实存在、72B，Main在私有内存核对其严格等于marker=加原marker一行，结果匹配。** nonce、文件内容和原始PTY不进入公开报告；raw仍为私有0600证据。

随后出现真实 **Harness tool approval**，请求工具aih_authority_exec，结构化命令为 `stat -f %z task-result.md`、cwd为`.`、pathArgs=[2]，对应本次Mac权威root。**Main未输入或模拟APPROVE，已经把具体命令呈交用户。** 当前还没有权威命令执行、第二层权威审批、命令结果后的原生readback、正常Close或同一新session实际Resume证据，不能宣告W3/全交接完成。

证据：`.test-artifacts/w3-native-business-r4-20261230/`，重点 `book-native/{stage-result.json,stage-original-tool-wait.main.json,stage-result-review.dirac.json,native-start-once-observation.main.json,live-real-approval.main.json}` 与 `human-approval-wait-checkpoint.main.json`。该等待checkpoint记录原活工具7041/55159/24523/73642和准确收尾顺序；截至本节观察时仍活，**不是终态回执**。原配置/最短依赖截止为2026-12-30 04:53:07 CST，不延长票据或伪装长期驻留；实际继续或取消均需保留真实审批和原handle收尾。

本阶段没有新测试用例，没有清理任何证据、runtime、凭据、worktree或分支；五个产品候选源码仍待业务/恢复审查，不为清空待提交而提前提交。原W1–W9计数不变：W2历史限定通过，其余8包尚未完整闭环。


## 11. 用户委托审批后继续推进：R4 原工具收取与真实 dirty checkpoint（09:27 CST）

用户最新明确要求自行决定和安排、能批准的自动批准。Main 已将此记录为**用户委托后由代理批准**：今后原真实 TTY 出现精确、低风险的 `stat -f %z task-result.md` 请求时，核对工具、参数、cwd、pathArgs 及本任务权威目录后直接批准；两道真实 gate 分别确认，不预排队、不改默认策略、不伪称用户本人键入 APPROVE。此授权不倒填 R4 尚未发生的命令效果，也不授权重放消费票、重新启用退役 key、改写历史 checkpoint 或丢弃同伴成果。

Main 于09:16通过原工具句柄收取：

| 原工具 | 实际收取 | 精确边界 |
|---|---|---|
| 合并服务7041 | 外层exit0；原server wait0，stdout/stderr均EOF且close；临时key disable/readback确认 | 已正常退役；不再沿用旧grant。公开退役收据SHA `23f604999e955c3a84eb47d1e453ef5e7811f07eca6dc6e0f45ca37bcaeeb0de` |
| Connector55159 | 外层exit0；原connect child wait130、owner SIGINT，faults为空；profile/enroll child均wait0，各流EOF/close无错 | 正常owned中断，不伪写child exit0 |
| Native73642 | 原外层工具exit1，无公开输出；私有ssh stderr仅关闭banner | 不能由外层退出推断内部clean close或命令通过 |
| Tunnel24523 | 原owner仍持有原SSH；截止已过但未自动发signal，`ownership_unknown=false` | 尚未取得适用退役条件；不按历史PID补杀，不签伪造的close/resume/final-close |

Curie随后单独一次新授权只读严格SSH观察原R4 root：原观察SSH wait0、双EOF/close、stderr0，root dev/inode及boot identity一致。真实checkpoint为 controller `be0c185e-bb1c-493e-9954-8cf9124e250c`、SessionID `ses_d3ca54f2affe3zU4n99djy1EJM`、**Closed=true、Dirty=true、Turns=0**；resume.once不存在。因此**R4不能合法resume**，不能把R2的clean checkpoint套到它，也不能改Dirty或换新session冒充恢复。

该观察没有发现本任务进程，但52个同UID进程的cwd/exe元数据无法分类，原结果明确 `no_live_consumers_evidence=false`；这不是“已证明没有消费者”。内部Native原wait也未由事后观察重建。保留缺口，继续有限分类及原owner异常收尾，不把业务失败包装成正常签收。

证据：`.test-artifacts/w3-native-business-r4-20261230/{delegated-approval-scope.main.json,original-terminal-collection.main.json}`、`mac-connector/attempt-457bb0f1-1427-4316-81d2-fddf136f5d9c/outcome.json`、`book-native/retirement-inspection-84fa7a82-0797-4f09-adb3-397f69b0ad0d/result.curie.json`。Raw PTY、marker、凭据不进入公开报告。

R5在全新request/root/controller/grant下准备最小复用链，**先完成源码冻结与审查，再启动有限寿命依赖**；原生read→edit→两层委托审批→权威stat→readback→clean close→同SessionID恢复→再次close，必须在同一有效key/endpoint/config窗口内实跑。已审helper继续使用局部profile-ID拼写`cp-w3r4-book/mac`，但存储home全部新建；相同局部标签不等于复用旧profile，无需为改标签重建helper。此时仅准备源码，不记R5业务PASS。

本次未新增测试用例、未删除证据或运行数据、未改五个待业务签收的产品候选、未动同伴路径；W1–W9计数仍为W2历史限定通过，其余8包未完整闭环。


## 12. R5 OpenCode 真实业务及同会话恢复限定通过（09:54 CST）

### 实际业务，不是另一次模型目录/编译绿灯

R5使用全新server request `5844f337-2327-4cc3-be04-0dff13433969`、Connector request `1636475e-bec8-4473-87cd-ae97b6a97f13`、workspace `wc-9926347db615178cd0` / connector `cn-d4714be82ca5fb5453`。M4权威目录、Book profile home/root/controller、grant与once均全新；只复用已审程序和局部profile标签拼写，不复用R4消费票/dirty checkpoint。实际模型为新私有入口当场可见并真正用于本轮推理的`aih/gpt-6.1-sol`；gpt-5.4未使用。没有AWS连接、部署或代理依赖。

| 顺序 | 实际发生及证据 |
|---|---|
| Stage | 原工具37084 exit0；原SSH/helper均wait0，stdin/双EOF/close无错、stderr0，Book新root dev64512 / inode8291945，CLI/OpenCode哈希匹配。单独Stage限定独审通过 |
| 原生读写 | 原Native工具75865；固定诊断的第1回合依序为read completed、edit-kind completed、aih_authority_exec completed、read completed，0 failed；edit-kind的Name是OTHER，不伪造具体编辑器名称。Mac-only marker未写入prompt，Mac权威task-result.md实有72B且私有内存比较严格匹配 |
| 两道实际审批 | Main先观察Harness的精确`aih_authority_exec`输入，再单独批准；随后观察Workspace authority的完整结构化命令与本轮connector/root/journal，再单独批准。各向原75865 TTY发送一次APPROVE，没有预排队、模型自批或默认审批策略变更。批准归属为用户明确委托下的Main，不是真人逐次手输 |
| Mac命令 | 实际launch `e3bc02f1-34b6-4126-88c0-532666ed63a3`，job `job-e3bc02f134b6412688c0532666ed63a3`；权威spool记录`stat -f %z task-result.md`、正确Mac cwd、State=exited、ExitCode=0、FamilyConfirmed=true、stdout严格72加换行、stderr0、无截断。不是仅凭批准或推算job ID判执行 |
| 命令后回读/首次关闭 | 实际read完成并只回复MATCH、end_turn；Main正常/exit，原75865 exit0。一次新授权只读SSH投影取得SessionID `ses_d3b61ff87ffelbhgLFYKSZL4Ip`、controller `4ed21473-0a61-4ed6-889c-570ca939724f`、Turns=1、Closed=true、Dirty=false、两个active guard不存在、磁盘exec ownership未决0，root/boot一致 |
| 同会话真实恢复 | 在同一有效server/key/endpoint/config/root/profile/controller窗口内用独立fresh resume.once启动原工具95688；不是新建空会话。恢复后真实两次原生read完成，只回复MATCH/end_turn，无新命令或审批。正常/exit后原95688 exit0；另一新只读SSH投影证明**相同SessionID，Turns=2、Closed=true、Dirty=false**、guards不存在、磁盘未决0、root/boot一致 |

只读观察的SSH wait与checkpoint不冒充事后重建的Native内部wait；磁盘未决0不冒充全系统内存或所有无关进程消失。OpenCode应用层策略也不是OS sandbox，本次正向业务不外推为全部拒绝路径的负向证明。

Dirac最终结论：**`PASS_OPENCODE_R5_CANDIDATE_BUSINESS_LIFECYCLE_ONLY`**，无blocking finding。报告为`.test-artifacts/w3-native-business-r5-20261230/book-native/final-business-chain-result-review.dirac.json`，SHA `14954161d808679ab15d45aa5176292fb8c730cde24aa40f76af04e8fff99a92`。此PASS不包括其他Harness、整个W3、W1–W9、长期可靠性、凭据轮换迁移或生产放行。

### 全部原R5工具已收取；SSH wrapper非零原样保留

- Native75865与resume95688均正常输入/exit并收原工具exit0；两次只读checkpoint观察也各自wait0/双EOF/close。
- Connector42386正常owner退役，外层exit0、实际child wait130（owned SIGINT）、faults为空；不伪写child0。
- Tunnel83761实际接收三份genuine close/resume/final-close pins的`retire-consumers-closed`，随后由原owner对原SSH发SIGINT；取得**SSH wait255、双EOF/close、journal close确认**，owner外层exit1，仅保留`SSH_EXIT_NONZERO`。资源已收取，但不将255涂成0或把wrapper签成全绿。此项与R4的deadline/提前退出失败严格分开。
- 合并server80886最后禁用并readback本轮临时key `ck_a7e396203da0`，原server wait0、双EOF/close/join；原工具exit0。退役公开收据SHA `62476b40d07224f223a2bb3cf96801a349b8eb5458a2b617874258d31635df1a`。
- `.test-artifacts/w3-native-business-r5-20261230/all-original-runtime-tools-collected.main.json` SHA `b07e689f0a4eeaf81737ae51de90029edabcca15ba9bd495c82cf2a5c70cb603`：没有待收的R5原runtime句柄。退役之后不得重新启用key或改配置冒充再恢复。

R4遗留隧道亦已另走有明确委托、独立审查边界的异常断链路径：Main重新核原owner/SSH的UID、PPID、start identity及完整固定argv，接受文档化的窄TOCTOU残余后仅对原SSH一次SIGINT，保留原owner/Popen实际收取wait255/双EOF/close及journal-close确认，原24523 exit1。原`HOLD_DEADLINE_RETAINED / SSH_EXIT_BEFORE_FINAL_RETIREMENT / SSH_EXIT_NONZERO`、Dirty checkpoint及Native/lease历史未知仍保留，不虚构consumer-stopped或正常恢复。

准备失败也未覆盖：R5首次Main误用相对`--model-binding`，固定源码要求绝对Path相等，admit返回前拒绝、runtime root不存在；保留旧permit/失败记录后，以绝对argv和新fresh permit进入未消费namespace。没有改gate、重放已消费root或丢失失败历史。

### 源码交付与全局边界

通过业务的产品变更仅5路径：`internal/runtime/remoteworkspace/`下的`opencode_linux.go`、`opencode_session_state_linux.go`、`opencode_bridge_linux.go`、`opencode_mcp_linux.go`、`opencode_diagnostics_linux.go`。原owner已将隔离worktree安全FF到`efc50a9b25b19e6e9996b66e078ee75f9038e2e5`，保留五源固定字节；官方buildGoCLIPlan只替换输出位置，Linux x64与Darwin arm64两次原build均wait0/双EOF/close，无新测试，旧R4二进制未改。Owner显式五路径提交 **`43cf07087dc950a9a2bc90946bac8615c6795762`**（+1289/-79）；Laplace有限构建/提交独审PASS，SHA `b74d5cc840960b02fbb8431084ea37aff1ec9ef356ce9925691e0b4d692496bd`。Main核对仅五路径、字节与review一致、index为空、同伴登录源码/未跟踪测试及Main报告工作字节均保留后，已FF合入并直接push；原Git工具23202 exit0，fresh ls-remote精确为该source commit，无AWS或全局代理修改。

W3的OpenCode欠账已取得上述限定正向闭环；Claude的完整远程循环及全W3签收仍待独立核对。W2保持历史限定通过，**8个工作包尚未完整闭环的总计数不变**；W10–W12仍未定义。W1真实丢响应、W4公网/三节点/NAT、W5完整LAN/fail-closed、W6互补/完整签收、W7迁移产品接入、W8真实24/48h与对照、W9安全发布等门禁未因本次PASS消失。

没有新增测试用例、没有混入或回退同伴源码、没有清理任意证据/凭据/runtime/worktree。用户“所有闭环后清理”的条件尚未整体满足；不为清空`.test-artifacts/`误删仍被引用的原件。


### 12.1 源码和制品交付实证（10:05 CST）

| 项目 | 实际结果 |
|---|---|
| 主线源码 | `43cf07087dc950a9a2bc90946bac8615c6795762`，仅前述五路径；源提交和main/远端包含关系已核，不把分支上的口头完成当交付 |
| Linux x64集成制品 | 77,586,592B，SHA `d5258b45f5d7f00cc819c20f797d3ae083654f03e7c3e219137dbc899fb501fb` |
| Darwin arm64集成制品 | 51,710,162B，SHA `976a40aefc3489f152100b10413e4680eaa6d9c14fa1d5fa8e53208f3575c9e4` |
| 实际业务所用制品边界 | R5完整正向链使用前述R4候选字节；新集成二进制获得编译、格式、哈希和五源不变复核，**没有冒称对新集成二进制又做了一轮真机业务或正式部署** |
| 收尾独审 | Arendt `VERIFIED_COLLECTED_WITH_TUNNEL_EXIT_FAILURE`，SHA `c0ddb4c2d7c90231e49b62ddb1a1a1632fc6aae5a7a069a2040d6c13d498ba57`；区分collection=COMPLETE与退出NONZERO，不能无证将255全局放行 |
| 剩余Harness | Halley有限旧证据核对未找到完整Claude远程链；此前Claude/OpenCode两项显式缺口现只余Claude一项，不能因此升级整个W3。当前Book Claude版本/MCP能力、可信helper和专用投影/真实Messages入口继续独立核，不借用R5退役key |

交付证据在`.test-artifacts/w3-native-business-r5-20261230/integration-build/`：`{source-commit-receipt.curie.json,build-summary.curie.json,result-commit-independent-review.laplace.json,main-landing-receipt.main.json,source-delivery-verified.main.json}`。两个集成制品只放此任务的`linux-x64/aih-go`及`darwin-arm64/aih-go`，没有复制源码树或node_modules。


## 13. R6 Claude 准备、控制误发与异常收取（11:59 CST checkpoint）

本阶段**尚无 Claude 业务或 Messages PASS**，不能升级 W3 或整体交接状态。此前候选源审与此处真实异常收取也不能互相替代。

- Book 任务私有目录中的 Claude 2.1.352 已通过官方签名 manifest 对照及实际 `--version` / `--help` 资格检查；Linux trusted authority helper 已构建。未运行全局安装器、改全局 keyring 或回退到旧模型。
- Main 首次启动 R6 服务后，误发 `{"action":"provision"}`，而该 owner 只接受严格 `id/op` 控制帧；服务在创建推理账号、托管 client key、Connector、Tunnel、Stage 或模型请求之前拒绝此帧并进入 retained。**这是 Main 的控制误发，不是已实证的 Claude/模型产品失败。** 私有 management grant 在 start 时已经存在，不能声称“没有任何凭据”。
- 原 owner 在 retained 中没有正常退休出口。独审限定允许身份绑定的异常收尾后，Main 重新核对原 UID/PPID/start/full argv/root/listener，只给原服务一次 SIGTERM，观察到同身份 zombie 及原 listener 撤除，再只给不可恢复的原 owner 一次 SIGKILL。原工具 `98726` 的真实收取结果是 **exit1**，不是预期 signal9 表示，也没有改写成0。
- 原服务 inner wait 保持 **UNKNOWN**；原 capture 的 EOF/close/join/same-FD seal 没有证据，不作补造。post-stop raw hash/marker 快照不是原句柄收尾证明。首个收尾观察脚本因 zombie 的 argv 变为 `<defunct>` 而中止，后续只续收，没有重发子服务 signal。
- 异常结果独审为 `PASS_ABNORMAL_TERMINATION_RECORD_ONLY_NOT_NORMAL_RETIREMENT`，仅签异常记录，不签正常退休、业务或全局安全。旧源码、许可、根、私有 grant、原失败与报告均保留；该窗口不得复用。
- 全新第二服务 request 为 `ecff1e49-55b8-4cda-a482-26a2a436245b`，其余确未消费的 Stage/Native/Connector/Tunnel IDs 保留并有限重绑。新 server 只增加了严格限定的控制拒绝后原 owner 异常收取出口，错误粘性保留、异常必须非零；不放宽 mutation/resource UNKNOWN。新 server、Stage/Native 与 Tunnel 分别获得新字节的 source-only 独审，不是 runtime PASS。
- 一次只读 clock 命令的 Python 语法错误已保留；独立第二次实际观察取得 Book uid/gid1000、MacBookPro12,1、同 boot、新任务 root 不存在，原 SSH wait0、双 EOF/close。实测 Book-minus-Mac 时钟区间约 `[-1.078,-0.650]` 秒，后续许可必须同时满足实际两端时钟，不延长硬期限。
- post-Stage Messages producer 的初次独审阻断了失败响应安全投影、全请求 deadline、Popen/部分 reader 创建 UNKNOWN 三项。作者已提交聚焦修复，**本 checkpoint 尚未取得其新 PASS，未为等审而开启第二依赖窗口，也未发起模型请求**。正常顺序仍为 Stage → 一次真实 Messages → 独立结果审查 → Claude 原生业务 → 同会话恢复与收尾。

证据根：`.test-artifacts/w3-claude-native-business-r6-20261230/`。

| 证据 | SHA256 / 结果 |
|---|---|
| `combined-server/abnormal-termination-result.main.json` | `2475a14f190497fd870f83453ce176ca7ada618259349b30f874558c41495ff3` |
| `combined-server/abnormal-termination-result-review.halley.json` | `e80a91cdec30e94e522c5970b09628ecab90a16435bb6b937d928c7a2e32960e` |
| 新 common namespace | `43b002df55df359675821c7f494b119174443f32deddc1b76d0f8e7214b83c07` |
| 新 server source review | `a3d602bccf7429840a1acba235d14c318631e534a3e0df39226fe2b8a4e5d1bb`，SOURCE_ONLY_PASS |
| Book Stage/Native manifest | `d3a5691bbfaeae8bb58e966a7506748871d259d66aefcc76cf530db12cf117d0`；两项增量 source review 无阻断 |
| `book-native/book-clock2-local-collection.main.json` | complete=true、actual SSH wait0、stdout/stderr EOF+close；不代表业务 |

本阶段没有新增测试用例、回退或提交同伴文件，也没有删除任何 `.test-artifacts/`、runtime 或 worktree。2026-12-30 11:40 前后的 `du -sh .test-artifacts` 快照约 **8.9G**；该体量不等于可删除量。用户要求“所有闭环后清理”的整体条件仍未满足。


## 14. R6 Messages 实测通过、Claude 未登录失败与全部原工具收取（12:33 CST）

第二窗口已实际启动并结束，不能继续沿用第13节11:59时“尚未启动”的历史状态。**Claude 原生业务仍失败，W3及整体8包未闭环的计数不变。**

| 环节 | 实际原工具与结果 | 明确边界 |
|---|---|---|
| 新私有服务 | `62762`；真实 provision，初始 catalog 空保留，后真实 Sol ready；最终 outer0/服务 child wait0、双 EOF/close/join、finalizer；task key disable/readback 确认 | 仅此专用服务；不改共享9527/全局账号或网络 |
| Mac Connector | `54678`；真实 READY，workspace `wc-a6e1b5b8ed13cd9d69` / connector `cn-5ce2653b0df976e34d`；最后 outer0、owned SIGINT 后 child130、faults[] | 不是子进程exit0，也不是业务执行通过 |
| 双反向隧道 | `94378`；Book实际管理41893/推理37093、实际同boot holder READY；最终原 SSH wait0、holder stdin EOF、双 EOF/close、journal close | Main明确走 `abort-transport`，**outer1、consumer/lease UNKNOWN**；SSH0不能改写为正常消费者收尾或业务PASS |
| 新 Stage | `28056` outer0；原 SSH wait0、helper wait0、双 EOF/close、全新 root dev64512/ino8414425，实际 CLI/helper/vendor hashes一致 | `staged=true/native_executed=false`；Dirac仅签 PASS_STAGE_ONLY |
| Book一次 Messages | `1684` outer0；实际POST `/v1/messages`，HTTP200/type message、请求/返回model `gpt-6.1-sol`、私有nonce匹配、body EOF/close、request_count1/max_tokens256；约3.8s | 独审 `PASS_ACTUAL_R6_MESSAGES_ADMISSION_ONLY`；只证明此 ingress。upstream account/protocol UNKNOWN；不等于 vendor 消费settings或Native业务。59B私有SSH stderr及本机Python warning保留，不声称stderr0 |
| Claude原生 | `22494` start取得persistent banner与 `claude>` 后，真正发送首个business prompt；原工具 **exit1**，报 `Claude turn not confirmed successful`，实际输出含固定 `Not logged in` 与 `/login` | banner不是vendor init成功证明。无authority gate、无APPROVE、无成功stop、Mac无task-result.md；没有实际stat；不签业务PASS |
| 失败checkpoint | 新只读观察原工具outer0；同UUID `08af63ce-f742-491a-8bc2-f77536b968b3`，**Turns0/Dirty=true**、owned launch0/pending0 | 不resume、不重放、不改record；RuntimeVersion/ResolvedModel未成功settle为空，不证明stream没有init。lock只作metadata，held UNKNOWN；不推断全机/全后代无进程 |

### 14.1 已定位的专用凭据消费合同缺口

当前与制品对应的 `claude_linux.go` 在受限启动时只给 PATH/HOME/CLAUDE_CONFIG_DIR 等clean env，**不传 ANTHROPIC_API_KEY/BASE_URL，也没有显式 --settings**；Stage只将key/origin写入普通用户 `.claude/settings.json.env`。已验证的2.1.352实际 `--help` 与官方CLI说明均明确：`--restricted` 忽略默认user/project/local settings，只接受managed及显式settings。**这证实该普通settings凭据投影没有接入受限子进程的显式认证入口，并与真实“未登录”吻合。**

不伪称本次具体HTTP401、未发任何网络请求，或唯一底层失败已排除。原vendor result的精确判别分支没有单独留存，继续为UNKNOWN；先前Messages成功不能替代vendor认证消费实证。Main已授权Curie在独立临时分支，只修改Claude adapter及聚焦private-auth模块：保留restricted、工具拒绝与clean env；只向原vendor child投影允许的专用认证/baseURL键，不传整个用户settings/hooks/MCP/permissions，不用ambient/vendor账号、不写回旧profile，不将密钥放argv/log/transcript。**本checkpoint修复尚在实现，未取得新候选业务PASS；R7必须全新root/UUID/Stage/key/许可，不能复活R6 dirty记录。**

### 14.2 收取与证据

所有Main原R6 runtime工具已终态收取；这只是原工具集合，不是Book上全UID/后代“无进程”声明。Task key已真实disable并读回；旧失败、私有grant、profile、root、raw及record全部保留。未删除证据、runtime、worktree或同伴文件，也未新增测试用例。

| 证据（R6根下） | SHA256 |
|---|---|
| `book-native/stage-result.json` | `c332c8275e79b4a54461848e3745c20e0ea4f1fac0ffcad43b5fd3fe764b189b` |
| `book-native/stage-result-review.dirac.json` | `3b8748c98ec8c9e674baefefbc7c7cd18ee9ad9fb4c3150d4cd54ef1eb7b0850` |
| `book-native/messages-probe-6c3fa9eb-6f97-4584-8697-7b1b63260309/result.json` | `2f2cde7f5ef08234d47142150c1dfd56bf3ef510a34c784f16bff107a282b401` |
| `book-native/messages-admission-result-review.dirac.json` | `e3855602dd41ee4b0cbbecec50d76373a6a2ed25b35416de46cef377fd1824dc` |
| `book-native/native-first-turn-failure.main.json` | `ed5c74b22a711a4a42870acfbb43bc5c089cf4495f381b0238c6a24bf31fae96` |
| `book-native/failed-native-checkpoint-observation.main.json` | `43f91efd9ed038a5bf73855efc95255f224227676a3c01b1f34efec8a1ce7c2e` |
| `book-native/native-auth-contract-finding.main.json` | `c93f5f5c3024c22dc2259afb5a579b757d7cc1c3bb545f117078ecaedd461f07` |
| `r6-runtime-collection.main.json` | `9f12aac8dece235146e314177cfdd19d876718934cb6a961eac39763ddcda118` |

R5原SSH255、R6首次控制误发的inner wait UNKNOWN，以及本次Native关闭/consumer lease UNKNOWN均保持各自历史边界，互不覆盖。W3完整签收另有指定R01/R02/R06/R07原件路径MISSING、归档位置UNKNOWN；不凭历史摘要补造，也不将Claude单链未来成功自动升级为全W3。


## 15. R7 Claude 真机失败与有界诊断（不重放、不增加超时）

本轮沿用用户已确认的无AWS设备范围，使用当前本地目录实际列出的 `gpt-6.1-sol`，不是回退旧模型。Claude auth源码候选 `df780db925d47d999eac7fab6f4c9fa66bb9b83b` / 候选HEAD `e977b1974296612f4a278cafc9c30e42b9727172` 经源码独审及Linux构建通过，**尚未合入main，也没有业务PASS**；不以缺少 `Not logged in` 文案判定认证成功。

| 实际观测 | 本次结论与边界 |
|---|---|
| R7原Native工具 `28104` 实际exit1，确已发送business prompt；record UUID `0d18b961-8b0d-4367-aef3-0ceddd914d48`，Turns0/Dirty=true，authority gate/APPROVE/成功stop均0，Mac无task-result.md | Claude业务失败；不resume、不重放、不修改record/settings；未证明全部后代停止或lease关闭 |
| 原Native保留10条serialized HTTP500 / `api_error` / 通用拒参文案，随后stream idle timeout | 超时是客户端最终报告，不是已定位的参数拒绝根因；没有调大300000ms默认超时 |
| 全局既有安全投影：10个exact request IDs对应HTTP400 / `invalid_request_error` / `invalid_request` | 只签该原件内的exact rows；未伪造Native UUID到每个upstream request ID的精确绑定 |
| 私有服务的固定每日日志在13:18–13:21窗口另有10条Codex Responses拒绝观测：HTTP400 / `invalid_request_error`，code/param均空 | 日志hook不带request ID，故只能时间/模型/条数相关，不能当成十条逐请求精确关联；没有盲查更多日期或账户 |
| 同一路线另一个一次性小型SSE实际请求：HTTP200，首字节约2.401秒、完整约3.021秒、nonce匹配、message_stop/EOF/close完整 | 小SSE通路成立；不能笼统声称网络不通或SSE完全不支持，也不外推到原生大请求/tool链成功；原SSH stderr59B保留 |
| 对既有十条exact rows的providerMessage做限定内部解析 | 10/10只是本地固定安全文案，不是原始provider JSON；可恢复JSON.error和白名单param均0，具体拒绝参数仍UNKNOWN |

诊断证据根：`.test-artifacts/w3-claude-native-business-r7-20261230/`。重点原件为 `book-native/native-first-turn-failure.main.json`、`diagnostics/stream-isolation-293c3b46-469e-4bf5-84d0-56bfd4eb607e/result.gauss.json`、`stream-timeout-readonly/isolated-log-correlation-6adeddc4-968b-45fb-a1cf-3b6305c8b1cd/safe-log-projection.gauss.json` 及 `ten-exact-provider-message-439636d5-e7e0-4673-be28-601901b097b4.gauss.json`。不导出原始prompt、响应正文、密钥或任意error.message，不从已经丢失的信息猜参数并删字段。

## 16. 自动推进的源码修复与真实资源收取

### 16.1 已交付的最小错误分类修复

- 原因链经Main、Curie和Dirac独立源码核对：`attemptfailure.New` 产生内部 `invalid_request`，Messages `ErrorTypeForFailure` 漏掉该code，非retryable默认分支落为 `api_error`，尚未提交SSE时HTTP层因此返回500；这与客户端反复重试的观测一致，**不是具体上游拒参字段的根因证明**。
- scoped commit **`4c0becf09758e8a083d76c2f649b977e375270ed`**：仅 `internal/adapters/clientprotocol/anthropicmessages/response_wire.go`，+2/-0，显式映射到 `invalid_request_error`；已有HTTP分支据此返回400。未扩展其他错误类别、超时或重试策略，也没有泄露上游原文。
- `go build -mod=readonly ./internal/adapters/clientprotocol/anthropicmessages ./internal/transport/http/anthropicmessagesapi` 在固定临时worktree实际wait0；gofmt及diff-check通过；Main独审无blocking，复核同源hash `37770fcabd653ae93c82dc6854a3b47608463dd3085e9e3125864373bb3bbc39`。
- Main只做fast-forward合入；原共享索引在前后均空。两份同伴登录文件hash及未跟踪pycache均保留，未reset/rebase/amend/夹带测试。原owner提交、Main落点及独审回执在 `invalid-request-messages-mapping.dirac/` 和 `.test-artifacts/closure-driver-20261230-r8/`。
- 直接 `git push origin main` 实际exit0（原工具 `36625` / chunk `0aefcb`），该source commit已送达origin/main。**没有重启共享服务或部署新二进制，没有新版真实400/原生业务PASS声明。**
- 额外执行固定提交的 `go build -mod=readonly ./...` 实际wait1、非超时：`internal/runtime/tccspawn` 报 `C source files not allowed when not using cgo or SWIG: disclaim_exec_darwin.c`。该包不在本次两行改动范围，旧源码字节未被本次修改；保留全仓构建失败，不将局部build0写成全仓绿色，也未为清空结果擅改该并行模块。原结果 `closure-driver-20261230-r8/full-go-build-result.main.json`。

### 16.2 原R7依赖已收取，异常不洗白

用户已委托例行审批并同意异常收尾。诊断结束后，Main使用原owner stdin各发送一次既有控制帧，未新增许可框架、重放消费票或自行kill未知进程。

| 原owner/工具 | 实际收取 | 保留边界 |
|---|---|---|
| Tunnel `19876` / chunk `c29f9c` | 既有 `abort-transport`；原SSHwait0、typed holder EOF、stdin一次close确认、双EOF/close、journal close | **外工具exit1**，`MAIN_ABORT_TRANSPORT_CONSUMER_LEASE_UNKNOWN`；不是正常消费者退休，不证明Native close或所有后代停止 |
| Mac Connector `77787` / chunk `6b1fa0` | 原owner `RETIRED` / faults[]；owned SIGINT后child130、双EOF、close errors空；外工具exit0 | 不把child130改写成0，也不把Connector收取等同业务PASS |
| 私有服务 `89699` / chunk `450f73` | task key `ck_c661d5c72c4b` 真实disable及readback确认；原server wait0、captures双EOF/close/join、finalizers；外工具exit0 | 只签本临时服务及专用key撤销；不删除私有grant/root/profile或失败证据，不代表Claude正常退休 |

原收取回执：R7根下 `runtime-retirement-r8/{main-exception-authority,tunnel-original-tool-collection.main,connector-original-tool-collection.main,server-original-tool-collection.main}.json`；原server最终receipt为 `/private/tmp/aih-w3-combined-server-090e1783-4c00-4a18-a9a3-3f11c08746d7/receipts/0029-public.json`。这些依赖不再为失败窗口保活；消费者/lease未知仍留账，不造全机无进程结论。

## 17. 原交接计数与清理决定（本轮删除0文件）

- 原件SHA仍为 `ff2235642a2803a51cf8524bef94057b55912fda38ad2cba5f793fd5b4ac408b`，**只有W1–W9，不存在W10/W11/W12**。本轮不改写原件、不豁免原业务门禁。
- W2历史限定通过；**W1/W3/W4/W5/W6/W7/W8/W9共8包未完整closed**。OpenCode已closed、Claude仍失败；单个Harness通过不能关闭整个W3。无AWS不阻塞已有Mac/Book路径，也不自动补齐Windows/第三物理节点、公网不同NAT或24/48h。
- 本轮起点 `du -sh .test-artifacts` 为9.0G，是占用快照，不是可回收量。复用既有清单，条件cache仅 `network-review-1217/host/.npm/_cacache` 与 `network-review-1217/__pycache__`，历史约269.289MiB；三个build候选组83条精确路径尚未证明重复/可重建或owner释放，部分同inode不能重复计算。
- **立即删除白名单仍为空。** 用户“全部闭环后清理”的条件尚未满足，本轮只撤销任务key及收取运行进程，不删除证据、缓存、原失败、消费票、profile/runtime、worktree或同伴内容；删除0文件、未声称释放磁盘空间。旧库存的“R7未启动”状态已过期，本轮仅复用候选路径/元数据，不沿用旧live判断。
- 下一工程入口是取得全新、明确绑定请求的低敏结构化拒绝字段，再修确证参数转换并运行新scope真实Claude业务；已有失败UUID/key/root不得重放。W1/W4/W5/W6及其余原包仍按原退出条件结清，不能用提交、构建或资源收取代替业务签收。


## 18. R9自主续行：指定Sol/xhigh实际可用、全仓构建阻塞已结清

用户明确：不等待Claude账号，使用 `gpt-6.1-sol`、`effort=xhigh`，继续直至所有需求完成。原始W1–W9及真实业务门禁保持；不依赖已退役AWS，不因例行审批等待而停工。

- **当前目录与真实推理**：本轮GET `/v1/models` HTTP200，156项中存在Sol；随后一次全新POST `/v1/responses`，request ID `669a0fdf-1b52-4ffe-9020-45f2af5163b8`，显式 `reasoning.effort=xhigh`。实际HTTP200、completed、model Sol、reasoning xhigh，17.758秒，body EOF/close。没有自动重试或R7重放。
- **不是只看回显**：以同一request ID、当日范围、scan=false只读查询管理明细，实际唯一记录 `provider=codex / model=gpt-6.1-sol / reasoningEffort=xhigh / status200 / succeeded / hasUsage=true`；input128、正文output143、reasoning607、total878。仅证明这条真实推理及用量链，不替代Native跨机工具闭环，也没有抓取独立上游wire。
- **账号边界**：该次实际账号与旧拒绝行同为 `acct_4a833dc13a62526ef5ab`，只读metadata为codex/OAuth/enabled；不需要Claude订阅账号。旧首末exact request的管理明细仍为400、reasoningEffort空，未由此猜定拒绝字段。真实密钥只在本机内存/授权header使用，不进argv、公开日志或提交。
- **全仓构建根因已修**：独立C helper误被Go当作package C源。`daaf6f8059a30c1fb8f7f1b0af3767837132f76f` 仅对 `internal/runtime/tccspawn/disclaim_exec_darwin.c` 增加 `//go:build ignore` 和空行，原C正文、go:embed及运行时clang参数不变。真实基线CGO1失败保留；修复后CGO0/1包构建、CGO1全仓 `go build -mod=readonly ./...`、官方Darwin CLI/Server构建及clang helper编译均exit0。Main实际执行该helper接管 `/usr/bin/true` 亦exit0，无stdout/stderr；未更改TCC授权或宣称真实GUI权限验收。
- **源码交付已核验**：原owner显式单路径提交、Main fast-forward/push均完成；只读ls-remote exact确认origin/main含daaf。共享索引空、两份同伴登录文件字节不变。第16节的全仓构建失败是保留的历史结果，不抹除，当前修复通过另记。
- **后续实际入口**：新scope仅一次官方Claude请求，使用新key/root/UUID和一次性loopback forwarder取证，核对CLI到wire/journal的xhigh；不重搭无关六段、不重放R7或向远端下发共享management key。此处尚未发起该Native诊断，也尚未补齐产品Native effort入口及跨机业务验收，不报W3通过。W1/W5、W4三物理机、W6现存32代证据及W7–W9已分owner并行推进。

本节证据根 `.test-artifacts/closure-continuation-20261230-r9/`：`{current-model-and-effort,real-sol-xhigh-inference,actual-route-and-effort.safe,original-native-failure-effort.safe}.main.json`、`tcc/{candidate-manifest.dirac,build-result.dirac,real-helper-exec.main,source-review.main,source-delivery.main}.json`。本轮仍无新增测试用例、生产重启或证据删除；指定模型路线通过不等于全部需求完成。


## 19. R10真实出站强度已签收，原生拒绝字段已定位（非W3通过）

用户指定的 `gpt-6.1-sol / xhigh` 已不止目录或入口回显：全新诊断 `db369453-d83e-400c-8b62-28e7e2e287dc` 先在新任务私服创建实际账号专用 `xhigh→xhigh` 规则，POST/GET唯一规则及generation读回；共享9527规则未改。官方Claude客户端使用任务API key而非Claude订阅登录。本次不是R9重放，未改一次性forwarder的body，也未放松strict-xhigh。

- **限定PASS**：Halley结果独审 `PASS_EXACT_RESPONSES_WIRE_MODEL_EFFORT_ONLY`，报告SHA256 `b8a530ce1bed69b8b94664210cd0f096b545193fa9dfb5b520dbcae26ca3934a`。实际发往共享网关的Responses body满足模型精确匹配、`wire_effort_enum=xhigh / exact=true`。只允许并实际发生一次共享网关POST；SDK后续重试均在本地拒绝，不新增上游调用。
- **实际失败不隐去**：唯一POST返回HTTP400，`invalid_request_error / param=tools.defer_loading`，request-ID精确匹配 `05c0e0a0-63de-4e9d-8f49-2d959a27b3e7`，response EOF/close/flush完整，运输错误为空。这是已实证的拒绝参数，不证明它是唯一剩余缺陷。forwarder的upstream是共享网关，未独立观测最终外部Provider wire。
- **使用记录边界**：按该exact request-ID、当日、scan=false只读查询得到唯一failed400、hasUsage=false、reasoningEffort空；不把该失败行填成xhigh，不宣称零计费或外部模型成功。
- **原工具已收部分**：producer10256 actual0；caller3355 actual0/SSH0/双EOF/close[]，但native vendor actual1、is_error=true。Tunnel46621经原stdin retire后actualSSH0、双EOF、journal-close确认及outer0；consumer/lease仍NOT_ASSESSED，不外推正常业务退休。Forwarder41616经原前台SIGINT后actual0、listener_closed=true。
- **私服异常收尾**：原owner42392由Dirac负责。实际0038回执证明task key disable/readback、child wait0、双EOF/close/join、owned resources空且无resource/mutation UNKNOWN；仅缺inference_closed/inference_joined/main_joined，故记录abnormally_collected、normal_retirement_pass=false、intended owner exit1。此追加时Main尚未拿到原outer terminal回执，不能用intended1或进程消失替代actual wait。
- **后续代码归属**：Dirac在独立临时worktree修canonical→Codex工具加载提示兼容，保留全部工具、Schema和权限，不在forwarder删字段、不擅自注入新的hosted工具、不影响原生Responses透传；候选尚待独审及新scope真实回归，不能提前报修复完成。

本节证据根 `.test-artifacts/closure-continuation-20261230-r10/w3/`：`source-review-r10.halley.json`、`result-review-r10.halley.json`、`actual-route-and-effort.safe.main.json`、`original-tool-collection.main.json`、两份attempt/collection的原result以及原tunnel journal。原失败UUID/root/key均不复用；本轮没有新增测试用例、生产重启、全局网络配置或文件清理。

## 20. W5真实LAN失败与W6交付补记（不升级整包状态）

- Arendt已按已审唯一候选执行Windows→Book原生LAN probe一次：原native wait1，准确错误为TCP dial到Book任务监听端口超时，尚未到Fabric认证握手/32B challenge。Book listener原owned SIGINT后wait130保留；所有原派发进程收取，不改写为成功，不用SSH隧道冒充LAN。
- 随后定向只读状态表明双方route为on-link、邻居Reachable，Windows缓存Book MAC匹配；这不是原失败时TCP可达证明。无密码sudo-n只读nft成功，Book IPv4 INPUT默认drop，但兼容xt/set/conntrack谓词未完整展开，入站过滤仅是具体因果候选。尚无产品缺陷定论，也未关闭防火墙、插入白名单、改变policy或重跑失败票。证据在r9 `w5-lan/attempt-9113a863-e824-4b44-bed2-a8eb688a9cd0/`、`network-state-40f5c516-cdb6-437f-addd-cbee75772945/`、`book-filter-read-216c254f-065e-469a-a0ab-dd2c7790ca7d/`。
- W6原生32代既有实证已由原owner scoped commit `fbf78187afcc2fc6ffd3609a16ad9af99a0f7213`，Main实际push0且ls-remote exact确认。仅ledger末尾追加44行/删除0；不是新造32代或全W6。交付证据为r10 `w6-doc-delivery.main.json`。
- W6下一只读资源候选已获Laplace `SOURCE_ONLY_PASS`；实际第一条native后失败、第二条未运行，原件11份及SSH1/双EOF/close[]已收。源准入通过不等于native容量或资源结论；原保护后像UNKNOWN、RSS/性能结论未获签收，原因由原owner核原捕获继续定位，不重放消费票、不换源洗白。

原handoff SHA256仍为 `ff2235642a2803a51cf8524bef94057b55912fda38ad2cba5f793fd5b4ac408b`，其范围只有W1–W9。W2历史限定通过，其余8包仍未整体closed；W10–W12不能凭空补造为完成。用户“全部闭环后清理”的条件未满足，立即删除白名单仍为空，当前删除0文件；现有证据、失败、认证/runtime、worktree和同伴文件全部保留。


## 21. R11原生单请求真实回归通过，仍不是完整W3业务验收

- **确证缺陷与源码交付**：`42bceab12de94bb6145451a433e9ffaf28c84909` 仅修 `internal/adapters/codex/responses/{request_encoder,wire}.go`，24+/3-；只有Anthropic入口的显式延迟加载提示映射为eager false，保留全部工具/namespace/schema/strictness/tool choice及权限拒绝条件。其它入口保留原值、原生Responses raw relay未改，不注入hosted工具。固定低敏日志只记降级数量，preflight日志不冒充POST计数。Main独审PASS后原owner显式提交、合入61451d1a1并实际push0/远端exact核对。
- **固定候选实际构建**：clean `61451d1a1e6afb8c57b59cd7194a23a1614b0718` 的官方Darwin server+CLI构建原tool57445实际0；server76,169,074B，SHA256 `fc51417d101b204d823adcceea339ffb6ae861977b168bc44609121137a04d91`，buildinfo vcs.modified=false。R11实际使用该binary，不把后来main其它源码说成已由此binary验收。
- **全新一次实跑**：R11 request `1b2f8750-d2b0-49cc-a978-a3c1f1842ba8`，shared request-ID `f13ac563-7992-41f7-ad95-0ca6e2b41184`，新root/key/session/namespace；仍是官方vendor的固定非敏诊断prompt，非Mac marker或authority工具业务。一次共享网关POST实际HTTP200，model精确Sol、wire enum=xhigh/exact=true、原defer true变为false（FALSE1/MISSING5），response EOF/close完整、运输错误0。没有重放R10或更改forwarder body/guard/预算。
- **原生与正常收取**：producer33789 actual0；caller61911 actual0/SSH0/vendor0、result_is_error=false、vendor_reported_success=true、双EOF/close[]。Tunnel21423原stdin retire后actualSSH0/双EOF/journal-close/outer0；consumer/lease仍NOT_ASSESSED，不外推authority正常退休。Forwarder71157原前台SIGINT actual0/listener_closed=true。Gateway原31617 actual0、child0，key disable+readback，双EOF/close/join，实际四finalization markers齐全、event=retired；正常收尾不是R10缺marker分支的豁免。
- **用量缺项不补造**：exact request-ID当日scan=false只读查询唯一`succeeded200/codex/gpt-6.1-sol/hasUsage=true`，input2531/output12/reasoning0/total2543；`reasoningEffort`字段实际仍为空。第一跳body的xhigh证据不被清零，但不能把用量空字段写成xhigh，也未独立抓取最终外部Provider wire。Dirac继续有限定位元数据链，不重启共享9527或用requested值冒充effective。
- **独立结果签收**：Halley `PASS_NATIVE_ONE_SHOT_COMPAT_REGRESSION_AND_FIRST_HOP_EXACT_MODEL_EFFORT_ONLY`，报告SHA256 `a352d50ca097c551f46b7c84cc60e746c587f6957f9785cd1d67daf211533b05`。只签原生单请求兼容回归及第一跳精确模型/强度；不签全W3、authority工具、业务正常退休或AIH Native生命周期恢复。
- **R10旧收尾补证**：原42392的Dirac实际terminal已核为exit1，child0/key disable及缺三marker事实均保留；第19节“当时Main未拿outer terminal”是历史边界，本补证不把它改记成normal0。

R11证据根 `.test-artifacts/closure-continuation-20261230-r11/w3/`：`{candidate-manifest.main,source-review.halley,result-review.halley,actual-route-and-effort.safe.main,original-tool-collection.main}.json`、forwarder/caller原result、原tunnel journal、`private-gateway/gateway-original-tool-terminal.dirac.json`。上一段R10失败原件、消费票和模型拒绝记录原样保留。

## 22. 既有源码欠账已交付主线，W7仅第一slice

- 原profile-auth依赖 `df780db925d47d999eac7fab6f4c9fa66bb9b83b` 与新effort提交 `65ef2e050` 已保留原历史，在owner worktree合并main后以 `45643751d51ed65e777c6cd78acf47409f697c8c` 由Main fast-forward/push0，远端exact确认。相对此前main仅四个NativeClaude路径，316+/13-；专用静态auth投影与显式`--claude-effort`、session选择绑定均已源码审查，Linux官方builder实际0、binary77,619,360B/SHA256 `952928d44e1d1859f0f64549375c27416cc5c3393abc3e834dad38b15b4489f8`。不声称OAuth/cloud-helper或凭据轮换验收，也不拿R11直启vendor替代AIH Native产品入口的真实业务/恢复测试。
- Curie的W7第一slice `fcc064c15` 新增有界目录codec与iterator两文件679+/0-；Main按既有协议候选逐项独审，Linux/Darwin实际package builds0，源码哈希冻结。经owner merge main后Main以 `82be68fc72b943bdf722f51f98e6333e7b8c9460` fast-forward/push0、远端exact确认。默认authority/GC/restore/migration/格式注册均未改；缺leaf/index-shard/F0-F5、CLI/store接点、真实超旧上限及三节点业务，**不是W7完成**。
- 上述auth/effort/codec提交已在main，不再仅存在侧分支；未重写、reset或回退同伴工作。主共享index为空；同伴登录改动/未跟踪文件未纳入这些提交。没有新增测试用例、生产部署、共享服务重启、全局代理或网络配置。

## 23. 当前仍开放的真实边界与清理

- W5已有真实TCP timeout及定向route/neighbor/filter观测；兼容iptables/ipset读数支持当前新任务TCP流的INPUT drop路径，但未取得原历史丢包packet。Arendt的新scope仅任务随机端口/固定source+interface的可撤销例外已被独审阻断W5-LPE-B1：缺少删自有规则后的全filter基线比较，正在最小修正，未执行配置变更或新probe；不能豁免readback，也不重跑旧票、关闭防火墙、改policy或持久配置。
- W6资源观察第一条native0.057秒即exit1，准确stderr=`clipboard_backup_witness_unclean_session`；非late、非旧命令不支持。原捕获已收，第二条未执行。随后唯一同源官方witness-status已实际返回running/revision186、同boot，native/SSH/外层均wait0、双EOF/close[]；原supervisor/controller精确PID均absent。witness186不等于binding181，不补原append是否提交或原native wait。标准authority-recover186仅新候选准备待独审，尚未执行；不reset、不换源洗白、不签性能或全W6。
- 本机只读签名能力盘点发现一个有效Apple Development identity；未使用或导出private key，**不能称没有任何证书，也不能把开发身份盘点升级为最终发行签名/notarization/平台信任通过**。
- 本轮新快照`.test-artifacts/`约10G；两个既有条件缓存leaf实际为npm `_cacache`约269M和`__pycache__`24K。它们仍需owner/占用/恢复依赖确认及用户“全部闭环后清理”的先决条件；不是立即可回收量。当前立即删除白名单为空、删除0文件，worktree/源码/认证/runtime/原失败/唯一证据均未清。

原交接仍为W1–W9、W2历史限定通过、其余8包未整体closed；W1真实丢committed-response和W3完整Native业务下一scope正在准备。W4公网受限协调资源、W7后续产品接入、W8真实24/48h、W9全发行/安装回滚/OS门禁均没有因此次局部成功而消失。无需等待普通审批，但没有实证的需求不能改成完成。


## 24. W1 真实在途响应丢失签收及累计结项（2026-12-30）

**原交接尚未全部完成，但 W1 的最后一个已定位欠项已经真实完成并独审；按用户取消 AWS、保留适用 Mac/Windows/本地设备的替代范围，W1 现可累计 closed，未完整闭环包数从8降为7。** W2 仍只是历史限定通过，W3–W9 不改分类；W10/W11/W12 在指定原文中未定义，不虚构完成或欠账。此计数不表示本轮重新全量审计其余7包，也不是全局生产签收。

### 24.1 本轮不是脚本准备或源码 PASS

- Main 唯一 dispatch：原工具 `60138`、R2 manifest `df5465308d480da0e716cfa74723067a51dc8a7999d48b2f130a832ac4aafae4`；原 poll `62a3c0` 实际 **exit0**。原工具为 PTY 合流，不虚构两根外层 pipe 的独立 EOF；真实 child 的 wait/EOF/close 以各原件分别计。
- 真实 Mac APFS 权威端 ↔ Book 原生 `fuse.aih-remotefs`，独占新目录、原生产品 RFS2 协议；不是 Mirror、模型叙述、模拟文件系统或重放旧票。
- mutation `fa01c8e3-3a52-47d1-8a7d-2687bf418e46`：append 实际只转发 **1次**；权威端已返回 `committed/written60/HTTP200` 后，Gate 实际丢弃响应 **1次**，目标下游响应 **0B**。产品自行用**同一 ID**查回 `committed`，没有再发 append。
- Book 单次 `write(60)`、fsync 成功，writer FD 关闭；挂载侧及 Mac 直接盘面都是 **48+60=108B**，payload仅1份，SHA256 同为 `6ae753bd25a486c92e363d5e7b0585d16630ed38d2798fce696646d8ede6bf75`，权威 inode 未换。
- 原 writer SSH、mount、Gate、route SSH、Hub 各对应 wait0；Connector **wait130** 原样保留。真实 lease-close ACK、卸载后 mount absent、Book/owner FD与journal关闭均已收。900s 最终 guard 位于收尾及终帧交付后；原 outer0支持该最终采样通过。`13.516802791s` 只是预收尾 intent 时间，不拿它冒充精确总耗时；中间 `accepted:false/null/pending` 未被回写成成功。

### 24.2 累计结项，不重跑已签历史，也不伪造旧原件

| 原 W1 退出条件 | 当前累计依据 |
|---|---|
| 同时 open、6写者1200唯一逐条追加、fsync与SHA | 12-05既已签收索引的1200条及权威hash；12-25固定候选另有6×200及盘面对账 |
| 跨 Server/session 同FD继续、不重复 | 既已签收同六FD续写至1320；不拿已完成写后的重启替代本次在途丢响应分支 |
| 外部同长覆盖拒绝、原子保存 | 既已签收两次EAGAIN且外部字节保持；270次原子替换及固定候选30次替换 |
| journal/lease/恢复及真实已提交响应丢失 | 既已签收1314 operations/1314 terminal/uncertain0，加本轮真实 same-ID recovery 与原工具收取 |

历史范围依据为两份既已签收独审及其精确索引；本轮不是重验旧 AWS，也没有重建丢失的历史日志。累计独审明确记录：所列旧 raw 精确路径目前 **NOT_LOCATED**，本轮只核封存的既有索引、历史已签结果及本轮新原件；不声称重新逐字节校验全部历史 raw。旧 Watch失败4次、非零退出、UNKNOWN、历史8包快照均继续保留，不因此归零或洗白。

### 24.3 可核对原件

证据根 `.test-artifacts/closure-continuation-20261230-r10/w1/dependencies/attempt-76b3e0b6-4ec2-481f-a693-3aca2b747bdc/`：

- `original-outer-collection.main.json` SHA256 `39bec996be41a3d24d32d091358bd613b272e2de1a1efb58fa79733d47c72cc4`，绑定原公开工具记录，不是新运行。
- `result-review.arendt.json` SHA256 `8e1e19e11d5520c3937a3cf8996effae06e96120e785702915c315a002010ac4`：真实在途分支限定 PASS，19条Gate事件、8条Book原件及10项收取。
- `cumulative-w1-exit-review.arendt.json` SHA256 `59050d3cc4eea7d045558ad52f2173a7a45fc572cd2faafd4bcc82832f9e27c8`：`PASS_W1_CUMULATIVELY_CLOSED_FOR_CURRENT_AUTHORIZED_DEVICE_REPLACEMENT_SCOPE`，blockers=[]，支持8→7；不是单次分支独自覆盖整个W1。

**清理先决条件仍未满足：**用户要求“所有闭环后清理”，W3–W9仍开放；本次没有删除、移动、prune、清空测试产物、worktree、runtime、认证或唯一原件。W1结项不自动授权删除本轮或历史证据。


## 25. 原W6流式化范围累计结清；全R15/生产不升级（2026-12-30）

本次只结算指定原件 §5.3(1)–(3) 和 W6 行要求：三源码及必需依赖的提交/独审/负例、必要平台互补、资源与耗时工程评估、指南44/45和R15/C08台账交付。W7累计扩容及产品接入、W8长跑/p99和W9生产门禁仍属于各自未完成包，不倒灌成W6的新门槛。

- 源码及负例：原三源码已以 `c2cec391d` 等提交主线；当前四条有界写/生命周期依赖 `9e3a98b15` 已经独审和真实限定业务、合入/推送 `8b679f1cd`。当前五组件按精确hash核对，不冒称原三文件或whole binary始终不变。历史ENOSPC、close EACCES、取消130、V7 Close-only已签范围保留；旧raw精确路径NOT_LOCATED不伪造本次重验，也不反向把历史通过改成产品失败。
- 设备互补：保留历史Windows32代/repack/同pending追加签收及其当前访问限制；用户已取消AWS依赖，实体Book的32代满代拒绝保护像、32→1、同pending追加、witness clean及35轮/562原wait已有独立签收。当前恢复后**31代/179076行**是另一份实测，不拿它倒改历史32，也不声称跑过AWS。
- 工程判断：Main已接受限定路由的资源量化和有条件预算，以及原六对 **+35ms** 的小负载成本。逻辑scratch包络 **120840000B** 不是RSS或物理分配上限；FD **51仅在F_base≤10时成立**，不认证全生命周期硬峰值，不减未知parent floor。新单对 **-0.740617915988s** 不作为统计/因果优化证明。原要求是评估，不是未承诺的加速或零回归。
- 构建与交接：保留 `c9a7f398d` 三目标官方Server+CLI/随附构件build-only已签收，以及后续Darwin/Linux CLI的精确构建范围；不声称后续每个修订或当前整个main已全发行复验。指南44/45、streaming文档及R15/C08台账已入main；本次追加索引及当前页由显式路径提交交付。

完整逐条件、源码/构建/文档提交和NOT_LOCATED清单已追加至 [原执行台账](2026-12-24-closure-execution-ledger.md) 的“2026-12-30 原W6 §5.3(1)–(3)证据索引收口”段。证据根 `.test-artifacts/closure-continuation-20261230-r9/w6/post-recovery-resource-21f78fae-85d3-4bb3-8967-394163f12691/`：

- `result-review.halley.json` SHA256 `3acc38d7e43725b3111c439f316c722a8af8dd24303142f9568196c24b2f551d`：真实恢复后source完整性及观察限定签收。
- `resource-analysis.gauss/resource-analysis.json` SHA256 `ffca229846df3277777e5d765c53a5a8d31aa9e54829c316fb06664c64f11625`：28原件、183扫描及逐inode分账。
- `engineering-dispositions.main.json` SHA256 `bb5908660e01ad08eeeb0ac65633a043fb0b8f43ad0e67040ee74280b9000d51`：真实Main工程决策，不冒充性能或全进程峰值PASS。
- `w6-exit-index-reconciliation.gauss.json` SHA256 `337d9b70187bd207c9b62a21ccc6d1bdbf4948b4f3a76980adacbd46d00dedb8`：原范围已完成项、历史访问限制及唯一余下文档交付动作。

**计数变化仅为W6：7→6。** W1累计结项与W2历史限定通过不改分类；W3/W4/W5/W7/W8/W9保持未完整闭环。清理仍受“所有闭环后”条件约束，未据此删除任何产物、有效归档、工作树或历史唯一证据。


## 26. W3累计结项：R14原生真业务、同SID恢复及受控退役（2026-12-30）

### 26.1 不是模型目录、脚本准备或仅源码PASS

本轮仍是授权的真实 Mac APFS 权威端↔实体Book原生FUSE/CLI链，隔离新项目而非生产目录，不是Mirror或伪造响应。工具壳为已资格确认的Claude CLI，推理走新私有Codex账号和 **gpt-6.1-sol / xhigh**；不依赖Claude登录账号，本轮未调用gpt-5.4。新workspace `wc-3810f79b252eff2c57`、Claude SID `bb4cbd7f-ec1a-46e8-9aad-225d024522b3`，R12/R13旧session/key/消费票均不复活。

- 实际完整第一轮：原生Read取Mac-only marker → 原生Write生成结果 → 真实当前authority gate → Main按用户委托仅批准 `bash -c 'stat -f %z task-result.md'`、cwd`.`、timeout120000 → Mac job `546651ac-00b6-4f9e-98f9-d2472d5eb99b`退出0/29ms → 原生Read核对 → **MATCH**。marker65B、result72B，独立Mac盘面对账精确相符；内容不公开。
- 真实审批先经当前pending列表确认，connector/root identity/launch/journal/命令均匹配。actor是 **Main delegated agent，不是真人审批**，没有预排APPROVE或放宽命令。
- 第一原工具 `76576` / `255294` 实际exit0，checkpoint turns1/Dirtyfalse；同SID、同live grant/profile/config/settings/ports的第二原工具 `22181` / `b35d17`真实resume，只Read、不写入/命令/审批，回读 **MATCH**、正常/exit0。最终turns2/Dirtyfalse，同scope/config，transcript前缀严格延续，effort xhigh；Claude不存在`Closed`字段，未补造。
- 源码及Messages实际审查先完成；Main以0600/O_EXCL复制审查**原字节**并核同hash，未改签发者/epoch/body。两次Native admission均真实签发后等待3秒再调用，解决已观测Book约1秒时钟落后，不改时钟、TTL或900秒上限。标准入口一次start、一次resume，无业务重放。
- 原counter最终 **9/24 POST**，每条请求在所观测共享出站入口均为精确Sol/xhigh、HTTP200、upstream EOF和response/connection close；不外推成已独立抓取最终外部Provider wire或全Provider审计。

### 26.2 所有原runtime已收，正常路径与原错误分别保留

| 原工具/角色 | 实际终态 |
|---|---|
| FD3 producer / Stage `4153` / Messages `73519` | 各自原outer0；Stage原SSH/Helper wait、EOF/close有原件 |
| Native start `76576` / resume `22181` | 原outer均0；两轮clean checkpoint、同SID延续；退出后实际mount absent |
| Tunnel `55200` | Main原stdin retire；typed holder EOF、SSH0、双EOF/close及journal close，outer0 |
| Connector `26707` | Main原stdin retire；自有SIGINT，**native child130**保留，outer0 |
| Hub `86025` | Main原stdin retire；task key disable实际回读；child0、四finalization markers及capture EOF/close/join，outer0 |
| Counter `42282` | Main最后对原owned process发SIGINT；OWNER_SIGNAL、listener closed、outer0；未等expiry |

九个原runtime outer均0，最后原终态收取距硬截止仍约122.1s；这不是“本轮每条报表命令都0”。后置本地投影工具`ee06f0`因可选`deadline_observed`字段缺失产生KeyError/exit1，已保留并仅离线修报表，不把不存在字段填成false，也未改原counter/运行数据。Tunnel原`NOT_ASSESSED`及Connector outcome标签继续保留；Main消费者评估以原Native退出、checkpoint、mount另证，不补造lease ACK或全局descendants无残留。

信号修复源提交 `b78382c213035cb2c81411ca6ff0d66de9e65ebe` 已入main并推送，仅 `cmd/aih-server/main.go`、`shutdown_guard.go`。单一有序信号入口保留42秒hard guard及原marker合同；新私有服务模型调用后真实正常收尾已验。早期基线也曾正常0，不声称本轮实验复现了竞态或已运行第二信号/42秒所有分支；共享服务未部署或重启。

R12完整业务/恢复的限定PASS与TTL异常收取仍保留；R13时钟准入和后续可变review路径的pin拒绝均发生在Native业务前，原失败/备份/unused-once实证保留，不倒改exit或把依赖0当业务PASS。

### 26.3 原包累计退出，而非扩大为全生产签收

既已签收的AGY/Codex/Pi/DSH具体跨机读写、命令/审批和退出/恢复历史，加R5 OpenCode实际全循环、同SID恢复及两次clean checkpoint，再加本轮R14 Claude完整生命周期，已覆盖原W3列出的受支持Harness。沿用旧已签范围，不要求全账号/模型笛卡尔积，不以缺失旧raw制造重跑门槛；旧raw精确路径NOT_LOCATED、R5 transport255和其他失败均不归零。

- 本轮独立实际结果审 `main-actual/result-review.halley.json` SHA256 `fc7c0242ca7f4cdf813f667f03580671f6bc755146ea910e1b2fe295bf2392ee`：只签本轮业务、同SID恢复及受控自有退役。
- 原包累计退出审 `main-actual/cumulative-w3-exit-review.arendt.json` SHA256 `2ca31ab5456249257d465dcaa8c63fc8a4d647fed1d252bd8a22bba1aa98b171`：`PASS_W3_CUMULATIVELY_CLOSED_FOR_CURRENT_AUTHORIZED_DEVICE_REPLACEMENT_SCOPE`，blockers=[]，支持 **6→5**。
- 原工具收取 `main-actual/original-runtime-terminal-collection.main.json` SHA256 `a85d2ca5e8577b7e7b674a6aee79b807679b26ac7457c25500a235012c8812b1`，链接全部原公开call/terminal记录，不含private reasoning。

上述路径相对 `.test-artifacts/closure-continuation-20261230-r14/w3/`。这些运行批次R12/R13/R14不是原文的W10/W11/W12新工作包。

### 26.4 当前工作包清单及清理

| 包 | 当前原退出口径 |
|---|---|
| W1 | 当前设备替代范围累计闭环，见第24节 |
| W2 | 保持历史限定通过，本轮未重做全平台/生产复验 |
| W3 | 当前设备替代范围累计闭环，见本节 |
| W4 | 未完整闭环：真公网native direct、三节点/不同NAT、fallback/resume；SSH不算P2P |
| W5 | 未完整闭环：LAN与原撤销/断链无直出、凭据和租约回收范围；旧规则JSON身份表达不匹配已定位，未伪造probe0为通过 |
| W6 | 原流式化§5.3(1)–(3)累计结清，见第25节；不是整个R15/生产 |
| W7 | 未完整闭环：长期层后续接入、迁移/旧版拒绝/崩溃回退、三节点宿主及证书链 |
| W8 | 未完整闭环：同条件对照、完整p50/p95/p99/资源/流量、真实24/48h及物理故障矩阵 |
| W9 | 未完整闭环：完整发行/签名/安全审查、目标部署、安装/备份/迁移/回滚及开机恢复 |

**共5包未完整closed，整个handoff仍未完成；W10–W12原件未定义。** 本轮没有重分类其余五包，不把限定闭环写成全R01–R18或全部98子项通过。用户要求“所有闭环后清理”的前提仍未满足；删除/移动/prune仍0。认证、有效运行数据、有效归档、同伴工作与唯一失败证据均保留，未来清理只针对已释放、确认可再生的精确产物。


## 27. R15 实际推进：LAN 独审、三段源码交付与真实三机基线（2026-12-30）

本段继续执行原目标，不重复已签 W1/W3/W6，不把源码/构建、限定验收和完整工作包混为一谈。根证据为 `.test-artifacts/closure-continuation-20261230-r15/`，所有旧失败与 consumed scope 保留，不重放 R3。

### 27.1 W5：一次真实 Windows→Book LAN 和精确规则回收

新 request `ba16fffd-492b-4c48-85bf-b24fe2deefb7` 由 Main 在固定源审通过后单次派发。修复的是验收脚本的规则归属读回：插入使用 iptables comment，原 nft JSON 没有暴露该 comment 值；现在以 iptables `-S` 的同一表示做有界完整 selector 与精确任务标记校验，前0/后1、精确 `-C`，不以 tuple 或猜测的 nft handle 代替身份。

- Windows `192.168.3.76` → Book `192.168.3.8:40413`，实际 CLI probe **1次、ok=true、lan-interface、94ms**。产品内32B challenge/echo校验不冒称独立 wire 字节测量。
- 原 outer `71758` 实际 exit0；15条原 SSH/SCP collection均0，listener原native **130**由owned SIGINT产生并保留。实际双EOF与close收据完整，不外推系统/其他会话全局无进程。
- 临时规则 exact-D 实际0，marker消失；完整 IPv4 filter canonical SHA回到 `44c0b908651ac0434ac796520841d92181702527697620e734361203aeffb509`。`normal_cleanup=true`，`nft_handle=null`且明确身份方法，不改policy/持久设置。
- 原结果 `w5/attempt-ba16fffd-492b-4c48-85bf-b24fe2deefb7/result.json` SHA256 `f27f2af7a97f2c4f6af0d6a54aec146e390b528e18a754c997ef96e192e2587c`；Arendt独立实际审 `result-review.arendt.json` SHA256 `7905a7019b0bc43dd15556db3a78e808a4294428c105576c0dbd3d566af6c824`，限定PASS，wholeW5=false。

另已提交并推送 **`d14cc14727b18ebfcdd4026cf120f40e3693697f`**，仅 `cmd/aih/proxy_serve_fabric.go` 和 `internal/runtime/proxytransport/fabric.go`：Fabric Release 不再吞掉 dial/deadline/write/read/negative ACK/close 错误；成功确认必须绑定精确 LeaseID，CLI 保留原错误并追加释放未确认。独立v2源审通过，Mac/Linux/Windows CLI构建均0。这不是实际代理释放已通过；全新正常释放及失链/拒绝/owner回收生命周期正在准备，旧v1审查发现和制品均保留。

### 27.2 W7：真实双副本原始行索引审计已接入 CLI

源提交 **`762660a7b`**，经 `0d89b1aac` 整合入 main并推送，仅三 focused index/shard模块和两 CLI dispatcher/help路径。正式入口 `aih network clipboard-e2ee history-segment-index-audit <primary> <replica> <revision>` 现在实际可用：保持注册旧 archive、独立解析双副本全部 canonical 原行、外部有界排序、七 lane 完整目录遍历与逐 key/完整 RowRef locator 相等；临时索引不注册为历史权威，不扩大旧限额或删原历史。

真实 Store API生成2050条 exchange历史后，通过正式CLI导出、双副本stage及新audit；跨2048行分片，**7目录页、8 shards、complete=true、authorityAdmission=false**。六个原CLI wait0/双EOF/close无错误，audit前后checkpoint与8个原文件inode/大小/SHA全同。actual记录 `w7/actual-cli/result.curie.json` SHA256 `adbdd6df37bce1787c41d64a004c1a3df7813decaf3b6670df30601933eabcee`；Main固定源/实际结果审 `w7/revision1/independent-review.main.json` SHA256 `e6a16f65d7109383538d69b3471f16315a6fe92b6abf95f71132579bdf826bf3`。

本次仅exchange lane非空；未声称旧累计上限以外、真实桌面剪贴板交互、persistent root注册、完整F0–F5、迁移、掉电回退或三节点生产已通过。Archive/Unit叶对象及选定authority/source映射后续切片仍在实现。

### 27.3 W9：可信安装器消费原生 CLI 完整性 pin，真实私有安装验收

**`c4146428b`**已入main并推送，严格两安装源码加必要安装指南。现有builder已发出的 `go_core.cli.binary/sha256` 现在实际作为安装准入：固定native leaf、Lstat常规文件、完整SHA匹配；缺失/不符拒绝，不从待安装字节重算可信pin。

候选可信CLI通过正式 `install --package-root ... --no-service --json` 在新私有Mac目录实际完成有效包安装0；五种无效输入由修复后的验证器分别拒绝1且无超时。每次均核已有有效安装收据、launcher/binding、受管二进制、DB/sidecar、sentinel和事务journal摘要不变；最后只执行有效已装entry，version精确1.0.0/exit0。没有让旧验证器安装坏包、没有执行无效包内程序。七原子进程实际wait与已关闭普通文件capture保留，不伪称pipe EOF；有效安装179B正常状态日志也保留。

原结果 `w9/actual-install-v2/result.dirac.json` SHA256 `bb03817c934ef5c9ce825e8709a51a61dce7139fa0ab665a98f46d7bb63a7dee`；Main实际/doc独审 `w9/independent-actual-and-doc-review-v2.main.json` SHA256 `d5c0f8584989bbb3a24aea04c140699308641b7412f4bcb760a0f68e77694643`。SHA校验不等于发布者认证、公证或Windows签名；不覆盖共享服务/生产切换/开机恢复或全W9。

### 27.4 W8：已有三机一次真实基线，48h 尚未开始

同参数正式 `bench fs`（1MiB/1writer/5rounds/10files）在新私有目录实际完成：M4 Mac 58.415ms、Book 121.586ms、Windows 102.747ms，各native wait0、两项数据完整性通过；Book/Windows原SSH也0，Windows222B既有SSH提示和native stderr0B分账。原件 `w8/baseline-results-and-owner-handoff.halley.json`。这只是一次各机原生文件系统基线，不是Remote Workspace、同条件VS Code对照或总体300ms达标证明。

48h model-free真实Workspace FUSE＋原生盘对照owner已冻结，request `e24ea9cd-7781-4fca-9cdf-1feb1435a602`。实际新私有Hub/Connector/SSH路由、profile/grant和authority准备正在推进，**本记录时未启动，不借R14旧900s或基线时长抵48h**。物理故障、四网络/VSCode对照、长期第三节点和独立wire流量仍未冒签。

当前各整包计数沿用第26.4节：本次完成的是上述精确工程/业务切片，而不是整个handoff。用户“全部闭环后清理”的条件仍未满足；本轮不删认证/有效归档/唯一失败证据/同伴工作，删除、移动和worktree prune均0。所有新源码pathspec提交已先核stage/show；主workspace同伴两文件hash保持，主index为空。未新增测试用例，使用真实产品CLI/Store操作。
