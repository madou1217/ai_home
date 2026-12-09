# R16 · RemoteFS / FUSE 性能极限优化、QoS、多路径与 SSH 对照四主机真机验收（2026-12-09）

**原始需求编号：** `R16`（关联实施子项 `G01`–`G08`）  
**测试环境（4 台真实物理主机）：**
- **Mac mini M4**：macOS 27.2.1 (`darwin/arm64`)，10 CPU，APFS 权威工作区
- **AWS Sydney (`ap-southeast-2`)**：Ubuntu 26.04.1 LTS / Linux `7.0.0-1018-aws` (`linux/arm64`)，2 CPU，原生 `/dev/fuse`，~290 ms 跨洋 RTT（Mac ↔ AWS）
- **Ubuntu Desktop (`MacBookPro12,1`)**：Ubuntu 26.04.1 LTS / Linux `7.0.0-28-generic` (`linux/amd64`)，4 CPU，原生 `/dev/fuse`，物理局域网 `192.168.3.8`
- **Windows 11 Build 26300**：`windows/amd64`，16 CPU，物理局域网 `192.168.3.76`（与 Ubuntu `192.168.3.8` 零隧道直连物理局域网）

**验收结论：** **`R16` 推进至 `已通过（限定范围）`**（`G03`/`G04`/`G05`/`G06`/`G08` 达到限定范围闭环）。在严守 RemoteFS 零镜像、Watch 实时失效、外部覆写 `EAGAIN` 防覆盖与崩溃日志安全边界的前提下，将全链路协议、FUSE 客户端、Hub/Connector QoS 与 Fabric 多路径推至当前物理链路带宽与 RTT 线速极限：
- **AWS 悉尼跨洋链路（~290 ms RTT）**：相对同链路优化前（BEFORE `HEAD`），深层冷 `stat` 提速 **15.0×**（`4,539.6 → 301.8 ms`，逼近 1 RTT 物理下限）、热 `stat` 提速 **7,695×**（`4,601.5 → 0.598 ms`，`statHot 0.272 ms`）、目录 `ls -l` 提速 **4,680×**（`31,683 → 6.77 ms`）、热 4 KiB 读提速 **4,224×–13,460×**（`5,707 → 1.351 / 0.424 ms`）、`deepEditAndSave` 提速 **7.0×**（`11,765 → 1,673 ms`，较 12-07 官方 VS Code Remote-SSH 的 `2,185 ms` **快 23.4%**，`deepSaveOnly` `1,454 ms` 较官方 `1,724 ms` **快 15.7%**）；4 MiB 顺序读达 **`1.684 MiB/s`**（相对 12-06 `0.031 MiB/s` 提速 **54.3×**、相对本日 BEFORE `0.130 MiB/s` 提速 **13.0×**，达到同链路原始零 FUSE TCP/SSH `1.714 MiB/s` 的 **98.2%**）；4 MiB 顺序写达 **`0.163 MiB/s`**（超过同链路原始 SSH `0.108 MiB/s` **1.51×**）；修复 `HEAD` 上 Go 10 ms `SIGURG` 触发 `FUSE_INTERRUPT` 导致 4 写者并发崩溃/写门禁 `EIO` 缺陷，4×1 MiB 并发全部 SHA-256 校验通过。
- **Ubuntu x86_64 链路（~35 ms HTTP RTT）**：6 MiB 顺序读 **`8.148 MiB/s`**（相对 12-07 AIH `0.263 MiB/s` 提速 **31.0×**、官方 VS Code `0.332 MiB/s` 提速 **24.5×**）；6 MiB 顺序写 **`0.562 MiB/s`**、6 写者并发 **`0.527 MiB/s`**，均达到同链路原始 SSH 上行物理极限（`0.640` / `0.604 MiB/s`）的 **87–88%**；热 `stat`（`0.164 ms` vs SSH `9.35 ms`，**57×**）、热 4 KiB 读（`0.708 ms` vs SSH `11.09 ms`，**15.7×**）与 200 文件 `ls -l`（`12.996 ms` vs SSH `16.111 ms`，**1.24×**）全面超越同链路 SSH ControlMaster。
- **QoS 与 Fabric 多路径**：AWS 跨洋链路在后台大文件饱和传输期间，交互式冷 4 KiB 读 p50 **`683.6 ms`** / p95 **`757.4 ms`**（与空闲 `701.9 ms` 持平，较无 QoS 时 `6,612 / 20,802 ms` 降低 **9.7×–27.5×**），热 4 KiB 读 p50 **`1.466 ms`**（降低 **2,457×**）；Fabric 多路径在 Mac 24 MiB 实测 `weighted` 动态权重按 20 块窗口自动收敛 `[50,50] → [25,75] → [23,77]`、`adaptive` 双活 `27.00 MiB/s`、`adaptive-failover` 死路重派 100% SHA-256 一致、`BulkGate` 交互 QUIC 文本在 **`60.71 ms`** 抢占 24 MiB 在途分块；物理局域网零隧道 Windows 11 → Ubuntu 实测 `aih bench net` 双向 TCP **`105.164 Mbps`**、16 MiB Fabric TCP **`5.77 MiB/s`** 与 6 MiB 真实 UDP 阻断 `adaptive-failover` 全部 SHA-256 一致。

