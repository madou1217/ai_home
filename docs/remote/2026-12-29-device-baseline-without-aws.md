# 2026-12-29 远程开发验收设备基线：不再依赖 AWS

## 1. 用户决定与保留范围

2026-12-29 用户明确：AWS server 已不存在，后续使用 **MacBook、Windows、本机测试**，也可使用与 MacBook 同一局域网的另一台 **Intel Mac mini**（可能未开机）。

这替换的是原交接中的 AWS 设备及部署角色，不是删除业务要求：

- Server、Provider、Agent 可以由明确可用且已授权的用户设备承担；不要求重建 AWS、恢复旧 AWS SSH、云安全组或云代理。
- 项目仍在其权威设备上。跨设备原生文件工具、命令的实际设备与 cwd、真实审批、Watch、恢复和多 Harness 验收保留；不以 Mirror、整树复制或本机 helper 演示代替。
- LAN 直连、SSH/Overlay、原生公网 QUIC/NAT、Relay 恢复分别记账。**LAN 成功不关闭公网/NAT 门禁；没有 AWS 也不自动取消公网业务要求。** 当前没有明确的不同 NAT 设备时保留未验收，不继续等待已不存在的 AWS。
- 跨平台、24/48h、性能对照、OS 隔离、签名、证书、备份/迁移/回滚及实际生产放行仍是独立门禁。
- 不扫描局域网、不猜 Intel Mini 的 IP、不唤醒或启动该机；只使用明确已配置、获授权的目标。

原文件 `/Users/model/Downloads/AIH-remote-network-handoff-2026-12-06.md` 保持原字节，SHA256：`ff2235642a2803a51cf8524bef94057b55912fda38ad2cba5f793fd5b4ac408b`。本文是新设备决定的补充，不改写历史失败或验收。

## 2. 设备适用表

| 设备 | 本轮证据 | 可承担角色及边界 |
|---|---|---|
| 当前本机 | 2026-12-29 实际 `uname`、`sw_vers`、`sysctl`、`system_profiler`：Mac mini / Apple M4 / Darwin arm64 / macOS 27.2.1 / Mac16,10 | 本地 Server、权威工作区 Connector、构建和本机验收；**不是 MacBook，也不是用户新增提及的 Intel Mini** |
| MacBook / 既有 Book 连接 | 12-29 单次严格 SSH 实读：Apple Inc. / MacBookPro12,1、Ubuntu 26.04.1、Linux x86_64、uid/gid 1000；独审限定通过，非仅靠别名或旧报告 | 对应已配置的实体 Ubuntu MacBook；适用 Linux/FUSE 原生路线，不需 AWS。只证明该观察时点的硬件/系统，不保证持续在线，不授权部署或业务命令 |
| Windows | 用户列入当前范围；12-03 历史真机 SSH/WSL 记录不等于当前在线或新版制品验收 | 原生 Windows、NTFS/ACL/Watch/进程模型及 Windows 制品；WSL 另列，不能用 guest 成功代替 Windows。不得为探测而隐含启动已停止 WSL |
| 另一台 Intel Mac mini | 用户明确同 LAN、可能关机；当前没有实测在线结论 | 明确身份与可用性后可补第三物理节点、Intel macOS 验收；关闭时保留缺口，不声称已有三节点，不拿同机三个进程代替 |
| 已退役 AWS | 用户明确不存在 | 不作当前验收/恢复/推送代理依赖；旧日志、制品与凭据归档不因退役而自动可删 |

本机记录：`.test-artifacts/device-baseline-20261229/{device-scope-decision.main.json,local-device-identity.main.json}`。历史设备来源：[跨平台 SSH/WSL 报告](2026-12-03-cross-platform-ssh-wsl-closure.md)。本轮尚未据此宣布任何跨机业务通过。

### 本次 MacBook 身份实测

request `720f71c2-22a4-4670-b9b4-9aef1f3b7c90`；精确已配置端点的一次只读 SSH，仅 DMI vendor/product、os-release、boot 及 uname/uid/gid，无扫描、写入、产品启动或重试。原 child 实际 exit0、双 EOF、三 pipe closed，耗时0.520256秒，stderr 0B、未发信号；现场 boot 与之前签收样本一致（不是持续活性保证）。

