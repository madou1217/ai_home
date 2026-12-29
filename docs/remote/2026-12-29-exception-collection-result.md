# 2026-12-29：原运行句柄异常收取结果与 W6 停止触发

## 结论

**本次 W3 保留运行链的原始工具句柄已全部收取；整份远程网络交接尚未闭环。** 本文是异常资源收取与停因定位检查点，不是正常业务、协议 lease、全 W3/W6 或生产验收。

原件 `/Users/model/Downloads/AIH-remote-network-handoff-2026-12-06.md` 的 SHA256 仍为 `ff2235642a2803a51cf8524bef94057b55912fda38ad2cba5f793fd5b4ac408b`。原件仅定义 W1–W9：W2 保留原包历史限定通过，另外 **8 包未完整闭环**；没有定义 W10–W12。不能把历史通过清零，也不能把限定通过升级成当前发布的全平台生产签收。

已下架的 `gpt-5.4` 不再用于新请求。前一检查点的当前模型实际预检只证明当次请求；本阶段未为目录探测、异常收尾或补证再次发起模型推理，历史负结果未被改写。

## 1. 最后保留的原 Hub 已异常退役并取得真实等待

基于新鲜的有界 OS 观察，Arendt 独立接受精确任务挂载为0、已知原生角色/任务候选及未决候选为空的任务级快照；没有声称全局进程或仅 FD 持有者全部不存在。此前无关进程 cwd 的 PermissionError 原失败记录仍保留，没有反复扩大扫描。

Arendt 的结论仅支持 main **另行记录异常退役许可**，不直接颁发执行许可。main 绑定独审、实际观察及原消费者终态，明确接受协议 lease ACK 仍 UNKNOWN、异常放弃而非正常 CLOSED；确认快照后没有启动新消费者或替换 owner。没有改写原源码、旧 launch 许可或消费过的票据。Laplace 提供的是原作者源码语义澄清，不冒称新的第三方源码 PASS。

随后仅调用一次原 Hub 的既有 FIFO 控制，nonce `bef5742a-7566-4030-a21a-d16f785156ec`。控制进程真实 exit0、原响应 `retire_requested=true`；并非凭此响应推断退出：main 再从原工具32154取得真实 **exit1**。

| 原资源/工具 | 原始等待与收取结果 | 保留的边界 |
|---|---|---|
| native76092 | 前阶段原前台 TTY 一次异常 ETX，原工具 exit1 | 可能产生 SIGINT；不是正常 Close 或命令成功 |
| Connector35170 | 前阶段原 FIFO 退役，connect exit130，原工具 exit1，已建句柄收取 | hold deadline 异常保留；不是正常成功 |
| Tunnel46777 | 原 SSH/observer wait0、双 EOF、close errors 空，原工具 exit0 | 前阶段 listener 移除快照不是业务验收 |
| Gateway4232 | 专用 task-key disable/readback，原 server wait0、双 EOF/close，原工具 exit0 | 不改共享9527；不是最终上游全归因 |
| Hub32154 | 本阶段原 Book server wait0、原 forwarding SSH wait1、原 owner wait1、外层原工具 exit1；各原管道 EOF/close、原 claim 释放均记录 | 本地 `FAILED_TERMINAL`；保留 `HOLD_DEADLINE_RETAINED` 和 `REMOTE_FAILED_TERMINAL`，不能改成正常 RETIRED/PASS |

Book server 的一次 SIGINT 由原 worker 对自持 **pidfd** 发送；没有按历史数字 PID 发信号。原 parent 的 `actual-wait-eof.json` / `parent-exit.json` 保留 owner wait1、双 EOF、关闭及空 parent errors，main 的外层原工具回执补足 upper wait，不伪造 parent 自证。

Arendt 后续对原 authority、控制与真实等待作离线独审，结论为 `PASS_EXCEPTION_HUB_PROCESS_COLLECTION_ONLY`；报告 `closure-20261229/hub-exception-result-review.arendt.json`，SHA256 `d88fafeedea7488213289b9c02432c1601f8090d477bf7343d6f8e6bcb2abd24`。仅异常进程收取通过，原失败终态不改。

**运行收取不等于秘密销毁：** Hub 退役源码没有持久化 key revoke/erase/profile-delete；这里只确认原 server 结束，不宣称私有凭据已抹除或所有副本消失。私有配置与原始证据仍受保护。正常 FUSE/managed lease ACK 仍 UNKNOWN，完整 W3 仍未通过。

证据：`.test-artifacts/w3-native-business-continuation-20261228/closure-20261229/` 中的 `os-quiescence-result-independent-review.arendt.json`、`hub-exception-retirement-permission.main.json`、`hub-exception-control-wait.main.json`、`original-hub-exception-wait.main.json`；及原 Hub outcome、原 parent 等待文件。前阶段失败和观察均不覆盖。

## 2. W6：原停止触发已定位，不是假装容量完成

新 UUID 的私有原件采集取得原 `live-handle.json`（115157B）及 `supervisor-final.json`（752B），原采集工具34410真实 exit0、原 SSH wait0、双 EOF、close errors 空。Gauss 离线交叉核验为 `PASS_STOPPED_ORIGINALS_ONLY`。

原 handle 的错误精确匹配冻结 controller 的 `native()` 第154行保护：**`Native operation exceeded180s`**。停止记录时间为 **2026-12-29 00:55:18 +08:00**。这是单次原生命令保护，不是外层采集 SSH 的超时，也不能证明数据库锁、资源耗尽或具体慢因。

未决引用为 `00479-a`、role a 的 `history-segment-authority-append`。异常路径会先清理自持 child，再跳过正常 native-result/pending-clear，因此 `pending/running` 残留本身不证明进程还活着；也不能恢复缺失的原 native wait。原 supervisor 记录 controller exit1/reaped、no remaining children；不以此伪造缺失的最外层 supervisor wait。

