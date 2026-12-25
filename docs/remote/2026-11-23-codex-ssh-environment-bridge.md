# Codex 的 SSH/远端环境接口调研：能否与 AIH ssh-hosts 双向同步

日期：2026-11-23（Asia/Shanghai）
状态：**仅调研，未实施**。以下每条结论都标注了证据等级（真机 / 二进制实证 / 官方文档 / 上游 issue）。

## 0. 结论先行

1. **Codex 确实有"远端环境"这一等公民，但它不是"SSH 主机管理"**。CLI/app-server 侧的环境是
   **exec-server 连接**（`program` 子进程 或 `url` WebSocket），没有 host/user/key/port 这套主机模型；
   "SSH 主机管理"只存在于 **Desktop 壳**（读 `~/.ssh/config`，状态落在 `.codex-global-state.json`）。
2. **AIH → Codex 同步：可行，且已有两条真机跑通的接法**（都比写 Desktop 私有状态干净）：
   - `program = "ssh"`：由 Codex 自己拉起 `ssh <host> codex exec-server --listen stdio`；
   - `url = ws://127.0.0.1:<port>`：AIH 建 SSH 本地转发，Codex 连本机回环端口。
3. **Codex → AIH 反向同步：只能读 Desktop 的私有状态，没有公开接口**。`~/.ssh/config` 是双方共同源头，
   可以从那里对齐；Desktop 的 `remote-projects` / `remote-connection-auto-connect-by-host-id` 是
   Electron 全局状态（未文档化、版本敏感、运行中会被内存状态覆写），上游明确有 issue 在要，
   官方至今**没有**提供 CLI/app-server 方法。
4. **app-server 的 `environment/add` 只对当前连接生效、不落盘**（真机验证：进程重启后
   `environment/status` 返回 `unknown environment id`）。因此"运行时注入"只能当辅助，持久化必须走
   `environments.toml`。

## 1. Codex 侧的三个不同概念（这是最容易搞混的地方）

| 概念 | 存储 | 是否有 host/user/key 模型 | 能否被外部程序化写入 |
| --- | --- | --- | --- |
| **CLI 远端执行环境** | `$CODEX_HOME/environments.toml` | 否（只有 exec-server 连接方式） | ✅ 纯 TOML，可写 |
| **app-server 运行时环境** | 内存（`environment/add`） | 否 | ✅ 但重启即失效 |
| **Desktop SSH 主机/远端项目** | `~/.ssh/config` + `~/.codex/.codex-global-state.json` | 是（主机别名 + 远端项目目录） | ⚠️ 私有状态，不受支持 |

## 2. `environments.toml` 的真实 schema（二进制实证）

从 `codex` 0.170.0 的解析报错逐字段探测得到（`unknown field ... expected one of`）：

```
EnvironmentsToml :
  default        = "<环境 id>"          # 默认环境；空串报 "default environment id cannot be empty"
  include_local  = <bool>              # 是否同时保留本机环境
  environments   = [EnvironmentToml]   # 注意是**数组表** [[environments]]，不是 map

EnvironmentToml (10 个字段) :
  id                    = "<环境 id>"           # 必填
  skills                = { required = [...] }  # 可选
  url                   = "ws://host:port"      # 二选一：WebSocket exec-server
  auth_bearer_token     = "<token>"             # url 模式的可选 bearer
  program               = "<可执行文件>"         # 二选一：spawn 一个 stdio exec-server
  args                  = ["..."]
  env                   = { ... }
  cwd                   = "<路径>"
  connect_timeout_sec   = <int>   # 仅 url 模式允许；与 program 同用会报 "connect_timeout_sec requires url"
  initialize_timeout_sec= <int>
```

要点：
- 顶层 `default = ""` 会直接拒载（`default environment id cannot be empty`）。
- `[environments.box1]` 的 table 写法是错的，会报 `invalid type: map, expected a sequence`。
- 未知字段在 **app-server 启动时**报错退出，`exec-server --strict-config` 反而不报（实测）。

## 3. 真机证据（本机 macOS 26.7.2 → AWS Ubuntu，SSH 别名 `aws`）

### 3.1 接法 A：`program = "ssh"`（Codex 自己拉 ssh）