原件：`.test-artifacts/device-baseline-20261229/{book-identity.stdout,book-identity.stderr,book-identity.result.main.json}`。Arendt 结果独审 `PASS_CONFIGURED_BOOK_IDENTITY_ONLY`，报告 `identity-observation-result-review.arendt.json` SHA256 `354c7ce78a343c9814d553ee1a3fcbb783faf2d131c90fbf39550b399596212f`；明确 `pipeline_authorized=false / execution_authorized=false`。

Curie 对现有六段落点的源码核对确认：Hub/Stage/Native 在该 Book，Gateway/Connector 在本机，Tunnel 仅连接这两端，**没有 AWS 节点依赖**；不据此推断模型 Provider 的外部部署位置。既有 Linux 原生路线可以在此设备范围继续，不需为了设备名 MacBook 改装 OS；旧包仍须经新设备适用性准入及 main 新许可后才能启动。

## 3. 旧 W3 部署候选冻结

旧六段准备目录：`.test-artifacts/w3-native-business-r2-20261229/assembly-c8968499-fbed-4d87-b614-e47ff2f42d92/`，其 `pipeline-plan.curie.json` 是 SOURCE_ONLY 计划（SHA256 `c1c8765e766d46c22a4d25b400c10b28dc95df1ee3ba307f7b77a403ad4cd78e`），不是启动许可。

- 已通知全部六个 owner/reviewer：先冻结旧部署，不创建新 profile/key/端口，不因旧 SOURCE_ONLY PASS 启动。
- Hub r4 最后有限绑定独审为 SOURCE_ONLY_PASS，明确 `FROZEN_DO_NOT_RUN / execution_authorized=false / dispatchable=false`；不升级为 runtime PASS。
- 已审 OpenCode 候选四源和已构建制品保留。当前 `workspace native` 入口有 Linux/FUSE 平台约束；Darwin 构建成功不证明 OpenCode 的 Linux 原生运行能力在 macOS 可用。
- 设备关联成立后可复用无 AWS 的业务架构，但必须重新核对设备、boot、时钟、输入、审批和启动时限；不回填时间、不重用已消费票、不把长 hold 当启动 TTL。
- 真实待批命令必须呈给用户；泛泛“全部同意”不转换为伪造的逐命令 APPROVE。

这是停止错误基础设施依赖的变更，不是回退同伴代码，也不改变原失败任务的结果。

## 4. W1–W9 计数与未完成边界

**原件仅定义 W1–W9，未定义 W10/W11/W12。** 沿用最近已提交审计口径：W2 只有历史限定通过；其余 **8 包尚未完整闭环**。这不是“8 个小问题”，也不把 W2 的全部平台/生产覆盖解释为已完成。此次设备变更没有新增业务 PASS。

| 包 | 当前口径 | 新设备范围内仍需完成 |
|---|---|---|
| W1 RemoteFS | 未完整闭环 | Mac 权威端与适用客户端的真实在途丢响应、多写者、跨 session、原生文件语义和恢复；原 AWS 客户端角色改由已授权适用设备承担 |
| W2 Windows/WSL/Ubuntu | 历史限定通过；当前未全量复验 | Windows/WSL/Ubuntu 各自真机、权限与进程/文件系统边界；设备换版不能沿用旧版 PASS |
| W3 工具与多 Harness | 未完整闭环 | OpenCode 桥实际注册、策略与本地执行拒绝、真实命令审批和效果、正常关闭、原 session resume；其余受支持 Harness 逐个同标准验收 |
| W4 P2P/Fabric | 未完整闭环 | 原生 LAN 与公网路径分别实测、双端认证字节、不同 NAT、relay→direct 与三节点；不再要求 AWS 协调器，但不能把 SSH 称为 P2P |
| W5 Overlay/Proxy | 未完整闭环 | 已授权真实 peer/握手、LAN/多出口、代理租约、断链 fail-closed、无凭据泄露与清理 |
| W6 剪贴板流式化 | 未完整闭环 | 已提交有界写批处理有新私有数据的限定真业务证据；原容量/自然历史与失败的完整关闭门禁不能靠换设备清空或重放来通过 |
| W7 长期容量/产品 | 未完整闭环 | 累计上限、迁移与旧版拒绝、掉电/前后像恢复、自动采集/粘贴、三物理节点与证书运维 |
| W8 性能/长期可靠性 | 未完整闭环 | 同条件 VS Code/网络对照、完整 p50/p95/p99/资源/流量、真实 24/48h 与物理故障矩阵；不折算、不缩时 |
| W9 安全生产/交付 | 未完整闭环 | Mac 构建适用制品、真实目标部署、开机/权限/签名/证书、独立安全审查、备份/迁移/回滚；Git 网络问题不得再依赖已退役 AWS 代理 |

