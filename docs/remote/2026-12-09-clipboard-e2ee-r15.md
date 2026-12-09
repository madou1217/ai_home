# 2026-12-09 · R15 跨设备 Clipboard E2EE、文本优先、分块、恢复与撤销四物理主机闭环验收

> 本文记录在四台物理主机（Mac mini M4 / AWS ARM64 / Ubuntu Desktop x86_64 / Windows 11 x64 Build 26300）与无头 Chrome 上，基于同一最新主线代码完成的 **R15（跨设备 Clipboard E2EE、文本优先、分块、恢复与撤销）** 全量修复与真机闭环验收结果。全部测试均为真机多进程/跨物理主机运行，四台物理主机测试后均复核零进程、零临时目录残留。

## 1. 测试主机与实测产物（SHA-256）

| 主机 | 平台与内核 | 实测二进制 SHA-256（`aih` / `aih-server`） |
|---|---|---|
| Mac mini M4 | macOS Darwin arm64（原生 `pbcopy`/`pbpaste`） | `c96ba1e34e8e6960...` / `1a8eec736cabcb47...` |
| AWS ARM64 (`aws`) | Ubuntu Linux 7.0 aarch64 | `5e0cf6b6e9f8c1d0...` / `74265ba75306c388...` |
| Ubuntu Desktop (`MacBookPro12,1`) | Ubuntu Linux x86_64（`192.168.3.8`） | `bf7c3b5bf1e2d92f...` / `9782a29232748168...` |
| Windows 11 x64 (`MeaDeo666`) | Windows 11 Build 26300 amd64（`192.168.3.76`，原生 `Get-Clipboard`/`Set-Clipboard`） | `96dfc88b72e2aeb3...` / `637844835aea7cb7...` |

## 2. 本轮修复的生产缺陷

1. **`OSBridge` Windows 剪贴板读/写超时与粘贴失败状态回滚**（`internal/runtime/clipboarde2eeclient/bridge.go`、`internal/runtime/clipboardio/clipboard_windows.go`）：
   - `OSBridge.seedLocalClipboard` / `pollOutbound` 原硬编码 `2s` 读超时，短于 Windows `windowsCommandTimeout`（原 `3s`），在 PowerShell `-STA` 冷启动或高负载时可能提前取消基线种入，导致启动前旧剪贴板在下一轮误发；同时将 `bridge.go` 读/写超时与 `windowsCommandTimeout` 统一提升至 `5s`（并在实体 Windows 11 实测验证 PowerShell 5.1 原始 UTF-8 输出无 BOM、384ms 逐字节匹配）。
   - 修复 `OSBridge.pollInbound` 在 `IO.WriteText` 失败后仍保留新 `lastPasted`/`lastCaptured` 哈希的问题：失败时回滚先前哈希，避免粘贴失败后永久抑制本机同内容采集。
2. **剪贴板路径注册全面统一 IPv4-mapped IPv6 与 Fake-IP fail-closed**（`internal/host/aihserver/network_fabric_api.go`、`internal/host/aihserver/network_fabric_bulk.go`）：
   - `clipboard-quic-path-add`、`clipboard-relay-path-add`、`clipboard-path-add` 与 `bulkCandidate` 不再在校验前调用 `Unmap()`，先显式拒止 `Is4In6()`（`::ffff:x.x.x.x`）、带 zone 与链路本地 IPv6，并对 Fake-IPv4/Fake-IPv6（`198.18.0.0/15`、`fc00::/18`、`fdfe:dcba:9876::/48`、`2001:db8::/32`）统一返回 `network.ErrFakeIP`（HTTP `409`）。
3. **四平台编译与竞态检查**：`darwin/arm64`、`linux/arm64`、`linux/amd64`、`windows/amd64` 四目标 `go vet` 与 `go test -race ./internal/host/aihserver/...` 零告警全通过。

## 3. Suite 1：四物理主机 E2EE、原生 `OSBridge` 与中继零明文证明（17/17 PASS）

### 3.1 Suite 1A — 跨三机原生 `OSBridge`（Mac mini M4 ↔ AWS ARM64 密文中继 ↔ Windows 11，12/12 PASS）

- 拓扑：AWS ARM64 独立节点 `R` 托管 mTLS TLS 1.3 + Ed25519 令牌密文中继；Mac mini M4 (`M`) 使用真实 `pbcopy`/`pbpaste`；Windows 11 (`W`) 在同一持久 Win32 窗口站内协同运行 `aih.exe` 原生 `windowsIO`（`Get-Clipboard`/`Set-Clipboard`）；运行前后自动保存并恢复宿主剪贴板。