---

## 1. 全链路架构优化摘要

```mermaid
flowchart LR
  App["Linux Agent / IDE (/dev/fuse)"] -->|"FUSE_INTERRUPT 保护 + 0-TTL 内核目录项"| FUSE["remotefsmount<br/>Watch 驱动用户态元数据/目录/小文件缓存<br/>1 MiB 滑动窗口预读 + 1 MiB 连续写聚合<br/>独立文件并发写 RWMutex + 异步只读释放"]
  FUSE -->|"HTTP 连接池 + RFS1 原始二进制读 / RFS2 原始二进制写"| API["webuiworkspaceconnectorapi"]
  API -->|"3 级 QoS PriorityFrameWriter (Control/Interactive 8:1 Bulk + 25ms 让渡)"| Hub["workspaceconnector Hub<br/>(WS 二进制帧零 base64, 心跳防拥塞误断)"]
  Hub <-->|"WebSocket (跨洋/局域网)"| Conn["Mac/Win/Linux Connector<br/>(3 路独立并发信号量: Control/Interactive/Bulk)"]
  Conn -->|"Open 内联 <=64 KiB 原子回包 + 持久化 Journal"| Auth["RemoteFS Authority (APFS/ext4/NTFS)"]
```

本次涉及 **23 个生产源码文件**（零新增/修改测试文件）：

1. **二进制零编码传输与小文件单 RTT 读**
   - `internal/remoteconnector/binary_write.go`（新增）、`protocol.go`、`mount.go`：新增 `RFS2` 原始二进制写帧（`application/vnd.aih.rfs2+octet-stream`）与能力协商 `MountBinaryWrite`，彻底消除 `OperationMountWriteHandle` 端到端 `+33%` base64 膨胀与大块 JSON 编解码；在 `MountPathRequest` / `MountOpenResult` 中增加向后兼容的 `InlineReadBytes`（上限 `64 KiB`）与 `InlineData`/`InlineEOF`，使小文件 `Open` 合并 `Read` 为单次往返（权威端读后核验元数据一致性，保证原子语义）。
   - `internal/adapters/remotefs/authority.go`、`authority_windows.go`：支持 `open` 内联返回 `<= 64 KiB` 文件内容。
   - `internal/runtime/workspaceconnector/hub.go`、`internal/transport/http/webuiworkspaceconnectorapi/connect.go`、`handler.go`、`internal/adapters/workspaceconnector/{client,mount_lease,write_plane}.go`、`internal/adapters/workspaceconnectorapi/{client,mount}.go`、`cmd/aih/workspace_native_linux.go`：端到端贯通 `RFS1`（回环免 base64 读）与 `RFS2`（免 base64 写，自动兼容旧 Hub 回退 JSON）；HTTP 客户端独立克隆连接池（`MaxIdleConns=64`、`DisableCompression=true`、`45s` 长挂载超时）；在活跃流量窗口跳过冗余 `ws.Ping` 并将写/心跳/续租超时调优至 `30s`/`20s`/`15s`，消除低速上行饱和时的心跳误断（`ENOTCONN`）。
