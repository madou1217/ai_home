# R15 · Clipboard E2EE 双向自动采集粘贴与中继密文证明

2026-12-07，在独立 Ubuntu 24.04 ARM64 来宾内使用两个隔离 X11 会话（`Xvfb :177`、`:178`）和独立回环网络命名空间，普通用户（UID 501）以 `f94c50cbf` 的 Linux ARM64 完整 CLI（SHA-256 `609c3e9d9fc98946c633b70b4c811388c1327fbcb12be39e0e5fd1728360dbf5`）完成 `sync-watch-path --auto-capture --auto-paste` 双向剪贴板投递、限额拦截、中继仅持密文核验、过期密文清理和信任撤销拒绝实测。

## 双向 X11 自动采集与粘贴（`OSBridge`）

中继 `R` 与设备 `A`、`B` 各自拥有独立的 Ed25519 节点身份、数据目录和独立 CA 签发证书。`A`、`B` 在各自私有 `DISPLAY` 上以 `resident-approve` + `resident-run` 启动 `sync-watch-path --auto-capture --capture-peer <peer> --auto-paste --capture-interval 400ms --capture-max-bytes 1024`。

| 实测场景 | 观测结果 |
| --- | --- |
| 启动前已有系统剪贴板文本 | `A`、`:177` 与 `B`、`:178` 启动前各自放入不同合成种子文本（`distinctInitialValues=true`）；启动后均未被自动外发（`initialContentsNotSent=true`）。 |
| `A → B` 自动采集与粘贴 | 写入 `A` 的 X11 `CLIPBOARD` 148 字节 UTF-8 合成文本（SHA-256 `14b35fff5e69d0df...`）；13.706 秒后在 `B` 的 X11 `CLIPBOARD` 读到逐字节相同文本，消息 ID `5fa46ea19523b00fee92a2e2de8f1c57`，仅采集一次（`capturedOnce=true`）。 |
| `B → A` 自动采集与粘贴 | 写入 `B` 的 X11 `CLIPBOARD` 148 字节 UTF-8 合成文本（SHA-256 `8abbcdd51d948dc8...`）；15.103 秒后在 `A` 的 X11 `CLIPBOARD` 读到逐字节相同文本，消息 ID `fd9937f5797597d189c83caa87375b04`，仅采集一次。 |
| 防回声与选区所有权变更 | 对端粘贴后未触发反向重复采集；在 `B` 更换选区所有者但保持相同文本后未产生重复发送（`afterClipboardOwnerChangeNoDuplicate=true`）。 |
| 超限拦截（`--capture-max-bytes 1024`） | 向 `A` 放入 1,439 字节文本；`A` 发出 3 次 `capture_skipped`（`reason=item_too_large`），`B` 剪贴板未被覆盖（`oversizeNotPasted=true`），`capture_error=0`、`paste_error=0`。 |
| 驻留审批与正常退出 | `R`、`A`、`B` 均在审批修订号 `1 → 3` 下运行，正常退出码均为 `0`，结束后以修订号 `4` 撤销驻留审批。 |

## 中继仅持密文与不可解密证明

对停机后的 `R`、`A`、`B` 数据目录进行只读 SQLite 与全文件字节扫描（`relay-ciphertext-proof.json`）：

- **无对端密钥与业务账本：** `R/network-fabric/identity.db` 中 `clipboard_peer_keys=0`、`clipboard_key_stages=0`、`clipboard_key_commits=0`、`clipboard_inbox_receipts=0`、`clipboard_outbox=0`；`R` 上执行 `capacity-status` 的 13 项指标全部为 0。
- **三方信封摘要一致与 AEAD 封装：** `R/network-fabric/clipboard-mailbox.db` 仅存 2 条密文信封（`cursor=1`、`cursor=2`），结构仅含 `header`、`nonce`（24 字节）和 `ciphertext`（164 字节 = 148 字节明文 + 16 字节 AEAD 认证标签）。
  - `A → B`（`5fa46ea19523b00fee92a2e2de8f1c57`）：`A` outbox 摘要、`R` mailbox 信封 SHA-256、`B` inbox receipt 摘要三方均为 `0bf45f0954c3ce64a175f4e8206403ea42713a3e248e36f98f929892c31a927d`。
  - `B → A`（`fd9937f5797597d189c83caa87375b04`）：`B` outbox 摘要、`R` mailbox 信封 SHA-256、`A` inbox receipt 摘要三方均为 `69d240d15911a403c73cb9edb84755501fa969725dc4c91c84867fe77604ab24`。
- **全盘明文扫描为零：** 对 `R/` 下全部数据库文件（`clipboard-mailbox.db` 32,768 字节、`identity.db` 163,840 字节）搜索本轮明文标记与明文摘要，命中数为 `0`。

## 过期密文清理与信任撤销边界

- **过期清理：** 超过 1 小时有效期后，`A`、`B` 的 `capacity-status` 均报告 `inboxExpiredBytes=663`。执行 `capacity-prune-expired` 后两端的 `inbox.bytes` 与 `inboxExpiredBytes` 均降至 `0`，同时永久去重表 `inbox.records` 保持 `1`（`revocation-and-capacity.json`）。
- **信任撤销拒绝：** 在 `A` 上执行 `aih network revoke <B> 2`，返回 `state=revoked`、`epoch=3`。随后尝试通过 `enqueue-text-path` 向已撤销对端 `B` 入队文本，CLI 返回退出码 `1` 与 `aih: network_node_revoked`，`A` 的 `outbox.records` 未增长（`revocation-proof.json`）。注：离线的 `resident-approve` 校验的是中继/issuer 世代和命令指纹，并不离线检查 `--capture-peer` 的当前信任态，实际发送仍由运行期信任门禁拒绝。

## 跨平台范围与证据位置

- 本轮 `OSBridge` 双向加密自动采集粘贴实测覆盖 Linux X11（隔离 `Xvfb`）。`aih-server` 本机剪贴板采集的零空闲子进程优化（`e44e484e0`）另已在 Windows 11 SSH 隔离窗口站、Linux Xvfb 与 headless Sway 实测通过（`.test-artifacts/clipboard-win-linux-20261207/verification.json`）。macOS/Windows 交互桌面下的 E2EE `OSBridge` 双向自动粘贴、图形界面大文件断点续传及生产部署仍待单独验收。
- 本轮原始证据位于 `.test-artifacts/r01-r18-r15-clipboard-gui/`（`x11-delivery.json`、`identities.json`、`relay-ciphertext-proof.json`、`revocation-and-capacity.json`、`revocation-proof.json` 及 `A/B/R.service.log`）。来宾临时目录 `/tmp/aih-r15-x11.PrF4No4m` 已清理。
