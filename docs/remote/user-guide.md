# 使用指南：连接电脑，让远程 Agent 操作项目

本页只写已经存在、命令已核对的使用方法。实验功能会明确标出，不把开发命令当作正式产品入口。

## 1. 连接远程电脑（SSH）

适合：你要在另一台电脑上打开目录、执行命令或使用远程终端。

1. 打开 AIH 的 **设置 → SSH 开发机**。
2. 点击 **添加连接**，填写远程电脑地址、端口、用户名和认证方式。
3. 保存后执行连接测试。主机密钥发生变化时不要跳过安全检查，应先核实远端主机身份。
4. 点击 **创建工作空间**，选择远程项目目录。
5. 在 Work 的远程工作区中打开项目。

已通过的真实组合：

- Mac mini → Windows OpenSSH。
- Mac mini → 实体 MacBook 上的 Ubuntu Linux（不是 macOS）。
- Mac mini → Windows SSH 跳板 → WSL2 Debian。
- Mac mini 本机 SSH。
- MacBook Ubuntu → Mac mini 的反向 SSH 临时隧道。

注意：MacBook 的硬件型号是 MacBookPro12,1，但本次验收系统是 Ubuntu 26.04.1 LTS。反向隧道已做真实测试；不同私网之间的直接 LAN SSH 尚未打通，不能把临时隧道说成永久直连。

### WSL2 怎么连接

把 WSL 发行版作为逻辑 SSH 主机保存：

- 主机：`wsl://Debian`（名称必须与 `wsl.exe --list --verbose` 一致）
- 端口：`22`
- 用户：Debian 里的 Linux 用户
- 跳板：运行该 WSL 的 Windows SSH 连接

Windows 端会在每次连接时重新查询 WSL 地址，不需要固定写死 WSL NAT IP，也不需要配置持久的 `netsh portproxy`。WSL 内仍需安装并启动 SSH Server，Windows SSH Server 需允许 TCP 转发。

## 2. 把本地项目授权给 AWS Server

适合：代码在 Mac mini 或其他本地电脑，但 Agent 和模型运行在 AWS AIH Server。

在**存放项目文件的那台电脑**上执行：

```bash
cd ~/Projects/my-app
aih workspace connect --server aws --root .
```

前提：

- 本机已经配置名为 `aws` 的 AIH Server Profile。
- 当前目录就是准备授权的项目目录。
- `aih workspace connect` 进程需要保持运行，才能继续提供工作区连接。

首次连接会创建一次性授权并保存本机工作区会话；以后可复用已保存会话并自动重连。也可以先在 WebUI 创建授权码，再用 `--code <code>` 连接。

检查是否在线：

```bash
aih workspace ls --server aws
aih remote target ls --server aws
```

检查某个工作区是否满足远程 Agent 的启动条件：

```bash
aih remote target doctor --server aws --workspace <workspace-id> --harness agy --model <model-id>
```

把 `<workspace-id>` 和 `<model-id>` 换成实际列表中的值。Doctor 是启动前检查，不保证模型账号一定能完成真实推理；真实 Agent 工具调用仍需单独验收。

### 控制 Agent 可以做什么

- 默认 `--approval=destructive`：危险命令需要审批。
- `--approval=all`：所有命令都需要审批，适合更谨慎的场景。
- `--no-command`：只开放文件能力，不开放本地命令执行。

例如：

```bash
aih workspace connect --server aws --root . --approval=all
```

命令审批可以在 WebUI 或 CLI 的工作区审批入口处理。工作目录限制和命令审批不是操作系统级沙箱；不要把它们当作运行不可信代码的安全隔离环境。

### 撤销授权

先从 `aih workspace ls --server aws` 找到工作区 ID，再执行：

```bash
aih workspace revoke <workspace-id> --server aws
```

撤销后，旧会话不应继续重连。

## 3. 借用远程电脑的网络出口

适合：当前电脑需要通过一台已保存的 SSH 主机访问网络。

使用 SSH 连接对应的远程出口：

```bash
aih proxy serve --ssh <connection-id>
```

如果远端电脑运行自己的 AIH，并希望由远端自己管理代理租约，可使用：

```bash
aih proxy serve --peer <connection-id>
```

命令会持续运行；按 Ctrl+C 结束并释放租约。默认只在本机建立回环代理入口，**不会修改系统代理**。只有明确指定 `--system` 才会写入系统代理；macOS 还需要指定 `--system-service`。

这项能力是代理出口借用，不等于 P2P 直连。

## 4. P2P 目前是什么状态

P2P 的目标是两台设备直接交换数据；协调服务器只交换连接信息，不替双方转发文件。

截至 2026-12-03：

- Mac mini 与 MacBook 的独立 IPv4 UDP 探针已直接互通。
- AIH 自研公网 Rendezvous + QUIC 双机直连尚未验收。
- MacBook 当前没有公网 IPv6 默认路由。
- `aih network` 是实验性网络管理和探针命令，不是普通用户的稳定 P2P 功能入口。

因此，当前正式远程开发请使用已经验证的 SSH/Workspace 路径；不要把实验性 P2P 命令用于生产数据传输。

## 5. 常见问题

| 现象 | 先检查什么 |
|---|---|
| SSH 连不上 | 地址、端口、远端 SSH Server、跳板配置和主机密钥 |
| 工作区显示离线 | 本地 `aih workspace connect` 是否仍运行；再执行 `aih workspace ls --server aws` |
| Agent 看不到项目 | 工作区是否授权、路径是否选对、`aih remote target doctor` 是否通过 |
| Linux 运行 Docker 时工作区报 `invalid mount source root/device` | 使用包含 12-03 D11 修复的版本；不要为了连接而关闭挂载安全检查。若仍失败，确认项目与私有状态目录位于同一受支持的本地文件系统 |
| 命令没有执行 | 是否用了 `--no-command`，或是否有待处理审批 |
| IPv6 不通 | 先检查设备是否有全局 IPv6 地址和默认路由；仅启用 IPv6 协议栈不代表公网可达 |
| P2P 显示 Relay | 数据经过中继，不是直连；这是路径类型，不一定是故障 |

## 6. 仍在开发/验收的能力

- Windows 完整可写权威工作区、WSL2 FUSE/PTY 崩溃恢复。
- Ubuntu Desktop 独立桌面环境的完整 Remote Workspace 验收。
- 所有 Agent/Harness 的原生文件、命令、终端工具完整接入。
- 完整 Linux inotify 语义、任意并发本地写入安全和严格 OS 沙箱。
- AIH 原生 IPv4/IPv6 公网 P2P、NAT 兼容矩阵及自动 Relay 恢复。
- 与 VS Code Remote SSH 同条件性能对照和 24/48 小时稳定性测试。

详细完成情况见[原始需求核对表](./requirements-audit-2026-12-03.md)。
