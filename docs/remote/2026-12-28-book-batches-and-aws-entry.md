# 2026-12-28 Book已完成批次原件与AWS入口复核

本报告仅关闭本次原件验收和采集器异常收尾，不关闭完整W6/W7、262144容量或生产。没有重启Book生产器，没有重放旧票或删除证据。

## 1. 第5–18批原件已收取并独立验收

- 原Book operation：`6e5c2520-ae8b-4b37-a890-bb8cb0c2f9ba`；本次新收取request：`bb0d2ee1-f391-4675-9bf9-a7057b7b5bdf`。
- 读取范围固定为已完成batch0005–0018各五件原始文件，共70件；没有读取batch19、原DB、live-handle或生产器锁，也没有执行产品命令。
- 原wire **27,472,716B**，SHA256 `a72ea6e2abdee29d509cea6497698a4ea3a1fb68786f48199b49f99ab2219e39`；严格离线解码70件共**20,590,722B**，每件原始摘要均匹配。
- Gauss独审通过每批gzip单成员、CRC/ISIZE、逐行/总字节限制、7-event状态机、receipt/stdout、身份/时间/ordinal及ID一致性。新增 **42,000轮、294,000 events**；generation为 **12004–54003**，无缺口或重叠。
- 独立重读前四批并核跨批ID后，合计**18批、54,000轮、378,000 events、54,000个跨轮/跨批唯一exchange ID**。这不是数据库容量行数，也不证明原生生产器已经退出。

| 范围 | 已验轮数 | 已验events | 日志generation范围 |
|---|---:|---:|---|
| 原第1–4批 | 12,000 | 84,000 | 4–12003 |
| 本次第5–18批 | 42,000 | 294,000 | 12004–54003 |
| 合计 | **54,000** | **378,000** | **4–54003** |

Gauss结论为 `PASS_BATCHES05_18_DATA_AND_LOG_SEMANTICS_ONLY_WITH_OUTER_FAILURE_RETAINED`，SHA256 `5706948578c39e4a4b9346fa7c9ad31837b98df32b62f4d5138119a1c7fe18e2`。先备份旧`accepted-batch-log-progress.json`再更新原件索引；不把旧四批记录改写或清零。

## 2. 原外层exit1保留；本机异常收尾单独闭合

此次**不能写成“采集脚本全部成功”**：原SSH5367确实wait0、双EOF、stderr0；但原父observer5365等待runner5366得到**exit1/reaped**。

- 根因是本机采集器变量遮蔽：循环内`claim = batch.get('receipt_claim', {})`覆盖外层锁FD变量；最后`os.close(owned)`收到dict，报 `TypeError: 'dict' object cannot be interpreted as an integer`。旧源码SHA256 `a166a85e9525b6f8a5ea706b27efbb2fc3734f032b1d5425b25a60b975291b35`；旧源码审查和失败均保留。源码独审确实漏掉此跨作用域生命周期问题。
- 关闭前outcome中的`true`不能覆盖最终`local_claim_release_confirmed=false`、close错误及`final-return-blocked`。原件数据完整不等于外层收尾成功。
- 按新独立审查只做一次本机postflight：指定旧attempt的`owner.lock`身份前后一致，`LOCK_EX|LOCK_NB`一次取得、解锁与两个自有FD关闭均成功，errors为空；没有读取/写入锁内容、远端操作、信号或重试。
- Halley独审 `PASS_LOCAL_OWNER_RELEASE_POSTFLIGHT_ONLY`，SHA256 `5b8670eed5777a50854c7a03d7613c10b9d478d58a2b6b4e7fc87cbb7d53b938`。这只证明本次本机异常收尾，不把原close改判成功、原exit1改成0，也不保证未来无人再持锁。
- 最小防复发补丁仅把receipt局部变量改为`receipt_claim`并同步引用，保存为`claim-shadowing-prevention.patch`（SHA256 `2dd6d64aedfce252fb3a2efafda3ead944078b91bb8ce22cc7d43514ff8343c2`）。**未回写旧签审源码，未重跑已消费request**；下一新scope派生必须纳入该修复并重新审查。

本节证据目录：`.test-artifacts/w6-book-capacity-safe-parent-20261227/batches05-18-collection/`。原wire、70件解码、根因诊断、旧源码/许可/失败、postflight均保留。

## 3. AWS入口重新核验，仍未取得远端metadata

2026-12-28 **10:55:08 +08:00**本机管理GET均HTTP200：可见3条SSH配置（Local Mac、Windows、独立Linux），无AWS/EC2；37个proxy候选均来自pool，无受管SSH/AWS候选。`ssh -G aws`仍有原EC2 hostname/ubuntu/22配置；系统DNS返回保留/ULA映射地址。该结果只描述当前可见配置与解析，不证明AWS资源不存在或离线。

随后按新request `d3487c45-845a-4430-b3ed-d00fcfddface`、新源码审查及600秒许可，只对**原配置hostname、严格hostkey和固定identity**尝试一次metadata-only SSH，没有替换DNS、强制IP、代理绕过、扫描或全局配置修改。

- 原SSH17682实际wait **255**、双EOF；stdout **0B**、stderr **43B**。
- stderr原文：`Connection closed by 198.18.91.55 port 22`，保留原CRLF；SHA256 `65eba704945de1be23c501b1e2ac341c6e30d01c80a88f8f670faa3707e81a1f`。
- 父observer17673对runner17674实际wait **1/reaped**，errors为空；本机claim释放、close无错误，`final-return-blocked`保留。
- Laplace独审 `ACCEPTED_FAILED_READONLY_ATTEMPT_ONLY`，SHA256 `2f801854298673920fd172b8d00eac27e17498e35ea8ede15f39f379b02a207c`。

**没有AWS metadata，也没有AWS32代验收。** 不能由此判断实例停机、不存在、认证结果或是谁关闭连接；更不能将WSL/Book结果代替AWS。下一步需要恢复或提供合法可用的AWS入口，再作新准入，不循环重放本次请求。

本节证据目录：`.test-artifacts/w6-aws-entry-20261228/`、`.test-artifacts/w6-aws-readonly-20261228/`。

## 4. 未变的边界

- 最新已独审Book进程观察仍是10:43:20那次；本次历史批次收取不刷新其当前存活状态。handle自报108008行不当作容量签收。
- 原Book任务、自然三条测试消息的退役确认、有效24/48h窗口、AWS32及后续全局门禁均未被本次结果替代。
- 未新增测试用例、未改产品/同伴源码、未部署、未删除文件或工作树。完整handoff仍未完成，原9包中8包尚不能完整签收。