```toml
default = "awsbox"

[[environments]]
id = "awsbox"
program = "ssh"
args = ["-o","BatchMode=yes","-T","aws","codex","exec-server","--listen","stdio"]
initialize_timeout_sec = 30
```

- `environment/info` → `{"shell":{"name":"bash","path":"/bin/bash"},"cwd":"file:///home/ubuntu"}`
- 完整模型回合（aih 网关 + `gpt-6.2-sol`）：模型调用 shell 工具 → `commandExecution`
  `aggregatedOutput="ip-172-31-36-89\n"`，`exitCode=0`，最终答复同值。**远端执行闭环成立**。
- 顺带证实：`codex exec`（非 app-server）也读 `environments.toml` 的 `default`，同样在远端跑出
  `ip-172-31-36-89`。其中一次 `unified exec` 报 `-32603 No such file or directory` 后自动回退
  `/bin/bash -c` 成功——远端首次启动的 shell 快照问题，不影响结论。

### 3.2 接法 B：`url = ws://127.0.0.1:<port>`（AIH 建转发，Codex 连回环）

远端：`codex exec-server --listen ws://127.0.0.1:7788`（需 `setsid nohup ... </dev/null` 才能脱离 ssh 会话存活）；
本机：`ssh -f -N -L 17788:127.0.0.1:7788 aws`。

```toml
[[environments]]
id = "awsbox"
url = "ws://127.0.0.1:17788"
connect_timeout_sec = 15
initialize_timeout_sec = 30
```

- `environment/status` → `pending` → `ready`；`environment/info` 同上。
- 完整模型回合：shell 工具执行 `hostname; cat /etc/hostname` → `ip-172-31-36-89`，最终答复一致。
- 未启动 ws 服务时，状态明确为 `disconnected` + 具体原因
  （`failed to connect to exec-server websocket ... Connection refused`），失败可观测。

### 3.3 exec-server 协议要点（若 AIH 自建代理时需要）

stdio 上是 JSON-RPC：`initialize{clientName,clientVersion}` → 通知 `initialized` →
`process/start{processId,argv,cwd(file://),env,tty}` → `process/read{processId}`。
`initialized` **必须是通知**，作为 request 会得到 `exec-server stub does not implement 'initialized' yet`。
输出以 base64 分块，`process/exited` 带 exitCode。

### 3.4 `environment/add` 不持久（真机）

`environment/add{environmentId,execServerUrl}` 返回 `{}`，随后 `environment/status` 为 `ready`；
**同一 CODEX_HOME 重启 app-server 后** 变为 `unknown environment id`；目录内也没有任何环境配置文件。
→ 运行时注入只能当"本次会话内临时挂载"。

## 4. Desktop 壳的 SSH 主机管理（用于反向同步判断）

官方文档（learn.chatgpt.com → `codex-manual.md` §"Connect to an SSH host"）：

- 主机来源是 **`~/.ssh/config` 里的具体 Host 别名**，"resolves them with OpenSSH, and ignores pattern-only hosts"；
- 远端会通过 SSH 启动 **远端 Codex app-server**，要求远端 `codex` 在该用户登录 shell 的 `PATH` 上；
- 深链：`codex://settings/connections/ssh`、`codex://settings/connections/ssh/add?name=<别名>`
  （**唯一官方文档化的程序化入口**，且别名必须已存在于 `~/.ssh/config`）。

持久化状态（上游 issue #21554 与 #59931 实证，本机 `.codex-global-state.json` 未启用远端项目故无这些键）：

- `remote-connection-auto-connect-by-host-id`
- `remote-projects`、`project-order`、`active-remote-project-id`、`selected-remote-host-id`
- `electron-persisted-atom-state.agent-mode-by-host-id`

本机现状（只读，未改动）：`.codex-global-state.json` 只有 `local-projects`（ai_home）与
`app-server-projects-migration-by-host: {"local:/Users/model/.codex": ...}`，**没有 remote-\*** 键；
`~/.codex/state_5.sqlite` 的 `projects` 只有 ai_home；`codex-dev.db` 的
`local_thread_catalog_hosts` 只有 `local` 与 `chatgpt:...`，无 `ssh` 行。
→ 这台机器的 Codex 目前没有任何 SSH 主机登记，反向同步没有现成数据可读。

