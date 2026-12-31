# AIH 进程管理插件

展示 **aih 自己** 和 **aih 拉起的进程**，再把它们拉起的进程继续展开成可折叠的树；每行显示层级、PID、CPU、RSS 和运行时长。非 aih 进程只给出计数和少量引用 AIH 路径的未归属候选，不混进 aih 树。非保护进程可以在确认后结束（连同后代）。

这是一个同时贡献 `command@1` 与 `app.instances` 的 `process` 插件（Python 3），不需要改 AIH 核心，也不新增 Node 实现。

## 安装与启用

```bash
aih plugin install plugins/process-manager --accept-permissions
aih plugin enable aih.process-manager --accept-permissions
```

调用：

```bash
aih plugin call aih.process-manager.command --value-json '{"action":"tree"}'
```

`aih plugin call` 输出的是 JSON 信封（`value.text` 里是已经排好版的树）。要直接看树，用下面的独立渲染入口。

## WebUI 入口

插件同时贡献 `app.instances`。安装并启用后，在 WebUI：

**插件与资源 → AIH 能力插件 → 进程管理（分类：应用管理）→ 功能 → 管理实例**

这里的进程数包括 AIH 服务、启动器及其子进程，不是看台的 Provider 启动实例数。WebUI 请求 `tree` 时指定 `compact: true`，保留 `roots`、保护标记、摘要和未归属候选，不重复返回 `rows` 和 `text`。默认调用仍返回完整结果。

从 0.3.3 起，`nodeCountSource: "executable"` 表示 `nodeProcesses` 只统计树中系统识别为 `node` 或 `nodejs` 的进程（Windows 取进程映像名）。命令行提到 Node、原生 Codex / OpenCode 和 Go 的本地桥都不因此计入。进程已退出或系统拒绝读取时记入 `unidentifiedProcesses`，不猜测运行时。旧版插件的混合计数不能当成 Node.js 数量。

- 箭头折叠/展开；「展开全部」「折叠全部」一次控制整棵树；
- 列：进程 / 命令、PID、CPU、内存、运行、操作；
- 行尾「结束」：结束该进程及其全部后代，带二次确认；
- `管理器进程链`、`受保护`、`终端附着` 等标签只说明为什么不能结束进程，不代表服务类型。`Go · aih-server` 是 Go 服务，`Node.js · 插件宿主` 运行 JS 插件；
- 底部的「未归属候选」单独展示，不计入上方树内进程数，仅供查看；
- 「刷新」重新扫描，不轮询。

保护规则：当前插件/aih-server/AI Home 父链、当前有终端附着的 tmux 会话、以及它们的后代都不能从 UI 结束；树内未受保护的进程可在确认后结束。

## 直接渲染（推荐）

插件文件本身同时是可执行 CLI，不经过 `plugin call` 的 JSON 信封：

```bash
python3 plugins/process-manager/process_manager.py tree
python3 plugins/process-manager/process_manager.py list
python3 plugins/process-manager/process_manager.py orphans
python3 plugins/process-manager/process_manager.py inspect 58659
python3 plugins/process-manager/process_manager.py stop 58659 --yes
```

常用参数：

| 参数 | 说明 |
|---|---|
| `--json` | 输出完整结构化结果 |
| `--no-color` | 关闭 ANSI 颜色（管道输出默认无色） |
| `--no-orphans` | 树末尾不显示未归属候选 |
| `--sample-ms 300` | CPU 采样窗口；`0` 表示只用 `ps` 的进程生命周期均值 |
| `--max-depth 24` | 最大展开深度 |
| `--max-nodes 400` | 最多渲染节点数 |
| `--orphan-limit 8` | 未归属候选条数 |

也可以做 git 工作区别名：

```bash
alias aih-ps='python3 /Users/model/projects/feature/ai_home/plugins/process-manager/process_manager.py'
aih-ps tree
```

## 读法

```
● Go · aih-server       28341    3.2%   160.4 MB     04:04
  ↑ 由 AI Home 拉起 (pid 28338)
│  ├─ node · plugin-host 28345    0.0%    14.0 MB     04:04
│  └─ sing-box           29766    0.0%    34.1 MB     00:04
```

- 缩进就是拉起关系：父行是拉起者，子行是它拉起的进程。
- WebUI 和插件 RPC 默认直接使用 `ps pcpu`，不等待第二次采样。独立 CLI 默认采样 300ms；可用 `--sample-ms 0` 读取快照，或在 RPC 中显式传入 `sampleMs` 指定采样窗口。
- `RSS` 是常驻内存，单位自动换算；超过 512 MB 会标红。
- 根节点下面一行 `↑ ...` 是根进程的父进程；父 PID 为 1 也可能是系统直接启动的服务。
- 树按 RSS 从大到小排子节点，方便先看最重的。