已独立签收仍止于 **26批：77534轮 / 542738事件 / 77534唯一逻辑 ID**。handle 的 batch30、173076行及代数属于原记录/历史快照，不据此接纳27–30批或宣称262144容量目标达标。原任务、锁与失败票据不重启、不重放；下一步只针对原引用日志作新许可的限定只读补证，元数据或源码 PASS 都不能替代日志或容量验收。

证据：`.test-artifacts/w6-book-stopped-originals-r2-20261229/result-independent-review.gauss.json` 及私有原件；此前旧64KiB采集失败、元数据诊断和实际原等待分别保留。

### 附加只读诊断的真实失败边界

新 metadata-only 请求 `151a7bc8-28ef-4827-b887-57f87404bf58` 的原工具8107实际 **exit1**。远端 SSH wait0、双 EOF；本机使用的系统 Python3.9.6 不支持 helper 所用的 `Path.stat(follow_symlinks=...)`，在原同 FD 封口阶段发生 TypeError。原 `output_seals={}`、`readonly_collection_complete=false` 和错误完整保留；没有重跑旧请求或修改已消费源码/票据。这是本地采集器解释器兼容问题，不是原 W6 命令超时根因。

Halley 对现存10304B capture仅作关闭后读取/哈希及严格JSON核对，结论 `ACCEPT_POST_CLOSE_METADATA_REFERENCE_ONLY`、**SAME-FD-SEAL NOT PROVEN**，不是正常 transport PASS。记录显示原 operation stdout/stderr 各0B、controller929155B/1970B；只能作明确带完整性缺口的元数据引用。下一单文件补证独立依据原 supervisor 已有1970B controller.stderr seal，不把此失败“修成绿”。证据：`.test-artifacts/w6-book-stop-log-metadata-20261229/`。

随后采用新请求 `19c0a5d9-f13b-4c17-977f-1b8d2f5dd547`，独审并另发单文件许可，使用本机实测 Python3.15.3；新 runner 在任何许可读取/消费/SSH之前检查 Python≥3.10。原采集工具62615真实exit0、原SSH wait0、双EOF、同FD封口及close errors空。实际私有导出的 `controller.stderr` 精确1970B、SHA256 `c2e9941fcef80accd33767025cd81f66e9c9bbb2c728af6c37684f11986ad7bc`，与此前原supervisor seal一致；没有重用或覆写tool8107失败。

Gauss 离线核验为 `PASS_CONTROLLER_STDERR_ORIGINAL_ONLY`：真实traceback经append/admin/native/wait_owned到固定controller.py:154的180秒guard，并由:13抛出RuntimeError。**只确认停止触发，不证明底层超时原因，不补造原native wait，不接纳27–30批或容量/全W6。** 证据：`.test-artifacts/w6-book-controller-stderr-original-20261229/result-independent-review.gauss.json`；私有原文不进本文或Git。

## 3. 分包真实欠账，不扩大或缩小原门禁

| 包 | 当前判定 | 尚需结清的原业务条件 |
|---|---|---|
| W1 | 部分完成 | Mac↔AWS 真 FUSE 的实际丢写响应后不重复，及原退出证据 |
| W2 | 历史限定通过 | 不冒称当前 release 重验或全平台生产放行 |
| W3 | 部分完成 | Claude/OpenCode 完整远程工具/命令/真实审批/回读/正常退役；本次文件层结果及异常收取不替代 |
| W4 | 部分完成 | 原定公网 direct、三节点/不同 NAT、fallback/resume 的完整证据 |
| W5 | 未闭环 | LAN 实际路径、撤销/断链 fail-closed、凭据保护和回收 |
| W6 | 未闭环 | AWS 同版32代互补、原停因后续与完整签收；不把 W7/W8 门禁倒灌成唯一条件 |
| W7 | 未闭环 | 联合设计/迁移、突破旧累计上限、完整认证历史、旧版拒绝/恢复及三节点产品接入 |
| W8 | 未闭环 | 同条件性能对照、完整指标、真实24/48小时及原故障矩阵 |
| W9 | 未闭环 | 固定发布安全、授权部署/回滚/恢复与条件清理 |

当前已观测连接目录只有 Mac、Windows、Book，没有 AWS 标签记录；未猜测历史地址/凭据。AWS 缺接入证据是明确的外部前置，不等于其他已完成成果不存在。

## 4. `.test-artifacts/`：仅条件候选，本次删除0文件

Curie 在2026-12-29的有界元数据盘点记录：89个直接子目录、4个直接文件，allocated 约 **7.145GiB**；这是一次空间快照，不是可删量或本次释放量。历史9处缓存叶子目前2处在、7处不在；删除者/时间未知，不把差额归功本次。

仍在的精确条件候选为 `.test-artifacts/network-review-1217/host/.npm/_cacache`（282345472B allocated）及 `.test-artifacts/network-review-1217/__pycache__`（24576B allocated），合计约269.3MiB。两者只具备原则上可再生的类别属性，原 owner 释放、引用/唯一离线来源、当前占用及精确删除范围尚未核准。**立即删除白名单为空，可删总量未建立。**

本次删除/移动0文件；未移除 worktree、原运行目录、凭据或并行会话源码。原失败、消费过的许可、日志、哈希、独审、原 wait/EOF/close 回执和迁移设计继续保留。全包尚未闭环，不执行“全部闭环后清理”。

盘点证据：`.test-artifacts/w3-native-business-continuation-20261228/closure-20261229/package-status-review.curie.json`。本阶段未新增测试用例、未部署、未修改产品代码；本文 scoped commit/push 属文档交付，不是业务或生产放行。
