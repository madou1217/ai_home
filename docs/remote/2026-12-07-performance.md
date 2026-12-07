# R16 · Workspace RPC、AWS FUSE 与 VS Code Remote-SSH 的实机对照

2026-12-07，Mac mini M4 分别通过 AIH Workspace Connector 和 VS Code Remote-SSH 访问同一台 Ubuntu Desktop 的 ext4 权威目录。优化普通位置读后，六轮 6 MiB 读取的 AIH 传入字节减少 24.99%，有效吞吐提高 24.55%。十份小源文件的编辑另存中位耗时从 89.6 ms 增至 106.3 ms。另一组在 AWS 悉尼的同一 VS Code 桌面上访问 Mac APFS，真实 FUSE 编辑保存中位耗时 18.214 秒，官方 Remote-SSH 为 2.185 秒。G06 已有两条链路的文件操作实测，R16 全范围仍待验收。

## 配对结果

同一 Mac、同一个本地 VS Code UI 扩展进程逐次发起两边的请求。VS Code 使用桌面版 1.148.0、官方 Remote-SSH 0.129.2026100915 和 `vscode.workspace.fs` 的 `vscode-remote` 文件提供器。AIH 使用固定提交 `4be6933ff` 的本机 Server，通过 Workspace Connector 管理 RPC 访问 Ubuntu。两条 OpenSSH 连接均经 Mac 的 `utun4` 到同一 Ubuntu SSH 端口 22008，均关闭 SSH 压缩。两边读取 Ubuntu 上相同路径和字节。每对创建操作使用相同负载，写入同一父目录的不同新文件。两个客户端均建立好会话后开始计时。

表中是毫秒，三个值依次为 p50、p95、p99，采用最近秩分位数。每对操作串行执行，轮换先后顺序。并发测量取四个操作全部返回的时间。前九行使用已经预读的测试数据，最后两行使用相同提交下 `core/network` 的全部 10 个 Go 源文件，共 14,155 字节，并逐次验证 Linux 页缓存状态。小样本的高分位数等于最大样本。

| 权威目录上的操作 | 每侧样本数 | AIH Workspace RPC | VS Code Remote-SSH |
|---|---:|---:|---:|
| 20 个文件逐个 stat | 20 | 19.1 / 138.0 / 156.5 | 16.8 / 883.9 / 1,833.1 |
| 同一文件反复 stat | 25 | 17.5 / 98.2 / 98.6 | 15.0 / 98.4 / 100.7 |
| 列举 20 个目录项 | 10 | 19.1 / 31.0 / 31.0 | 34.4 / 120.4 / 120.4 |
| 读取 4 KiB | 10 | 25.2 / 111.3 / 111.3 | 14.5 / 54.2 / 54.2 |
| 新建 4 KiB | 10 | 26.6 / 466.3 / 466.3 | 73.4 / 195.3 / 195.3 |
| 并发读 4 × 4 KiB | 6 | 75.4 / 193.8 / 193.8 | 26.5 / 136.9 / 136.9 |
| 并发新建 4 × 4 KiB | 6 | 45.1 / 101.9 / 101.9 | 157.2 / 212.9 / 212.9 |
| 读完整 6 MiB | 4 | 22,355.3 / 28,819.7 / 28,819.7 | 15,157.6 / 24,933.2 / 24,933.2 |
| 读完整 16 MiB | 2 | 43,742.8 / 55,806.1 / 55,806.1 | 77,660.7 / 83,586.5 / 83,586.5 |
| 读取未驻留的 Go 源文件 | 20 | 20.9 / 325.8 / 460.2 | 18.8 / 481.6 / 711.4 |
| 读取已驻留的 Go 源文件 | 20 | 20.6 / 85.7 / 104.3 | 17.3 / 115.5 / 2,980.5 |

