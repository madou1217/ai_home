# 2026-12-04 RemoteFS 文件与目录 fsync 真机验收

## 结论

**实验性可写 FUSE 的文件 `fsync`、父目录 `fsync`、挂载根目录 `fsync` 和子目录 `fsync` 均已在真实 Mac APFS 权威目录上通过。** Mac 本地独立读取两份 AWS 创建的文件，内容和 SHA-256 一致。

这关闭的是 R04 中 Linux FUSE 的目录同步回调缺失，不代表 RemoteFS 全部语义或生产放行完成。

## 修复内容

1. Linux FUSE 节点原来没有实现 `NodeFsyncer`，内核对目录执行 `fsync` 返回 `EOPNOTSUPP`。
2. 新增节点级 `Fsync`：对目录重新查询权威元数据并核对 inode identity；路径已被替换时返回 `ESTALE`。
3. go-fuse 优先分派 `NodeFsyncer`，因此节点级回调必须把普通文件句柄的 `FileFsyncer` 显式委派回原有文件同步逻辑。否则会绕过文件数据同步。
4. 目录项变更在 authority 完成时已同步受影响父目录：Create、Mkdir、Rename（源和目标父目录）、Unlink/Rmdir（先移入隔离区并同步父目录）、Symlink；文件/目录 chmod 和 times 也同步目标描述符。目录 `FsyncDir` 因而负责重新验证当前目录身份，不会把身份变化伪装成成功。

## 数据流

```mermaid
sequenceDiagram
    participant A as AWS Linux FUSE
    participant C as Workspace Connector
    participant M as Mac APFS 权威目录
    A->>C: Create / Write / Rename
    C->>M: 权威文件系统操作
    M-->>C: 操作完成并同步文件/父目录
    C-->>A: mutation receipt
    A->>C: fsync(file handle)
    C->>M: FileFsyncer / MutationFsync
    M-->>C: fsync 完成
    C-->>A: success
    A->>C: fsync(directory)
    C->>M: MountLookup + identity check
    M-->>C: 当前目录 identity
    C-->>A: success / ESTALE
```

## 真机环境

| 设备 | 系统 | 架构 / 内核 | Go |
|---|---|---|---|
| Mac mini M4 | macOS 27.2.1 | Darwin arm64 | 1.27.3 |
| AWS 测试主机 | Ubuntu 26.04.1 LTS | ARM64，Linux `7.0.0-1018-aws` | 1.27.3 |

使用隔离测试 Server、独立临时 Workspace、Mac 临时 APFS 根目录和 AWS `/dev/fuse` 实际内核挂载。传输经 SSH 本地转发；**不是 AIH 原生 P2P**。未修改生产服务、安全组、防火墙或凭据。

## 自动化内核回归

Linux ARM64 测试二进制执行：

```bash
AIH_TEST_FUSE_MOUNT=1 remotefsmount-fsync-test -test.v
```

结果：

- `TestReadOnlyFUSEMountRoundTrip`：真实 Linux `/dev/fuse` 只读内核挂载、目录读取和目录 `fsync` PASS。
- `TestDirectoryFsyncRevalidatesAuthorityIdentity`：当前 identity PASS；替换 identity 返回 `ESTALE` PASS。
- `TestNodeFsyncDelegatesRegularFileHandle`：文件句柄同步委派一次且原样传递 `ESTALE` PASS。
- 完整 `remotefsmount` Linux ARM64 测试二进制在 AWS 原生执行，exit 0（5.62s）；同批还通过读句柄重绑、断线/超时分类、不重放模糊 open/write、租约退休、ACL/replacement policy 和 Watch FUSE 内核失效测试。
- 测试二进制：`remotefsmount-linux-arm64-fsync-fixed.test`，SHA-256 `17251dee70ae5ff534508cddef3b4ddb2cca3baca6225eb181887aa95e7ad636`。
- 实际挂载客户端：`aih-linux-dir-fsync-fixed2`，SHA-256 `725a3ecb61222036003d0fa251288e124d9b805a779af6f4990281d7238c6be7`。