上游对这块的态度（均未关闭）：#21554 要求"支持的方式从自动化注册 SSH 远端项目"（现只能 best-effort
写 global-state，且 App 运行中会被覆写）；#41401 要求文档化"App 到底读哪些文件、哪些稳定"，
跟进评论确认：托管配置（`requirements.toml` / `managed_config.toml`）**没有**声明 SSH 连接的键，
只有 `[[remote_sandbox_config]]` 按 hostname 选 sandbox。

## 5. 与 AIH ssh-hosts 的事实对照

AIH 侧（`app_kv: ssh_connections`，本机 4 条）：

```
{id, label, host, user, port, authType(agent|key|key-file|password),
 identityFile, privateKey, password, egressConnectionId, reverseTunnel, proxyEnabled, createdAt}
```

- 认证方式比 OpenSSH config 更宽：`password` 需要 askpass（AIH 已有：
  私钥落 `run/ssh-remote/<key>.key` 0600，密码走 `SSH_ASKPASS` + `SSH_ASKPASS_REQUIRE=force`，密码只进环境变量）。
- 有跳板链（`Connection.Jump`，最多 5 跳）、出口绑定（`egressConnectionId`）、反向隧道（`reverseTunnel`）。
  → 这些**无法用一行 `Host` 块表达**（跳板可 `ProxyJump`，出口/反向隧道不行）。
- 已有可复用的通道建设能力：`sshremote.Client.DialTCP`（direct-tcpip，不执行远端命令）、
  `sshremote` 反向隧道、`runtime/sshtunnel` 守护（断线退避重建 + 30s 探活）、
  `proxytransport`（把 remote loopback 变成本机 loopback）。

**关键结论：AIH 的 SSH 事实模型比 Codex 的远端环境模型信息量更大**（认证/跳板/出口/隧道 vs 只有"怎么连 exec-server"）。
所以同步不能是"逐字段映射"，只能是"在 Codex 侧的两种连接原语里挑一个落地"。

## 6. 落地方案与实现状态

### 6.1 AIH → Codex：生成 `environments.toml`（**已实现**：`internal/runtime/codexenvironments`）

实现要点（每条都由真机验证支撑）：

- **只写受管块**：`# >>> aih managed environments` 之间由 AIH 全权维护，块外用户内容原样保留；
  合并幂等，重复同步不产生 diff。
- **顶层键是封闭集合**：Codex 遇到 `default` / `include_local` / `environments` 之外的任何顶层键
  都会拒载整份文件（实测报 `unknown field`）。因此合并时会剥离并**上报** `DroppedRootKeys`，
  而不是把用户的非法内容带进去一起崩掉。
- **每条连接 → `program = "ssh"` + 显式参数**：`-T -o BatchMode=yes -o ConnectTimeout=12`，
  非 22 端口用 `-p`，身份文件用 `-i … -o IdentitiesOnly=yes`，跳板用 `-o ProxyJump=…`。
  目标串必须带 `user@host`：只写 host 会退化成当前用户（实测 `Permission denied (publickey)`）。
- **探测必须复刻 Codex 的调用方式**：Codex 直接 spawn `ssh <target> codex exec-server`（非登录 shell）。
  用 `sh -lc` 探测会得到假结论——本机登录 shell 的 PATH 有 `~/.local/bin/codex`，
  而 Codex 拿不到。修正为裸 `command -v codex` 后，探测结果与真实连接结果一致。
- **不静默丢弃**：不可用的连接不写入，改为返回稳定原因码
  （`codex_environment_unreachable` / `codex_environment_remote_codex_missing` /
  `codex_environment_unsupported_auth` / `codex_environment_invalid_connection`），
  由调用方原样透出。`password` 认证明确拒绝（需要 askpass 临时凭据，Codex 无法复用）。
- `url` 模式（AIH 建 `DialTCP` 本地监听 → `ws://127.0.0.1:<port>`）同样真机验证可用，
  适合后续承接"反向隧道/出口绑定"这类 expr 不出来的连接。
