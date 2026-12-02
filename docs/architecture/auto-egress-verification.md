# 自动代理（auto egress）验证记录

本文记录「直连网络失败后自动使用受管代理并轮换」这条链路的验证方式与结果，
以及**尚未验证**的部分。它是验收依据，不是设计文档；设计理由写在对应源码注释里。

## 覆盖范围

同一条 `updateproxy.RetryWithEgress` 状态机服务三个入口：

| 入口 | 装配位置 | 触发条件 |
| --- | --- | --- |
| `aih <provider> install\|update` | `cmd/aih/provider_update.go` | 直连失败且归类为网络错误 |
| 缺失 CLI 的自动安装 | `internal/host/aihcli/provider_cli_remediation.go` | 同上 |
| WebUI 工具箱安装作业 | `internal/runtime/toolkit/apps/jobs.go` | 同上，仅当作业未显式指定代理 |
| `aih proxy serve` 长驻自愈 | `cmd/aih/proxy_serve_heal.go` | 续期失败且属于租约丢失 |

显式 `--proxy`（或作业里显式传 proxy）**永不**轮换：用户点名出口就是选定出口。

## 已真机验证（macOS 15 / darwin arm64，本地 aih-server）

### 1. CLI 入口

死代理端口 + 空 npm 缓存，令直连必然失败：

```
[aih] 由于连接被拒绝，已自动启用代理 AWS（仅本次任务，不改全局配置）。
[aih] codex CLI 更新验证通过: 0.171.0 -> 0.171.0
[aih] 本次经自动代理 AWS 完成；全局代理配置未改动。
```

### 2. 轮换 A→B

真实租约 + 真实 npm 请求，确认首个出口失败后换下一个并逐条告知：

```
[aih] 由于连接被拒绝，已自动启用代理 AWS（仅本次任务，不改全局配置）。
[aih] 代理 AWS 不可用（连接被拒绝），已自动切换到 🇯🇵JP02。
```

候选全部尝试完时：`自动代理的候选出口都已尝试（…）；不再重试。`

### 3. WebUI 作业

server 进程带死代理启动，调用
`POST /v1/management/webui/toolkit/apps/install {"appId":"grok","action":"install","kind":"cli"}`：

```
status: succeeded | proxy field: 'AWS'
  A: Grok CLI 官方 macOS/Linux 安装器            ok=False   (curl 28 直连超时)
  A: 由于连接被拒绝，已自动启用代理 AWS（…）      ok=True    (轮换告知进 attempts)
  A: Grok CLI 官方 macOS/Linux 安装器            ok=True    (经代理成功)
```

作业视图 `proxy` 字段由建单时的空值回写为 `AWS`。轮换告知放进 `attempts`
而不只是进度 label——label 会被下一个计划覆盖，实测原先看不到。

### 4. 健康账本回写

成功出口按**出口身份**记账（不是显示名：账本条目名是 `node-<index>` / `ssh|connId`）：

```
ssh|conn_d05358604a4ee45b:  uses 0 -> 1, successes 0 -> 1
```

### 5. 候选排序

排序改为与 `NodeHealthLedger.PickBest` 共用同一份评分后，候选顺序由健康账本驱动；
SSH 出口（账本无事实，计「从未探测」500 分）正确排在池内陈旧失败（300 分）之前。

### 6. `proxy serve` 自愈

运行中的常驻入口被服务端删除租约（404）后：

```
[aih] 出口已失效（代理管理 API 返回 HTTP 404），正在自动切换…
[aih] 已切换到出口 AWS（入口已重建）。
[aih] HTTP 代理入口：http://…@127.0.0.1:64604   ← 端口已换，入口重建
```

TUN 路由、系统代理与已发布的 `run/proxy/entry.json` 随整套入口一起重建。

### 7. 反例（必须不触发）

| 真实失败文案 | 是否触发代理 | 理由 |
| --- | --- | --- |
| `npm error code ETARGET No matching version found` | 否 | 版本不存在，换出口无用 |
| `npm error code ENOTEMPTY ... rename` | 否 | 文件系统问题 |
| `npm error code E403` | 否 | 上游拒绝 |
| `此 Windows 官方安装器不能保证所有下载使用 --proxy` | 否 | 显式终止条件，见下 |

