# Linux FUSE 上的原生 Codex 工作区

2026 年 12 月 7 日，北京时间。R03 / F03 的一条真实组合已通过。AWS 的官方 Codex App Server 0.174.0 用已启用的 Codex #5 和 `gpt-6.2-sol` 读取 Mac 上的文件、创建和修正文件，并在一次明确审批后执行 `pwd`。最终写入的 46 字节、SHA-256 和命令工作目录均由 Mac 权威端独立确认。浏览器终端使用的 MCP 路径有单独的验收记录。[浏览器终端报告](2026-12-07-connector-agent-terminal.md)

## 账号与两端

| 项目 | 本轮实测 |
| --- | --- |
| AWS 账号 | 正式管理目录显示本机 Codex #5 `acct_f543b2bf61e6241b1f72` 已启用并带 OAuth 凭据。固定该 ref 的模型目录含 `gpt-6.2-sol`。同机官方 `account/read` 的登录身份与登记身份完全相等，回执仅保留匹配结果。账号沿用该机原有私有投影 |
| 运行端 | AWS Ubuntu ARM64，受管 Codex ELF 权限 0755，运行时 0.174.0。正常入口为 `aih workspace native --harness codex`，内核记录挂载类型 `fuse.aih-remotefs`，选项含 `rw,nosuid,nodev,noexec` |
| 权威端 | Mac 上独立的 Server、APFS 工作区和状态目录，使用 `workspace enroll --native`、`workspace connect --native --approval all` 登记。Workspace 为 `wc-d7c7d8f7cb28c34c86`，Connector 为 `cn-cc00bdb15c579a8f73`。会话经既有 SSH 的任务专用回环转发访问该 Server |
| 文件与账号范围 | 两次使用的文件均为本次新建。原生线程直接使用 AWS 已登录账号的 `openai` provider。Mac 上的协议诊断另用本机已授权的 Codex #43，只读本次新建的协议样本 |

## 原版与修复

AWS 上的 AIH 1.0.17-rc.1 建立了真实挂载和新线程。模型首次调用 `read_file` 时，适配器返回 `invalid, duplicate or unadmitted Codex tool call` 并以 1 退出。Mac 上的同版官方 App Server 实际发出字段 `supportedResultFormat: "structuredContent"`，并接受原有 `contentItems` 回执。模型随即返回仅存在于文件中的随机值。官方 0.174.0 schema 也将该字段声明为可选枚举。

提交 `8c37977ff` 在严格解码器中接收这一已声明值。原有的线程、轮次、工具身份、命名空间与重复调用检查继续生效。AWS 候选 CLI 的 SHA-256 为 `b97e1ba520a3c5cd28511318ccebc9c2edef0fd06fc44f915bb17cd5236aa7a7`。[原生适配器](../../internal/runtime/remoteworkspace/codex_linux.go)

## 模型回合与一次审批

1. 提示只给出 `seed.txt` 和输出文件名。模型取得 39 字节的 `seed.txt`，其中随机值未出现在提示里。第一次写入的 `native-result.txt` 恰为 `stored=` 加原文件的全部字节，含末尾换行。
2. 在新的私有持久线程中，模型首次把工具的序列化结果拼成了 16 字节的 `stored=undefined`。本轮结束前，它自行读回 `confirmed-result.txt`，以当前 SHA-256 调用 `replace_file` 修正。Mac 在修正前后分别采到了这两个文件状态。
3. 两个最终文件分别为 46 字节、单个结尾换行，Mac 独立计算的 SHA-256 均为 `d724388410030c475a5f404cb7ba965e1a1dbb45a7c01c6f6339f87b3b5954f3`，与原生工具回执一致。
4. `run_command` 请求 `bash -c pwd`、工作目录 `.`、超时 10 秒。Mac 此时列出的待审 ID 为 `ap-57bd5589c1794fe54f`。核对终端显示的同一命令后输入一次 `APPROVE`。权威端作业 `9bea807d-4dcc-48ef-9944-509d36493090` 退出 0，stderr 为空，stdout 为该 Mac 私有权威目录的绝对路径。

## 持久会话

AWS 登录 shell 的默认 `umask 002` 使第一次新建的原生 rollout 权限为 0664。文件写入成功后，AIH 按现有权限检查拒绝提交该线程检查点，并将其保留为 dirty。新建 controller 时使用任务进程的 `umask 077`，原生 rollout 权限为 0600。模型回合正常完成，`/exit` 退出 0。线程 `01a24c8c-88b7-7332-80c8-939ed7f52b12` 的 144,563 字节 rollout 与 AIH 的单轮检查点 SHA-256 一致，均为 `b936261e2e79b78be22bc8efe815f0a9652d1807e7b66899465ceaefee5b80bf`。

随后对该线程调用 `--codex-resume`，新进程在接受任何模型输入前退出 1。同一任务线程的官方协议回执显示，新进程在 `thread/resume` 时选回 `local` 环境。AIH 要求显式空环境，因此拒绝继续。此次跨进程恢复仍有缺口。

## 复核证据

原始回执位于 `.test-artifacts/r01-r18-r03-codex-native/`。账号与内核挂载见 `aws-codex-identity.json`、`aws-live-mount.json`。原版拒绝、官方 schema 和实际请求见 `aws-real-baseline.json`、`official-schema.json`、`mac-official-dynamic-wire.json`。权威文件、审批、命令退出和原生工具账目见 `mac-file-proof.json`、`mac-approval-pending.json`、`mac-command-exit.json`、`aws-first-clean-turn.json`。持久化和恢复限制见 `aws-persistent-initial-fence.json`、`aws-resume-fields.json`。

AWS 复核挂载已解除并清除任务候选程序和私有解包。Mac 已撤销本次登记，隔离 Server 和 Connector 均已停止。两端回执见 `aws-unmount-and-release.json` 和 `mac-cleanup.json`。