- 远端前置条件要显式校验：远端 `codex` 在登录 shell `PATH` 内（可用 AIH 已有 `sshhost.Probe` 探）。
- 命名与 UI：环境 id 稳定为 `aih-<connectionId>`，这样重复生成幂等；删除连接时删对应条目。
- **准入闸门（默认不导出）**：只有连接记录带 `codexEnvironment: true`（WebUI「作为 Codex 执行环境」开关）时才会写入
  `environments.toml`。原因不是性能，而是 Codex 的会话语义：只要声明了任何远端环境，**每个会话都会同时选中
  「远端 + 本机」多环境**（实测：`include_local = true` 时即使不写 `default`，`thread/start` 仍返回 2 个
  environment），而 TUI 的文件预览只接受恰好一个本机工作区（`tui/src/app_server_session/fs.rs` 的
  `local_preview_workspace` 用 `match envs { [only] => … }`），多环境时点击链接直接报
  `File previews require a workspace on the app-server host`。因此「有 SSH 连接」不等于「要在远端跑 Codex」，
  未勾选时 `environments.toml` 只留 `include_local = true`，会话保持单一本机环境，预览可用。

### 6.2 AIH → Desktop：只在用户明确要 Desktop 场景时做

- 先读 `~/.ssh/config`，对 AIH 连接生成**受管块**（标记注释包裹，`Host aih-<label>` + `HostName/User/Port/IdentityFile`，
  跳板写 `ProxyJump`），再触发深链 `codex://settings/connections/ssh/add?name=aih-<label>`。
- 明确写不进去的情况：`password` 认证、`egressConnectionId`、`reverseTunnel` —— 必须显式告知用户"这条在 Desktop 里连不了/会绕开出口"，
  不能静默降级（符合仓库的"禁止静默失败"原则）。
- 不要直接写 `.codex-global-state.json`：App 运行中会被内存覆盖，且属于未文档化的私有格式。
  （写入必须"先退出 App → 写 → 再启动"；实现在 §9 有真机验证，但仍不建议作为默认路径。）

### 6.4 实测后的修正：Desktop 侧的真实连接契约（见 §9）

真机验证推翻了三条早期假设，落地必须按实测来：

1. **ssh config 里的别名不会自动变成连接**。`loadRemoteConnections()` 只从已保存的
   `codex-managed-remote-connections` 出发；`eeu(~/.ssh/config)` 的结果只用于
   "已有 remote-projects 时补回连接"和设置页Discover，不进连接列表。
2. **深链 `?name=` 只打开表单**，不会直接建连接（实测路由到达、状态文件无新增条目）。
3. **连接必须先有一条 remote project 才能真正连上**；且远端 codex 必须有**已配置的认证**
   （`authMethod != null`），否则停在 `login-required`。OAuth **不是**必需的，见 §9.5。

### 6.3 Codex → AIH：只做"导入"，不做"双向同步"

- 可读且稳定的只有 **`~/.ssh/config`**（双方共同源头）→ 提供"从 ssh config 导入为 AIH 连接"
  （已有连接按 host+port+user 去重）。
- Desktop 的 `remote-projects` 只在用户明确要求时**一次性读取**（识别远端项目目录 → 建档为 AIH ssh_workspaces），
  并明确标注"非官方状态格式，版本变化后可能读不到"。

## 7. 未验证 / 风险清单

- Desktop 的 **remote-project 注册**未跑通（`remote-projects` 仍是 null）：连接本身已 `connected`，
  但要新建远端项目、跑任务还需要 UI 侧动作；其状态格式同属未文档化私有格式，需下一步验证。
- `environments.toml` 属于未文档化接口（官方文档只有 `environment/info` 这一个实验性方法），
  字段可能随版本变化 → 需要做"版本探测 + 解析失败不阻断 CLI 启动"的降级。
- `url` 模式要求远端常驻 `exec-server`，AIH 需要负责其生命周期（复用 `sshtunnel` 的退避/探活思路）。
- exec-server 的 `stdout` 首次 unified-exec 失败（`-32603`）说明远端 shell 快照有冷启动问题，实施时要做重试。
- 反向同步读 Desktop 状态在 Codex 更新后可能失效，必须做成"只读探测 + 读不到就明说"。

## 8. 附：本次验证用到的命令（可复现）