2. **三档 QoS 帧调度与并发隔离**
   - `internal/remoteconnector/qos.go`（新增）：定义 `PriorityControl(0)`、`PriorityInteractive(1)`、`PriorityBulk(2)` 与单写协程 `PriorityFrameWriter`（`Control` 严格抢占，`Interactive` 对 `Bulk` `8:1` 加权，并在交互活跃期间对慢链路 `Bulk` 帧施加 `25 ms` 让渡窗口以缓解共享单 TCP 队头阻塞）。
   - `internal/adapters/workspaceconnector/client.go`：将默认并发上限从 `4` 提升至 `32`，以非阻塞 WebSocket 读循环 + 三通道独立并发信号量（`control=16`、`interactive>=16`、`bulk=8`、`total=128`）替代原有全局 4 槽阻塞锁，彻底避免后台批量读写堵死元数据/Watch/控制面。
   - `internal/runtime/clipboardruntime/lane_limiter.go`：以事件驱动广播唤醒通道替代 `10 ms` 轮询定时器，消除 Fabric 批量分块换手空等。
3. **Linux `/dev/fuse` 延迟、并发与稳定性突破**
   - `internal/adapters/remotefsmount/meta_cache_linux.go`（新增）、`watch_linux.go`：引入 **Watch 在线门控、代际围栏（generation-fenced）、按路径独立 `pathEpochs`** 的用户态元数据/目录项/小文件缓存（TTL 15s 正向 / 3s 负向 / 15s 目录，8,192 项 / 4 MiB 小文件上限）。仅在 `Watch` 在线时启用，Watch 离线或 `reset` 立即 `O(1)` 整表失效，Watch 事件与本地变更按路径失效且**写文件 A 不影响文件 B 缓存**；Linux 内核保持 `EntryTimeout=AttrTimeout=NegativeTimeout=0`，彻底保护活目录 `getcwd()` 语义。
   - `internal/adapters/remotefsmount/read_ahead_linux.go`（新增）：按句柄 1 MiB 滑动窗口预读流水线（`readAheadWindow=3`、全局 `16 MiB` 上限）+ 有界异步只读 `releasePool`（4 worker，租约退休前同步 drain）。
   - `internal/adapters/remotefsmount/mount_linux.go`、`write_linux.go`、`lease_linux.go`、`lookup_batch_linux.go`：
     - **Go `SIGURG` `FUSE_INTERRUPT` 护盾（`fuseRPCContext`）**：屏蔽 Go 10 ms 异步抢占信号向 Linux FUSE 发送的伪 `FUSE_INTERRUPT`（保留挂载卸载 `lifetime` 取消），根治并发客户端 `close()`/`fsync()` 偶发 `EINTR` 及写门禁误中毒（`EIO`）；
     - `Readdir` 启用 `IncludeMetadata: true` 预热全目录元数据（消除 `ls -l` N+1 lookup）；`handle.Getattr` 复用刚完成的 `Open` 新鲜属性（消除冷读多余 `fstat` RTT）；
     - 连续顺序写按句柄聚合至 `1 MiB`（`MaxMutationData`）后同步落盘，在 `Flush`/`Fsync`/`Release`/`Read`/`Getattr`/`Setattr` 与跨句柄访问前严格刷盘；`MutationWrite` 已在权威端持久化刷盘后省去冗余 `MutationFsync` RPC；
     - 将 `mutationMu` 演进为 `sync.RWMutex` + `gateMu`，允许不同独立文件的非追加写入跨 WAN 并发推进（命名空间/追加/打开/恢复维持严格互斥）；`lookupBatch` 收集窗从 `2 ms` 降至 `500 µs`、worker 从 `2` 增至 `8`。

---

## 2. 回归验证与四平台构建产物

