# 2026-12-31 剩余目标真实运行检查点

## 结论与范围

原交接 `/Users/model/Downloads/AIH-remote-network-handoff-2026-12-06.md` 尚未整体完成。本轮继续真实执行，不重复已消费任务，不把源码审查、交叉构建或挂载就绪记成业务/生产通过。

原件只定义 W1–W9，没有 W10–W12。沿用 [12-30 累计签收](2026-12-30-no-aws-native-business-checkpoint.md) 的原退出范围：W1/W3/W6 为当前设备替代范围内累计闭环；W2 保持历史限定通过；W4/W5/W7/W8/W9 共5包尚未完整闭环。W2 不是本轮完整全平台/生产复验通过。

设备仍只使用已配置的现有用户设备，不再依赖已退役 AWS，不扫描局域网、不唤醒可选 Intel Mini。没有新增测试用例，构建和实际业务验收分别记录。

## 1. W5：真实释放错误必须越过根信号适配层

旧 `59b286ef-ad9a-4dfc-8f08-c310cd91f3d4` 真实业务在同一 CONNECT/TLS 连接得到两次 HTTP 200；但它的验收脚本错误要求 Native SIGINT 退出0，实际130后未完成 after-inspect，因此旧票仍失败且不重放。另经源码定位，CLI根入口会优先返回信号码，掩盖下层真实释放错误。

源码修复提交 **`02e55eae25608b85becde726bd41d2a6b85e22ee`** 已由独立 worktree 显式三路径提交、fast-forward 入 main、推送并通过 `git ls-remote origin refs/heads/main` 核验。仅修改：

- `cmd/aih/main.go`
- `cmd/aih/managed_owner_error.go`
- `cmd/aih/proxy_serve_fabric.go`

最后执行的 defer 仅标记非空的真实 Fabric 最终错误；根信号适配层不再用130覆盖该错误。正常 Fabric SIGINT 仍保留130，不改写0；既有 clipboard resident 信号语义和错误链保持。

独立源码审查为 SOURCE_ONLY_PASS。Mac arm64、Linux amd64、Windows amd64 的原始构建退出均0。Linux候选 SHA256 为 `0059d049a3cead577cc8c43fb06ed6cbd51b9e234220108a43cd905912e3bba7`。构建成功不是实际释放通过。

证据：`.test-artifacts/closure-continuation-20261230-r15/w5-signal-outcome/`，含源清单、独审、三个构建回执和提交/推送原工具收据。新的正常生命周期为 `w5-proxy/b5b532e4-ad69-42d6-a1b3-3e80abae058e/`，已单次实际运行并收取。原outer tool **77451** / terminal chunk `3afc15` 实际退出 **2**，按已冻结合同保留任务agent受控SIGTERM的原始2分类，不伪装为0。Native代理原实际退出 **130**、owned SIGINT一次、stderr0、双EOF/close无错误、无release ACK错误；SSH wrapper自己的正常退出0与Native130分开保存。

- 同一CONNECT/TLS socket完成两组真实HTTP **200**，无重试、无改路；不是LAN/QUIC/direct证据。
- after-inspect实际HTTP200：`registryPresent=false`、`active=false`、`trackedSockets=0`；没有手工清租约。registry absence本身不声称TCP close证明。
- 私有server两个serve loop joined、listener close标记齐全；原任务agent实际2、双EOF/close、socket absent。原子进程wait和资源收取分别记录，不仅凭退出意图判断。
- 25份安全结果/事件原字节已复制至该bundle的 `actual-public-receipts/`，没有复制运行home/data、key或整个源码树。原 `result.json` SHA256 **`4ab33645dc6334a409c461681d171d85955ba6e917d6959beb50291c5b98fb10`**；`original-tool-terminal.main.json`绑定实际outer wait2。

独立实际结果复核为 **`LIMITED_ACTUAL_NORMAL_LIFECYCLE_PASS`**、无阻断，报告为该bundle的 `result-review.arendt.json`，SHA256 **`9b9d0a0519bddc11d3396156d85d2fc24eeb38b83a21adf08fe36341a9b54aa8`**。仅签本次正常生命周期，未据此关闭整个W5。异常、撤销、断链fail-closed路径也不能由正常路径推定。

## 2. W8：全新两节点48h已实际通过挂载就绪并开始计时

首轮旧任务在 `ACTUAL_AIH_MOUNT_REQUIRED` 检查阶段失败，未进入48h计时。旧 mount 原wait0只含native统计；所有旧原始句柄已收取。失败当时没有完整mountinfo快照，不能将短读、namespace或protocol中的任何一项冒称唯一历史根因。

新候选补齐proc元数据读至实际EOF和私有就绪收据，仍要求唯一任务mountpoint、`fuse.aih-remotefs`及精确workspace source全部匹配；未延长或放松就绪门禁。全新UUID、运行根、profile、grant和独立审查与旧任务隔离。