- 6 MiB 读测试每侧四轮，按完成字节数除以总耗时，AIH 为 **0.263 MiB/s**，VS Code 为 **0.332 MiB/s**。16 MiB 两轮的对应值为 **0.321** 和 **0.198 MiB/s**。每次读取都校验长度和 SHA-256。
- 两侧分别完成 10 次单文件创建和 6 轮四文件并发创建。Ubuntu 直接读取这 68 个文件，全部与各自的发送端 SHA-256 一致。这里比较的是 API 确认创建的耗时。AIH 的实现含临时文件、文件 fsync 和 rename，VS Code 记录文件提供器的写入回执。
- 两个 `stat` 行分别表示每个路径第一次显式调用和对同一路径的重复调用。两轮源文件测试仅对临时文件进行 `POSIX_FADV_DONTNEED` 或预读，用 `mincore` 确认每次计时前的目标内容页全部未驻留或全部驻留。每侧每种状态 20 次，用相反顺序重复一轮以控制顺序影响。元数据和磁盘控制器的缓存状态独立于这个内容页测量。

## 大文件读经过的路径

基线版 AIH 的 `workspace.remotefs.read` 单次最多返回 1 MiB，读取 6 MiB 需要六次连续位置读。数据经过 Connector 到 Hub 的 JSON/base64 响应，由本机管理 API 返回调用方。VS Code 扩展调用一次 `workspace.fs.readFile` 取得整份内容。附加的一轮以 macOS `nettop` 读取各自独立 SSH TCP 连接的计数器，选取 `utun4` 上的已建立流。

| 同一 6 MiB 文件 | 调用耗时 | SSH 流传入字节增量 | SSH 流传出字节增量 |
|---|---:|---:|---:|
| AIH | 19.77 s | 8,400,608 | 3,728 |
| VS Code | 14.98 s | 6,308,020 | 2,948 |

这组计数包含 SSH 和相应服务的控制流量。原始记录还包括每次调用期间 Mac UI 扩展宿主的用户态 / 内核态 CPU 用时与常驻内存样本。两端整机 CPU、磁盘 IOPS 和各服务内存尚需单独采集。

## 普通位置读的二进制传输复验

基线把文件字节编码为 base64 后跨 SSH 传输。新版 Connector 在握手时提出对普通 `workspace.remotefs.read` 使用已有的 RFS1 帧格式，Hub 核对当前会话已获准的操作后确认。每个响应包含待处理请求的 ID、文件元数据、EOF 与最多 1 MiB 的原始字节。旧 Hub 或旧 Connector 自动沿用原有 JSON。Mac 上的管理 API 在所有组合中都返回相同的 JSON 字段。原生挂载句柄读取另有能力协商和租约。

三方复验在同一台 Mac 上使用同一个 VS Code 1.148.0 桌面 UI 扩展进程。原版与新版 AIH 都经本机管理 API 发出六次连续位置读。官方 Remote-SSH 0.129.2026100915 经 `vscode.workspace.fs.readFile` 一次读取整份文件。每侧使用一条独立的 OpenSSH TCP 连接访问同一台 Ubuntu、相同的 ext4 路径和文件，均经 `utun4`，关闭压缩。每次计时前预读，并以 `mincore` 核实同一份 6 MiB 文件的 1,536 页全部驻留。三者的六种先后顺序各运行一次，在校验字节数和 SHA-256 后计入结果。独立的长稳观察继续在其他专属连接上运行。

| 实际操作或计数 | 基线 AIH | 优化后 AIH | VS Code Remote-SSH |
|---|---:|---:|---:|
| 完整 6 MiB 读取，P50 / P95 秒 | 18.691 / 20.566 | 14.050 / 19.057 | 44.706 / 73.092 |
| 验证后总吞吐，MiB/s | 0.326 | 0.405 | 0.124 |
| 返回 36 MiB 有效数据的 SSH 总传入字节 | 50,400,064 | 37,807,192 | 37,850,372 |
| 同批 SSH 总传出字节 | 21,700 | 18,388 | 14,140 |
| 每次读取期间 UI 扩展宿主 CPU 用时中位数，ms | 185.8 | 157.3 | 451.4 |
| 修改源码并另存，P50 / P95 毫秒 | 89.6 / 565.6 | 106.3 / 388.2 | 252.8 / 2,142.2 |

