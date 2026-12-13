# AIH 进程管理插件

展示 **aih 自己** 和 **aih 拉起的进程**，再把它们拉起的进程继续展开成可折叠的树；每行显示层级、PID、CPU、RSS 和运行时长。非 aih 进程只给出计数和少量 `ppid=1` 的疑似遗留候选，不混进 aih 树。非保护进程可以在确认后结束（连同后代）。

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
- 受保护标签：`当前会话`、`核心进程`、`终端附着`，这些行不显示结束按钮；
- 底部的「未归属候选」单独列出 `ppid=1` 的进程，仅供查看；
- 「刷新」重新扫描，不轮询。

保护规则：当前插件/aih-server/AI Home 父链、当前有终端附着的 tmux 会话、以及它们的后代都不能从 UI 结束；旧的、未附着的 tmux 根和遗留进程可以结束。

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
- 根节点下面一行 `↑ ...` 是根进程的父进程；`launchd 收养` 表示原父进程已经退出。
- 树按 RSS 从大到小排子节点，方便先看最重的。

## 未归属候选

树只包含 aih 根及其后代。下面这些进程 `ppid=1`，已经不在任何 aih 父链里，所以单独列出来：

```
未归属候选（不在 aih 树内，ppid=1）
  ○ opencode   46955    0.0%    63.3 MB  04-07:24:48
      /opt/homebrew/lib/node_modules/@opencode/cli/bin/opencode.exe serve --service
  说明：ppid=1 表示原父进程已退出，当前由 launchd 收养；仅凭进程表无法证明最初是谁启动的。
```

这条信息只能证明「现在没有 aih 父进程」，不能证明「从来没有被 aih 拉起过」。要追启动者，需要 launchd 日志、终端历史或对应程序的日志。

## 动作

| 动作 | 作用 |
|---|---|
| `tree` | aih 树（默认） |
| `list` | 同一批进程的扁平表 |
| `orphans` | 只看 `ppid=1` 的疑似遗留 |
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