```bash
# 二进制实证 schema（故意写错字段看 expected one of）
CODEX_HOME=$(mktemp -d); printf 'default = "b"\n[[environments]]\nid = "b"\nprogram = "/bin/cat"\nbogus = 1\n' \
  > $CODEX_HOME/environments.toml; codex app-server < /dev/null   # → unknown field `bogus`, expected one of ...

# 远端 exec-server 直连验证
ssh aws 'codex --version'                                        # codex-cli 0.171.0
ssh -o BatchMode=yes -T aws codex exec-server --listen stdio     # 初始化后 process/start 返回 AIH_EXEC_OK
```

## 9. Desktop 壳真机验证（2026-11-24）

### 9.1 安装路径（走 AIH 自己的 WebUI，不是手工 brew）

`/v1/management/webui/toolkit/apps` 里 `codex-desktop`（type=desktop）未安装；计划接口
`POST .../toolkit/apps/plan` 返回 `brew install --cask chatgpt`。

实测踩到两个坑：
- 任务队列在内存里，**服务重启后 job 记录丢失**（查询 404 `job_not_found`），要重新发起；
- cask 记录存在但 `/Applications/ChatGPT.app` 已被删除 → brew 报
  `It seems the App source '/Applications/ChatGPT.app' is not there`。先
  `brew uninstall --cask --force chatgpt` 再装即可，之后 WebUI 正确显示
  `installed: true, version 26.1117.41037`。

### 9.2 状态文件与键名（从 app.asar 解包实证）

主进程 `.vite/build/early-bootstrap*.js`，状态文件 `~/.codex/.codex-global-state.json`：

| 键 | 含义 |
| --- | --- |
| `codex-managed-remote-connections` | 连接列表（**唯一**的连接来源） |
| `remote-projects` | 远端项目（hostId + 目录），连接恢复以它为前提 |
| `remote-connection-auto-connect-by-host-id` | 按 hostId 的自动连接开关 |
| `selected-remote-host-id` / `active-remote-project-id` / `project-order` | 选择与排序 |

连接对象两种形态：

```js
// source=discovered —— 引用 ~/.ssh/config 别名
{hostId:"remote-ssh-discovered:<encodeURIComponent(alias)>", displayName, source:"discovered",
 alias:"aws", hostname:null, sshPort:null, identity:null}
// source=codex-managed —— 直接 host/port/identity
{hostId:"remote-ssh-codex-managed:<uuid>", displayName, source:"codex-managed",
 alias:null, hostname:"host", sshPort:22, identity:"~/.ssh/id_x"}
```

hostId 生成：`remote-ssh-discovered:` + `encodeURIComponent(alias)`（实测 `aws` → `remote-ssh-discovered:aws`）。

别名发现算法（`eeu`/`eeh`，已按源码复刻并跑真实配置）：
- 入口固定 `~/.ssh/config`；支持 `Include` 递归（相对路径按入口所在目录解析，支持 glob）；
- 每个 `Host` **只取第一个别名**；跳过含 `!*?[]` 的通配别名；过滤 `colima`；
- 随后对每个别名执行 `ssh -G -F <config> <alias>` 解析真实 hostname/port/identity，
  hostname 为 `github.com` 的直接排除。
- 用本机真实配置复刻结果：收集 `["colima","aws","github.com"]` → 过滤后 `["aws"]`。

### 9.3 实测结论（关键）

写入 `codex-managed-remote-connections`（`aws`，discovered 形态）+ 自动连接开关，
**退出 App 后写入再启动**，App 日志确认：

```
load_completed savedRemoteConnectionCount=1
ssh_websocket_v0.shell_env_load_completed sshAlias=aws sshAttempted=true
  sshHost=ec2-16-178-55-97.ap-southeast-2.compute.amazonaws.com sshPort=22 status=loaded
remote_connections.connection_state_changed hostId=remote-ssh-discovered:aws state=error
  error={"code":"login-required"}
```

即：**AIH 的连接事实可以被 Desktop 直接消费**，解析别名、起远端 app-server 都成功；
唯一关卡是桌面端与远端的 ChatGPT 账号登录。远端 app-server 报
`appServerVersion=0.171.0-alpha.13`（AWS 上装的就是 0.171.0）。