| 用例 | 实测结果 |
|---|---|
| `S1A-T1` 跨 OS 三阶段密钥交换 | Mac ↔ Windows 11 `key-listen` / `key-dial-path` 完成 `stage(0->gen1)` → `confirm` → `commit`（`exchangeId=7255db97...`）。 |
| `S1A-T2` 启动前剪贴板零泄漏 | 启动前 Mac 与 Windows 11 分别写入含中文的不同种子文本，双方 `bridge_ready` 后静默观测，采集计数均为 `(mac:0, win:0)`，双方种子完好保留。 |
| `S1A-T3` Mac → AWS → Windows 11 自动采集粘贴 | Mac `pbcopy` 写入 UTF-8+中文+Emoji 文本 → `17.59s` 自动解密粘贴进真实 Windows 11 剪贴板（`sha256=1b5ded957a2ace56`，`captured=1`/`pasted=1`/`echo=0`）。 |
| `S1A-T4` Windows 11 → AWS → Mac 自动采集粘贴 | Windows 11 `Set-Clipboard` 写入不同 UTF-8+中文+Emoji 文本 → `9.89s` 自动解密粘贴进真实 Mac 剪贴板（`sha256=2eb3ff70cecd3ff1`，`captured=1`/`pasted=1`/`echo=0`）。 |
| `S1A-T5` / `T6` 双端超限拒止（`--capture-max-bytes 1024`） | Mac 1,467B 触发 `capture_skipped(item_too_large)=5`、Windows 1,467B 触发 `capture_skipped(item_too_large)=6`，`capture_error=0`，对端剪贴板均未覆写。 |
| `S1A-T7` Windows 11 崩溃重启断点续拉 | 强杀 Windows 11 `sync-watch-path`，Mac 离线发送第 3 条消息至 AWS 中继；重新批准并启动 Windows 11 后仅续拉并自动粘贴第 3 条（`msgId=2083cec9...`），前两条零重复。 |
| `S1A-T8` 正常退出与 `resident-disarm` | AWS 中继、Mac、Windows 11 三端正常停机并按动态修订号全部完成 `resident-disarm`。 |
| `S1A-T9` AWS 中继零明文零密钥全盘证明 | `identity.db` 5 张密钥/账本表全为 `0`；`capacity-status` 13 项指标全为 `0`；`clipboard_e2ee_mailbox` 仅存 3 条 AEAD 信封（`nonce=24B`、`tag=+16B`）；全盘扫描 `196,608 B` 搜索全部 3 条明文/中文片段/SHA-256 命中数为 `0`。 |
| `S1A-T10` 离线精确备份指纹校验 | Mac (`91c96c5db37c60eb`) 与 Windows 11 (`54e48696f3cc2f79`) `backup-checkpoint` + `backup-verify` 双端通过。 |
| `S1A-T11` 过期密文清理保留永久去重 | 过期后 `inboxExpiredBytes=539` → `capacity-prune-expired` 清零 `inbox.bytes=0` 与 `inboxExpiredBytes=0`，永久去重表 `inbox.records=1` 完整保留。 |
| `S1A-T12` 双端实时撤销 fail-closed | Mac 撤销 Windows、Windows 撤销 Mac 后，`enqueue-text-path` 均退出码 `1` 并返回 `aih: network_node_revoked`，outbox 计数未增长。 |

### 3.2 Suite 1B — 物理局域网零隧道 E2EE、无头控制台、`SIGHUP` 热重载与纯 IPv6 E2EE（5/5 PASS）

| 用例 | 实测结果 |
|---|---|
| `S1B-T1` 物理局域网零隧道三阶段密钥交换 | **零 SSH 转发**：Ubuntu Desktop (`192.168.3.8:39415`) ↔ Windows 11 (`192.168.3.76`) 直接完成 `stage`/`confirm`/`commit`（`exchangeId=e3c873f3...`）。 |
| `S1B-T2` 物理局域网零隧道无头控制台 API | Ubuntu 中继直绑物理网卡 `192.168.3.8:39413/39414`，Ubuntu 设备运行 `sync-console-path --headless --credential-file`（权限 `0600`，未认证请求返回 HTTP `401`）；经 `/api/enqueue` 发往 Windows 11（`pull-once-path Imported=1`），Windows 11 回发中文文本后 Ubuntu 经 `/api/list` + `/api/read` 逐字节解密一致，`/api/clear` 返回 `200`。 |
| `S1B-T3` Ubuntu 实机 `SIGHUP` CA 根证书热重载 | 原子替换拼接双 CA 根证书并向运行中中继发送 `SIGHUP`，不停机输出 `rootFile="reloaded"`、`rootReloadCount=1`。 |
| `S1B-T4` Ubuntu 局域网中继零明文证明 | 全盘扫描 `196,608 B` 命中 `0` 明文、5 张业务/密钥表全 `0`、2 条信封 `nonce=24B`。 |
| `S1B-T5` Mac 纯 IPv6 `[::1]` E2EE 中继与投递 | 中继/密钥交换/发送/拉取全程运行于 `[::1]:49563/49564/49565` 与 `::1` IP SAN 证书，`pull-once-path Imported=1`。 |

## 4. Suite 2：跨机文本优先、多 MB 分块、断点复用、中继、IPv6 与无头 Chrome WebUI（10/10 PASS）

