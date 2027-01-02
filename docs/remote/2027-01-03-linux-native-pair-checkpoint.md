# W4-09：Mac 发起 → Linux 接收闭环记录

日期：2027-01-03。执行 owner：Main；候选源码 owner：Darwin；独立审查：Faraday。

## 范围与当前状态

当前只推进 **Mac dial → Linux accept** 一个新方向。首轮f86被共享父目录权限guard安全拒绝，原80503 wait1全收、原件保留。随后新be219c18 scope经独审/fresh后真实运行，**原91209 wait0已全收，本轮0 build**；两端64KiB与原始收尾已核，独立actual `PASS / blockers[]`，仅签本次Mac→Linux格。不重放 29a / 3a545374 / 旧 Linux 671c consumed scope，不将预检或资格 build 当作本格 actual PASS。

W4-09 六个独立发起方向中，Mac→Windows、Windows→Mac、Mac→Linux 三格为有限独立 actual PASS；Linux→Mac、Windows→Linux、Linux→Windows 三格尚未签收。一次连接内的双向 payload 不计为两个发起方向。**W4/W7/W8/W9 仍 OPEN，24/48h 尚未开始。**

## 已完成：复用既有 Linux 真机资格制品的只读核验

资格 commit：`c85e0d40976c676d6d969b91625c69f1ee41f58a`，tree：`b43658bd3f7dfb051d0c4ad6d189e2f1cbe66472`。这是历史精确 c85 制品，不是本轮或最新 Main 构建。用户已要求后续构建全部 remote；本轮未本机编译、交叉编译或隐式构建。

| 制品 | 远端实测大小 | SHA256 |
|---|---:|---|
| `artifacts/aih-linux-amd64` | 104188684 B | `e993367ec11d92f6f7b753f3e9fbcf939142bbc1e8d4593e79561ab286ef2b23` |
| `artifacts/BUILD_INFO.json` | 555570 B | `6c23e396d6870c1b4af8a78f77239e5963c631ebfac9c7a7cc3a31a743ed062b` |

远端 root：`/home/model/aih-build/aih-w4-linux-qualification-7c38ca49-6a43-46d6-87a0-4f6df4865306`。BUILD_INFO 是早期 metadata；资格须绑定原 final facts、原 SSH/outer exit0、完整子工具链和独立 actual 审查，不要求或改写 metadata 的 qualification 标志。原 r4 actual PASS：`6d15006f52d832640792affd90cbe47c05369fd39dbd4ce7f5efe29cd1baadb8`。

本轮 Linux 只读原 native48839 exit0 已收，binary/info pins 仍一致；未下载 100MB binary 到 Mac，不重新构建。独立恢复核对报告 `prior-evidence-refresh.faraday.json` SHA `9c19f535d79613214ef088e355b9aab3e7111be439f4015538223cc6c96b28fe` 仅确认既有原件仍在，不授予新 runtime 资格。

相关 committed source 六 root / 64 tree rows（含 `cmd/aih/network_p2p.go`）采样与 c85 一致；不是全 Main 重新资格。实际 once 前仍须再次 fresh 核验。

## 已完成：设备与存储边界核对，未签拓扑完成

| 设备 | 原件记录 | 明确边界 |
|---|---|---|
| 本机 Mac | Mac16,10 / arm64；en1 `192.168.31.8` | 原默认 route 选 utun5 / gateway `198.18.0.1`，不能把默认路由写成直走 en1；后续 native 方向须独立实证。 |
| desired Linux | MacBookPro12,1 / x86_64；wlp3s0 `192.168.3.8`，gateway `192.168.3.1` | detector 原 `none / wait1`；首轮拟置于 `/home/model/aih-build/`，后经guard拒绝；下一新scope改为HOME直下新私有root。 |
| Windows | MSI MS-7D25；Ethernet `192.168.3.76/24` | 原 SSH0 / outer1 / PIDnull 保留；GB18030 原 bytes 离线恢复，不重演查询，HypervisorPresent=true 不直接判为 VM。 |

独立拓扑报告 `topology-preflight-review.faraday.json` SHA `ba1f6212090d05747dec9edfd0577e0b3475b855399097306359a75a5ee25973`：只签有限 facts 和原收集/恢复边界一致，**不足签三物理节点或不同 NAT**。不同型号、私网子网、公网出口都不能单独升级为完整证明。Linux 与 Windows 处于相同 `192.168.3.x`，也不能宣称异 NAT。