## 未归属候选

从 0.3.4 起，只单列树外、`ppid=1` 且命令行包含 `.ai_home` 目录路径的进程。例如，网络工具引用了 `.ai_home/plugin-state/` 下的配置，但没有可追溯到 AIH 的父链。其他项目的 Node.js 服务、单独启动的 Codex / OpenCode 或仅在参数中提到工具名称的命令，不再凭名称出现在这里。

路径是线索，不是归属证明；`ppid=1` 不能证明原父进程已退出，也不能说明该进程可以清理。

## 动作

| 动作 | 作用 |
|---|---|
| `tree` | aih 树（默认） |
| `list` | 同一批进程的扁平表 |
| `orphans` | 只看符合上述条件的未归属候选 |
| `inspect <pid>` | 单进程详情、父链、直接子进程 |
| `stop <pid> --yes` | 结束进程及其后代（保护进程拒绝） |
| `describe` | 动作与边界说明 |

## 边界

- `tree` / `list` / `orphans` / `inspect` 只读；`stop` 只结束目标进程及其后代，不会做全机清理。
- 受保护目标会拒绝：当前会话父链、aih-server/AI Home/插件宿主、当前有终端附着的 tmux 会话，以及这些进程的后代。
- 不读取环境变量；命令行中的凭据按常见 flag 规则脱敏。
- 通过 `ps` / Windows CIM 观察进程表。按系统映像名识别运行时：macOS 用 `proc_pidpath`，Linux 只读 `/proc/<pid>/exe` 符号链接，Windows 用 CIM `Name`。命令行不可见的 Windows 进程只读，不提供结束操作。采样不持久化。
- `ppid` 会被 `launchd`/init 收养；父进程退出后就无法再从进程表恢复原始父子关系。
- 根进程判定基于 aih 的二进制路径、`~/.ai_home` 运行时路径、`aih-tmux-` 和 AI Home 应用路径；不把普通 `.../projects/.../ai_home` 仓库路径误判成 aih 进程。

## 0.3.5 托管只读迁移（Darwin，实际资格待验证）

托管 process 模式通过 `host.process.snapshot` 请求宿主提供当前有效用户的进程元数据和有界脱敏命令行。新清单显式申请 `processSnapshot: true`；新制品须通过已有信任/完整性链，权限变化须由真实用户确认，不能沿用 0.3.4 空权限的同意记录。命令行脱敏不保证移除任意秘密值。

托管 `tree/list/orphans/inspect`、实例 list/log/inspect 使用同一父调用绑定的只读快照；不得回退本地 ps、libproc、/proc、tmux 或 signal。`nodeCountSource: "ps.comm"` 是非原子的 OS comm 名观测，不是 executable attestation。托管行均 `canStop=false`，stop 明确返回未授权；旧文中的终止能力仅描述独立 CLI，不属于本托管读权限。

独立 CLI 仍单独运行原生代码，不可拿它证明宿主隔离或 broker 业务成功。Windows/Linux、受限 process control、bridge、生产 App Sandbox/helper 仍未迁移。本片源实现不代表编译、OS 或业务验收已完成。

宿主有界存储容量 8MiB、宿主预留 32MiB、collector 预留 128MiB；64MiB 仅原 `Cmd.Wait` 的 Maxrss 事后观测阈值，不是 live sampler 或硬峰值保证。超限/不支持/UNKNOWN 不伪造空成功，也不放宽权限或用 PID 观察代替原收取。

托管非零 `sampleMs` 保留同一父 invoke 最多两次快照。请求的 sleep 只安排第二次调用；CPU counter 差值除以宿主两次 metrics 查询**实际单调时钟观测窗口中点之差**，不是请求的 sleep。窗口从真实 `/bin/ps` Start 边界到原 stdout 读完，`observedAt` 对应 metrics 开始而非响应编码。`cpuSample` 暴露两窗口/实际间隔和 `atomic:false`；ps 枚举与 counter 精度均非原子，PID/ppid/image 一致也不是进程身份认证。缺失/变化的行或 counter 倒退不伪造零样本，保留显式 `cpuSource: ps.pcpu_lifetime_average` 与 `cpuSampleStatus: unknown_*`；正常近似样本标记 `host_observed_window_midpoints_approx`。默认 `sampleMs:0` 仍只用一次快照/生命周期均值，不消耗第二次查询。

原 collector 的 Wait/IO/close 未确认时，禁止进入下一原生查询阶段或发布成功快照。显式 Stop/Dispose 仅有界重收同一原 endpoint，串行 join 在飞收尾、不重复 Wait、不用新查询/PID补收；真正不可确认继续 UNKNOWN。已确认的非零/信号/报告失败保留为失败事实，不当成永久 owner 泄漏；全量原义务确认后全局容量只释放一次。