大文件每侧六轮，共验证 37,748,736 字节。新版的单次 SSH 传入量为 6,300,388–6,302,980 字节，原版为 8,399,848–8,400,136 字节。新版在本轮 6 MiB 读上超过同轮 VS Code，旧版四轮对照中则是 VS Code 吞吐更高。网络耗时在两个时间段都有波动。表内 CPU 是同一 Mac 扩展宿主的进程用时。

源码工作流从相同的十份 `core/network` 源文件读取、追加相同一行、另存到同一父目录。每侧每个文件一次。Ubuntu 从 30 个独立 inode 直接读回 43,545 字节，逐文件与预期内容相符。新版的小文件中位耗时较原版增加 16.7 ms，P95 则降低。P50 取样本中位数，P95、P99 按最近秩法计算。两个工作负载内 P95、P99 都落在各组最大样本上。

在实际旧注册上读取相同的 1,048,576 字节，旧 Hub / 旧 Connector、旧 Hub / 新 Connector、新 Hub / 旧 Connector 的 SSH 传入字节依次为 1,399,908、1,399,908、1,399,944。新 Hub / 新 Connector 为 1,049,968，显式要求 JSON 时为 1,400,808。四组均读回正确的内容、元数据和空文件 EOF。缺文件均返回 HTTP 404 和 `path_not_found`，超过 1 MiB 均返回 HTTP 400 和 `invalid_payload`，错误文案逐一相同。新版同时读取八个不同偏移，八个响应的内容与各自的请求吻合。首次混合版本预演中一次范围请求未成功，原始错误正文未留存，随后观测到同一注册使用新会话。这里列出的是完整重跑四组的原始结果。

在一项独立的 1 MiB 读取中，监测到 SSH 已传入 58,664 字节时切断新版 Connector 的专属转发。在途调用返回 HTTP 409 / `workspace_offline`。恢复转发后，Connector 以原 Workspace ID 和 Connector ID、新的 Session ID 上线。重新发起的完整读取通过 1 MiB SHA-256 校验，SSH 连接传入 1,049,968 字节。

这一轮的固定基线为 `4be6933ff`，叠加 `718368383` 的五个 Go 源文件后得到 Git 源码树 `0162647b685e1a1c78828c6fee0cba8c09920d5f`。两版 Mac Hub 与 Ubuntu Connector 各自使用相同的 Go 1.27.4 构建参数。受影响的协议、Connector、Hub 与 HTTP 包执行了 `go test` 和 `go vet`，均退出 0。HTTP 包的处理路径由上述真实连接覆盖。

本机证据在 `.test-artifacts/r01-r18-resume-perf/binary-range/`。原始采样为 `samples.jsonl`，可用 `python3 .test-artifacts/r01-r18-resume-perf/binary-range/summarize.py` 重新校验配对顺序、摘要、有效字节及分位数。构建哈希、版本组合、落盘校验、断线与 Go 检查分别见 `build.json`、`compatibility.json`、`authority-audit.json`、`in-flight-reconnect.json`、`go-checks.json`。6 MiB 权威文件的 SHA-256 为 `489e9495110905ff85dc1f0417f3f526e06b7190d4612262167efb8b1fb1ada6`。

## AWS 悉尼 FUSE 与官方 Remote-SSH 的编辑器对照