另有三条与预期不同的行为，落地时必须处理：
1. `refresh_completed discoveredConnectionCount=0`：ssh config 别名**不会**自动进连接列表，
   `loadRemoteConnections()` 只从已保存连接出发。
2. 深链 `codex://settings/connections/ssh/add?name=aws` 只把界面路由到
   `/settings/connections/ssh/add?name=aws`（日志 `ownerRoutePath` 证实），**不落连接**。
3. 没有 `remote-projects` 时 `remote_project_connection_restore_skipped reason=no_remote_projects`。

### 9.4 逆向得到的 App 内部错误码分类（用于把失败原因如实透出）

`remote-codex-not-found` / `login-required` / `update-required` / `restart-required` /
`connection-failed`。AIH 若接管这块 UI，应按这套分类映射，而不是笼统报"连接失败"。

### 9.5 `login-required` 的真实根因：**不是 OAuth**（实测纠正）

早先据此结论写成"必须登录 ChatGPT OAuth 账号"是错的。`app-server-host.js` 里的判定只有一句：

```js
async getPostInitializeConnectionState() {
  if (!this.options.ensureAuth) return {state:"connected", error:null};
  let e = await this.requestAuthStatus(false, false);
  return e?.authMethod == null && (e?.requiresOpenaiAuth ?? true)
    ? {state:"error", error:{code:"login-required"}}   // iQ
    : {state:"connected", error:null};
}
```

即：**只要远端 app-server 报 `authMethod != null` 就连上**；`requiresOpenaiAuth` 只是第二条件，
且缺省值是 `true`（所以"什么都没配"才落到 error）。真机对照：

| 远端 aws 的状态 | `getAuthStatus` 返回 | 桌面端结果 |
| --- | --- | --- |
| 无 auth.json | `authMethod:null, requiresOpenaiAuth:true` | `state=error, code=login-required` |
| 自定义 provider + 环境变量 key | `authMethod:null, requiresOpenaiAuth:**false**` | 判定通过（第一条件 false） |
| `codex login --with-api-key`（**非 OAuth**） | `authMethod:**"apikey"`** | 判定通过，`state=connected` |

最终实测（API key 登录后重启桌面端）：

```
[AppServerConnection] Starting app-server connection hostId=remote-ssh-discovered:aws transport=websocket
[AppServerConnection] Transport start success connectionId=2
[AppServerConnection] Current reported app-server version: currentVersion=0.171.0
[AppServerConnection] state_changed cause=post_initialize_connection_state
  next=connected connectionError=null
remote_connections.connection_state_changed hostId=remote-ssh-discovered:aws
  state=connected appServerVersion=0.171.0 error=null
```

**结论：桌面端远程连 codex 只需远端有任意可用认证（API key 即可），不需要 ChatGPT OAuth。**
这也解释了为什么 `codex login --with-api-key` 是存在的：它就是给无人值守/远程场景用的。

（注：`codex login --with-api-key` 存的是 `auth_mode: apikey`；登录后远端 models 刷新仍会打
`chatgpt.com/backend-api` 并 401，那是模型目录刷新，不影响连接与执行——用自定义 provider 即可避开。）



## 10. 校验方法：`--print-startup-config` 不是充分条件

`codex app-server --print-startup-config` 只校验**能不能解析**，不校验**语义约束**。
实测：`program` 与 `connect_timeout_sec` 同写时它照样输出 `appServerVersion`，
只有 app-server 真正启动才报：

```
Error: exec-server protocol error: environment `x` connect_timeout_sec requires url
```

因此凡是验证 environments.toml 的改动，一律用真实启动（喂空 stdin 即可）判定，
不用 `--print-startup-config`。这一条曾让我误以为「program + connect_timeout_sec 合法」。

## 11. 实现完成度（2026-11-24）