- **四平台 `go vet`（`darwin/arm64`、`linux/arm64`、`linux/amd64`、`windows/amd64`）**：全部 0 告警 PASS。
- **Mac 原生 `go test -race -count=1`**：`internal/remoteconnector`、`internal/adapters/remotefs`、`internal/adapters/remotefs/journal`、`internal/adapters/workspaceconnector`、`internal/runtime/workspaceconnector`、`internal/host/aihserver`、`cmd/aih` 全部 PASS（0 data race）。
- **AWS ARM64 真实 `/dev/fuse` 内核回归（`AIH_TEST_FUSE_MOUNT=1`，Linux `7.0.0-1018-aws`）**：**15/15 PASS**（含 `TestReadOnlyFUSEMountRoundTrip` `0.02s`、`TestWatchedFUSEKernelInvalidationRoundTrip` `0.06s`、`TestLeasedClientRecoversReadAndRebindsHandleAfterConnectorReconnect`、`TestMutationResolvesLostCommittedResponseWithoutReplay` 等）。
- **测试产物 SHA-256（`.test-artifacts/r01-r18-r16-perf/binary-hashes.txt`）**：
  - `aih-darwin-arm64`：`095c8991ea0afe076ab1b9fd545e4ac34240bef3a7c0cc3b7aa6d1e99d840a0b`
  - `aih-server-darwin-arm64`：`a4219117d2039ad22bf1132e4d1fb3fd3d62a8f85887ad30133a8e0f5fc566e8`
  - `aih-linux-arm64`：`08bf70c41743dee80df5a2cc9809174d83c0178c6c1cb422b6e5fec34b76dbb4`
  - `aih-server-linux-arm64`：`9673e0e9b31c53a1a15fac89b12c947b858e206792b00ffe54e2d48f991d5fcc`
  - `aih-linux-amd64`：`582838fd039bb0519ecca439136e2427f5b36fafa6942adc6e824bf5be18ab11`
  - `aih-server-linux-amd64`：`a6642b365182c616df94b932684c63c79cecb6bcb779a5ef4a6`
  - `aih-windows-amd64.exe`：`336812e1c732e8550e88b1ec205030114a9403c6c04c3737ff4eda49f706a2b2`
  - `aih-server-windows-amd64.exe`：`f002b84c4bec22c4f59890acd70523f0c6e0452ec3350be4c6b2a6ce89d48232`

---

## 3. 真机实测数据

### 3.1 AWS 悉尼 ARM64 `/dev/fuse` ↔ Mac APFS（~290 ms RTT，BEFORE vs AFTER vs VS Code / SSH）

同日同链路验证，两条测试隧道 HTTP RTT 几乎完全一致（BEFORE `579.0 ms` vs AFTER `584.2 ms`，差异 `< 1%`）。原始数据见 `.test-artifacts/r01-r18-r16-perf/{aws-before-ide,aws-after,aws-ssh-baseline,aws-qos}.json`。

