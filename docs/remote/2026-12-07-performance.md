# R16 · Mac 与 Ubuntu 上的 VS Code Remote-SSH 性能对照

2026-12-07，Mac mini M4 上的 AIH Workspace Connector 和 VS Code Remote-SSH 访问同一台 Ubuntu Desktop 的 ext4 权威目录。4 KiB 单读的中位耗时分别为 25.2 ms 和 14.5 ms，4 路并发创建分别为 45.1 ms 和 157.2 ms。大文件读取的结果也随大小变化。G06 获得这条链路上的文件操作实测，R16 全范围仍待验收。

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

AIH 的 `workspace.remotefs.read` 单次最多返回 1 MiB，读取 6 MiB 需要六次连续位置读。数据经过 Workspace RPC 的 JSON/base64 响应并解码后交给调用方。VS Code 扩展调用一次 `workspace.fs.readFile` 取得整份内容。附加的一轮以 macOS `nettop` 读取各自独立 SSH TCP 连接的计数器，选取 `utun4` 上的已建立流。

| 同一 6 MiB 文件 | 调用耗时 | SSH 流传入字节增量 | SSH 流传出字节增量 |
|---|---:|---:|---:|
| AIH | 19.77 s | 8,400,608 | 3,728 |
| VS Code | 14.98 s | 6,308,020 | 2,948 |

这组计数包含 SSH 和相应服务的控制流量。下一轮可用相同文件比较 AIH 连续位置读与已协商的二进制挂载读，量化分块、编码和网络波动分别带来的开销。原始记录还包括每次调用期间 Mac UI 扩展宿主的用户态 / 内核态 CPU 用时与常驻内存样本。两端整机 CPU、磁盘 IOPS 和各服务内存尚需单独采集。

## 基准工具修正与复验

- `4fc62da98` 修正 `aih bench fs` 并发有效吞吐的分子。12 月 6 日的 AWS FUSE 记录中，4 个写者均未完成校验仍报告 0.130 MiB/s。本次在 64 MiB 独立 HFS+ 卷保留 9,699,328 字节空间，使用 4 × 2 MiB 实际写入触发 ENOSPC。旧版校验 0/4 却输出 17,611.447 MiB/s。修正版的 `verifiedBytes` 为 0、有效吞吐为 0，进程退出码为 1。充足空间下校验 4/4、8,388,608 字节，进程退出码为 0。
- `811d88d02` 修正并发总负载。修正前 `--size-mb 1 --writers 6` 实写 1,572,864 字节。修正后 1、6、64 个写者均读回并验证 1,048,576 字节。6 写者时，每人写 174,762 字节，前 4 人各多写 1 字节。报告保留计划总量 `totalBytes`、平均拆分的整数部分 `bytesPerWriter` 和实际验证量 `verifiedBytes`，余数由 `extraByteWriters` 表示。

## 复验入口与范围

构建基线为 `4be6933ffd1b2f114e9a09c1469da732f2dfd16b`。Mac 为 macOS 27.2.1（26B131）arm64，Ubuntu 为 Linux 7.0.0-28-generic x86_64。VS Code 的本地桌面和 Ubuntu 服务器均为提交 `661626d0e72f97806550790a98fb87116c9db825`。AIH Server 与 Linux Connector 的二进制哈希见本机 `.test-artifacts/r01-r18-resume-perf/provenance.json`。

1. 建立隔离的 Mac Server、Ubuntu 工作目录和 SSH 转发，在 Ubuntu 使用 `aih workspace connect --server <隔离配置> --root <目录> --no-command`。用 VS Code 的独立用户目录、扩展目录及 `remote.SSH.serverInstallPath` 连接同一目录。配对采样前预读两侧共用的 20 个 4 KiB 文件和 6、16 MiB 文件。
2. 在 UI 扩展中用 `performance.now()` 包围 VS Code 的 `stat/readDirectory/readFile/writeFile`，以及 AIH 对应的 `workspace.remotefs.stat`、`workspace.list_directory`、`workspace.remotefs.read`、`workspace.write_file`。读取分块、解码及合并在计时内，核对结果的 SHA-256 在计时外。启动命令为 `code --new-window --user-data-dir <profile> --extensions-dir <extensions> --extensionDevelopmentPath=<sampler> --folder-uri vscode-remote://ssh-remote+<alias>/<workspace>`。
3. 本机证据目录的 `paired-driver.cjs`、`project-driver.cjs`、`authority-cache.py` 与 `extension-manifest.json` 保留了实际操作、顺序与缓存检查。实际会话使用的临时路径在复跑脚本中通过 `R16_LOCAL_RUN_DIR`、`R16_REMOTE_RUN_DIR`、`R16_AUTHORITY_ROOT` 和 `R16_EVIDENCE_DIR` 指定。配对原始数据为 `paired.samples.jsonl` 的 `v2` 轮，两次源文件轮为 `project-cache*.samples.jsonl`，统计为 `paired-summary.json`。首次采样 `v1` 因桌面运行时不支持所用随机数据生成算法，在写入前中止，其记录保留。完成轮改为向两侧发送同一块 `randomBytes`。
4. 命令行计量可用 `aih bench fs --dir <临时卷> --size-mb 8 --writers 4 --files 10 --rounds 5 --json` 复验。磁盘充足和 ENOSPC 的原始命令结果位于 `baseline-full.json`、`fixed-full.json`、`fixed-healthy.json`、`quota-runs.json`，多写者负载结果为 `before-budget.json` 与 `budget-*.json`。

本轮覆盖受控目录中的 Workspace 文件操作。AWS Linux FUSE 挂载的 VS Code 配对、编辑器完整项目操作、PTY 首字节、重连、QUIC、QoS 和独立路径故障切换仍待实机对照。12 月 6 日的 FUSE 与 SSH ControlMaster 记录可作为该链路的历史基线。[原 FUSE 实测第 9.1 节](./2026-12-05-mac-aws-native-workspace-e2e.md)
