# AIH 远程开发与网络系统 — Master Closure Ledger V2

**基准：2026-12-03 · 本文是维护规则和总入口，不是新的功能需求。**

## 重要修正

V1 把仓库中的实现点拆成 98 项，但没有充分追溯到最初的业务目标。它容易让“新增了技术模块”替代“原始目标是否完成”的判断。

**V2 改为以原始需求 R01–R18 为唯一主线。** V1 的 98 项清单不再作为完成度依据；全部历史编号保留在[实施子项索引](../remote/implementation-checklist.md)，映射到原始需求，逐轮维护，不丢弃。以后每次汇报必须保留 R01–R18 全量状态，不能只汇报最近开发的内容。

## 唯一入口

- [远程开发与网络功能总览](../remote/README.md)：给普通用户看的首页。
- [原始需求核对与新计划](../remote/requirements-audit-2026-12-03.md)：R01–R18、原计划阶段、已完成/未完成证据和新推进顺序。
- [普通用户使用指南](../remote/user-guide.md)：SSH、Workspace Connector、代理借用的实际操作。
- [文档维护流程](../remote/documentation-process.md)：需求优先、测试后更新、流程图/截图要求和每轮汇报规则。
- [P2P 双机实测](../remote/2026-12-03-p2p-macbook-macmini-probe.md)：独立 UDP 直连证据和 AIH 原生 P2P 的边界。
- [双栈 Rendezvous 验收报告](../remote/2026-12-03-dual-stack-rendezvous-validation.md)：Mac mini M4 与 AWS Linux ARM64 的真实测试结果；公网 IPv6 双机直连为可选项。

## 原始目标优先级

1. **Remote Workspace 是核心业务目标**：AWS Agent 直接使用 Mac 权威项目，不做 Mirror；文件读写、变更通知、远程命令、PTY、恢复和安全语义必须完整。
2. **Network Fabric 是共享基础设施**：统一设备身份、授权、传输、路径证据和安全策略，供 Workspace、Proxy、Clipboard 等业务使用。
3. **P2P 是一种传输能力**：需要真实证明 direct；Relay、SSH jump、DERP、outbound tunnel 必须如实分类。不能因为 P2P 是新话题就取代远程开发主线。
4. **多 Harness 是架构要求**：AGY 只是其中一个适配器，不得将公共核心绑定 AGY。
5. **生产就绪是独立门禁**：编译、隔离测试、真机验收和生产部署分别记录。

## 状态定义

| 状态 | 含义 |
|---|---|
| 已通过（限定范围） | 指定设备、系统、版本和场景有真实证据 |
| 部分完成 | 核心已实现，但仍有明确功能或验收缺口 |
| 待开发 | 原始能力尚未完整实现 |
| 待验收 | 代码存在，但缺少目标平台/故障场景的真实测试 |
| 外部阻塞 | 设备网络、权限或上游条件不满足 |
| 待复核 | 历史记录存在，但尚未对当前主线复核 |

禁止把交叉编译当真机通过、同机多进程当跨设备通过、SSH/Relay 当 P2P、协议启动当真实模型推理、前台实验当生产部署。

## 每次继续工作的固定流程

1. 先读本页、[原始需求核对表](../remote/requirements-audit-2026-12-03.md) 和对应原始设计。
2. 拉取/核对最新 main，记录 SHA；查看工作区和所有相关 Worktree，识别并行 Agent 的未提交内容。
3. 将用户新要求归入现有 R 编号；若确属新需求，先补原始需求和验收条件，不直接扩大开发范围。
4. 先审计已有代码和证据，再决定缺的是开发、测试、部署还是外部条件。
5. 只有确认原始未完成项后才开发；按小范围提交，频繁合并，不覆盖其他 Agent 工作。
6. 真实测试记录设备、系统、版本、命令、数据、退出码、日志和失败重试；不虚报范围。
7. 合并前同步更新用户指南、技术说明、验收记录、流程图和真实 UI 截图（有 UI 变化时）。
8. 合并后核对主分支和 CI；仅清理自己已合并、干净、无进程占用的 Worktree。未合并或 dirty 的工作区必须先核对归属，不能擅删。