- dependency ID：`5b3257e9-5df4-47d3-b49b-852945f5e47a`。
- remote request ID：`417cdfb2-d8ca-4a33-8de7-5039de2517bc`。
- driver manifest SHA256：`ab9536d263ed94cde1878259c4637cb4f8cbc25bae70c6217d1fb1d0d70d06a9`。
- 新独审 SHA256：`7d6c79921fcff577bfb0bd87fb62d7114ffa51c6b634d957f8e813c74025a8b1`，SOURCE_ONLY_PASS，不是48h结果。
- Main持有原 outer PTY tool session **42330**，首次派发chunk `8e9326`。outer PTY不声称为双pipe EOF；内部原Popen仍分别收取wait/EOF/close。
- 原工具chunk `94cc00` 实际收到 `ACTUAL_REMOTE_MOUNT_READY_48H_CLOCK_STARTED`，时间 **2026-12-31 00:51:44 +08:00**。
- 48h须自然运行至 **2027-01-02 00:51:44 +08:00** 附近以后，并以远端原始start/终态和实际耗时为准，再完成挂载/lease及依赖按序退休。上述时间只是观察事件加48h，不是提前签收或自动通过。
- 2026-12-31 00:54:12 +08:00原stdin status实收 `stop_requested=false`、7个original roles中2个已收取；这只是该时点状态，不是最终稳定性保证。

根证据：`.test-artifacts/closure-continuation-20261230-r15/w8/fresh48h-5b3257e9-5df4-47d3-b49b-852945f5e47a.dirac/`。原实际挂载事件在 `attempt-driver-5b3257e9-5df4-47d3-b49b-852945f5e47a/0012-actual-mount-ready.json`；`original-outer-handle.main.json`保留原工具身份。

本轮仅Mac权威端与Book原生consumer/control两物理节点。Windows第三lane、WAN/不同NAT、完整物理故障矩阵、VS Code/网络同条件对照、全分位数与资源/流量门禁仍开放，不能把本轮开始计时升级为整个W8。

## 3. W4 当前可用资源与Windows第三lane边界

W4 本轮只做了被动本机metadata读取：本机 `en1` 为 `192.168.31.8/24`、默认网关 `192.168.31.1`；三个原命令wait0。Book/Windows既有 `192.168.3.0/24` 记录与本机不同，但不同私有网段不证明不同公网NAT。当前已知索引尚未定位到可用且身份绑定的原生公网UDP peer或双方可达rendezvous/coordinator；缺的是资源事实，不是新增批准。既有SSH端口不替代原生公网路径。报告 `w4/public-topology-gap-and-next-action.gauss.json` SHA256 `d5f088830a056b1bf80f248a89351a9bec35c277d098d3dd21c61fd8273d42d9`。

Windows第三lane输入owner已切换正式 `server add --management-key-stdin`，原构建wait0，产物3607040B、SHA256 `aeafe9c71eaebd59c3647fb4570127a5431e7c2830e3c47383ede628c85cc214`；这是本机构建，不是Windows目标运行。新候选 `w8/windows-lane-cli-input-5f2fe4dd-7e04-463e-b76f-5946a0901890.halley/candidate-manifest.halley.json` SHA256 `8b4a5078f84b2f34668c2cf76c7ced01e4cf42ca306b006e6633da8b22f601f9`，仍须独立源审、私有路由、实际Connector/双挂载READY和独立三节点owner整合。不能热接或借用当前两节点48h的Hub、key、时钟；并行负载也不能称无干扰。

## 4. 当前剩余与清理

| 工作包 | 仍须真实完成 |
|---|---|
| W4 | 原生公网direct、三节点/不同NAT、fallback/resume；SSH不算P2P |
| W5 | 新正常释放实跑及限定独审PASS；撤销/断链fail-closed、凭据及租约完整回收仍须逐实际路径验收 |
| W7 | persistent root/authority admission、长期层接入、迁移/旧版拒绝/崩溃回退、三节点宿主/证书 |
| W8 | 本轮48h自然终态及退休、第三节点、完整对照/资源/流量/物理故障矩阵 |
| W9 | 完整发行/签名/安全审查、目标部署、安装/备份/迁移/回滚及开机恢复 |

本轮真实盘点 `.test-artifacts/` 为 **13.663 GiB allocated、172个顶层目录**；该总量不是可释放量。清单为 `.test-artifacts/cleanup-inventory-20261231-main/inventory.main.json`。用户要求“全部闭环后清理”的条件尚未满足，当前删除/移动/prune仍0，立即删除白名单为空。认证、有效运行数据、有效归档、同伴工作、运行中的48h证据及唯一失败证据全部保留。候选缓存与可再生构建产物仍须逐路径确认owner释放和无进程占用后才能清理，不能整目录盲删。
