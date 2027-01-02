# 2027-01-02 W4 五源资格构建与单次 Windows gather

## 结论与范围

总交接仍未完成：**W4/W7/W8/W9 OPEN**，原包只有 W1–W9。本轮没有累计24/48h，没有部署或生产放行，不把公网候选等同于 QUIC/direct 或全 W4 通过。

本次交付范围是 W4 五源增量的最新 Main 集成、两个新资格制品，以及一次真实 Windows CLI 的历史 gather 观测。**原外层 driver exit1 保留；不能签 normal-driver PASS。** 未重放探针、未改旧报告/claim/冻结四源码，已过期候选不得复用。

## 1. 源码与构建

- 原已审五源提交：`5f72bdb889af64ee2f46694c71c5db9c86b2fac1`。
- 本次运行前 Main：`508454ccba62bcd43f2e70ae7f4ba557c40ff894`。
- 新集成资格提交：`f46daeda7e444092c107dd8cd76ba909ae9aee0f`，tree `db7dc5170af3499d21b57dac8edd7de4f7f9da12`。
- 相对 Main 精确5路径、+179/-2；五源码 SHA 与原已审版本一致，范围外 tracked blobs 保留；同伴6个 dirty 源码及未跟踪文件未带入。
- 只用系统临时 Git worktree，不复制/解包整树。原088b源码审查及0452 manifest不改写。
- v3/v4构建入口独审发现的离线 helper 环境、最终时间/收据一致性问题均在独立 v5 入口修复；旧 BLOCKED 原件保留，v5 SOURCE_ONLY_PASS。
- 原180s/target、420s合计、1GiB scratch、128MiB合计产物预算保留；为满足当前 active floor34,628,173,824B，准入提高为35,836,133,376B，没有降低原门槛。真实 Go0/空间在各入口重查。
- Darwin→Windows 串行构建；原 native session63960 / terminal564c9f exit0。两 compiler wait0、双EOF/close、组空、helpers齐、自有scratch已收；源码及模块 before/after 未变。最低观察free40,941,481,984B。

| 目标 | bytes | SHA256 |
|---|---:|---|
| Darwin arm64 | 54,604,658 | `df9d6c761e26aca599b19c0f9f3834fc8d935921d1c56aa6e76a87101985fd56` |
| Windows amd64 | 59,824,640 | `2e6d943da3564e6bac4119e4b31165b16258e2db0adf00a31a455868233a28ff` |

这两制品只资格上述提交；不是昨日65e旧制品，也不是未来变更的资格。原 wait、架构头、`go version -m`、源码/模块和二进制 pins 见各目标 `BUILD_INFO.json` 与原收据。源码落地/push以实际 Git/ref 收据为准，不由编译结果推定。

## 2. 一次实际 gather 与捕获失败

绑定实际制品后，经作者独立的有限 binding 审查，运行原冻结入口。scope `551f5eda-d1f5-4c75-98e2-d259d1478536`，3SSH+1SCP、仅一次 explicit p2p-gather；无pair/coordinator/holder、全局网络或权限变更。

原 native outer session19329 / terminal f34413 **exit1**；原 result SHA `d48d8171d4a3b96f979af1482d7325be400d95f14988d77d46758d65b2a27745`，failure `LOCAL_TYPED_EXCEPTION`、native/gather字段null，保留不改。

离线复核原字节发现：第一 START 帧包含非UTF8的 Windows 控制台接口名称字节，按CP936可还原为请求的“以太网”；原 Python 对该行 `json.loads(bytes)` 按UTF8拒绝。第二 TERMINAL 帧全ASCII，可独立解析，其原生stdout由base64完整保存并有SHA。**离线恢复不执行入口、SSH、产品或新探针，也不把原外层exit1改成exit0。**

恢复出的历史事实：