## Windows 真机验证（已完成）

主机：`Windows - MeaDeo`（`madou@www.desired.cn:22009`，Windows 10.0.26300）。
主机信息从 `aih.db` 的 `ssh_connections` 查，见 skill
`assets/provider-skills/remote-realmachine`。

### 发现并修复的两个真实缺陷

**1. PowerShell 安装器完全无视代理**

`Invoke-RestMethod` / `Invoke-WebRequest` **不读** `HTTP_PROXY`/`HTTPS_PROXY`。
真机对照：

| 设置 | `irm https://x.ai/cli/install.ps1` |
| --- | --- |
| 仅 `$env:HTTPS_PROXY=http://127.0.0.1:9` | 成功返回脚本（代理被忽略） |
| 加 `[System.Net.WebRequest]::DefaultWebProxy` | `无法连接到远程服务器`（代理生效） |

影响 6 个 provider 的 Windows 计划（claude / grok / opencode / kimi / kiro /
codebuddy）。自动代理选中出口后，这些安装器仍会直连下载——「看起来成功、
实际没走代理」。

修法用 `DefaultWebProxy` 而非给单条请求加 `-Proxy`：官方脚本首屏之后还会继续
下载，只代理第一跳没用。代理地址从环境读，不拼进脚本——Windows 上 argv 对所有
进程可见。

**2. `ALL_PROXY` 让 Windows 自带 curl 全部失败**

```
curl: (5) Unsupported proxy syntax in 'http://aih:tok@...': Port number was not a decimal number
```

设成空串更糟：cmd 传播出 `' '`，curl 报 `Unsupported proxy syntax in ' '`。
所有走 curl 的 Windows 计划（cmd 脚本计划全部）在设了代理后反而**连下载都发不出去**。

修法：Windows 上从任务环境里**删除** `ALL_PROXY`/`all_proxy`（不是设空），
`HTTP(S)_PROXY` 已足够 curl/npm 使用；执行层新增 `UnsetEnv` 表达「移除继承变量」。
真机核对：生成的任务环境里 `HTTP_PROXY`/`HTTPS_PROXY` 无尾随空白、`ALL_PROXY`
不存在、`UnsetForTask` 返回 `[ALL_PROXY all_proxy]`；干净环境安装仍成功。

### 3. WebProxy 不会把 URL 里的凭据当代理凭据（PS 5.1）

受管租约地址是 `http://aih:<token>@127.0.0.1:<port>`。PowerShell 5.1 既不会把
URL 里的 userinfo 当凭据，`New-Object System.Net.WebProxy($url)` 和 `-Proxy $url`
都一样。真机测（代理侧记录 `Proxy-Authorization`）：

| 写法 | 结果 | 代理收到的头 |
| --- | --- | --- |
| `irm -Proxy 'http://aih:tok@…'` | 407 | `MISSING` |
| `DefaultWebProxy = WebProxy('http://aih:tok@…')` | 407 | `MISSING` |
| `WebProxy('http://host:port')` + `.Credentials` | OK | `OK` |

**这正是先前验证方法的缺陷**：只用死端口测「连接被拒」，认证路径从未被走通，
于是「代理生效」的结论是错的。修正后计划会重建无凭据地址并显式设
`.Credentials`；用真实受管租约（端口 9618）在该主机上跑通 irm 下载，curl
路径同样跑通。

### 4. 覆盖面的补充修复（逐路径复核后发现）

前几轮只修了「我恰好测过的那条路径」。按「所有能执行安装器的路径」复核后补了四处：

