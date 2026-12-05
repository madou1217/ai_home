# 远程开发与网络功能

> 给使用者看的入口。先看这里，再按需要进入技术文档。

AIH 这部分功能解决三件事：

1. **连上另一台电脑**：通过 SSH 管理远程主机、目录和终端。
2. **让远程 Agent 操作本地项目**：项目文件留在原电脑，AWS 上的 Agent 直接读写，不靠整份目录同步。
3. **选择合适的网络路径**：优先直连；条件不满足时使用受控隧道或中继，并如实显示路径类型。

## 先选你要做的事

| 你想做什么 | 使用哪个功能 | 当前状态 |
|---|---|---|
| 连接 Windows、Linux、Mac 或 WSL 主机 | SSH 开发机 | 已通过指定真机组合 |
| 让 AWS 上的 Agent 操作 Mac 项目 | Remote Workspace | 核心链路已通过，完整产品验收未完成 |
| 借用另一台机器的网络出口 | 代理借用 | 指定 SSH 拓扑已通过 |
| 两台设备不经中继直接传数据 | P2P | 独立 UDP 探针通过；AIH 原生公网 P2P 未闭环 |
| 跨设备加密剪贴板 | Network Fabric / Clipboard | 三台物理设备的数据面已验；生产运维仍未闭环 |

## 快速开始

- [跨设备加密文本：新手指南（流程图与真实截图）](./clipboard-e2ee-guide.md)
- [普通用户使用指南](./user-guide.md)：按步骤连接 SSH、共享工作目录、检查状态和撤销授权。
- [原始需求核对与完成情况](./requirements-audit-2026-12-03.md)：以最初目标为准，查看完成项和遗留项。
- [98 项实施子项索引](./implementation-checklist.md)：保留全部历史编号，映射原始需求。
- [12 月 3 日 P2P 实测记录](./2026-12-03-p2p-macbook-macmini-probe.md)：区分独立 UDP 直连和 AIH 原生 P2P。
- [双栈 Rendezvous 验收报告](./2026-12-03-dual-stack-rendezvous-validation.md)：IPv4/IPv6 协议、loopback 集成测试和公网验收边界。
- [Tailscale Overlay 双栈验收](./2026-12-04-tailscale-overlay-aihfabric-validation.md)：Mac mini↔AWS 的 IPv4/IPv6 Overlay adapter 测试，不等于原生 P2P。
- [RemoteFS 断线恢复与租约退休](./2026-12-03-remotefs-recovery-validation.md)：说明只读请求的恢复边界、租约身份保留和真实 FUSE 测试范围。
- [RemoteWatch 文件变化通知与验收](./2026-12-04-remotefs-watch-validation.md)：普通文件事件、目录拓扑重置、溢出恢复和游标确认的边界。
- [RemoteFS 文件与目录 fsync 真机验收](./2026-12-04-remotefs-directory-fsync.md)：真实 Mac APFS ↔ AWS ARM64 FUSE 文件和目录同步验证及剩余限制。
- [文档维护流程](./documentation-process.md)：以后每次开发、测试、合并必须怎样更新文档。

## 看图理解

### 远程开发：文件不搬家，Agent 远程访问

![Remote Workspace 架构示意图](../assets/remote-workspace-architecture.svg)

### 网络路径：直连、中继和 SSH 跳板不是一回事

![网络路径示意图](../assets/network-paths.svg)

### 普通工作区连接流程

![工作区连接步骤图](../assets/workspace-connect-flow.svg)

### 每轮开发闭环

![需求优先的开发闭环流程图](../assets/documentation-closure-flow.svg)

## 设计原则

- Mac 项目目录是权威数据源；不以 Mirror、整目录复制或后台 rsync 作为默认方案。
- Agent、Provider 账号和模型运行在所选 AIH Server；本地 Connector 只开放用户明确授权的目录和能力。
- SSH、P2P、Overlay 和 Relay 必须区分；连接成功不代表 P2P 直连。
- 代码实现、真机验收和生产部署分别记录，不能互相替代。

## 技术资料

- [Remote Execution Target 设计](../superpowers/specs/2026-11-22-remote-execution-target-design.md)
- [Workspace Connector 设计与能力](./2026-11-22-workspace-connector.md)
- [Remote Workspace V2 技术记录](./2026-11-29-remote-workspace-v2.md)
- [Network Fabric P0 安全契约](../superpowers/specs/2026-11-30-network-fabric-p0.md)
- [Network Fabric P1 实施计划](../superpowers/plans/2026-11-30-network-fabric-p1.md)
- [代理借用与 P2P 设计](../architecture/proxy-borrowing-and-p2p.md)
- [跨平台 SSH / WSL 验收](./2026-12-03-cross-platform-ssh-wsl-closure.md)
- [macOS 工作区存储与恢复入口验收](./2026-12-04-macos-storage-recovery-validation.md)

> 状态基准：2026-12-04。R05 已补齐原生 Watch 协议、Linux FUSE 内核通知和 connector session replacement 的本机生命周期/游标连续性回归；物理 Mac↔AWS Connector 事件传输 E2E、Windows/WSL 真机仍待验收。这里的“已通过”只对文档注明的设备、版本和测试范围有效，不代表所有平台或生产环境均已完成。
