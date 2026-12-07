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

随后对该线程调用 `--codex-resume`，新进程在接受任何模型输入前退出 1。同一任务线程的官方协议回执显示，新进程在 `thread/resume` 时选回 `local` 环境。该版本的 AIH 要求显式空环境，因此拒绝继续。

### 从旧发行版的检查点续聊

同日另建 Mac 权威目录与 AWS 挂载。正式发行版 AIH 1.0.17-rc.1 在 `umask 077` 下，用同机 Codex #5 和 `gpt-6.2-sol` 新建持久线程 `01a24c9a-488d-77b3-9d9c-dffdf8782a55`，让模型记住随机串，收到 `SAVED` 后正常退出。此时才在 Mac 放入第二个随机串，写入 `next.txt`。

提交 `2514f57ab` 的候选使用相同 controller、账号、模型与挂载调用 `--codex-resume`。它核对先前已提交的完整历史和该挂载的唯一默认 `local` 环境，调用官方 `thread/settings/update` 清空环境，再通过 `thread/read` 验证同一线程的环境数组为 `[]` 且处于 idle。正式协议追加了一条设置回执。主机独立读取原生 rollout 作了如下核对。[恢复时的设置校验](../../internal/runtime/remoteworkspace/codex_resume_settings_linux.go)

| 检查点 | 原生字节数 | SHA-256 |
| --- | ---: | --- |
| 原发行版完成第一轮 | 120,163 | `3ebd7a2621b6555715badbd9446b924d756610f335215ae31a66ce41154b9220` |
| 候选完成环境回读，尚未发送第二轮 | 120,917 | `1e5b3488db1693f278381e4c4e43b8391eb565253ccba5c37cdb95ad29f51b07` |
| 完成第二轮 | 130,435 | `5f09f23de8ae5c2b28b0e6ee2b5ff91f9f45309099ddc086c898888ae5ce5b2c` |

新回执占 754 字节。旧前缀的每个字节仍与旧检查点相符。除时间戳外，新增的整行与同一线程上次已提交的设置回执逐字节相同。候选保留了转换前后的摘要和字节数。第二轮里，模型正确复述上轮随机串，又通过 `read_file` 取得新文件里的随机串。两个原生进程均退出 0，最终账本为两轮、`dirty=false`，与 0600 原生 rollout 的完整摘要一致。此次恢复覆盖正常退出后的新进程续聊。断电与网络中断尚待实机验收。

## 复核证据

原始回执位于 `.test-artifacts/r01-r18-r03-codex-native/`。账号与内核挂载见 `aws-codex-identity.json`、`aws-live-mount.json`。原版拒绝、官方 schema 和实际请求见 `aws-real-baseline.json`、`official-schema.json`、`mac-official-dynamic-wire.json`。权威文件、审批、命令退出和原生工具账目见 `mac-file-proof.json`、`mac-approval-pending.json`、`mac-command-exit.json`、`aws-first-clean-turn.json`。持久化和恢复限制见 `aws-persistent-initial-fence.json`、`aws-resume-fields.json`。

AWS 复核挂载已解除并清除任务候选程序和私有解包。Mac 已撤销本次登记，隔离 Server 和 Connector 均已停止。两端回执见 `aws-unmount-and-release.json` 和 `mac-cleanup.json`。

后续跨发行版恢复回执在同目录的 `f07/`，包括 `original-release-checkpoint.json`、`before-resumed-turn.json`、`aws-native-settings-prefix.json`、`aws-resumed-live-markers.json`、`aws-native-rollout.json` 和两端清理回执。两组历史分别属于各自新建的任务线程。

## 连续两次维护与 Mac 构建

AWS 的 Codex App Server 0.174.0 通过 `aih workspace native --harness codex` 在真实 Linux FUSE 上连续维护了 Mac 的 `labelbox`。任务项目原有 `main.c`、`format.c`、共享头文件和能构建 arm64 程序的 `Makefile`。AWS 原生 `account/read` 与当地已登记的 Codex #5 一致，线程使用 `gpt-6.2-sol`。工作区为 `wc-4e2b94fbd74ab44795`，两个进程使用同一内核挂载路径和同一线程 `01a24e48-4825-7830-8356-f94206628a75`。

每轮模型先读原文件，再用原文件的 SHA-256 修改两个模块和头文件。Mac 操作者核对了实际源码、待批准的作业 ID、工作目录 `release` 和命令 `bash -c 'make build'`，然后在原生控制终端输入一次 `APPROVE`。两轮的 `Makefile` 与基线逐字节一致。权威端各启动一个编译作业，实际命令均为 `cc -std=c11 -O2 -Wall -Wextra -Werror main.c format.c -o labelbox`，退出 0，stderr 为空。