| 遗漏 | 后果 |
| --- | --- |
| `sshExecutor`（WebUI 作业派发到远端）忽略 `UnsetEnv` | 远端残留 `ALL_PROXY`，BUG2 在远端主机上依旧 |
| 代理注入只写在 `buildPowerShellScriptPlan` | 另外 8 个 PowerShell 计划（opencode/qoder 桌面端下载、kimi/kiro/agy/zcode 桌面端）全部绕过；已下沉到 `buildPowerShellPlan` 这一唯一出口 |
| Windows 代理检查只看 `kind=cli`，且只在用户显式 `--proxy` 时 | 桌面端从不检查；**自动代理那一轮传的是 `proxyActive=false`，检查等于没跑** |
| 检查遇到第一个不可代理计划就整体拒绝 | claude 的 Windows 计划是 PowerShell + cmd + winget 顺序尝试，winget 让整条链路失败；改为剔除并点名 |

### 5. winget：唯一确认无法代理的安装器

死代理（`HTTP_PROXY`/`HTTPS_PROXY`/`DefaultWebProxy` 全部指向 `127.0.0.1:9`）下：

```
winget install --id ...  →  "No package found matching input criteria"
```

它没有报连接错误，而是正常访问了源并给出业务结论 —— 证明完全无视代理。现在在
`proxyActive` 时显式跳过并告知：

```
[aih] 已跳过不支持代理的安装器：WinGet 安装 Claude Code
```

### 6. 真实租约端到端（最终确认）

Windows 主机上用真实受管租约（入口带 `aih:<token>@` 凭据）跑完整安装：

```
LEASE port=44700 userinfo=True
[aih] grok CLI 安装验证通过: 1.0.92 -> 1.0.92
exit=0
```

### 7. 更正：原生 exe 安装器**可以**代理

先前文档写「非 PowerShell、非 curl、非 npm 的原生 exe 安装器一律按不可代理处理」，
这是错的，而且那条规则会**跳过本来能用的计划**。核实结果：

`opencode_desktop_windows`（其他 exe 桌面端同理）的计划体是：

```
[aih] ProxyPrepend: DefaultWebProxy + Credentials
$curl = Get-Command curl.exe; & $curl.Source -fL ... -o $dest <url>   ← 下载，受控
Start-Process -FilePath $dest ...                                      ← 之后才跑 exe
```

下载那一步是我们自己的 curl / Invoke-WebRequest，完整受代理控制；exe 只是本地
执行，不需要代理。把它判成不可代理是分类错误。

`uv`（kimi 的 `kimi_uv_official`）同样被判错：它读 `HTTP(S)_PROXY`
（官方环境变量文档列出两者）。

判定规则已改为「这个可执行文件读不读代理配置」，并按机制而不是命令名判断：

| 计划 | 依据 | 结果 |
| --- | --- | --- |
| `npm` / `npm.cmd` | 读 `npm_config_proxy`、`HTTP(S)_PROXY` | 可代理 |
| `uv` / `uv.exe` | 读 `HTTP(S)_PROXY` | 可代理 |
| `cmd` + curl | curl 读 `HTTPS_PROXY` | 可代理 |
| PowerShell | 已注入 `DefaultWebProxy`，或计划内自带 curl | 可代理 |
| **`winget.exe`** | **真机：死代理下仍访问源** | 不可代理 |
| 裸 `msiexec` | 自己拉 URL，无法注入 | 不可代理 |

全量矩阵（13 个 provider × cli/desktop）修复后只剩 **3 条**不可代理，全部是
winget（claude cli、claude desktop、codex desktop）。

真机最终确认（真实租约，端口 54674）：

```
[aih] 已跳过不支持代理的安装器：WinGet 安装 Claude Code
[aih] claude CLI 安装验证通过: 2.1.330 -> 2.1.331
exit=0
```

### 8. 更正：winget **可以**代理，只是开关默认关闭

先前把它判为「唯一不可代理」也是错的。真机（winget v1.29.380）核实：

| 机制 | 结果 |
| --- | --- |
| `HTTP(S)_PROXY` | 忽略 |
| `DefaultWebProxy` | 忽略 |
| `--proxy`（默认） | **被禁用**：`This feature needs to be enabled by administrators. To run: winget settings --enable ProxyCommandLineOptions as administrator` |
| `--proxy`（启用后） | 生效 |
| `--proxy` + 认证入口 | `0x80190197 Proxy authentication required (407)` |
| `--proxy` + **匿名**入口 | 源、清单、安装包下载全部走代理 |