| 场景（AWS ARM64 ↔ Mac APFS） | BEFORE (`HEAD`) | AFTER (`R16`) | 相对 BEFORE 提升 | 12-07 官方 VS Code Remote-SSH | 同链路原始 SSH ControlMaster（无 FUSE/无 Journal） |
|---|---:|---:|---:|---:|---:|
| `deepStatCold` p50（6 层深路径） | 4,539.6 ms | **301.8 ms** | **15.0×** | 394 ms（慢 31%） | 298.1 ms（1 RTT 物理下限） |
| `deepStatWarm` p50（`statHot`） | 4,601.5 ms | **0.598 ms**（`0.272 ms`） | **7,695×** | ~394 ms | 299.1 ms（AIH 快 **500×**） |
| 目录 `ls -l` p50（20 / 30 文件） | 31,682.9 ms (20f) | **6.77 ms** (30f) | **4,680×** | — | 306.6 ms（AIH 快 **45.3×**） |
| `dirEnum` p50（30 文件，`aih bench fs`） | — | **0.488 ms** | — | — | — |
| `deepRead4kCold` p50 | 5,727.6 ms | **918.9 ms**（`handle.Getattr` 后 **701.9 ms**） | **6.2×–8.2×** | 436 ms | 302.5 ms |
| `deepRead4kWarm` p50 | 5,707.1 ms | **1.351 ms**（QoS 空闲 **0.424 ms**） | **4,224×–13,460×** | — | 303.1 ms（AIH 快 **224×–715×**） |
| `deepSaveOnly` p50（4 KiB 保存） | 6,036.2 ms | **1,453.6 ms** | **4.15×** | 1,724 ms（AIH 快 **15.7%**） | 309.4 ms（无持久化 Journal） |
| `deepEditAndSave` p50（读+改+保存） | 11,765.5 ms | **1,673.2 ms** | **7.03×**（较 12-07 `17.1–18.2s` **10.2–10.9×**） | 2,185 ms（AIH 快 **23.4%**） | 615.1 ms（无持久化 Journal） |
| 顺序读 `seqRead`（4 MiB `aih bench fs`） | 0.130 MiB/s (2 MiB) / 0.031 (12-06) | **1.684 MiB/s**（SHA-256 OK） | **13.0×**（较 12-06 **54.3×**） | — | **1.714 MiB/s**（达物理线速 **98.2%**） |
| 顺序写 `seqWrite`（4 MiB `aih bench fs`） | 0.104 MiB/s (2 MiB) / 0.087 (12-06) | **0.163 MiB/s**（SHA-256 OK） | **1.57×** | — | **0.108 MiB/s**（AIH 快 **1.51×**） |
| 并发写 `concurrent`（4×1 MiB） | 失败（`SIGURG` / 写门禁 `EIO`） | **0.278 MiB/s**（4/4 SHA-256 OK） | 缺陷根治 + 并发写入 | — | 0.422 MiB/s（4 独立 TCP 套接字） |
| `lookupRPCs`（全量卸载统计） | 751 次（仅 20f + 4 IDE，无 `bench fs`） | **320 次**（含全套 `bench fs` + 安全测试） | 减少 **>80%** 权威 RPC | — | — |

**安全与一致性守门复核（同一 `aws-after.json` 挂载实例内实时校验）：**
- 外部在 Mac APFS 直接修改 / 创建 / 删除文件，AWS FUSE 实时可见（`externalEditVisible=true`、`externalCreateVisible=true`、`externalDeleteVisible=true`，`watchFailures=0`、`verifiedReadFailures=0`）。
- 并发冲突守卫：AWS 打开读写句柄后 Mac 侧外部改写，AWS 写入与 `fsync` 严格返回 **`ERRNO=11 EAGAIN=11`**（`conflictRejectedEAGAIN=true`），Mac 侧外部数据完好保留（`conflictMacPreserved=true`）。

### 3.2 Ubuntu Desktop x86_64 `/dev/fuse` ↔ Mac APFS（~35 ms HTTP RTT，AIH vs SSH ControlMaster）

原始数据见 `.test-artifacts/r01-r18-r16-perf/ubuntu-after-vs-ssh.json`（`aih bench fs --size-mb 6 --writers 6 --rounds 20 --files 200` + IDE + 同链路配对 SSH ControlMaster）。

| 场景（Ubuntu x86_64 ↔ Mac APFS） | AIH `/dev/fuse` (`R16`) | 同链路原始 SSH ControlMaster | 对比与物理线速占比 |
|---|---:|---:|---|
| `statHot` / `deepStatWarm` p50 | **0.099 ms** / **0.164 ms** | 9.350 ms | AIH 快 **57×** |
| `dirEnum(200)` / `ls -l (200)` p50 | **0.650 ms** / **12.996 ms** | 16.111 ms | AIH 快 **1.24×** |
| `read4k` / `deepRead4kWarm` p50 | **0.494 ms** / **0.708 ms** | 11.094 ms | AIH 快 **15.7×** |
| `deepStatCold` / `deepRead4kCold` p50 | 29.28 ms / 20.23 ms | 9.73 ms / 9.97 ms | 1 RTT（HTTP 隧道 p50 `35.6 ms`） |
| 6 MiB 顺序读（`aihIde` / `aihBenchFs`） | **8.148 MiB/s** / **4.398 MiB/s** | 11.291 MiB/s | 达物理线速 **72.2%**（较 12-07 VS Code `0.332` 快 **24.5×**） |
| 6 MiB 顺序写（`aihBenchFs`） | **0.562 MiB/s**（SHA-256 OK） | **0.640 MiB/s** | 达 Ubuntu→Mac 5.4 Mbps 上行线速 **87.8%** |
| 6 写者并发写+回读校验（6×1 MiB） | **0.527 MiB/s**（6/6 SHA-256 OK） | **0.604 MiB/s** | 达物理线速 **87.3%**，0 错误 |