前端都在 AWS 悉尼 `ap-southeast-2b` 的同一个 Linux ARM64 桌面、同一个 VS Code UI 扩展进程内。FUSE 一侧通过 `file://` 访问 Linux 内核已挂载的 `fuse.aih-remotefs`，经 AWS Hub 和 Mac 原生 Connector 读写 APFS。官方 Remote-SSH 一侧通过 `vscode-remote://ssh-remote+g06-code` 访问同一 APFS 目录中的配对文件。两条内层 OpenSSH 连接都关闭压缩，共用一个绑定回环端口的 Mac ↔ AWS 广域 SSH 转发。前文 Mac ↔ Ubuntu 的普通 RPC 数据单独计量。

两侧使用同一套编辑器接口。元数据查询调用 `workspace.fs.stat`，读取调用 `workspace.fs.readFile`。保存从 `openTextDocument` 开始，用 `WorkspaceEdit` 在原 4 KiB 的 JavaScript 文本末尾插入 22 字节，再调用 `TextDocument.save()` 并确认编辑器已清除未保存状态。每对使用内容相同、名称和 inode 独立的文件，轮换先后顺序。Mac 在每次计时前核对源文件 SHA-256，并通过 `mincore` 确认其页面全部驻留。每次保存后，Mac 对原路径和父目录执行 `fsync` 并从文件读回内容。这些盘检在编辑器计时之外。

北京时间 01:59:32 至 02:04:46 共完成 36 次操作。每项六对，其中各有三对先运行 FUSE，三对先运行官方 Remote-SSH。计时期间每次采样的专属内层 TCP 与共享外层 TCP 进程均稳定。下表时延为秒，P50 取中位数，六个样本的最近秩 P95 即最大值。字节数为 AWS 对应 SSH 套接字在六次工作流期间的 `bytes_acked` 与 `bytes_received` 增量之和。

| 实际编辑器操作 | AWS FUSE P50 / P95 | 官方 Remote-SSH P50 / P95 | FUSE / 官方内层 TCP 字节 |
|---|---:|---:|---:|
| 查询独立文件元数据 | 2.760 / 3.536 | 0.394 / 0.986 | 35,656 / 2,156 |
| 读取 4 KiB 并核对 SHA-256 | 4.246 / 8.081 | 0.436 / 0.676 | 80,156 / 27,068 |
| 打开、修改、保存原文件 | 18.214 / 41.544 | 2.185 / 3.824 | 281,096 / 20,628 |

官方 Remote-SSH 在这 18 对中逐对用时更短。FUSE 与官方的 `save()` 阶段中位用时分别为 13.812 秒和 1.724 秒，应用编辑本身分别为 5.3、5.4 ms。Mac 的最终独立盘检在同一 APFS 设备上重开全部 38 个文件，确认 inode 各不相同，12 次保存合计 49,416 字节，逐一与预期 SHA-256 相符。

Mac 还独立读取了 `utun4` 上专属外层 SSH 的双向字节。按表中三项顺序，FUSE 各增加 39,012、90,220、349,628 字节，官方各增加 8,800、33,528、40,176 字节。外层计数包含同一连接上的背景流量，两次未发文件操作的约 6 秒观察分别增加 4,436 和 3,408 字节。正式采样后的 Linux PSS 中位数为两侧共用的 VS Code 桌面 513.0 MiB、Xvfb 21.1 MiB、AIH Hub 64.0 MiB、FUSE 进程 18.8 MiB。Mac 活动快照中 Connector 的 RSS 为 12.3 MiB，六个 VS Code Server 进程的 RSS 合计 251.7 MiB，RSS 合计包含共享页。

AIH Hub、Mac Connector 和 AWS 挂载 CLI 的基线为 `4be6933ff`。Mac 工作区启用了 `mountWrite`、`mountWatch` 与 `mountLeaseRequired`，远程命令能力关闭。Linux 官方桌面和 Mac 官方 VS Code Server 均为 `1.148.0`、提交 `661626d0e72f97806550790a98fb87116c9db825`，Remote-SSH 扩展为 `0.129.2026100915`。AWS 使用专属 Xvfb 和桌面数据目录。该主机的 Electron 沙箱辅助程序及非特权用户命名空间不可用，两侧共用的临时桌面以 `--no-sandbox` 运行。

