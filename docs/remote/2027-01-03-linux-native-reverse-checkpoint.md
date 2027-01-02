# W4-09：Linux 发起 → Mac 接收闭环记录

日期：2027-01-03。执行 Main；冻结源码 Darwin；独立 source/actual reviewer Ramanujan。

## 本格与当前状态

新scope `3e4be92f-425f-4654-9ac4-623caf25edfb`，**Linux dial → Mac accept**。原 Main native **37566 / PID5560 / wait0** 已全收，业务检查通过、failures[]，独立actual **PASS / blockers[]**，仅此新反向格；六方向表更新为 **4/6有限独立PASS，2格未验收**。本轮0新build、0本机compile，c85资格不重标最新Main。

已交付前向Mac→Linux格：`087b9b45f74b6d5803249873f0ddb7f402505335`，远端main已包含，独立actual `a45be5b8…`。不能由前向连接内双向payload签本反向格。前一f86共享parent0775安全拒绝和原claim/results保持、不重放。

## 独立源码与Main准入修复边界

- 候选目录（相对证据根）：`linux-reverse-candidate/3e4be92f-425f-4654-9ac4-623caf25edfb/`。manifest **14066B / `a1196fd15e7ef1f43ccdf4046f358de9f7e0ac66891e613628818aa17c1fa8d8`**；完整delta `2ad5aeaae0a1ca160c73613f6b2ad6fbe8ee8e5311661503077677fa46ce8cae`。manifest的runtime_binding=null始终未改，Main另写bound。
- Linux原worker固定dial；Macaccept原Child/Popen、PID和当时alive记录先于Linuxdial原SSH派发。typed role/label/原PID/raw校验同步换向；normal-close合同观察者为Linuxdial，Macaccept false允许且不改写。accept_readiness_ack=false，不把Popen或alive说成协议ready ACK。
- HOME直下新private root、uid/boot/dev/inode/strictparent guard、Linux8GiB真实盘floor和Mac严格gate、prep/data/total预算、原PG/wait/双EOF/raw/两ownerrelease/journal/绝对clock保持；只读原c85 Linux artifact，不移动/chmod或重新构建。
- 原Faraday本格source任务native429/systemError，0工具/0报告，未冒称审过或循环重试；转原native独立Ramanujan，不伪称未列出的模型override。
- ops-v5的fresh root存在性probe误写pair前缀，被独立 `LINUX-REVERSE-OPS-001` BLOCKED；v5从未运行、未建bound。修复只改实际reverse root字符串、review文件名及失败receipt后缀；原BLOCKED报告SHA `06b9355ac234f456d418d4737f9d235d7bed990f402bef7b57f1f72cd4af45b5`保留。
- ops-v6 **18723B / `8b3764266567c61c5b089e5d7f89787dc1e11c36f0dd640beb15840b39d27275`**；独立 `SOURCE_ONLY_PASS / blockers[]`，报告 **`f8b99a1506a3bf54a9e5240a464fccd994d6159b06e476ffa11d3ef4e8a58b69`**，只关闭source问题，未预签fresh或actual。
- Main实际前重新核六root/64行（含network_p2p）及tracked bytes、双方主机/接口、真实HOME parent、资源、原制品和前格owner收齐；只填模板合同9个null事实/时间。fresh receipt **34366B / `74f56e480dcb8f41eb96966285cd992a563b59fafb1ca8b158952c471140914a`**；bound **3057B / `90447739f7be82a98b55133a5874a2c323285ab9c4cf344fa9b59909a956e580`**。未增加用户批准层。

## 原运行实际证据

| 项目 | 本次原结果 |
|---|---|
| result | 50174B / `cb1dd9448e20bb592fa890cb77c51bb31f7f53fc190d98efa2ccab0145c5fe23` |
| Main原receipt | `ce17c0c95d8c65dc467014bc94e9a85e9a05a8c15071a1210f01366c4743614b` |
| payload | 两端各sent/received65536B，SHA `3609d07c02f9d9890c91b65a1a1e1474387bf4c0d74a15fe96b3e7e1d0748002` |
| 连接合同 | ACK32、EOF、sameSocket、认证QUIC、角色/身份/peer一致 |
| normal-close | Linux dial=true；Mac accept=false原值保留 |
| Macaccept先启动 | 原PID5798、当时alive=true先记录，随后Linuxdial SSHdispatch；ready ACK仍false |
| 本地原收尾 | 17child=16×wait0＋coordinator预期130；34raw SHA/双EOF/close/groupempty齐 |
| Linux原收尾 | setup5＋dial1均wait0；12返回原流/base64/原收据/本地副本SHA一致；两个原owner RELEASE及journal fsync/close实收 |
| 数据＋收尾/总计 | 1.547989s / 4.828701s；不是24/48h或性能基准 |
| 本机free | 125116256256→125115949056B；35836133376B gate/34628173824B floor未降 |

runtime root：Mac `/private/tmp/aih-w4-linux-reverse-3e4be92f-425f-4654-9ac4-623caf25edfb`，Linux `/home/model/aih-w4-linux-reverse-3e4be92f-425f-4654-9ac4-623caf25edfb`。原once、journals/raw/results保留，不重放、不补观察者wait、不把SSHexit当owner release。Main当前无活command handle。

两份QUIC receive-buffer warning保留，不隐瞒且不由本格签性能。Macloopback coordinator与SSH-R仅控制，不是第三物理node或payload relay；不同公网端点不独自证明不同NAT。三物理/NAT归属、Linux↔Windows、direct→relay→direct/续传、wholeW4均未签。

## 独立actual与交付

独立actual报告 `original-once.actual-review.ramanujan.json` 为 **60444B / SHA `d753ca74b1b7dbb4d47a314645237535045e9441996812c472c60489e6702a3d`**，`PASS / blockers[]`，只签本次Linux dial→Mac accept。原运行、资格/绑定/fresh及全部原收尾经独立核对后才改矩阵；sourcePASS没有代替actualPASS。实际与交付证据根 `.test-artifacts/grouped-closure-20270103/w4/`，不提交该目录产物。只交付本记录及总账；提交、push及ref以本scope `scoped-docs.delivery.actual.main.json`原收据为准，不从文档编辑推定已push。

仍为7Group/37项/13完成或历史限定/24未完成，W4/W7/W8/W9 OPEN，24/48h未开始。当前常用Edge无可连会话，最新正文未同步；不新开临时browser冒充、不重复导入、不直接写浏览器数据库。

## 下一原子项边界

当前4格为Mac→Windows、Windows→Mac、Mac→Linux、Linux→Mac；剩余Windows→Linux与Linux→Windows，仍不关闭W4-09、三物理/NAT或整体W4。

下一Windowsdial→Linuxaccept只读source计划 **17962B / SHA `9bf12024618618ca2e086f3b8e233f67c265cb66f4c02da9f3ec4f5226912542`** 已留证，`SOURCE_PLAN_ONLY_NOT_IMPLEMENTED_NOT_REVIEWED`。计划明确两remote setup的identity bootstrap不能直接拼接、各自独立SSH-R控制route、Windows旧收尾/相对超时/raw返回需要有限改造；原distinct-public gate与同LAN/hairpin适用范围尚需明确。没有驱动实现、sourcePASS或runtime，不静默取消门槛，不把同LAN成功升级为异NAT证明。