| 用例 | 实测结果 |
|---|---|
| `S2-T1` 剪贴板 4 类路径 API fail-closed | `clipboard-quic-path-add`/`clipboard-relay-path-add`/`clipboard-path-add`/`clipboard-bulk-path-add` 对 12 组 Fake-IPv4/Fake-IPv6/`::ffff:`/`fe80::` 全部拒止（HTTP `409`）。 |
| `S2-T2` 物理局域网零隧道 6 MiB 真实 UDP 丢包 `adaptive-failover` | Windows 11 (`192.168.3.76`) → Ubuntu (`192.168.3.8`，零 SSH 转发)：真实物理局域网丢弃 UDP `39424` 时，自动标定 QUIC `unavailable=True` 并 `reassigned=1` 切至 TCP-session `39423`，`5.52s` 收齐 13 块，Ubuntu 落盘文件 SHA-256 `82f1b62d96c42ca4` 逐字节一致。 |
| `S2-T3` 物理局域网 16 MiB 分块 + `BulkGate` 文本优先抢占 | 零隧道 Windows 11 → Ubuntu 16 MiB TCP-session 分块 `2.76s` 完成（SHA-256 `c370c27b1de59186`）；并发 16 MiB 分块进行中触发 `clipboard-send`（`BulkGate.BeginPriority`/`EndPriority`），交互文本经 QUIC 仅 **`21.4ms`** 抢占送达（同期 16 MiB 分块总耗时 `485.1ms`），双端 SHA-256 精确一致。 |
| `S2-T4` 24 MiB 中途取消与断点续传分块复用 | 24 MiB（49 块）作业确认部分分块后调用 `clipboard-bulk-job-cancel`（终态 `cancelled`，`partial=1`）；重新发送同条目命中 **`reusedChunks=2`**（复测另多次命中 `3–5` 块复用），落盘 24 MiB SHA-256 `28f6fc3f6694b4d2` 逐字节一致。 |
| `S2-T5` 死通道故障切换 + 双活 QUIC/TCP `adaptive` | 死 TCP 通道 → 活 QUIC-mux 3 MiB `reassigned=1`（SHA-256 `bf6088ed57deb361`）；6 MiB 双活 `adaptive` 由 QUIC（`4` 块）与 TCP（`9` 块）并行分担收齐。 |
| `S2-T6` PNG 图片分块同步 | 96×96 真 PNG（18,217 B）经 QUIC-mux 同步，接收端 `kind=image`、`mime=image/png`、SHA-256 `902d55757a42cb0b` 一致。 |
| `S2-T7` 跨机 AWS ARM64 Peer-Relay 分块 | Mac A → 真实 AWS ARM64 协调器 → Mac B 经 `relay-session`（`p2p-receiver-start service=clipboard-bulk-session`）同步多块文件（`relaySessions=1`、`chunks=2`，此前同代码另通过 2 MiB `chunks=5`），落盘 SHA-256 `006b04115b47d78c` 精确一致。 |
| `S2-T8` 纯 IPv6 `[::1]` 文本 + 3 MiB 分块 | `[::1]` QUIC 文本（HTTP `200`）+ `[::1]` QUIC-mux 3 MiB（`7` 块）在 IPv6 接收端双双验证通过。 |
| `S2-T9` 实时撤销拒止且保留既有历史 | 接收端执行 `revoke` 后，`clipboard-send` 与 `clipboard-bulk-send` 立即返回 HTTP `409`，已入库的文本与 PNG 图片历史记录完整保留。 |
| `S2-T10` 无头 Chrome `/ui/clipboard` 视觉与内容审计 | 真实无头 Chrome 访问 `/ui/clipboard` 完整渲染同步后的文本、96×96 PNG 缩略图与 5 个多 MB 分块文件（共 8 条记录），`alertCount=0`、`thickLeftBarCount=0`、`jsExceptions=[]`、`failedApiCalls=[]`。 |

## 5. 零残留复核、证据位置与限定边界

- **四机零残留复核**：`MAC: PROCS=0 DIRS=0`、`AWS: PROCS=0 DIRS=0`、`UBU: PROCS=0 DIRS=0`、`WIN: PROCS=0 DIRS=0`。
- **本地验收证据目录**：`.test-artifacts/r01-r18-r15-clipboard/`（`binary-hashes.txt`、`suite1a-summary.json`、`s1a-aws-relay-proof.json`、`s1a-capacity-prune.json`、`suite1b-summary.json`、`s1b-ubu-relay-proof.json`、`s1b-ubu-relay-sighup.log`、`suite2-summary.json`、`chrome_clipboard_audit.json`、`webui_clipboard.png`）。
- **限定范围与边界**：本轮覆盖隔离 `aih-server` / 前台 `resident-run` 实例、物理局域网零隧道与 AWS 转发口径；Windows 11 原生 `OSBridge` 在同一持久 Win32 窗口站内验证（跨独立 SSH 会话的 Windows 非交互窗口站彼此隔离属 OS 机制）；宿主开机常驻服务生产部署、跨公网原生 UDP P2P（`B06`）与 24/48h 长跑/物理断电分别归属 `R11`、`R17`、`R18`。
