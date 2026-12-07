# 让 Linux Workspace Connector 经已登记的 SSH 主机连接 Hub

有些 SSH 会话中断后，远端 sshd 仍保留上一条反向监听。显式工作区 SSH 链路为每次连接申请新的回环端口。Connector 保留原 Server profile、endpoint、工作区根目录和已登记身份。

## 启动

Linux 工作区主机与 Hub 主机各需一个指向其本地回环 HTTP(S) 地址的 Server profile。两个 profile 使用同一 Hub 的管理凭据，名称和本地端口可以不同。Hub 主机还需已有的 SSH 连接 ID，登录用户与运行 Linux Connector 的用户相同。下例把工作区限制为文件操作。

在 Linux 工作区主机前台运行下列命令。

```sh
aih workspace connect --ssh-link --server my-hub --root /work/project --no-command
```

复制该命令输出的 `/…/aih-workspace-link-…/control.sock`。在 Hub 主机的另一终端使用该路径和已登记的 SSH ID。

```sh
aih workspace ssh-link --connection CONNECTION_ID --server local-hub --socket /tmp/aih-workspace-link-123456789/control.sock
```

首次成功后，`workspace ssh-link` 会显示代号、已验证的 Hub ID 和 sshd 分配的回环端口。`aih workspace ls --server local-hub --json` 可检查 Connector 是否在线。原有 `--native` 登记、根目录和批准规则同样适用。

## 连接和恢复

- Linux Connector 在权限为 `0700` 的随机临时目录里创建 `0600` Unix socket。Hub 通过已登记 SSH 的主机密钥校验与登录，使用 OpenSSH `direct-streamlocal@openssh.com` 访问该路径。同一 SSH 连接通过 `tcpip-forward` 的端口 0 请求原子分配回环 TCP 端口。这两项转发须已获该用户的 sshd 策略许可。
- Connector 从 `/proc/net/tcp` 和 `/proc/net/tcp6` 核实内核实际监听地址。两表各最多读取 8 MiB。任一表不可读、超过上限或找不到预期回环地址会报告 `reject-listener-unverified`。该端口出现通配或外部绑定会报告 `reject-public-listener`。OpenSSH 的分配回复只含端口号。若 sshd 强制对外绑定，它可能在核查之前短暂创建监听。核查拒绝后 Hub 将关闭该代 SSH 会话。
- 每代都有独立、暂存内存的 TLS 证书。双方通过私有 SSH 控制通道交换公钥证书。数据连接使用标准双向 TLS 1.3。每条数据连接均用 TLS exporter 和角色区分的 HMAC 核对双方的 profile 凭据。验证通过后，Hub 才拨通所选服务，Connector 才发送 HTTP 请求。两边的正常管理 API 独立核对 Hub ID。已登记工作区逐次核对 workspace ID、connector ID 和撤销状态。
- 控制通道每 5 秒探活，Linux 端空闲超时为 20 秒。断线后 Hub 端以 1 至 20 秒退避重建，当前控制器的新代通过校验后才替换旧代。竞争的控制器须等原控制器释放。被替换的旧控制器再次接入会收到 `reject-retired-controller` 并退出。单个 Connector 进程可保留 256 个已退休控制器。达到上限后，新的控制器收到 `reject-controller-limit`，当前控制器仍可重连。
- SSH 链路只承载该 Connector 新建的 HTTP(S) 或 WebSocket 连接。断线时正在执行的文件变更遵循原操作的回执与恢复规则。对结果未知的写入先核对工作区文件、版本和原回执，原生挂载可使用现有 `aih workspace recovery` 入口。

## 停止与撤销

在 Hub 端按 Ctrl+C 会关闭该进程的 SSH 连接和本机数据监听。Linux Connector 收到控制通道结束后等待可用的新代。退出 Connector 后，其私有控制 socket 和临时目录随即清理。再次启动 Connector 会输出新的 socket 路径。若远端 sshd 尚未发现网络中断，旧 sshd 可能继续占用旧端口，等该会话终止才释放。

要撤销工作区，在 Hub 端执行 `aih workspace revoke WORKSPACE_ID --server local-hub`。撤销沿用原应用身份和存储。恢复同一工作区时须保留其原 profile、endpoint 和根目录。实测平台为 macOS Hub、Ubuntu 的 x86_64 和 arm64 Connector。

## 2026-12-07 实机验收

Mac mini M4 运行隔离 Hub。两台 Linux 主机均运行 OpenSSH 10.2p1。受控断线在 Mac 端切断本轮专用 SSH 客户端的 TCP，保留到真实 sshd 的旧 TCP。连接记录的目标和主机密钥取自原登记主机。独立读取 Linux 内核监听和权威盘的 SSH 不参与被切断的数据通道。表中“新会话”取自已认证的 Workspace 库存，文件完成时间包括正常读写、独立盘面和 Hub 读回验证。

| Linux 权威机 | 两次新会话可见 | 两次单写 4 KiB 文件完成 | 继任者接管后，新控制器再断线至文件完成 |
| --- | --- | --- | --- |
| Book Ubuntu x86_64 | 3.559 / 2.252 秒 | 4.174 / 2.607 秒 | 6.556 秒 |
| AWS Ubuntu arm64 | 8.052 / 8.169 秒 | 10.483 / 10.677 秒 | 29.194 秒 |

每机 7 次操作各派发一次写入，共 57,344 B。四份源和目标摘要以及写回版本逐次吻合。两台机器的旧 sshd 均在新代文件通过验证时仍持有原监听。暂停旧控制器、由继任者接管并退出后，旧控制器在空档中恢复，均以 1 退出。另一个控制器随后正常接入并重连。保存的 Workspace 与 Connector 身份通过重启核对。

错误管理凭据在两机均被拒绝，错误服务观察到的远端 bearer 请求数均为 0。另一座采用同一管理凭据的真实 Hub 也因缺少该工作区身份被拒。两台 Linux 上占用原 profile 逻辑端口的独立进程在运行期间共接收 0 次连接。撤销后 Workspace 离线且私有 socket 消失。复核时每机 7 个已公布的端口均已释放。Book 的隔离 Mac Hub 有后台编译临时目录在首次清理时仍存在，随后核实无进程持有并清理。

此前单向凭据确认构建有一次 AWS 尝试在传输层报告就绪后，额外 45 秒内没有观测到新的应用 SessionID。这一轮未派发后续写入。当时的收据不足以确定原因。同一构建复跑在 16.020 秒内取得该项文件回执。以上为短时恢复验收，持续 24/48 小时的进度另见 soak 报告。

原始回执、两台架构的二进制 SHA-256、版本和清理复核位于 `.test-artifacts/r01-r18-soak-product-link/`，汇总为 `paired-summary.json`。