`--proxy` 会把 URL 里的 userinfo 丢掉，所以认证入口必然 407。因此租约现在
**同时**开一个匿名 loopback 入口（与系统代理入口同一安全边界），winget 计划
在可用时自动注入 `--proxy <该地址>`；地址不带 userinfo。

另修一个由此暴露的真实缺陷：`proxyActive` 曾由「环境里恰好有没有代理变量」
推导，导致自动代理的**直连轮**也认为自己配了代理，把 winget 误剔除。现在只看
本轮实际拿到哪个出口。

启用 `ProxyCommandLineOptions` 是**机器级管理员设置**，我们不静默修改；未启用时
winget 会以自己的退出码和提示说明，用户可自行开启。

### 并行修掉的同类缺陷

- `sshExecutor` 忽略 `UnsetEnv`（远端残留 `ALL_PROXY`）
- 代理注入只写在 `buildPowerShellScriptPlan`，8 个 PowerShell 计划绕过
- Windows 代理检查只看 `kind=cli`，且自动代理轮传 `proxyActive=false`
- 检查遇第一个不可代理计划就整体拒绝（winget 让 claude 整条链路失败）

### 9. winget 代理开关：通过 UAC 征得同意后启用

`--proxy` 需要管理员执行 `winget settings --enable ProxyCommandLineOptions`。
现在当计划里有 winget 且读到的开关是关的，`EnsureWingetProxy` 会：

1. 用 `configedit.RunElevatedCommand` 请求提权（Windows 走 `-Verb RunAs`，
   即标准 UAC 对话框）；
2. 成功则就地给 winget 计划补上 `--proxy <匿名入口>`；
3. 失败/拒绝则**保持原计划并说明原因**，不报错——装个 CLI 不该因为一个可选
   开关而整体失败。后续过滤会把确实无法代理的计划剔除并点名。

刻意不自行改写机器级设置：它是管理员设置，必须经过用户的授权对话框。

**真机验证**

| 场景 | 结果 |
| --- | --- |
| 开关已开 + `--proxy auto` | 出口 `local-clash-verge`，`2.1.331 -> 2.1.331`，exit=0 |
| 开关关闭 + 计划含 winget | 到达提权分支，输出「正在请求管理员权限…」 |
| SSH 非交互会话 | **同样成功**：`RunAs` 1.56s 返回 exit=0，开关由 false 变 true |

**注意**：本机管理员账户在此主机上已获准提权，因此 SSH 会话也能直接成功；
普通（非管理员或 UAC 需确认）账户在无交互桌面下仍可能拿不到授权，此时按上面的
降级语义处理并说明原因。

完整链路实测输出：

```
before=false
[progress] 正在请求管理员权限以启用 winget 代理支持…
[progress] 已启用 winget 代理支持
after=true
```

（早先一次失败是因为跑了加过诊断的旧二进制，不是代码问题。）

### 10. 插件式应用：Antigravity Desktop / IDE 真实安装与卸载（Windows）

`antigravity` 插件（`antigravity.apps`）通过 `app.install` 能力提供两个独立产品
（Desktop 2.35.x / IDE 2.8.x）。插件作业现在也在自动出口轮换内部执行——此前
留在轮换之外，网络失败不会触发换出口。

真机证据（Windows 11，安装到 `%LOCALAPPDATA%\Programs`）：

| 动作 | 结果 |
| --- | --- |
| 安装 Desktop | `Antigravity 2.35.1`，主程序 246,599,680 字节 |
| 安装 IDE | `Antigravity IDE 2.8.0`，Electron 结构，主程序 210,848,768 字节 |
| 二者共存 | 独立目录、独立卸载项，互不覆盖 |
| 卸载（Tools 作业） | `删除 Antigravity IDE ok=True`、`删除 Antigravity ok=True`，两次 `status=succeeded` |
| 卸载后文件系统 | 两个安装目录均不存在 |
| 卸载后清单 | `GET /v1/management/webui/toolkit/apps` 对两个 appId 均返回 `installed=false` |