计时前，专属跨洋 SSH 在 01:46:27 关闭。官方安装器此前已下载 26,263,552 字节，后续按完整包恢复，Mac 与 AWS 独立取得的 227,337,596 字节微软包 SHA-256 一致。此时真实 FUSE 预检也曾报告 `ENOTCONN`。恢复原端口和认证后，原挂载进程读取了正确的 4 KiB，随后两侧都通过了同一权威盘的读取预检。

正式操作结束后，FUSE 正常卸载。进程累计记录 331 次 lookup RPC 尝试、8 个 lookup 批次、28 次合并和 20 次已验证读缓存未命中，watch 累计报告 63 次失败与 4 次重置。这些计数包含启动、中断、预检和正式操作，各工作流的时延与字节分别使用逐次回执计算。

本机证据目录为 `.test-artifacts/r01-r18-resume-perf/aws-fuse/`。`samples.jsonl` 保存逐次编辑器时延、内外层 TCP 计数、CPU、PSS 和盘面回执，`apfs-final.json` 保存最终 38 份盘面摘要，`probes.jsonl` 包含中断时的失败和恢复后的两个正式预检。执行 `python3 .test-artifacts/r01-r18-resume-perf/aws-fuse/summarize.py` 可从原始记录重新计算配对结果。

## Linux FUSE 写打开的权威校验

上一次卸载时的 331 次 lookup、20 次已验证读取未命中和 63 次 watch 失败覆盖了整个挂载寿命。原始采样缺少逐操作边界。本次在悉尼 AWS 的两套专属 Linux FUSE 挂载上按 AWS 单调时钟标记编辑步骤。表中两份 CLI 构建各增加一个私有 Unix socket 读取已有挂载计数器，回环 HTTP 转发记录发往专属 Hub 的 RPC 起止。5 秒空闲对照中，两侧这些计数的增量都为零。基线的两次正常保存各有 30 次 lookup，其中四次路径遍历占 28 次，另两次发生在写打开前，分别取父目录身份和普通文件版本。一次自然掉线的基线保存只开始了 21 次 lookup，出现一次 watch 失败，写打开和后续写入均未派发。Mac 读回原始 4,096 字节及其 SHA-256。

候选保留最近一次权威 `Getattr` 返回的文件版本，仅用于构造下一次写打开的前置条件。权威端在返回描述符前仍核对当前父目录、文件身份、完整版本和访问权限。确认前置条件过期后才走原查询流程。目录项与属性的 TTL 仍为零。运行的 Mac Connector 和 AWS Hub 都是原版 `f6f0a9848`，两套 Linux 客户端使用同一个已授权工作区。

北京时间 02:30:48 至 02:38:34，AWS 上同一个 VS Code 1.148.0 桌面扩展进程按前节的 `file://` 工作流操作 38 个独立 APFS inode。双方使用内容相同的 4 KiB 源文件，计时前 `mincore` 均确认全驻留。共有 14 次实际保存，Mac 逐次同步文件与父目录并重开核对，57,652 字节及各自 SHA-256 全部吻合。一对保存横跨专属 SSH 进程更换，原始记录保留，另用预置的独立文件补了一对。下表各项均为 6 对，单对内的外层 SSH 和 FUSE 内层 SSH 进程一致。

| 实际步骤 | 原版 P50，秒 | 候选 P50，秒 | 逐次权威请求 |
|---|---:|---:|---|
| `workspace.fs.stat` | 2.337 | 2.308 | 两侧均 7 次 lookup |
| `workspace.fs.readFile` 读取 4 KiB | 3.603 | 3.612 | 两侧均 7 次 lookup 和 1 次已验证读取未命中 |
| 最后一次文件属性回包至写打开回包 | 1.043 | 0.377 | 六对均由 3 次往返降至 1 次 |
| 编辑器 `TextDocument.save()` | 13.123 | 12.967 | lookup 由 30 次降至 28 次，截断、写入、fsync 各一次 |
| 完整打开、编辑和保存 | 17.086 | 17.769 | 六对原 inode 均保留 |