Linux HOME 真实盘预检可用 243058925568 B；远端 `/tmp` 总容量只有 8063012864 B，不能以它承接既定 8GiB floor。Mac 预检可用约 125GB，高于原 35836133376 B strict gate；未来 actual 仍须 fresh。没有降低 floor、清 peer cache、杀 peer producer 或扩大清盘范围。

## 已完成：首轮候选源码冻结与独立 source-only 审查

新 scope：`f86e315f-212c-4d36-81fb-aee4ec215d5c`。候选目录：`linux-pair-candidate/f86e315f-212c-4d36-81fb-aee4ec215d5c/`（相对本轮证据根）。manifest SHA `b842f2dd94d023f754ff3276061501a9d7c27c171c592d28638d1be97073af87`；完整 delta SHA `5169ec5b517d5621870d86a49a998024fde2eb53cb99841760baa83efcc8b844`；模板 SHA `846d00e2c3963cce43d2882b75767cbb8a5d1bc55f3d58d35f08e8209ff9de54`。作者仅 AST/pins 静态检查，未 import/执行/SSH/SCP；Main 已独立回读全部 freeze pins，未自签候选 PASS。

`manifest.runtime_binding=null` 保持，Main 按已审模板创建独立 active bound；没有修改冻结算法或原manifest。最初 Main fresh 采样脚本 v1 的超时失败收尾被独审 BLOCKED（报告 `13d66a4c…`），未执行；v2补齐同一原Popen/own PG的有限收尾、双流finally保存和未知拒绝后，独立 `SOURCE_ONLY_PASS / blockers[]`，报告 SHA `af02fbcc8d8aac9e3d128d147587c35e47a0c87854c3ff024b28b48346a32f9d`。原v1及BLOCKED报告保留。

Main实际前重新读取六root/64行及tracked bytes、两端资源/主机/接口与制品pins、既有owner实际收齐原件，才填模板允许的null事实/时间；原只读子工具wait/双EOF/close/raw均留存。fresh receipt SHA `2b889a42895e6f716a93cd1040c3a5297ab604a8970d6091784f3d5b925539f4`；bound SHA `9540bf60d8a4303abeab649d0622ed22ee379d44a96093e1c55f03c766d346a5`。这是该次准入事实，不签native业务或未来准入。

## 首轮实际结果：安全前置拒绝，业务仍未通过

Main原native **80503 / wait1**、原driver PID43742已收。3个原child为Mac identity0、coordinator identity0、stage-create SSH1，6份原raw SHA及双EOF/close/group-empty均核齐。result **6196B / `91cdf8e3b128cce3df30a697bcc1bb001e1974f2076a87640997f848fb9458e1`**；Main原receipt SHA `bc8f8f5cae038fe6f7a45deef250891668e01796ca8bf0b9348f7b3f581c49fd`。

stage-create在父目录 `uid/type/not-group-or-other-writable` assert处拒绝，发生在远端 `mkdir` 前。**0 SCP、0 Linux setup/probe、没有两Linux owner启动、没有原生QUIC/payload PASS**。remote state原值 `UNKNOWN_OR_NOT_STARTED`、release[]、业务false和原failures保留；不能把SSH已退出说成两未启动owner已release。

Main随后只读核父目录：`/home/model/aih-build` uid1000/mode0775；`/home/model` uid1000/mode0750，二者同dev64512且实际可用243049500672B。该次原SSH wait0/双EOFclose已收，报告 SHA `5651715c46204357cf0803e46a7670f5438821d87e1d23e43f0cb547e53bb27b`。**根因是共享parent元数据不符合严格guard，不是磁盘容量不足；安全检查按合同工作。**

原f86 roots/claim/raw/result保持，不replay、不删失败原件、不chmod共享parent或降低8GiB门槛。下一独立scope仅将新运行root改为 `/home/model/aih-w4-linux-pair-<newUUID>`，使用已核0750父目录；原已资格binary仍只读留在原aih-build artifact路径，不移动或重编。失败actual独立审查已确认该安全拒绝和原工具完整收齐，报告 SHA `6e426b6483e3929f7ac79a95e0f4c4abbb1cde182a754cec72d226049859d992`；只签失败边界，不把收尾签为业务PASS。

## 新scope：HOME私有运行root，已原执行exit0

scope：`be219c18-72fe-444c-9d19-f1bab507045b`。manifest SHA `05b9e09467fafce130f46fe323ecadb9d0e50441f4eff5b173128cf361fc884f`；有限 delta SHA `d286975da4a4781e261e576f85ff8afc453f033f5ca0f65e940431282b54ba2f`。3个执行源归一化UUID和Linux运行root前缀后，与f86逐byte相同；严格parent/floor/预算、算法、角色、制品均保留。Main已静态回读全部freeze pins，后按下述独审/fresh合同实际执行一次。