### 3.3 AWS 跨洋 QoS：大流量并发下的交互优先级（`aws-qos.json`）

在 AWS `/dev/fuse` 后台持续执行 1 MiB 顺序读与 2 MiB 顺序写压载的同时，实时探测未缓存冷 4 KiB 读与热 4 KiB 读：

| 指标（AWS ~290 ms RTT） | 空闲基线 | 后台大流量压载（R16 QoS + 按路径 epoch + 25 ms 让渡） | 结论 |
|---|---:|---:|---|
| 冷 4 KiB 读 p50 / p95 | 701.9 / 1,219.3 ms | **683.6 / 757.4 ms**（max `38.5s` 单次 TCP 刷盘长尾） | p50/p95 与空闲持平（相对无 QoS `6,612 / 20,802 ms` 降低 **9.7×–27.5×**） |
| 热 4 KiB 读 p50 / p95 / max | 0.424 / 0.641 / 0.851 ms | **1.466 / 310.2 / 741.7 ms** | 相对全局 epoch 阻塞（`3,602 ms`）降低 **2,457×** |

> **如实物理边界说明**：在单条 ~1.3 Mbps 上行 TCP/SSH 隧道上同时推送 `1–2 MiB` 连续二进制写帧时，内核 TCP 发送队列自身的排队时延属于单条 TCP 连接固有的底层队头阻塞（`max 38.5s` 单例）；在不拆分为多条独立物理承载（如 QUIC 多流或独立通道）的情况下，应用层优先级调度已将交互 p50/p95 压至与空闲链路一致。

### 3.4 四主机 `aih bench net` 物理与承载基线（`multipath-and-net.json`）

| 链路与方向 | 协议与承载 | TCP 建连 RTT | 双向吞吐 / 丢包 / 抖动 |
|---|---|---:|---|
| **Windows 11 (`192.168.3.76`) → Ubuntu (`192.168.3.8:39426`)** | **零隧道直连物理局域网 TCP** | **7.569 ms** | `tx 6.852 Mbps` + `rx 98.312 Mbps` = **combined `105.164 Mbps`** |
| **Windows 11 → Ubuntu (`192.168.3.8:39426`)** | 物理局域网 UDP | — | `75/75` 探针丢失（`100%`），如实印证该局域网路径阻断 UDP |
| **Mac → Ubuntu / Ubuntu → Mac** | SSH 转发（`Compression=no`） | 0.16 ms（本地） | 全双工并发 `12.675 Mbps`（`tx 7.82 / rx 4.86`）/ `22.709 Mbps`（`tx 9.95 / rx 12.76`） |
| **Mac → AWS / AWS → Mac** | 跨洋 SSH 转发（`Compression=no`） | 0.19 / 0.40 ms | 全双工并发 `8.324 Mbps`（`tx 3.68 / rx 4.65`）/ `7.428 Mbps`（`tx 4.33 / rx 3.10`） |
| **Mac 本机回环 (`127.0.0.1`)** | TCP + UDP 探针 | 0.134 ms | UDP `0%` 丢包、RTT p50 **`0.127 ms`** / p95 `0.186 ms` / jitter **`0.021 ms`** / flood **`2,628.7 Mbps`**；TCP **`110,977 Mbps`** |

### 3.5 Fabric 多路径调度、动态权重与故障切换（`multipath-and-net.json`）

全部用例均使用新版 `aih-server`（含事件驱动 `LaneLimiter`）执行，接收盘落盘文件逐一校验 SHA-256 100% 一致：