写打开阶段的 P50 缩短 0.666 秒。配对的 `save()` 用时差取中位数，候选快 0.331 秒。完整编辑的 P50 比原版慢 0.683 秒。双方在正式保存区间均无 watch 失败。两个同开的挂载共享 FUSE 内层 SSH，六次保存期间该套接字双向流量合计为原版 331,428 字节、候选 328,124 字节，包含两个挂载的后台 watch 活动。Mac 同时承载其他工作，02:36 的一分钟负载为 35.13，机器有 10 个逻辑 CPU。

真实 APFS 并发改动中，已打开的文件被替换后，两个版本对旧描述符的追加都返回 `EAGAIN`，原 inode 与替换 inode 都保持原字节。替换发生在路径打开期间时，两个版本都先拒绝旧身份，Linux 重新解析路径后才对新 inode 成功追加。候选遇到同一 inode 的外部版本变更、父目录更换时按权威前置条件重新打开，改为只读时返回 `EACCES`。权威返回成功的写打开后，我们在挂载侧切断 HTTP 连接。Linux 返回 `EIO`，只发出一次写打开，权威 SHA-256 保持原值。随后在另一文件已取得真实写描述符时断开专属广域 SSH，追加操作得到 `ENOTCONN`，Mac 仍保留原 40 字节。连接恢复后，对一个独立文件的 15 字节追加取得同步落盘回执。

源码提交 `16b57d7a4` 显式要求父身份非空，已记录的版本身份非空且等于当前 inode 身份。常规 Linux ARM64 二进制的 SHA-256 为 `24a94e944e91795ab86616a06ea5dc52e95f9e57a6a23f4acde5b4215cfd857a`。在原双层转发上，两份常规 CLI 的追加复核遇到掉线。第一份原版编辑用 140.960 秒取得成功回执，另三个文件在首次读取时遇到 `ENOTCONN`，权威盘仍为原始字节。随后同一 Mac Connector 通过专属 SSH 本地转发直达同一 AWS Hub，两份常规 CLI 在相同路径上对四个独立 APFS 文件各追加 18 字节并 fsync。两对均复核到原版 3 次、最终版 1 次，文件和父身份同时绑定。随后用同一个官方 VS Code 对两份新文件各实际保存一次，写打开仍为 3 次和 1 次，分别耗时 0.913 秒和 0.298 秒。两份 4,118 字节内容及原 inode 均通过独立盘检。这批独立回执单列。正式表格的时延来自前述 38 次双层转发采样。启用真实内核 FUSE 的最终包回归 16 项全部通过。

原始证据在 `.test-artifacts/r01-r18-resume-perf/fuse-save-optimization/`。其中 `paired-summary.json`、`samples.jsonl`、`intervals-{base,candidate}.json` 保留逐对时延、内层字节、独立盘检及请求边界。`replacement-equivalence.json`、`retained-fd-*.json` 和 `controlled-ssh.json` 分别记录路径重新解析、已有描述符和真实广域中断的结果。最终源码和常规构建对应 `final-source.json`、`guarded-normal-opens.json`、`direct-editor-result.json` 与 `final-kernel-regression.json`。首轮诊断、跨 SSH 的样本和备用文件均可单独复核。

## 基准工具修正与复验