## Mac APFS ↔ AWS ARM64 可写挂载实测

通过实际实验性可写 FUSE 挂载，逐项执行：

| 操作 | 结果 |
|---|---|
| 挂载根目录 `fsync` | PASS |
| `src` 子目录 `fsync` | PASS |
| AWS 创建新文件 | PASS |
| 写入文件内容 | PASS |
| 文件描述符 `fsync` | PASS |
| 关闭文件 | PASS |
| 父目录 `fsync` | PASS |
| FUSE 内重新读取内容 | PASS |
| Mac APFS 权威端独立读取 | PASS |
| 两端 SHA-256 一致 | PASS |

Mac 权威端独立复核：

- `dir-fsync-probe-first2.txt`：`e4fdde300ad2d5dd647bf6f97034553544260a47a87a0f6a4ff71e8de5d147fd`
- `dir-fsync-root-probe.txt`：`c0c205af664d9532d040af1287c62b9607c009168e09c075ae5e8e815bba133c`

第一轮实测还发现节点级 `Fsync` 会截断文件句柄的 `FileFsyncer`。修复委派后重新构建客户端、重新挂载并重复执行文件与目录同步，以上全部通过；没有把第一次失败隐藏为通过。

## 同一文件描述符跨真实网络断线恢复

在同一个 AWS Linux FUSE 挂载 `mnt-first2` 上，使用独立 Python 进程打开文件并一直保留原始 FD。测试期间只终止本轮创建的 SSH 本地转发进程，不卸载 FUSE、不重启 AWS Server、不关闭 FD；AWS Workspace 状态实际从 online 变为 offline。恢复转发后，Mac Connector 以相同 Connector ID、不同 Session ID 重新连接，随后触发原进程继续使用断线前的文件描述符。

| 验证 | 结果 |
|---|---|
| 原读 FD 跨断线保持进程/PID、FD 编号和 inode | PASS |
| 原读 FD 在新 Connector Session 上继续读取 | PASS |
| 原写 FD 跨断线保持进程/PID、FD 编号和 inode | PASS |
| 原写 FD 在新 Session 上执行 `pwrite` 15 bytes + `fsync` | PASS |
| 原写 FD 读回完整内容 | PASS |
| Mac APFS 权威端独立读取并核对 SHA-256 | PASS |

Mac APFS 独立校验：

- `same-fd-reconnect-probe.txt`：`e71d9e4d735252fc7250539d2cc83e9777ed884ea13c0e70fe5307d14a9c09f6`
- `same-fd-write-probe.txt`：`1522cf3efc0b4a1643bb5e63509653e6dbd43bbed6d2719a813a7432a38fab92`

这证明同一读/写 FD 在真实 SSH 网络中断、Workspace 离线及 Connector Session 替换后能够透明恢复。写入操作是在重连后发起；本轮没有模拟 mutation RPC 已发送但响应丢失，也没有重启 Connector 进程、Hub 或 FUSE 客户端。传输仍是 SSH 本地转发，不是原生 P2P。

## 尚未关闭的门禁

- 整机掉电、内核崩溃后的真实持久化恢复。
- 本地编辑器与远端 Agent 对同一文件并发写入的完整冲突策略。
- 全 POSIX inode/link/权限语义和 Windows NTFS/ACL 等价行为。
- 同一读/写 FD 跨真实 SSH 隧道断线及 Connector Session 替换已通过；Connector 进程、Hub、AWS Server 或 FUSE 客户端重启后的同一 FD 恢复，以及 mutation 在途响应丢失的完整故障注入仍未完成。
- Windows、WSL2、Ubuntu Desktop 完整 Remote Workspace 真机验收。
- 生产可写挂载仍未注册；本次是隔离 scratch Workspace 的实验性挂载。
- 原生公网 IPv4 P2P、Relay 自动回退和 VS Code Remote SSH 同条件性能对照仍未验收。