| 能力 | 状态 | 证据 |
| --- | --- | --- |
| 生成受管块并保留用户内容 | 已实现 | 10 类边界用例，含表在首/尾、缩进表体、id 冲突、CRLF、重复根键 |
| 合并幂等 | 已实现 | 二次合并字节相同 |
| 顶层键封闭集合 | 已实现 | 非法键被剥离并上报 `DroppedRootKeys` |
| `default` 指向真实条目 | 已实现 | 悬空值回退；`DefaultKept` 只报真正保留的 |
| program 模式（ssh 直连） | 已实现 | AWS `bash`、Windows `powershell` 均 `environment/info` 成功 |
| 探测可执行文件真的能跑 | 已实现 | Windows 上跳过不兼容 exe，选中 pnpm shim |
| url 模式渲染 | 已实现 | 生成的 `url` + `connect_timeout_sec` 通过真实启动 |
| 探测结果缓存 | 已实现 | 冷启动 5.5s、热启动 0.34s |
| 反向隧道连接 | 正常渲染 | 隧道只把远端端口转发回 AIH，与 Codex 直连正交 |
| 密码认证连接 | 转 url 模式 | 由常驻宿主用凭据本体拨号；program 模式仍拒绝 |
| 出口绑定（egress）多跳（各跳都用 agent） | 展开为 ProxyJump 列表 | 渲染已修正为合法形式；未真机验 3 跳 |
| 跳板需专用私钥 / 密码认证 | 自动转 url 模式 | 见 §13 |
| url 模式通道宿主 | 已实现 | 真机完整回合跑通；由 aih-server 常驻维持 |
| 通道宿主常驻监督 | 已实现 | 3s 周期对账；Apply 收缩、退避重建、状态可观测 |
| Desktop `remote-projects` | 未做 | 见 §6.4，需要先解决账号作用域 |

### 11.1 已知缺口

- **url 宿主已接进 aih-server**：`startBackgroundDaemons` 启动 `HostSupervisor`，
  `StartURLHostDaemon` 每 3s 把宿主集合与 `ssh_connections` 对齐；CLI 只写端口
  确实在监听的 url 条目。新增连接最迟下一轮生效。
- **同步必须同步执行**：最初放在后台 goroutine 里，实测 CLI 一两秒就退出、任务被杀，
  文件永远写不出来。现在靠"探测结果缓存 + 有界预算"解决启动耗时，而不是靠异步。
- **多跳（egress 链）只做了 ProxyJump 字符串拼接**，没有真机验证过 3 段以上链路。
- **Windows 上 Codex 的默认 shell 是 powershell**：`exec-server` 能起来，但
  `process/start` 里的 `sh` 脚本假设在 Windows 上不成立；走 Windows 环境时应让
  模型用 PowerShell 语法，或由 AIH 显式传 `cwd`/shell。

## 12. Desktop 远端项目：契约与真机验证（2026-11-24）

§6.4 说过「连接通了但 remote-projects 还是 null」。现已把这块逆向清楚并真机验证。

### 12.1 精确 schema（源码实证：`app.asar` 的 zod 定义 `eD1` / `eD2`）

```js
// createRemote 入参
{appearance: <obj|null>, hostId: string, label: string, remotePath: string, reuseExisting?: boolean}
// 落盘对象（createRemote 内部构造）
{id: string, hostId: string, remotePath: string, label: string}
```

ID 生成：`id = String(randomUUID())`（`Np8` 是恒等函数）。
`remotePath` 经 `GGi→oY` 归一：trim、`/` 折叠、去掉尾部 `/`。
`label` 为空时取路径的 posix basename。

### 12.2 写入必须同时维护的键

| 键 | 必需性 | 说明 |
| --- | --- | --- |
| `remote-projects` | 必需 | 项目数组，顺序即展示顺序 |
| `project-order` | 必需 | `createRemote` 会把新 id 插到最前 |
| `remote-connection-auto-connect-by-host-id` | 建议 | 否则重连要靠手点 |
| `codex-managed-remote-connections` | 必需 | 连接本体，`hostId` 必须与项目一致 |
| `remote-project-connection-backfill-completed` | 建议 | 置 true 后不再走回填补齐 |
| `selected-remote-host-id` / `active-remote-project-id` | 可选 | 只是当前选中态 |

### 12.3 真机验证（App 26.1117.41037，macOS）

退出 App → 写入 `remote-projects` 一条（`hostId=remote-ssh-discovered:aws`，
`remotePath=/home/ubuntu`）→ 重启。日志：