## 每轮汇报的强制结构

- 本轮原始需求编号（Rxx）与目标。
- 已修改内容和实际验收结果。
- 失败、阻塞和未覆盖场景。
- Commit / PR / main SHA / CI / 证据位置。
- **R01–R18 全量状态**：无变化也注明“无变化”，不得省略已完成或未完成项；同步维护[98 项实施子项](../remote/implementation-checklist.md)，不得删除历史编号。
- 下一轮只从原始计划的未闭环项中选择；新增需求先入账。

## 文档原则

- 用户文档用日常中文；先说能做什么，再写操作步骤。
- 每项功能尽量采用“用途、准备、步骤、验证、限制、排障”六段。
- 用流程图解释操作顺序，用架构图解释数据流；真实 UI 截图必须来自真实运行版本。
- 示意图要标注“示意图”，不得伪装成截图。
- 最少文字表达完整信息；技术细节放专项文档，不堆到快速使用指南。

## 本轮审计结论

- 本轮已建立 R01–R18 原始需求追踪、普通用户入口、使用指南、文档流程及三张 SVG 示意图。
- 已记录 12 月 3 日 Mac mini↔Ubuntu MacBook 的独立 IPv4 UDP 直连探针；不将它计为 AIH 原生公网 P2P。
- AIH 双栈 Rendezvous 最新分支同步 main 后，Mac mini M4 测试/race/vet 通过；networkfabric 测试二进制在实体 Ubuntu MacBook x86_64 与 AWS Ubuntu ARM64 实际执行通过；完整 Rendezvous/QUIC identity/channel/challenge loopback 集成测试在 Mac mini、Book、AWS 的 IPv4/IPv6 各 3 轮通过（不等于跨设备 P2P）；Linux AMD64/ARM64 测试包交叉构建与 vet 通过。aihserver Linux 真机测试未执行。Fake-IP `198.18.0.0/15` 已 fail-closed。AWS 当前运行旧制品 `1.0.17-rc.1`，仅 loopback 监听且未启用 Fabric/P2P；安全组 `sg-015eb6d7f7274f60e` 经 IMDS + Boto3 `DescribeSecurityGroups` 只读检查，入站仅 TCP22（`0.0.0.0/0`），没有 Rendezvous TCP/UDP 端口；`AuthorizeSecurityGroupIngress` dry-run 返回 `UnauthorizedOperation`，当前实例角色不能修改，未改规则。SSH 来源过宽列为独立加固项。Mini 的 STUN 必须显式绑定物理接口；AIH 原生公网 IPv4 双机 QUIC、NAT 矩阵和 Relay 自动回退仍未闭环。公网 IPv6 双机直连由用户明确降为可选项，不得阻塞 Remote Workspace 原始目标。
- 本轮没有新增运行时代码，没有更改生产网络/凭据，也没有删除或清理其他 Agent 的工作区。
- 具体状态和新计划以[原始需求核对表](../remote/requirements-audit-2026-12-03.md)为准。

## 原始技术资料

- [Remote Execution Target 设计](../superpowers/specs/2026-11-22-remote-execution-target-design.md)
- [Remote Execution Target 实施计划](../superpowers/plans/2026-11-22-remote-execution-target.md)
- [Remote Workspace V2](../remote/2026-11-29-remote-workspace-v2.md)
- [Network Fabric P0](../superpowers/specs/2026-11-30-network-fabric-p0.md)
- [Network Fabric P1](../superpowers/specs/2026-11-30-network-fabric-p1.md)
- [Network Fabric 验收台账](./network-fabric-acceptance.md)
- [代理借用与 P2P](./proxy-borrowing-and-p2p.md)
- [SSH / WSL 真机验收](../remote/2026-12-03-cross-platform-ssh-wsl-closure.md)