- `4fc62da98` 修正 `aih bench fs` 并发有效吞吐的分子。12 月 6 日的 AWS FUSE 记录中，4 个写者均未完成校验仍报告 0.130 MiB/s。本次在 64 MiB 独立 HFS+ 卷保留 9,699,328 字节空间，使用 4 × 2 MiB 实际写入触发 ENOSPC。旧版校验 0/4 却输出 17,611.447 MiB/s。修正版的 `verifiedBytes` 为 0、有效吞吐为 0，进程退出码为 1。充足空间下校验 4/4、8,388,608 字节，进程退出码为 0。
- `811d88d02` 修正并发总负载。修正前 `--size-mb 1 --writers 6` 实写 1,572,864 字节。修正后 1、6、64 个写者均读回并验证 1,048,576 字节。6 写者时，每人写 174,762 字节，前 4 人各多写 1 字节。报告保留计划总量 `totalBytes`、平均拆分的整数部分 `bytesPerWriter` 和实际验证量 `verifiedBytes`，余数由 `extraByteWriters` 表示。

## 复验入口与范围

构建基线为 `4be6933ffd1b2f114e9a09c1469da732f2dfd16b`。Mac 为 macOS 27.2.1（26B131）arm64，Ubuntu 为 Linux 7.0.0-28-generic x86_64。VS Code 的本地桌面和 Ubuntu 服务器均为提交 `661626d0e72f97806550790a98fb87116c9db825`。AIH Server 与 Linux Connector 的二进制哈希见本机 `.test-artifacts/r01-r18-resume-perf/provenance.json`。

1. 建立隔离的 Mac Server、Ubuntu 工作目录和 SSH 转发，在 Ubuntu 使用 `aih workspace connect --server <隔离配置> --root <目录> --no-command`。用 VS Code 的独立用户目录、扩展目录及 `remote.SSH.serverInstallPath` 连接同一目录。配对采样前预读两侧共用的 20 个 4 KiB 文件和 6、16 MiB 文件。
2. 在 UI 扩展中用 `performance.now()` 包围 VS Code 的 `stat/readDirectory/readFile/writeFile`，以及 AIH 对应的 `workspace.remotefs.stat`、`workspace.list_directory`、`workspace.remotefs.read`、`workspace.write_file`。读取分块、解码及合并在计时内，核对结果的 SHA-256 在计时外。启动命令为 `code --new-window --user-data-dir <profile> --extensions-dir <extensions> --extensionDevelopmentPath=<sampler> --folder-uri vscode-remote://ssh-remote+<alias>/<workspace>`。
3. 本机证据目录的 `paired-driver.cjs`、`project-driver.cjs`、`authority-cache.py` 与 `extension-manifest.json` 保留了实际操作、顺序与缓存检查。实际会话使用的临时路径在复跑脚本中通过 `R16_LOCAL_RUN_DIR`、`R16_REMOTE_RUN_DIR`、`R16_AUTHORITY_ROOT` 和 `R16_EVIDENCE_DIR` 指定。配对原始数据为 `paired.samples.jsonl` 的 `v2` 轮，两次源文件轮为 `project-cache*.samples.jsonl`，统计为 `paired-summary.json`。首次采样 `v1` 因桌面运行时不支持所用随机数据生成算法，在写入前中止，其记录保留。完成轮改为向两侧发送同一块 `randomBytes`。
4. 命令行计量可用 `aih bench fs --dir <临时卷> --size-mb 8 --writers 4 --files 10 --rounds 5 --json` 复验。磁盘充足和 ENOSPC 的原始命令结果位于 `baseline-full.json`、`fixed-full.json`、`fixed-healthy.json`、`quota-runs.json`，多写者负载结果为 `before-budget.json` 与 `budget-*.json`。

本轮覆盖两条链路上的文件操作、AWS Linux FUSE 与官方 Remote-SSH 的编辑保存配对，以及一次普通 Workspace 在途读取中断后的恢复。编辑器完整项目操作、PTY 首字节、双方重连的延迟分位数、QUIC、QoS 和独立路径故障切换仍待实机对照。12 月 6 日的 FUSE 与 SSH ControlMaster 记录保留为该链路的历史基线。[原 FUSE 实测第 9.1 节](./2026-12-05-mac-aws-native-workspace-e2e.md)