```
remote_project_connection_restore_completed discoveredAliasCount=2
  remoteProjectCount=1 restoredConnectionCount=0 savedRemoteConnectionCountAfter=1
AppServerConnection Transport start success hostId=remote-ssh-discovered:aws
app_server_connection.state_changed cause=post_initialize_connection_state next=connected
```

`remoteProjectCount=1` 说明项目被接受，连接随项目自动建立并达到 `connected`。

### 12.4 仍然存在的限制

- **账号作用域**：状态键有 `:signed-out` / `electron-owner-value:<key>:<scope>` 变体。
  本次是在未登录状态下写入并生效的；登录后是否沿用同一份 `remote-projects` 未验证。
  因此 AIH 若代写这块状态，**必须先确认 App 已退出**，并在写前备份
  （App 运行时会用内存态覆写文件）。
- `confirmProjectFolders` 是 UI 侧授权流程，代写绕过了它；若目标目录该账号无权访问，
  App 会在打开项目时自行报错，不会静默。

## 13. url 模式：通道宿主与模式分流（2026-11-24）

### 13.1 为什么需要宿主

`url = "ws://127.0.0.1:18081"` 只是个地址，端口上必须有东西在监听并把字节经 SSH
送到远端 `codex exec-server --listen ws://127.0.0.1:7788`。`OpenHost` 就是这个宿主：
`proxytransport.NewSSH`（监听 + DialTCP + 双向 relay）+ `ReconnectingConnector`
（SSH 断开后重建拨号器，监听端口不变）。

### 13.2 模式分流规则（`SelectMode`）

program 模式把跳板压成 `ProxyJump`，而 ProxyJump 只接受 `[user@]host[:port]`，
**无法逐跳指定 `-i` 或密码**。实测证据：跳板需要专用私钥时

```
ssh -o ProxyJump=ubuntu@aws -i ~/.ssh/aws.pem ubuntu@127.0.0.1
→ Permission denied (publickey). Connection closed by UNKNOWN
```

因此：

| 连接形态 | 模式 | 原因码 |
| --- | --- | --- |
| 单跳，agent 或密钥 | program | — |
| 多跳，各跳都用 agent | program（ProxyJump 列表） | — |
| 任意密码认证 | url | `password_auth` |
| 跳板需专用私钥 | url | `jump_needs_identity` |
| 跳板用密码 | url | `jump_needs_password` |
| 应为 url 但没有宿主在监听 | 不写入 | `codex_environment_url_host_required` |

最后一行是刻意设计：宁可如实报告"需要宿主"，也不让 Codex 去连一个空端口。

### 13.3 端口稳定性

宿主端口由连接 ID 的 SHA-256 映射到 `[20000,40000)`，冲突时线性探测，
输出与输入顺序无关。**端口必须稳定**，因为地址要写进 `environments.toml`；
每次重启换端口就得重写文件并让 Codex 的现有连接失效。

### 13.4 真机验证

```
远端: codex exec-server --listen ws://127.0.0.1:7788   (AWS)
宿主: 127.0.0.1:18081 / 18082 监听
Codex: environment/info → {"shell":{"name":"bash","path":"/bin/bash"},"cwd":"file:///home/ubuntu"}
完整回合: 模型调用 shell → aggregatedOutput="ip-172-31-36-89\n" → final_answer 同值
监督器: state=ready → Apply(nil) 收缩 → Close 干净退出
```

### 13.5 产品接线（2026-11-25）

- `aih-server` 的 `startBackgroundDaemons` 创建 `HostSupervisor`，并由
  `StartURLHostDaemon` 每 3s 对账：新增连接自动建宿主，删除连接自动关闭；
  已在监督器里的连接不重复探测。
- CLI 的 `SyncProbed` 设置 `DetectURLHosts`：按连接 ID 的固定端口探测本机监听，
  只把真的有人监听的连接写成 `url` 条目；没有宿主时仍按 `codex_url_host_required`
  拒绝，不会写出 connection refused 的坏地址。
- url 模式拨号所需 `password` / `privateKey` 从 `ssh_connections` 读取并只用于
  AIH 自己拨号，不进入 `environments.toml`。
- 远端 `codex exec-server --listen ws` 由 `OpenHost` 在建隧道前拉起（POSIX 用
  `setsid`，Windows 用 WMI），连接删除或进程退出时随宿主关闭。