Main ops-v3只变新scope/pins/独立原流前缀，并将真实HOME parent的uid/type/mode/realpath/free与新root不存在纳入once前fresh检查；另核f86原句柄全收，不只是沿用旧Mac/Windows释放。冻结模板仍只允许独审后补9个null事实/时间，不加入新许可层。source/template/ops-v3独立 `SOURCE_ONLY_PASS / blockers[]`，报告 SHA `55b2ed89cd118960b011f21be3016c752edc63f3afa31969a855ffc421bcefdf`。Main ops-v3 SHA `b4b00be9c55daee3a969c535b2f9b5dec54c59d2ed440fd9dfd03bf25d559947`；实际前fresh receipt SHA `db33733c1d3e5442213ebe0f13d61c8b4385c99877c4b61061c6d9481ce9dd78`、新bound SHA `1fc5d13cef1ada7ea8f53cf07f76f796bca08d4a2ce45b74d18757cc59eab525`。

## 新scope实际原件：两端字节与收尾通过，独立actual PASS

- Main原native **91209 / wait0** 全收；原driver PID98959。result **49903B / `4310056b700d899eecc71a8819ac8218cc3479a6c9a3107f19c736a88a7822ed`**；Main原receipt SHA `c79342eb97f29ad575c1cb5e56eb3fd02ddd07af205a0c5464e9469d3f234c9d`。
- Mac dial → Linux accept：两端各sent/received **65536B**，payload SHA `4725ae9c447a84525aab243090d019bb08937d74c8e3a88ff9287490040fb6c6`，ACK32、EOF、sameSocket与认证QUIC字段一致。Mac normal-close=true，Linux accept=false原值保留；accept_readiness_ack=false，不补造ACK。
- **17个本地原child=16×wait0＋coordinator预期130，34份原raw SHA/双EOF/close/group-empty齐**。Linux setup5 child＋probe1 child wait0，**12份返回原流**与原base64及收据SHA一致；两个原owner RELEASE ACK、journal fsync/close、safe_children均已实收，原SSH收尾不是观察者补wait。
- 数据＋收尾 **1.997695s**，含前置与发布前总计 **6.029538s**。free **125131145216→125130440704B**，原35836133376B strict gate /34628173824B active floor未降，未清peer cache、未杀peer producer。
- SSH反向隧道仅承载Mac loopback coordinator控制；应用payload为原生UDP/QUIC，不把coordinator identity算第三物理node。观测到不同公网端点，不据此独自签不同NAT或三物理完整证明。
- 原QUIC receive-buffer warning保留，不影响本次字节/退出检查，但没有签性能或长期容量；W8基准与24/48h不能由本次6秒样本替代。
- 仍是精确c85历史制品，**0新build、0本机compile、0installed替换**；相关Main源fresh相同不等于最新Main制品资格。

独立actual报告 `original-once.actual-review.faraday.json` 为 **62605B / SHA `a45be5b818af25d8bb8277b6891dc0b5fe2b9428e121bc4c7e7065ae5cf48a3f`**，`PASS / blockers[]`，仅限本次Mac dial→Linux accept。没有把`business_checks_passed=true`或原exit0直接当作独立PASS。整个matrix、反向Linux→Mac、两个Linux↔Windows方向、三物理/NAT归属、direct→relay→direct/续传和wholeW4均未签。

## 本格闭环与下一步

1. 新be219c18已完成独立actual，本格列入六方向表的3个有限PASS之一；不勾整W4-09或减少24个未完成大项。
2. 本记录与总账按两路径有限审查、private index scoped交付。具体commit/push/ref以本scope的 `scoped-docs.delivery.actual.main.json` 原收据为准，不从文档编辑推定已push；原总交接只追加真实结果。
3. 下一Linux→Mac方向另开新scope，不复用本格双向payload作反向发起证明，不重放f86/be219c18 once。

## 交付与 Todo 边界

证据根：`.test-artifacts/grouped-closure-20270103/w4/`。测试产物不提交；只提交本记录及 `docs/remote/remote-network-closure-todolist.md`。共享 main/index 的 peer 改动保持，不裸 commit、reset 或夹带提交。

7 Group / 37 项 / 13 完成或历史限定 / 24 未完成保持。`playwright-cli list` 当前无可连接浏览器会话，最新正文尚未同步常用 Edge；不新开临时浏览器冒充同步、不重复导入、不直接修改浏览器数据库。