- 4个原本地 transport 全部 wait0/双EOF-close/无溢出/未触发stop；remote terminal记录原Windows child PID12044、wait0/双EOF-close、journal关闭、无异常终止。
- 原生 stdout1262B，SHA `2e007a5c3c097af0169d48cd13220f3ab60f7e33b26580b916638639cb31accf`；stderr0B。
- 实际显式 IPv4 `192.168.3.76`、接口“以太网”、IfIndex31。
- STUN resolve failures0、bind attempts1、successes1、failures0、candidate rejections0；host与一个公网srflx候选。候选仅代表当时观测，TTL已过，不作为现在可连接或实际QUIC数据证明。
- 所有SSH原stderr仍保存标准OpenSSH升级提示及CLIXML progress，不静音、不称生产安全通过。

## 3. 仍未关闭与清理边界

- 原冻结一次driver的UTF8聚合正常成功路径仍未通过；恢复事实不代替原外层成功。
- W4仍缺完整真实QUIC/direct、relay恢复、双向加密业务、三节点/不同NAT矩阵。不能由STUN成功推定防火墙、链路或全W4已修复。
- W7完整容量/IMPORT产品接入、W8真实持续24/48h、W9 OS/backend/签名/服务/生产门保持各自未完成状态。
- 第二台AWS地址仍未实证；原live一台不算两台。未增加认证探测或扫描。
- 原一次claim已消费，不重放；本地原件保持，远端scope已在独立核对后精确清理（见§5），不批量删除测试证据或peer缓存。

## 4. 原件

新证据根：`.test-artifacts/closure-continuation-20270102/main/w4-gather/`。

关键文件：`integration.main.json`、`candidate-manifest-v5.main.json`、`source-and-build-entry-review-v5.faraday.json`、两目标 `BUILD_INFO.json`、`serial-build-receipt.main.json`、`actual-runtime-binding.main.json`、`bound-driver-manifest.main.json`、`bound-driver-source-review.faraday.json`、`actual-windows-once/offline-recovery.main.json`。运行时原件仍在精确scope `/private/tmp/aih-w4-windows-gather-551f5eda-d1f5-4c75-98e2-d259d1478536/`，其路径和SHA由恢复收据引用；不改写原result。

## 5. 后续实际交付与精确收尾

五源码及初版本文已通过 Main 安全FF落地至 `d281d0dd384676ba2665f497d9fb45295ff98f75`，`git push` 原session26579/cbced5 exit0，`ls-remote` 原session40226/6cb5f6 exit0、远端main exact同SHA。主索引仍空；原6个peer dirty及2个已知untracked文件逐字节保持。已审源码及本文以外没有带入。这不改变制品仍绑定资格源码 `f46daeda…` 的事实；后续本文补充提交亦不得重标制品来源。

本次远端scope已收尾：只读inventory原session7269/0e3ef3 exit0，确认恰3files、2空子目录、scope进程0；981B远端journal已完整保存到本地，SHA `4317661a51e4da5b30a8ac2040e6e9aba01f94ed2efd04c74523fbe0e3948856`。经过精确清理源码独审后，原session41909/a72ed4 exit0，删除3个已核SHA文件、2个空子目录及空root；原stdout确认 `scopeRemoved=true`。没有递归删除、扩大范围或重试。合计59,836,553B为已删除文件的apparent bytes，不声称Mac磁盘释放了该数值。stderr222B标准OpenSSH升级提示原样保留，不作生产安全通过。

清理只针对本次受保护Windows TEMP scope；本地原始result/claim/transport captures、失败、offline恢复、原冻driver及所有旧证据未改写/删除，worktree/branch亦未删除。v1清理命令因过长未执行，实际使用独审v2。原包装器exit1与所有全局未完成边界保持。新增收据 `actual-windows-once/scope-inventory.actual.main.json`、`actual-windows-once/cleanup-source-review.faraday.json`、`actual-windows-once/scope-cleanup.actual.main.json`、`push-and-ref.main.json`。
