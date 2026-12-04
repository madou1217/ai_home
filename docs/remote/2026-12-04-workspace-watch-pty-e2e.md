# 2026-12-04 Workspace Watch 与 PTY 真实链路补充验收

## 本轮结论

- **R03/R04：** AWS Ubuntu ARM64 通过真实 Linux FUSE 挂载 Mac mini M4 上的 APFS 权威目录，读取文件，并从 AWS 创建文件、执行文件 `fsync`；Mac 端独立核对文件内容和 SHA-256 一致。不是 Mirror，也不是 Mock。初次目录 `fsync` 返回 `EOPNOTSUPP`，该缺陷随后已修复；真实 AWS `/dev/fuse` 可写挂载 Mac APFS 的根目录、子目录、文件与父目录 fsync 复验通过。生产可写挂载、掉电恢复和并发写语义仍未通过。详见[RemoteFS 文件与目录 fsync 真机验收](./2026-12-04-remotefs-directory-fsync.md)。
- **R05：** Mac mini M4 原生 Darwin watcher 经真实 Mac↔AWS Workspace Connector 数据面返回 `darwin-fsnotify-v1` 事件。真实创建和修改事件均推进同一 generation 的 cursor；15 秒持续 Watch 后发送 SIGINT，CLI 正常退出（exit 0）。本轮链路经 SSH 本地转发，不计为原生 P2P。
- **R06：** 修复 `workspace pty open-owned` / `cancel-owned` 未携带 Connector ID 和 Root Identity 的 CLI 缺陷。`workspace pty inspect` 已在真实连接上返回三项权威身份；`open-owned` 请求通过身份校验并进入人工审批门禁。测试命令 `uname -a` 尚未执行，必须由用户在 AIH 中批准后再重试。

## 数据流

```mermaid
sequenceDiagram
    participant A as AWS Ubuntu ARM64
    participant S as AIH Server
    participant M as Mac Workspace Connector
    participant F as Mac APFS
    A->>S: Workspace RPC / Watch cursor
    S->>M: 已认证 Connector 会话
    M->>F: 读取、写入或监听权威目录
    F-->>M: 文件数据 / Darwin 文件事件
    M-->>S: 数据与 Watch generation/cursor
    S-->>A: RPC 响应
```

## Watch 行为

当 Workspace 要求 Mount Lease 时，`aih workspace watch`：

1. 检查 Workspace、Connector、Session 身份及 `MountWatch` 能力。
2. 查询权威根目录身份，申请只读 Mount Lease。
3. 每次 Watch RPC 携带 Lease 和原有 generation/cursor。
4. 长时间运行时续租。
5. 退出时重试幂等 Close；只有服务端确认关闭才清空本地 Lease 身份。短暂超时或 `Closed=false` 不得假报成功。

不要求 Mount Lease 的旧 Workspace 保留原有请求格式。

## PTY owned 行为

先执行 `aih workspace pty inspect` 获取 `connectorId`、`journal`、`rootIdentity`，然后将三者一并传给 `open-owned` / `cancel-owned`。缺少任一身份、UUID 非规范格式、控制字符或超长身份均 fail closed。Journal 单独不足以证明当前 Connector 和 Workspace Root 仍是同一权威对象。

示例（把占位符替换为 `pty inspect` 的实际输出）：

```bash
aih workspace pty open-owned \
  --server <server> --workspace-id <workspace-id> --id <pty-id> \
  --journal <journal-uuid> --connector-id <connector-id> \
  --root-identity <root-identity> --cwd . --timeout-ms 60000 \
  -- uname -a
```

PTY 仍执行独立人工审批；CLI 不会自动批准。

## 验证环境与结果

- Mac mini M4 / macOS 27.2.1 / Darwin arm64。
- AWS Ubuntu ARM64；使用隔离测试 Server、临时身份、临时 Workspace 和临时端口 `56321/56322`。
- Mac↔AWS Connector 通过 SSH 本地转发连接；这证明真实跨设备 Connector 数据面，不证明 AIH 原生 P2P。
- Linux FUSE 挂载实际读到 Mac 上的 `README.md` 和 marker；AWS 创建 `src/remote-write.txt` 后，Mac 端核对字节和 SHA-256 一致。
- Watch 源为 `darwin-fsnotify-v1`；创建和修改事件均观察到 cursor 增长；15 秒 SIGINT soak 后 CLI exit 0。
- PTY inspect 的 Connector、Journal、Root 身份均从真实会话读取；`open-owned` 已到达审批门禁，但命令尚未执行。

## 代码测试

针对 `./cmd/aih`：

- `go test -count=1 -timeout=8m`：PASS。
- `go test -race -count=1 -timeout=10m`：PASS。
- `go vet`：PASS。
- Windows AMD64、Linux ARM64 测试二进制交叉编译：PASS。
- Darwin ARM64、Linux ARM64 CLI 构建：PASS。
- `git diff --check`：PASS。

## 尚未通过的边界

- 目录 `fsync` 回调缺陷已由独立修复并完成真实 FUSE/APFS 复验；生产可写挂载未注册，掉电恢复、并发写冲突和进程重启后的同一 FD 恢复仍未通过。
- 同一读/写 FD 跨 SSH 隧道断线与 Connector Session 替换已在独立真机验收中通过；Connector/Hub/Server 进程重启、在途 mutation 响应丢失、并发写冲突、掉电恢复仍未通过。详见[RemoteFS 文件与目录 fsync 真机验收](./2026-12-04-remotefs-directory-fsync.md)。
- Windows / WSL2 / Ubuntu Desktop 的完整 Workspace 真机链路仍未通过。
- PTY 的真实执行、输出流、取消、崩溃恢复需在用户批准 `uname -a` 后继续验证。
- 这次 SSH 转发链路不能算原生 UDP/QUIC P2P；原生 IPv4 打洞、Relay 自动回退和 VS Code Remote SSH 同条件对照仍未通过。
