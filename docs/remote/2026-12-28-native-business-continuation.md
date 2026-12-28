# 2026-12-28 原生业务续接：安全输入、原件增量与真实准入阻断

## 验收结论

这是指定 `AIH-remote-network-handoff-2026-12-06.md` 的增量记录，不是整份交接签收。原件仍只有 W1–W9；W2 保留历史限定通过，另外 8 包未完整闭环。没有新增测试用例，没有把构建、源码审查或目录准备改称模型业务验收。

## 1. 安全的一次性连接码输入已进入主线

提交 `7f82afb14413bdf4fe009d36686e866058a72adf` 仅包含：

- `cmd/aih/workspace.go`
- `cmd/aih/workspace_enrollment_input.go`

新增 `workspace connect --code-stdin`，复用现有 `boundedinput.Read`，以 15 秒/4096 字节限制读取调用方管道或文件；与非空 `--code` 值互斥，拒绝错误子命令，去除输入首尾空白后检查非空及可打印 ASCII，不回显输入，不改变原生命令审批策略。

独立源码审查为 `SOURCE_ONLY_PASS`。官方 Darwin CLI 构建及四次真实 CLI 边界调用已核对；这些不证明有效连接码已经完成真实 native enrollment 消费。随后从相同提交完成官方 Linux server/CLI 配套构建，未部署到远端。

经本次命令专用受管出口推送，远端 `main` 已核验包含该提交。自动选择及部分指定出口失败的原件保留；没有修改全局代理、Git 或 SSH 配置。提交前后共享索引保持为空，三件同伴源码的磁盘哈希保持不变；没有移除工作树。

证据：`.test-artifacts/w3-native-business-continuation-20261228/workspace-code-stdin/`，重点为 `source-review.gauss.json`、`real-cli-observations-review.gauss.json`、`commit-receipt.json`、`build-committed.json`、`linux-server-build.json`、`remote-main.stdout`。

## 2. Book 原任务：新的真实观察及第23批原件签收

16:23:26（UTC+8）新只读观察中，原 boot、supervisor743374、controller743376 和当时 batch24 的 PID/start 均匹配且 live；没有 `supervisor-final`。137076 行及 115/3000 是 handle 自报，不是数据库容量或批次完成证明。没有重启原任务、重放 producer、改锁或发送远端信号。

随后仅收取第23批五件原始文件。传输独审核对本次 parent75372 → runner75373 → 原 SSH 的真实 wait、双 EOF、封口和 claim 收尾；另由 Gauss 对原始 gzip 逐条核验，确认 3000 轮/21000 条事件，与先前65534个 exchange ID 无重合。该批从原 C 预置 generation3 继续至3003，不冒称全部参与者共用一条全局 generation 序列。

累计原件/日志已验至 **23 批、68534 轮、479738 条事件、68534 个唯一 exchange ID**。完整数据库容量、原 producer 最终退出及整个 W6 仍未签收。

证据：

- `.test-artifacts/w6-book-capacity-safe-parent-20261227/status-refresh-20261228-goal/result-independent-review.json`
- `.test-artifacts/w6-book-capacity-safe-parent-20261227/batch23-collection/transport-result-review.arendt.json`
- `.test-artifacts/w6-book-capacity-safe-parent-20261227/batch23-collection/result-semantic-review.gauss.json`
- `.test-artifacts/w6-book-capacity-safe-parent-20261227/accepted-original-batches-20261228-through23.json`

## 3. Mac native enrollment 实际失败，不是模型业务通过

私有 Mac profile 的只读 workspace list 实际返回成功，隔离 authority/state 目录的原生存储检查返回 `darwin/native-unix/apfs`。marker 只记录摘要，未把内容交给模型或写入提示。

此后 fresh Mac connector owner 实际启动一次 enrollment：原 enroll 子进程91437 已 wait1/reaped、双 EOF，stdout0B、stderr95B。输出按安全合同隐藏，不能依据字节数或 SHA 猜测错误原文。connector 从未启动；没有发生本次 OpenCode 模型业务。`RETAINED` 在该终态是失败材料保留标签，不是 owner 仍在运行；原工具 session99063 实际退出1。

新的只读诊断定位到 Book 32443 的 `aih-server` PID667080/start948754319，原 boot/UID匹配，所读环境未设置 `AIH_ENABLE_NATIVE_WORKSPACE`。仅导出这一布尔结果，不保留其他环境值。当前源码仅在该值精确为 `1` 时启用 native enrollment，因此这是当前目标的准入缺口；它不能复原旧95B错误，也不能替代旧请求的服务端审计。

不为绕过此门禁重放 enrollment，不修改/重启共享 Hub。后续须在独立审查下选择隔离 native-enabled Hub 或取得明确共享服务变更许可；所有原账号和同伴会话保持不变。

证据：`.test-artifacts/w3-native-business-continuation-20261228/mac-native-connector-v2/attempts/d6998292-0117-44de-b840-053c60a0932c/`、`mac-native-enrollment-diagnostic/`，以及 `.test-artifacts/w3-native-business-20261228-8417459d-e2f2-455f-963e-efdbed20dfbb/evidence/`。

## 4. 仍开放的业务与资源边界

私有 inference Gateway、限额客户端 key、owned tunnel 的目录或监听就绪仅是基础设施进展，不是推理成功。原始60秒初始监听回执不能被改时间或把非探测 status 冒称 fresh probe；任何续接都要保留原件、单独审查真实使用点验证，不降低门禁。

本轮未删除任何 `.test-artifacts/` 证据或缓存。9处约971.57MiB缓存仍只是条件候选；原始日志、失败回执、Book任务/锁/恢复数据及未批准移除的工作树继续保留。完整交接、W3、W6 均保持开放。