卸载一律走工具箱作业（`POST /v1/management/webui/toolkit/apps/install`，
`action=uninstall`），不用文件系统删除代替。

顺带修掉的真机缺陷：`plugin_generation_unknown`。`HybridHost.Prepare` 之前把
状态硬编码为 `prepared`，node 侧拒绝时（旧插件没有 `apply` 导出）不透传，
`Activate` 随后指向一个从未注册的 generation；现在拒绝态如实上抛，错误信息
回到真正的根因，而不是被空 generation 覆盖。

### 仍未验证

- **非管理员 / UAC 需人工确认的账户**：当前主机管理员账户已获准提权，SSH 无交互
  会话也能成功拉起 UAC；需要人工点确认的账户在无桌面场景大概率拿不到授权，
  按降级语义处理（计划照跑、点名跳过），未实机复现。
- **其它插件应用**：插件安装契约（describe/status/operate）已在 antigravity 上
  端到端跑通，其余插件应用尚未逐个真机安装/卸载。

## 相关源码

- `internal/runtime/updateproxy/egress.go` — 轮换状态机
- `internal/runtime/updateproxy/retry.go` — `RetryWithEgress`（唯一重试实现）
- `internal/runtime/providercliupgrade/egressfailure.go` — 网络失败归因
- `internal/adapters/managementproxy/client.go` — 管理面租约与 loopback 入口
- `internal/runtime/sshproxy/leases.go` — 候选排序、`Rotation`、auto 回落
- `internal/runtime/egress/health_select.go` — 出口偏好分（唯一实现）

## 2026-12-02 SSH managed-outlet availability and revocation closure

The SSH-managed outlet now has an explicit, continuously refreshed egress-ready
state rather than treating an authenticated SSH transport as proof of usable
internet egress.

- DNS remains certificate-verified DNS-over-HTTPS through the selected outlet.
  Cloudflare (1.1.1.1:443, cloudflare-dns.com) is primary and Google
  (8.8.8.8:443, dns.google) and AliDNS (223.5.5.5:443, dns.alidns.com)
  are fallback providers. If all providers fail, name
  resolution fails closed; there is no plaintext/system-resolver fallback.
- An outlet is ready only after at least one independent public HTTPS probe
  succeeds: npm Registry ping, Cloudflare trace, or example.com. The probe
  runs at initial connection and refreshes every 90 seconds. SSH keepalive
  remains independent and runs every 25 seconds.
- A failed egress refresh marks the outlet unavailable without discarding a
  healthy SSH transport. A later successful probe restores availability.
- Every SSH outlet instance receives a monotonically increasing generation.
  Lease acquisition and subsequent SSH dials are bound to the selected generation and revalidate it
  before publishing the lease, preventing a same-ID connection replacement
  from inheriting an in-flight acquisition.
- Removing or replacing a configured SSH connection revokes all associated
  task leases: authenticated and anonymous listeners, active ingress sockets,
  and pending acquisitions. Replacement startup is ordered after old-generation
  revocation completes. A transient transport reconnect under unchanged
  configuration does not revoke leases.

Acceptance scope: the Linux host returned HTTPS 200 for public targets and
successfully queried AliDNS using the fixed IP and certificate verification;
Cloudflare and Google fixed IP requests timed out. This host-level probe is
not equivalent to an end-to-end managed SSH lease acceptance.

Real Linux host acceptance (isolated loopback SSH server, generated temporary
credentials, actual direct-tcpip channels to the public internet): 11 PASS,
exit 0. Public HTTPS returned 200 via authenticated and anonymous task
listeners; same-ID replacement denied old renewal/connect and closed both
active ingress sockets without timeout; new generation acquired a fresh
lease and returned HTTP 200; removal revoked the replacement lease.
Evidence: .test-artifacts/native-runner-closure-20261202/ssh-egress-live-linux.log.
Not a production deployment or a cross-host managed SSH transport test.
No production configuration or credential changed. Independent reviewer
unavailable; self_review and plan_check (generation check before/after dial,
generation-scoped cancellation, explicit listener close, existing TLS and
public-IP gate retained). The new DNS provider may receive queried hostnames.