| Mac 产物 | 文件与运行结果 | 产物 SHA-256 |
| --- | --- | --- |
| 原始 `labelbox` | 33,560 字节。`labelbox opal` 输出 `label=opal`。 | `b0f294017a39edaf989f727acbc060d4f11615425ac44917fd30261b48f4e514` |
| 首轮新增可选数量 | 原生 PID `3040746`，批准 `ap-8166ab103ef3f595b0`。33,560 字节。不带数量时保持原输出，带 `3` 时实际输出 `label=maple-e3e0b892 x3`。 | `2247a2ca23b38da87eb60396de2e75a90ca552e1e9621c859ff67a718c128abf` |
| 新进程续做 `--upper` | 原生 PID `3041788`，批准 `ap-53eab0569d64195c4a`。33,688 字节。同一输入加标志时输出 `label=MAPLE-FC0DE7B0 x3`，移除标志后输出 `label=maple-fc0de7b0 x3`。 | `7f84ab49e20f08378913b6557bd961511a2825f2a9123cf5ca41a8ae28deecc9` |

首轮模型回合正常完成。随后 `/exit` 时 Connector RPC 清理超时，外层返回 1。Mac 已收到成功的构建回执，AWS 核实首个原生 PID 已退出、挂载已解除、一轮检查点为 `dirty=false`。新进程用 `--codex-resume` 恢复后先回读同一线程的官方设置回执，再接受第二轮需求。第二轮正常退出 0。最终原生历史为 178,785 字节，首轮 149,731 字节前缀的 SHA-256 保持 `f4da687715f49c84923dd04f5380283e8b444caf80ab60852c6e6c4393c42a6c`。完整文件与最终两轮检查点的摘要同为 `51ada35be15d02d83fed1abff3180ee601649c36b073cd22640fe0faf5ebd389`。

另一个先期任务线程同时验证了两种审批入口。先从 Mac 的 `workspace approvals approve` 批准，随后在原生控制终端再次确认同一意图，产品返回 `approval_used`，Mac 实际作业数为 0，线程停在 0 个已完成回合。上表使用独立项目目录和新 controller，两次构建都经单次确认。

证据在 `.test-artifacts/r01-r18-r03-codex-native/maintenance/`。`phase1-pending.json`、`phase2-pending.json` 保存审批参数与实际源码差异，`phase1-mac-output.json`、`phase2-mac-output.json` 记录作业、产物和运行输出。`phase1-labelbox`、`phase2-labelbox` 是再次运行并核过摘要的 Mach-O 文件。`phase1-exit.json`、`before-second-turn.json`、`two-turn-prefix.json` 和两个控制台日志记录进程更换与完整历史。`external-and-native-decision/` 单独保留重复审批回执。Mac 已撤销本次登记并停止 Server 和 Connector，AWS 已解除挂载并移除专用程序和暂存目录。

## 原生退出时的挂载租约回执

首轮维护提交检查点时，原生控制器已确认命令和终端队列清空。退出路径在内核卸载后最多等待 10 秒，原版挂载客户端只给租约关闭 RPC 3 秒。原日志记录了客户端的 HTTP POST 超时，Mac 收到那次关闭请求的时刻未知。为复核这条路径，在另一私有工作区 `wc-00638c92e91bd00db6` 启动 AWS 原生 Codex，等 `codex>` 出现后退出。观测端在 Mac 返回同一工作区、同一租约的真实 `Closed:true` 后延迟发送回执。全程未发送模型提示，文件写入、命令与审批次数均为零。

| AWS 原生入口 | 对已确认回执附加的延迟 | 权威端依次返回的 `Closed` | 从操作到 CLI 退出 |
| --- | ---: | --- | --- |
| 已安装的 1.0.17-rc.1，`/exit` | 4.5 秒 | `true` | 3,015.8 ms，退出 1，保留 `Post …: context deadline exceeded` |
| 修复版 `48dd85aaa`，`/exit` | 4.5 秒 | `true` | 5,185.6 ms，退出 0 |
| 修复版，`/exit` | 11.5 秒 | `false → false → true` | 9,025.6 ms，退出 1，保留同一 HTTP 超时 |
| 已安装版 / 修复版，在空闲提示符发送 SIGTERM | 0 | 各 `true` | 697.8 / 647.5 ms，均退出 0 |

修复版给同一租约的全部关闭查询共用 9 秒。在超预算的一次中，Mac 从第一条关闭请求到权威端确认用时 1,419.2 ms，到实际尝试发出这份回执用时 12,920.8 ms。全部终端回执均核实内核挂载已解除。另一次外部 `fusermount3 -u` 与程序自己的卸载重叠，产生额外的挂载表错误。上表各次均从原生终端退出。两次启动阶段即遇到链路超时，另存原始结果。

逐请求时间、租约摘要、原始进程退出、构建与清理回执位于 `.test-artifacts/r01-r18-r03-codex-native/lease-retirement/` 的 `wire.jsonl`、`summary.json`、`idle-*.json`、`build.json` 和 `*-cleanup.json`。Mac 已撤销两个验收工作区并停止专用进程。AWS 已确认 11 个记录的进程全部退出并删除临时目录。两份构建产物重新运行和校验后，三个本轮 Mac 临时目录均已清理。