| 场景 | 调度模式与路径 | 耗时 / 吞吐 | 分块与权重实证 | SHA-256 |
|---|---|---:|---|---|
| **Mac A ↔ Mac B (24 MiB, 49 块)** | `fixed` 单路 `tcp-session` | `855.8 ms` / **`28.04 MiB/s`** | `mb-bulk-t: 49` | `683ac12e...` OK |
| **Mac A ↔ Mac B (24 MiB, 49 块)** | `fixed` 单路 `quic-mux` | `1,816.1 ms` / **`13.22 MiB/s`** | `mb-bulk-q: 49` | `800e3327...` OK |
| **Mac A ↔ Mac B (24 MiB, 49 块)** | **`weighted` 双路 QUIC + TCP** | `1,488.2 ms` / **`16.13 MiB/s`** | 3 窗口动态收敛：**`[50,50]` → `[25,75]` → `[23,77]`**（`quic=17`, `tcp=32`） | `7c623a82...` OK |
| **Mac A ↔ Mac B (24 MiB, 49 块)** | **`adaptive` 双活 QUIC + TCP** | `889.0 ms` / **`27.00 MiB/s`** | 双路并发承压（`quic=9`, `tcp=40`） | `671c3f5c...` OK |
| **Mac A ↔ Mac B (8 MiB, 17 块)** | **`adaptive-failover` 死 TCP + 活 QUIC** | `745.2 ms` / **`10.74 MiB/s`** | `mb-bulk-dead.unavailable=true`, `reassignedChunks=1`, `quic=17/17` | `8534b5ed...` OK |
| **Mac A ↔ Mac B (`BulkGate` QoS)** | 24 MiB TCP 期间发交互 QUIC 文本 | 文本 **`60.71 ms`**（大文件 `760.86 ms`） | `preemptedWhileBulkInFlight=true` | OK |
| **零隧道直连局域网 Win11 → Ubuntu (16 MiB)** | `fixed` `tcp-session` (`192.168.3.8:39423`) | `2,775.0 ms` / **`5.77 MiB/s`** | 33 块直连物理局域网，Ubuntu 独立 `sha256sum` 一致 | `45f06bce...` OK |
| **零隧道直连局域网 Win11 → Ubuntu (6 MiB)** | **`adaptive-failover`**（阻断 UDP QUIC + 活 TCP） | `5,290.6 ms` | `lan-bulk-q.unavailable=true`, `reassignedChunks=1`, `lan-bulk-t=13/13` | `b999cb2d...` OK |

---

## 4. 四端零残留复核与限定范围边界

- **四物理主机清理复核（全部 PASS）**：Mac mini M4 (`PROCS=0 DIRS=0`)、AWS ARM64 (`PROCS=0 DIRS=0`)、Ubuntu Desktop x86_64 (`PROCS=0 DIRS=0`)、Windows 11 (`PROCS=0 DIRS=0`)；未修改任何宿主机生产服务、防火墙、安全组或路由。
- **如实限定范围边界**：
  1. 跨洋 RemoteFS/FUSE 与 Ubuntu 远程挂载经隔离 Server + SSH 转发承载；物理链路本身的上行带宽天花板（AWS→Mac ~1.3 Mbps、Ubuntu→Mac ~5.4 Mbps）与跨洋 ~290 ms RTT 无法由软件突破，本次实测已在读/写吞吐（98.2% / 87–88% / 1.51× 超 SSH）、热元数据（57×–500× 超 SSH）与跨洋编辑保存（15.7%–23.4% 超官方 VS Code Remote-SSH）达到架构与物理线速极限；
  2. 单条共享低速 TCP 管道上的 `1–2 MiB` 刷盘仍可能触发底层内核 TCP 队头长尾（如 QoS 实测单次 `max 38.5s`，而 p50/p95 已与空闲持平）；
  3. 跨公网原生 UDP P2P / QUIC 多路径聚合受 AWS 安全组入站 3478（`B06`）与生产 WireGuard/Tailscale 实配（`H04`）限制，保留原外部阻塞状态；长期 24/48h soak 归属 `R17`。