详见[12-27/28 完整计数审计](2026-12-27-handoff-completion-audit.md)、[12-29 已提交业务与根因进展](2026-12-29-command-bridge-and-write-batch-progress.md)。这里只调整设备依赖，不重新签收旧证据。

## 5. R01–R18 全量保留

| 原始需求 | 状态与设备变更影响 |
|---|---|
| R01 统一执行目标 | 部分完成，无新增业务验收；组合中选择实际用户设备，不再使用退役 AWS |
| R02 Workspace Connector | 部分完成，无变化；授权目录、原生工具、命令/Job、审批、取消/退休仍需逐 Harness 证实 |
| R03 跨设备开发权威项目 | 部分完成；原 AWS Agent 位置改为适用用户设备，原生读写/正确设备执行/无 Mirror/恢复要求保留 |
| R04 RemoteFS | 部分完成；平台语义、真实丢响应、协作写与恢复要求不变 |
| R05 RemoteWatch | 部分完成；所有适用平台/Watcher、重连重扫与缓存一致性未因换机通过 |
| R06 RemoteExec/PTY | 部分完成；真实逐命令审批、正确 cwd、进程归属、取消/重连和 OS 隔离要求不变 |
| R07 多 Agent/多 Harness | 部分完成；不能把一个 OpenCode 补丁或当前模型预检当作全部 Harness 通过 |
| R08 全平台 | 部分完成；当前实物优先 MacBook/Windows/本机，Intel Mini 可用后补验；旧 Linux/ARM64 覆盖不得伪造或隐去 |
| R09 SSH | 历史限定通过，本轮未复验；新设备基线不保证现在可达，不把 SSH 隧道当原生 direct |
| R10 Fabric 安全 | 部分完成；所有 transport 的身份、撤销、授权与路径证据仍需完整验收 |
| R11 原生 P2P/NAT | 部分完成；AWS 协调器退役不等于能力取消，LAN/不同 NAT/公网/Relay 各自保留门禁 |
| R12 IPv6 | 部分完成；公网 IPv6 双机仍是原有可选增强，不造在线地址或直连结论 |
| R13 多路径/选择恢复 | 部分完成；实际可用 LAN/SSH/Overlay 与原生 QUIC 分开验，不以 label 证明路径 |
| R14 代理借用 | 历史安全路径限定通过，完整矩阵未完成；只用现有用户设备出口，不再索取 AWS 租约 |
| R15 Clipboard E2EE | 部分完成；30 批原件和有界写批处理是限定证据，容量、自然窗口、产品与三节点仍未全过 |
| R16 性能/QoS | 部分实现、待完整验收；同条件对照和真实度量要求不变 |
| R17 可靠恢复 | 部分完成；原任务不重放，物理故障和真实长期时长仍需验收 |
| R18 安全生产化 | 部分实现、待完整验收；新目标部署/签名/证书/权限/回滚与独审仍是门禁 |

## 6. 清理和交付边界

本轮没有删除 `.test-artifacts/`、历史原件、运行数据、配置凭据、部署包、worktree 或分支。用户此前要求“全部闭环后清理”的条件尚未满足。旧缓存大小只是历史快照，不当作当前可释放量；设备退役也不使混合证据目录自动进入删除白名单。

本阶段仅修改本文和总台账中的最新基线入口；原始需求、98 个历史子项与既有业务报告保留。文档独审通过后使用显式路径 scoped commit；提交、推送与远端 SHA 的真实结果另留收据。**不宣告全目标完成，不把源码审查/编译/设备盘点当作业务或生产验收。**
