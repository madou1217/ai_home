<p align="center">
  <img src="web/src/assets/brand/ai-home-logo.png" alt="AI Home 品牌标识" width="180" />
</p>

<h1 align="center">AI Home（aih）</h1>

<p align="center"><b>把多个 AI CLI 的账号、配额、会话和 MCP，收进一个本机端点。</b></p>

<p align="center">
  <a href="https://madou1217.github.io/ai_home/">产品页（含动画）</a> ·
  <a href="#快速开始">快速开始</a> ·
  <a href="#它是怎么工作的">架构</a> ·
  <a href="#代理与出口">代理与出口</a> ·
  <a href="#mcp-选择">MCP</a> ·
  <a href="#安装">安装</a>
</p>

<p align="center">
  <img src="site/assets/hero.svg" alt="AI Home 架构示意：多个本地终端经中央本机网关按配额调度到不同账号并转发至上游 Provider" width="840" />
  <br />
  <sub>示意：多个本地终端经 AIH 本机网关按配额调度到不同账号，再转发至官方 Provider。</sub>
</p>

AI Home（命令 `aih`）是一台机器上的 **AI CLI 控制面**：管理 `codex`、`claude`、`gemini`、`agy` 等 16 个 CLI 的多个账号，内置 OpenAI / Anthropic / Gemini 兼容网关（**AIH Server**），并提供 WebUI、持久会话、MCP 选择与远程 Server。默认只监听 `127.0.0.1`。

- **账号只隔离凭据。** 每个账号的目录里只有自己的登录态；会话、历史、设置和工具缓存共用一份，换账号不会让历史“消失”。
- **一个端点，按池路由。** 裸启动默认走 AIH Server：按剩余额度加权选号，按（账号, 模型）熔断，模型别名按优先级降级。
- **会话不丢。** CLI 会话跑在 tmux 里；`aih resume` 跨 provider 续接，`aih <cli> fork` 从最近一段分叉。
- **MCP 可控。** 账号级 `auto / 手动选择 / 全部关闭`，会话级 `--mcp` / `--no-mcp` / `--mcp-status`，共享桥 `global / workspace / off`。

它**不是**云端账号托管，也不是新的聊天客户端：请求仍发往各 provider 的官方接口，账号密码与二次验证仍由你完成，provider 的条款与风控由你承担。

## 快速开始

```bash
# 安装（二选一）
# 1) 下载对应平台的 release 单文件后：
chmod +x aih-<version>-<target>.run && ./aih-<version>-<target>.run
# 2) 从源码：
npm install && npm link

aih server start          # 启动本机 Server（默认 127.0.0.1:9527）
aih codex login           # 添加账号（claude 等同理）
aih ls                    # 看账号与状态
aih codex                 # 走 AIH Server 账号池
aih codex 1               # 指定 1 号账号
aih resume                # 跨 provider 续接会话
```

WebUI：`http://127.0.0.1:9527/ui/`（需要 Management Key，见下文「AIH Server」）。

支持的 CLI：`codex`、`claude`、`gemini`、`agy`（Antigravity）、`opencode`、`grok`、`kimi`、`kiro`、`qoder`、`qodercn`、`zcode`、`codebuddy`、`codebuddycn`、`workbuddy`、`workbuddycn`、`cline`。上游 Gemini CLI 已停止服务，Google 账号请改用 `agy`。

> 账号浏览器（WebUI 里完成 OAuth 的内置浏览器）在 macOS 上由 **AI Home.app** 统一持有一次屏幕录制/辅助功能授权；升级 Server 不需要重复授权。步骤与排错见[产品页](https://madou1217.github.io/ai_home/)。

## 它是怎么工作的

```
CLI 会话 / WebUI
        │  本机回环（默认 127.0.0.1:9527）
        ▼
   AIH Server（Go）
   账号凭据索引 · 账号池 · 额度/熔断 · 模型别名
   MCP 策略 · 会话选择 · WebUI 管理面
        │
        ▼
各 provider 官方接口（OpenAI / Anthropic / Gemini …）
```

- **多 Server**：CLI 与浏览器都可以保存多个 Server（URL + Management Key），随时切换；远程 Server 只暴露网关与管理面。
- **Workspace Connector**：把本机某个目录登记成工作区，远程会话通过受控工具访问它；不暴露任意路径。
- **持久会话**：tmux 负责脱离终端；`aih resume` / `aih ss` 负责跨工具找回。
- 完整命令与边界见下文，设计细节见 `docs/`。

## 代理与出口

AI Home 把代理拆成**控制面**（候选/租约/管理鉴权，挂载在 `:9527`）、**传输面**（SSH 本地转发、SSH 跳板、`--peer` 对等借用与反向隧道；Tailscale/WireGuard 属于 `network.connector@1` 插件契约，非默认）与**出口面**（AIH 出口池 `:17890`/`:17891`、无内核直连节点池、SSH 出口、系统代理与外部 TUN 复用）。显式账号出口一律**失败关闭（fail-closed）**，不静默回落宿主网络。

<p align="center">
  <a href="docs/assets/proxy-architecture.svg"><img src="docs/assets/proxy-architecture.svg" alt="AI Home 代理与出口架构图：控制面、传输面、出口面三个平面，9527 网关、6152/6153 proxy serve 本机入口、17890/17891 出口池及账号级 6 种出口模式" width="960" /></a>
  <br />
  <sub>图：AI Home 代理与出口静态架构（三平面、本机双入口、出口池与账号级 6 模式） · <a href="docs/assets/proxy-architecture.svg">打开原图</a></sub>
</p>

<p align="center">
  <a href="docs/assets/proxy-request-flow.svg"><img src="docs/assets/proxy-request-flow.svg" alt="AI Home 双泳道请求流转动态图：泳道一 CLI 经 9527 网关解析账号出口到 Provider，泳道二浏览器或应用经 6152/6153 proxy serve 与租约通道访问互联网" width="960" /></a>
  <br />
  <sub>图：两条核心请求路径动态示意（支持 SVG 动画的浏览器打开原图可播放；README 中为静态首帧）与 404/410 租约立即自愈 · <a href="docs/assets/proxy-request-flow.svg">打开动态图</a></sub>
</p>

### 两条请求路径

1. **AI CLI / 网关推理链路**：`CLI / WebUI` → **`127.0.0.1:9527`** AIH Server 网关 → 按 `aih.db` KV `account:egress:<accountRef>` 解析账号出口（6 模式）→ AIH 出口池（`:17890` mixed / `:17891` Clash API，支持 `sing-box` / `mihomo` 插件车道；无内核时自动降级到 HTTP/SOCKS/SSH 直连节点池）或 SSH 回环出口 → 官方 Provider。
2. **浏览器 / App 通用代理链路**：`浏览器 / 桌面 App` → **`127.0.0.1:6152`**（HTTP）/ **`6153`**（SOCKS5）`aih proxy serve` 本机入口 → 经控制面租约（HTTP Upgrade `aih-proxy`，TTL 3h / 每 30m 续租；`404`/`410` 在首个失败请求立即换出口并重建入口）→ 本机出口池或 `--ssh` / `--peer` 跨机借用出口 → 互联网。

### 账号级出口 6 模式

| 模式 | 行为要点 | 关键边界 |
| --- | --- | --- |
| `direct` | 不走代理；网关绕过全局上游代理，CLI 清除宿主代理变量 | 宿主机已激活的外部 TUN 仍生效；适合 CN 账号 |
| `system` | 只读复用当前操作系统代理（`HTTPS > HTTP > SOCKS5`） | 不修改系统设置；无可用系统代理时失败关闭 |
| `url` | 指定 HTTP(S) / SOCKS5 代理地址 | 绑定不保存带账号密码（userinfo）的 URL |
| `ssh` | AIH 管理的 SSH 回环隧道（`ssh:<connectionId>`） | 不依赖 `mihomo` / `sing-box` 代理内核 |
| `pool` | AIH 出口池（有核走 `sticky/shared/session` 车道，无核降级直连池） | 失败关闭，绝不回落宿主网络 |
| `tun` | 仅检测并复用宿主机已激活的外部 TUN | AIH 不创建不启停，**不同于 `aih proxy serve --tun`** |

### 按地区选临时出口

`--proxy` 不再只能点名一个节点，也可以给**临时代理池**划地区范围（`aih proxy serve --selector` 同样适用）：

```bash
aih codex install --proxy us,sg            # 只用美国/新加坡
aih codex install --proxy lax,sin          # 只用洛杉矶/新加坡（IATA 3 字城市码）
aih codex install --proxy us,sg,exclude:hk # 美国/新加坡，但排除香港
aih proxy regions --all                    # 查 2 字国家码 / 3 字城市码的中文码表
```

- **2 字 = 国家**（ISO 3166-1 alpha-2，如 `US`/`SG`）；**3 字 = 城市**（IATA，如 `LAX`/`SIN`），可混用。
- `exclude:` 排除多个，排除优先；大小写不敏感。
- TAB 只列出当前候选里**实际存在**的码，并带中文描述（如 `us — 美国(US) · 19 个出口`、`exclude:jp — 排除日本`）。
- 地区范围只作用于**临时受管代理池**；点名具体节点仍然不轮换，地区范围在范围内轮换；没有匹配出口时**失败关闭**，不回落直连或全部出口。
- 城市码依赖候选的解析城市（`node-health.geo` 或节点名中的 IATA）；当前池没有城市数据时先用国家码，`aih proxy regions --all` 可看完整城市表。

### 应用看台：启动应用与代理参数

「开发工具 → 应用与集成 → 应用看台」把 `aih app` 的能力可视化：选择本机应用，按需选择**直连 / 本机代理 / 自定义代理 URL**，启动独立实例；实例、PID、代理端口、出口国家/城市与运行时长会实时显示。命令行等价：

```bash
aih app "Google Chrome"                                   # 直连启动独立实例
aih app "Google Chrome" --proxy                           # 走本机 6152 入口
aih app "Google Chrome" --proxy us,jp,exclude:cn          # 节点/地区选择：独立临时入口
aih app "Google Chrome" --proxy-selector node_a40e...     # 显式节点 ID
aih app "Google Chrome" --proxy-url http://127.0.0.1:6156 # 自定义代理 URL
aih app                                                    # 看台：只列运行中的实例
aih app --history                                          # 已结束实例的历史记录
```

- **节点/地区选择器**与 `aih proxy serve --selector` 完全同源：2 字国家码、3 字 IATA 城市码、逗号多选、`exclude:` 排除、节点 ID/名称、`auto`/`pool`。每个选择器启动一个独立临时入口（随机空闲端口），多个 App 可以同时使用不同地区。
- WebUI「启动应用」的「节点/地区」模式与 CLI 使用同一套解析与入口实现。
- 临时入口启动前会做一次实际出网探测，自动跳过返回 403/5xx 的候选；同 selector 的多个 App 可共享入口。

- Chromium 系使用独立 profile + `--proxy-server`；其它应用注入 `HTTP(S)_PROXY`（应用不读取则不生效）。
- 挂了代理的实例会显示端口与**出口国家/城市**（由入口租约名或 `run/proxy/endpoints/<port>.json` 解析，解析不出就不显示，绝不猜）。
- 已结束的实例会移入历史（保留最近 24 小时、最多 200 条），主列表只显示运行中；WebUI 顶部可切换「运行中 / 历史」，CLI 用 `aih app --history`。
- 每个代理实例都做端口探活：不可达时 WebUI 显示红色「代理已断开」并给出原因，CLI 显示 `⚠ ... [代理已断开]`；行内/工具条的续约会在**原端口**重启该实例的临时入口，已打开的浏览器无需重启。Server 重启后也会自动恢复这些入口。
- 进程归属去重：一个 PID 只属于一条看台记录；带 profile 的浏览器优先按 `--user-data-dir` 匹配，无 profile 的实例按最接近的启动时间匹配。结束实例会连带该 profile 的 renderer/GPU/helper 子进程与专属临时代理入口；手动关闭窗口后下一次刷新即同步为「已结束」，不会留下孤儿进程。
- **代理断链默认失败关闭（fail closed）**：代理是唯一桥梁，入口只把流量转给租约上游；上游租约丢失、Server 不可达或节点拒绝时返回 502/拒绝连接，**绝不回落到直连**。恢复时优先保持入口、原地重取上游并重试当前请求；只有认证入口或 TUN 等无法原地恢复时才关闭入口、按原端口重建。只有显式选择「直连」或应用自身不读取代理环境变量时才会直连。
- Windows 的 `shell:AppsFolder` / `.lnk` 启动项无法透传 Chromium 参数；`aih app` 会解析真实 `chrome.exe` / `msedge.exe` 后再带参数启动，避免“显示已启动但代理没生效”。

### 常用入口与边界

```bash
aih proxy serve                                     # 启动本机 HTTP/SOCKS5 入口（不发布 entry.json）
aih proxy serve --system --system-service <name>    # 显式开启系统代理（退出恢复快照，绕过回环）
aih proxy serve --peer <connectionId>               # 借用对端 AIH 出口（远端密钥不出对端）
aih proxy serve --tun-dry-run                       # 仅校验 AIH 自建 sing-box TUN 配置（--tun 需 root）
aih proxy regions --all                             # 2 字国家码 / 3 字城市码中文表
```

- **`6152` / `6153` 是本机入口，不是出口池**（出口池在 `17890` / `17891`）；受监督实例（`--exit-with-parent`）独占默认 `6152`/`6153` 并发布 `0600` 权限的 `run/proxy/entry.json`。
- **系统代理默认关闭**，不静默抢占；**CN 账号不要走海外出口**（建议绑定 `direct`）。

完整功能矩阵、端口/文件速查、6152/6153 案例复盘与 P2P 证据边界见 **[代理与出口完整功能矩阵](docs/architecture/proxy-functional-matrix.md)**（跨机借用与 P2P 设计见 [proxy-borrowing-and-p2p.md](docs/architecture/proxy-borrowing-and-p2p.md)）。

## 设计原则

- **账号之间只隔离凭据。** 每个账号的目录（`~/.ai_home/run/auth-projections/<provider>/<accountRef>/`）里只放该账号的凭据。
- **会话在原生位置，所有账号共用一份。** 会话、历史、设置和工具缓存都留在各工具自己的目录里（如 `~/.codex/sessions`、`~/.claude/projects`、`~/.kiro/sessions`），宿主和各账号看到的是同一份，换账号不会让会话"消失"。
  - agy 是唯一例外：它固定从 `$HOME` 读凭据，所以启动时 HOME 指向账号目录，会话仍共享 `~/.gemini/antigravity-cli`。
  - 桌面 App 中，WorkBuddy 的数据目录整体共享宿主；CodeBuddy IDE 和 ZCode 只共享会话存储，因为登录态和会话在同一个目录里。
- **aih 自己的数据只放在 `~/.ai_home`**（可用 `AIH_HOME_DIR` 改到别处），不在宿主 home 另建目录，也不留备份文件。

## 安装

### 安装包（推荐，无需预装 Node）

每个平台一个文件，内置构建时选定的 Node 运行时、npm、生产依赖和构建好的 WebUI：

| 平台 | 单文件 |
|---|---|
| macOS Apple Silicon | `aih-<version>-darwin-arm64.run` |
| macOS Intel | `aih-<version>-darwin-x64.run` |
| Linux x64 / arm64 | `aih-<version>-linux-x64.run` / `-linux-arm64.run` |
| Windows x64 / arm64 | `aih-<version>-win32-x64.exe` / `-win32-arm64.exe` |

```bash
chmod +x aih-<version>-<target>.run
./aih-<version>-<target>.run          # 首次运行自动解包
```

把文件放进 `PATH`（例如 `~/.local/bin/aih`）即可长期使用。目录归档（`.tar.gz` / `.zip`）解压后运行 `install.sh` / `install.ps1` 可安装到用户目录并写入 PATH。Windows 直接运行 `.exe` 即可；用 `.zip` 时 `install.ps1` 会把程序放进 `%LOCALAPPDATA%\aih` 并加入用户 PATH。

- 数据仍在 `~/.ai_home`，升级或删除程序不会动账号
- 单文件首次运行解包到 `~/.ai_home/pkg/<version>-<target>-<sha8>/`；升级后旧目录可手动删除
- 分发包用 `aih update --check` 只会提示下载新安装包，不要用 npm 原地更新
- 构建方法、产物布局与验证命令见 [安装](#安装)

macOS / Linux 建议安装 `tmux`；Windows 会自动使用 `psmux` 或 MSYS2 / Cygwin 的 `tmux.exe`。

### 从源码

需要 Node.js 22 或更新版本，并提供内置 `node:sqlite`。

```bash
cd ai_home
npm install       # 同时安装并构建 WebUI
npm link          # 把 aih 命令装到 PATH，指向这份源码
```

更新：在仓库目录执行 `git pull --ff-only`；如果 WebUI 有变化，再执行 `npm run build`；最后 `aih server restart`。`aih update --check` 会显示当前的安装来源。

## 账号

### 启动用哪个账号

| 命令 | 使用的账号 |
|---|---|
| `aih codex`、`aih claude`、`aih opencode`、`aih kimi`、`aih cline`（可带原生参数） | **AIH Server**：请求走网关账号池，不锁定某个账号 |
| `aih <cli> .aih-server [args]` | 显式指定 AIH Server（仅限上面 5 个 provider） |
| `aih <cli> <id> [args]` | 指定的账号 |
| `aih agy`、`aih grok`、`aih kiro`、`aih qoder`、`aih codebuddy` 等其他 provider（不带 ID） | 默认账号；没有设置默认账号时用 1 号账号 |

**默认账号**（`set-default <id>`）：

- 对 codex、claude、opencode、kimi、cline：只决定**不经 aih** 直接运行的原生 CLI（终端里的 `codex`、`claude`、IDE 插件等）和桌面 App 用哪个账号，不影响 `aih <cli>` 的裸启动。
- 对其他 provider：除上面的作用外，也决定 `aih <cli>` 裸启动用哪个账号。
- `aih codex|claude|opencode|kimi|cline set-default`（不带 ID）：让宿主上的原生 CLI 也改走 AIH Server。

### 常用命令

```bash
aih ls                                # 所有工具的账号与状态
aih codex ls                          # 某个工具的账号
aih ls buddy                          # provider 过滤（子串，不用加引号）
aih ls budd                           # 同上：budd → codebuddy / codebuddycn / workbuddy / workbuddycn
aih ls '*buddy*'                      # 通配写法（zsh 会先展开 *，必须加引号）
aih ls --scope codebuddy workbuddy    # 等价写法：显式列 provider（也可用逗号）
aih provider ls                       # provider 目录：各自多少账号、有没有原生 CLI

aih codex login                       # 新增账号并登录（浏览器）
aih codex login --no-browser          # 无浏览器 / 设备码登录
aih codex login api_key               # 新增 API Key 账号（交互输入 Key 与可选 Base URL）

aih codex 3                           # 用 3 号账号启动
aih codex 3 exec "fix the tests"      # 原生参数照常透传
aih codex 3 --model gpt-5 --model-alias gpt-5-mini   # 本次会话请求 gpt-5 时实际用 gpt-5-mini
aih codex 3 --model-alias gpt-5-mini                 # 省略 --model：本次会话任何模型都落到 gpt-5-mini
aih codex 3 home                      # 查看该账号实际使用的 HOME / 配置路径

aih codex usage 3 --refresh           # 查询并刷新单个账号额度
aih codex usage                       # 扫描全部账号（-j N 控制并发）

aih codex install                     # 安装 harness/provider CLI，执行后核验实际版本
aih codex update                      # 更新 harness/provider CLI，不是更新 AIH 或模型
aih codex install --proxy             # 裸 --proxy 自动选择可用受管代理
aih claude update --proxy AWS         # 用唯一名称选择；TAB 展示可用节点名称/稳定 ID
aih codex update --proxy=ssh:conn_...  # 也支持 SSH 节点稳定 ID、普通节点 ID、pool
aih codex update --proxy http://127.0.0.1:8080  # 仅本次更新使用代理
aih claude update --proxy http://127.0.0.1:8080
aih agy update --proxy http://127.0.0.1:8080
aih codex -- update                   # 需要官方 CLI 原生 update 时显式透传
aih codex set-default 3               # 设置默认账号（作用见上）
aih codex set-default                 # 宿主原生 CLI 改走 AIH Server
aih codex unset-default
aih codex --restart-client            # 重启 / 启动已识别的桌面 App
aih codex set-mobile 3                # 设置 Codex App 账号（仅 ChatGPT OAuth 账号）
aih codex unset-mobile
aih claude set-default 2 --desktop-mode web --restart-client   # Claude Desktop：web 或 api 模式
aih codex policy set workspace-write  # codex exec 沙箱策略（read-only / workspace-write / danger-full-access）
aih codex auto-switch on --remaining 10   # 原生模式额度见底 / 429 时自动换号并续接会话（默认关闭）
aih codex auto-switch status              # 查看开关与触发阈值

aih codex delete 1,2,3                # 也支持 1-9 这样的范围
aih codex deleteall
aih codex terminal-icon --install     # 为当前终端安装 provider 图标

aih desktop status                    # 桌面端总览：canonical / 影子副本 / 运行中实例 / 漂移
aih provider capabilities --json      # 各 provider 的资源边界与缺口
aih claim --dry-run                   # 每日签到 / 活动福利：先看有什么可领
```

`aih <provider> install|update [--proxy[=<选择器或 HTTP(S) URL>]]` 只作用于本次任务，不写入全局配置；不加旗标则继承当前代理环境。裸 `--proxy` 选择 `auto`，支持 `--proxy 名称`、`--proxy=稳定ID`、`ssh:conn_...` 或 `pool`；同名冲突请用稳定 ID，下一项旗标不会被当成代理值。显式 HTTP(S) URL 仍可离线于 AIH Server 使用；SOCKS URL 需先转换为 HTTP 代理。Windows 上无法保证遵守代理的官方安装器会明确拒绝，不回落直连。

**不加 `--proxy` 时会自动兜底**：先直连，只有当失败明确属于网络层（DNS 解析失败、连接超时/被拒/被重置、网络不可达、代理隧道失败）才自动取一个可用受管出口重试。版本不存在、权限不足、安装脚本报错等不触发——换个出口不会让它们成功。选中出口不可用时按 Server 的候选顺序换下一个，终端会逐条说明：

```
[aih] 由于连接被拒绝，已自动启用代理 AWS（仅本次任务，不改全局配置）。
[aih] 代理 AWS 不可用（DNS 解析失败），已自动切换到 🇯🇵JP02。
[aih] 本次经自动代理 🇯🇵JP02 完成；全局代理配置未改动。
```

显式 `--proxy` 时**绝不**自动换出口——你选的就是唯一出口，失败即失败。缺 CLI 时的自动安装（`aih <provider>` 交互确认后运行官方安装器）走同一套轮换，且允许从本地 `config:server` 兜底管理密钥（仅回环地址生效）。

命名/自动选择使用既有管理面配置（`AIH_SERVER_BASE_URL` / `AIH_SERVER_MANAGEMENT_KEY`，Node 入口也读取现有 Server 配置；显式指定远程地址时须同时提供对应管理 key），申请任务 lease。远程 CLI 不使用 Server 的 localhost 地址：CLI 在自己的 `127.0.0.1` 随机端口建立认证入口，每个连接通过带管理认证的 HTTP Upgrade 转发到租约代理，TLS 证书验证保持不变。正常完成、失败及取消都会关闭本机入口并释放 lease；崩溃残留由 Server 在 3 小时到期时清理。管理凭据不传给安装器。

`--proxy` 值位置的 TAB 补全仅读取有界、短缓存的管理面候选快照，只列可用项（稳定 ID 和名称）；不会拨号 SSH、申请 lease 或切换全局代理。`aih <provider> -- install|update` 继续原样透传给官方 CLI。安装复用已有官方安装计划，更新保留现有渠道判定；完成后核验实际可执行文件与版本。

`aih ls` 在终端里是交互式的：`/` 进入筛选（边打边缩小，按整行文字和 provider 名匹配），`Enter` 保留筛选，`Esc` 清空筛选，`q` / `Esc` 退出。筛选输入态里 `q` 是普通字符（否则搜不了 qoder）。

## 导入导出

```bash
# 格式：aih 本机原生账号 JSON（与 WebUI「导出 / 导入」同一份），所有 provider 无损往返。
# 文件含明文凭据（token / API key），请妥善保管。
aih export                                    # 全部账号 → aih-accounts-<date>.json
aih export codex claude:1,2 mine.json         # 选择器：provider、provider:编号、或 acct_… 账号引用
aih codex export 3                            # 单个账号（aih codex 3）

aih import mine.json                          # 同一身份更新原账号，新身份新增，重复导入不会多出账号
aih import mine.json --dry-run                # 只解析统计，不写入
aih codex import mine.json                    # 只导入文件里的 codex 账号

aih codebuddy detect                          # 扫描本机已登录账号（CodeBuddy / WorkBuddy 家族与 cline）并入库
```

- **导入来源**：目录、zip（含嵌套 zip）、单账号 JSON、JSONL、手动粘贴的 JSON、CLIProxyAPI 配置与 auth-dir（仅 codex / gemini / claude）、sub2api 的 `sub2api-data` / `sub2api-bundle`、Antigravity-Manager 的 JSON。
- **去重**：同一身份已存在时跳过，不覆盖已有凭据。
  - OAuth 账号按各 provider 稳定的账号标识判断，例如 codex 的用户 ID、claude 的账号 UUID；gemini 和 agy 按邮箱。
  - API Key 账号按 provider + 规范化后的 URL + Key 判断。
- **sub2api 元数据**：`notes`、`proxy_key`、`priority`、`concurrency` 等字段会保存下来，再次导出 sub2api 时原样带回。
- **账号编号**：aih 内部用 `accountRef` 唯一标识账号，CLI 里的数字 ID 只是别名。导入到另一台机器时会重新分配数字。

### 远程自动备份（SSH）

```bash
aih backup add me@backup-host             # 添加目标，可加多个
aih backup add me@vps2 --key ~/.ssh/id_ed25519 --remote-dir ~/aih-backup
aih backup list                           # 目标与最近一次结果
aih backup run                            # 立即备份（默认只传变化的账号）
aih backup restore me@backup-host --dry-run
```

- 账号新增 / 导入（含同身份换凭据）/ 删除 / 启停后由 `aih server` 自动增量备份；token 刷新按 `interval`（默认 360 分钟）周期补跑，事件去抖 30 秒。
- 增量按账号内容 sha256 比对，未变化的账号不重传；远端按 `accounts/<provider>/<acct_…>.json` 存放，`manifest.json` 记录版本与删除墓碑。
- 密码只从 `--password-env` 指定的环境变量读取，不落盘；首次连接记录主机指纹（TOFU），之后不匹配直接拒绝。
- 

## AIH Server（内置网关）

```bash
aih server start                  # 后台启动（不带参数的 aih serve 与之相同）
aih server status
aih server restart
aih server stop
aih server serve --port 9527      # 前台运行
aih daemon status                 # aih daemon 是 aih server 的别名

aih server autostart install      # 开机自启；还有 status / uninstall
aih server config show            # 加 --show-secrets 才显示真实密钥
aih server config set --client-key <key>
```

- **默认监听**：`http://127.0.0.1:9527`。
- **兼容端点**：OpenAI（`/v1/chat/completions`、`/v1/responses`、`/v1/models`）、Anthropic（`/v1/messages`）、Gemini（`/v1beta/...`）。外部工具把 `base_url` 设为 `http://127.0.0.1:9527/v1` 即可。
- **Client Key**：没有配置时，任意 key 都能调用；配置后，请求必须带这个 key。
- **代码更新**：源码有变化时，`aih server status` 会显示 `stale`，执行 `aih server restart` 生效。运行中的请求不会被自动打断。
- **生命周期命令**：`start` / `restart` / `stop` / `status` 管理单实例，不接收端口参数，使用已保存的 Server 配置。
- **自启位置**：
  - macOS：`~/Library/LaunchAgents/com.meadeo.ai_home.plist`（launchd 直接运行 `aih`）
  - Linux：`~/.config/systemd/user/com.meadeo.ai_home.service`（用户级 systemd；无人登录时也要运行，需要启用 linger）
  - Windows：`com.meadeo.ai_home`（默认 Startup VBS；受控文件夹拒绝写 `.vbs` 时自动降级为 ONLOGON 计划任务，运行 `~/.ai_home/run/aih-server-serve.cmd`）

### 模型别名与调度

- **模型别名**（WebUI 设置页）：把对外的模型名映射到真实模型，支持通配（如 `claude-*`）和优先级。同名的多条规则按优先级组成 fallback 链。通配规则不会出现在 `/v1/models` 列表里，但请求时照常解析。
- **选号**：按各账号的剩余额度加权。
- **熔断**：429 和额度耗尽按（账号, 模型）熔断。某账号的一个模型被限流，它的其他模型照常可用。
- **降级**：某个别名目标在所有账号上都不可用时，自动降级到下一条优先级的别名。
- **单次会话改写（`--model-alias`）**：`aih <cli> <id> --model A --model-alias B` 让**本次启动**请求 A 时实际用 B；省略 `--model` 时任何模型都落到 B。和上面的持久别名是两回事——它不落库、退出即失效，优先级更高（在别名解析之前生效），换 provider、选号都不受影响。
  - 送达方式按 CLI 能力分两种：claude / codex 走自定义请求头；gemini、codebuddy 家族、kimi、cline、opencode 这类没有可追加头的原生 CLI，把规则编进网关 base URL 的路径前缀（`/-/ma/<token>`），网关在路由匹配前剥掉。
  - qoder / zcode 的推理地址写死在客户端里、没有注入点，只能在启动时改写 `--model`，因此**必须同时给 `--model`**。

### 图片生成与编辑

- **接口**：`POST /v1/images/generations`（文生图）和 `POST /v1/images/edits`（图生图）。
  - 请求字段兼容 OpenAI：`model`、`prompt`、`n`（1–10）、`size`、`quality`、`response_format`。
  - 编辑接口接受 multipart 上传或 JSON data URL，支持 png / jpeg / webp，单张不超过 4 MiB，最多 16 张，可带 `mask`。
  - `response_format=url` 时，图片存入本机 blob 存储，返回 `/v1/blobs/<id>`。
- **按账号类型选择实现**：
  - API Key 账号：直通上游的 Images API。
  - codex OAuth 账号：使用 ChatGPT Codex Images（`gpt-image-2`，最多 5 张参考图）。
  - agy / gemini OAuth 账号：`gemini-*-image` 系列模型。
  - grok OAuth 账号：xAI Images（最多 3 张参考图）。
- **报错**：某个 provider 或模型不支持的参数会明确报错，不会被静默丢弃。

## MCP 选择

AIH 管理的 MCP 来自统一注册表 `~/.ai_home/mcp/registry.json`：内置 `aih_remote`（工作区工具桥），可追加自定义 stdio MCP。控制分三层：

- **账号级**：WebUI「账号 → 运行设置 → MCP」，`自动 / 手动选择 / 全部关闭`。账号策略是硬天花板，会话只能收窄。
- **会话级**：`aih codex --mcp aih_remote,github`、`--no-mcp`、`--mcp-profile work`、`--mcp-status`。选择会校验账号策略；未配置的 id 直接报错。
- **共享桥**：`aih server config set --mcp-bridge-sharing global|workspace|off`（默认 `global`），也可在 WebUI「开发工具 → 应用管理 → Codex 高级设置 → MCP」切换。`global` / `workspace` 用一个 daemon 服务多个会话，`off` 回到每会话一个桥；Windows 当前回退为每会话一个桥。
- **原生 MCP 安装**：WebUI「开发工具 → 插件与资源 → MCP → 安装资源」把 MCP 写进指定 Provider 自己的配置，支持 stdio（command / args / cwd / env）与 HTTP / SSE（URL / headers）；它不走账号 MCP 策略。CLI 示例：

```bash
aih mcp add github --command npx --arg -y --arg @modelcontextprotocol/server-github --provider claude
aih mcp add sentry --transport http --url https://mcp.sentry.dev/mcp \
  --header "Authorization: Bearer $TOKEN" --provider claude
```

  Codex 只支持 Streamable HTTP（不支持 SSE）；Cline 的远端 MCP 尚未声明，会明确返回不支持。

外部注册表 MCP 统一以 `<id>.<tool>` 暴露，避免与原生工具重名；本地 CLI 通过 stdio 前缀代理挂载。配置集格式：

```json
{"profiles": {"work": ["aih_remote", "github"]}}
```

Tab 补全候选 = Provider 原生 MCP ∪ 账号允许的注册表 MCP；`--mcp-status` 会打印当前解析结果、共享模式与配置集。

## Skill 安装与接管

- **WebUI**：开发工具 → 插件与资源 → Skill → 安装资源；组卡片按 Provider 显示已启用/未启用，详情里逐项启停。
- **CLI**：`aih skill install <skillDir> --provider <id>`、`aih skill enable|disable <id> --provider <id>`、`aih skill list`、`aih skill doctor`。
- **未托管目录**：`aih skill adopt <id> --provider <id>`。只认领内容与包一致的目录，不移动、不重写文件；
  用 `install` 指向与目标目录内容一致的源时也会自动接管。
- **链接投影**：`aih skill install <skillDir> --provider <id> --link`，或在 WebUI 安装时勾选「使用链接投影」。
  Provider 目录指向 `managed-resources/skills/<digest>` 共享快照；macOS/Linux 用 symlink，Windows 用 junction。
  停用只移除链接、快照保留；已托管的复制目录在 digest 一致时可迁移为链接。

> 资源去重：默认仍是目录复制，可选择 link 投影。macOS 上 Claude / Codex / CodeBuddy / CodeBuddy CN / Gemini
> 已实测可加载软链接 Skill；Windows 复用 `artifactstore` 的 junction 实现，CLI、临时 server/WebUI
> 与已安装 `AihServerWindows` 任务端到端已实测。未设置 `AIH_PACKAGE_ROOT` 的旧 run.cmd
> 由 server 自动发现 `<AIH_HOME_DIR>/pkg` 下的完整发行包。
> 详见 `docs/testing/2026-11-25-skill-symlink-and-adopt.md`。

## Web UI

服务启动后打开 `http://127.0.0.1:9527/ui/`。WebUI 和管理接口即使从本机访问，也需要 Management Key（见下文）。

<p align="center">
  <img src="docs/assets/webui-mock.png" alt="AI Home WebUI 账号调度状态与 MCP 策略面板示意（示例数据）" width="560" />
  <br />
  <sub>示意图（示例数据）：展示 <code>127.0.0.1:9527/ui/accounts</code> 中的账号可调度/冷却状态与 MCP 自动策略，不包含真实账号信息。</sub>
</p>

页面：

- 仪表盘
- 账号管理：登录、额度、导入导出、按账号打开桌面 App 或终端
- AI 会话：网关会话，以及各 provider 的原生会话续写
- 模型用量
- 模型目录
- 开发工具
- AI 生图
- Server 管理、SSH 开发机
- 设置：Server 配置、模型别名等

手机上有单独的移动端布局，也可以作为 Web App 安装。

### 账号浏览器

WebUI 的 OAuth 任务可以直接点「在内置浏览器打开」，在服务端的 Edge 里完成登录；浏览器 Profile 与 Cookie 按账号隔离，登录态在关闭前落盘、重开时可复用。macOS 的屏幕录制/辅助功能授权集中在 `AI Home.app`，升级 Server 不需要重复授权；Windows 使用对应的 helper。

注意事项：

- 需要真实账号密码与二次验证的步骤只能由你本人完成。
- `navigate` 会拒绝回环/私网地址；页面内部的跳转不受此限制。
- 账号浏览器的代理、登录态和平台限制以 WebUI 与产品页的当前说明为准。

## 远程 Server 与 SSH 开发机

只有三个概念：

- **Server**：运行网关和管理接口，持有账号、模型、会话、SSH 配置。
- **Client**：浏览器 / Web App 和 CLI，可以保存多个 Server 并随时切换。
- **SSH 开发机**：由 Server 保存的 SSH 连接与工作区，用于远程开发。

客户端连接 Server 只需要 **Server URL + Management Key**。

- Management Key 具有完整管理权限，所有可信客户端共用同一把。
- 跨不可信网络时，请通过 HTTPS、VPN 或受控隧道暴露 Server。
- 浏览器会把 Server URL 和 Management Key 存在浏览器存储里，只应在受信任的浏览器里使用。

在 Server 上开放局域网访问：

```bash
aih server config set --open-network --generate-management-key
aih server restart
aih server config show --show-secrets   # 查看密钥（只在受信任的终端里用）
aih server config show --show-secrets --qr  # 手机扫码填写 Server URL 和 Management Key
aih server config show --show-secrets --qr --qr-url https://aih.example.com
```

把 Server 暴露到公网时，用 `aih edge` 生成 frp / nginx / caddy 配置（先校验后落地，失败自动回滚）：

```bash
aih edge status                          # 查看本机入口转发现状
aih edge plan frpc --remote-port 9527     # 预览配置改动
aih edge apply frpc --remote-port 9527    # 写入配置（--dry-run 只预览不写）
```

WebUI「开发工具 → 入口与转发」是同一套配置的界面。

在另一台机器的 CLI 上保存并切换 Server：

```bash
aih server add home --url http://192.168.3.181:9527 --management-key "<management-key>"
aih server ls          # 只显示是否已配置密钥，不输出原文
aih server use home
aih server remove home
```

浏览器里在「Server 管理」页填写同样的 URL 和 Management Key。已认证的客户端可以在该页轮换密钥，也可以在 Server 上执行 `aih server config set --generate-management-key`。

手机可在 Management Key 输入框旁点「扫描二维码」，识别终端里的凭据二维码，填入地址和密钥后再提交。二维码包含完整管理密钥，只应展示给你信任的设备。`--qr` 默认从监听配置和可用网卡选择地址；公网、HTTPS 或 VPN 地址可用 `--qr-url` 指定。终端二维码需要足够的窗口宽度；过长的自定义密钥可能超过二维码容量，仍可手动输入。

普通配置更新和空白输入会保留已有 Management Key。清理密钥会关闭管理面，必须显式执行 `aih server config set --clear-management-key --confirm-clear-management-key`，随后重启生效。诊断和页面验收应使用隔离数据目录，保留用户正在使用的密钥；不要临时替换后再清空。

部署到远端服务器（二进制，不在远端装依赖）：

```bash
npm run pkg:build -- --targets linux-x64           # 产出 dist/release/aih-<version>-linux-x64.run
npm run deploy:server -- --ssh me@host --artifact dist/release/aih-<version>-linux-x64.run
npm run deploy:server -- --ssh me@host --artifact <包> --dry-run  # 只打印上传路径与安装脚本，不连远端
```

安装脚本会停旧服务、把上一版留成 `aih.prev`、换上新二进制、`aih server autostart install` 后重启并轮询 `/readyz`，失败自动回滚。Windows 目标自动改用 `scp` + PowerShell。细节见 [安装](#安装)。

> `aih codex` 等使用的内置 `.aih-server` 是 provider 的启动 profile，和这里保存的远程 Server 是两回事。

## 持久会话

`aih` 用 tmux 把每个 CLI 会话放在后台持久进程里，关终端、SSH 断线、合盖睡眠都不会丢。直接运行总是**新建**会话；要回到已有会话用 `sessions` 选择器，要接着上一段对话用 `resume`。

```bash
cd ~/projA && aih claude     # 新建会话（AIH Server）
aih resume                   # 跨 provider 选一段会话继续（可带关键词过滤）
aih claude sessions          # 列出 claude 所有账号和 AIH Server 的会话，选中后按 Enter 进入
aih claude 1                 # 用 1 号账号新建会话
aih claude sessions 1        # 只看 1 号账号的会话
aih claude 1 -S debug        # 具名会话：不存在就新建，已存在就进入
aih claude 1 -R              # 接管本项目最近的会话（原来的终端被挤下线）
aih claude 1 -M              # 镜像本项目最近的会话（两边同屏，谁都不挤掉谁）
aih claude resume            # 续接最近一段对话（翻译成各 provider 的原生 resume）
aih claude 1 resume <会话ID> # 指定账号 + 指定会话续接
aih claude fork              # 从最近一段分叉出新会话（原对话不动）
aih ss                       # 所有工具的会话总览（--list 只预览）
```

- **空闲回收**：打开 `aih ss` / `aih <cli> sessions` 时，以及 `aih server` 每 30 分钟，会回收空闲会话。空闲超过 1 天（`AIH_SESSION_IDLE_TTL_MINUTES`，默认 1440）直接释放；空闲会话最多保留 10 个（`AIH_SESSION_MAX_IDLE`），超出按最久未活动优先淘汰。有客户端附着的会话永不回收；「最近激活」取输出与附着/交互时间的较大值，所以差一分钟到期时被打开会重新计时。`AIH_SESSION_REAP=0` 关闭回收。
- **跨 provider 续聊**：`aih resume [关键词]` 不指定 CLI，按标题过滤后直接续；`--provider` / `--account` 收窄范围，`--limit` 控制条数，`--json` 给脚本用。
- **选择器标记**：`⠿/⠋…` 运行中（本轮在跑，逐帧转圈）、`◐` 等待输入、`○` 空闲（进程或 tmux pane 仍在）、`✕` 已结束（只能按 ID 续接）。原生会话关闭终端后仍会以「已结束」保留 24 小时；更早的历史用 `aih <cli> sessions --history`。列表按显示宽度裁列，`aih ss` 与 `aih <cli> sessions` 都可以直接上下选择、Enter 进入。
- **范围规则**：在普通项目目录只显示本项目；在 `$HOME` 或当前目录没有会话时显示全部项目，`--all-projects` 可强制全部。进入会话前会先切到会话所属项目目录；`aih ss <TAB>` 会补全有会话的项目路径。
- **最新消息**：宽屏列表增加「最新消息」列（`我 · …` / `AI · …`），从原生 transcript 尾部读取并随 2s 刷新更新；窄屏会优先保留标题、去掉最新消息/ID 等辅助列，完整内容可在 `d` 详情查看。
- **首帧**：TTY 下先用 30 分钟内的 `ss-rows.json` 缓存立即渲染（无缓存显示「正在加载会话…」），完整采集由后台立即刷新接管，不再阻塞终端 2~3 秒。
- **关闭语义**：`x` 关闭选中的 tmux 会话，或把已结束的原生会话从列表移除；`X` 关闭全部空闲 tmux 会话并移除列表里的已结束会话（24 小时后或会话重新运行时恢复可见）。
- **Subagent**：Provider 明确标记的 subagent 会话默认折叠在主会话下面，主行显示 `▸`；按 `Space` 展开为 `↳ <agent> · <标题>`，再按一次折叠。`--list` 与 provider sessions 的非交互表格默认只显示主会话，不把 subagent 当独立会话。
- **长参数**：`-S`、`-R`、`-M` 是 aih 自己的开关，对应 `--session`、`--aih-resume`、`--aih-mirror`；它们不会吞掉原生的 `--resume` 等参数。
- **续接与分叉**：`resume` 把「接着上次聊」翻译成各 provider 的原生恢复参数；`fork` 从上一段对话分叉出新会话、原对话不动（无分叉能力的 provider 会明确拒绝）。不带 ID 时用「最近一段」（cline 必须给 ID，kimi / kiro 的入口在 TUI 内）。对应关系见 `aih <cli> resume --help`。
- **原生透传**：`aih <cli> -- <任意原生参数...>` 把 `--` 之后逐字交给原生 CLI，即使撞上 aih 的保留字（`ls`、`login`、`resume`…）也不会被拦截。
- **socket 命名**：交互式 provider/harness 启动时注册到持久会话表，socket 为 `aih-tmux-<provider>`；`aih ss` 通过持久注册表发现并 attach。`aih ss` 本身只读，不会创建 tmux 会话。

tmux 常用操作（指挥键 `Ctrl-b`：先按 `Ctrl-b` 松开，再按下一个键）：

| 想做什么 | 怎么做 |
|---|---|
| 暂时离开、让它在后台继续跑 | `Ctrl-b` 然后 `d` |
| 往回翻历史 | 鼠标滚轮，或 `Ctrl-b` 然后 `[`，按 `q` 退出（保留 5 万行） |
| 彻底结束会话 | 在工具里用它自己的退出命令正常退出 |
| 强制结束卡死的会话 | `tmux -L aih-claude-<accountRef> kill-session -t <会话名>` |

不想用 tmux：`AIH_NO_PERSIST=1 aih claude 1`，直接前台运行，断线即丢。

在另一台电脑接着干：`ssh` 回到这台机器，进入项目目录，运行 `aih claude sessions` 选中原来的会话即可。

### 自动换号（原生模式）

用 `aih codex 1`、`aih claude 2` 这种**指定账号**的启动方式时，账号是进程启动时读进内存的。打开自动换号后，额度见底、或上游返回 429 并给出恢复时刻时，aih 会用下一个可用账号重启这个会话，并**续接同一段对话**——不用退出，也不用再手动 `resume`。

```bash
aih codex auto-switch on --remaining 10   # 剩余 ≤10% 就换；省略 --remaining 则跟随 threshold_pct
aih codex auto-switch status              # 查看开关与阈值
aih codex auto-switch off
```

- 默认**关闭**，设置是全局的（额度事实与账号池本来就跨 provider 共用一套）。
- 只影响原生模式。`aih codex`（走 AIH Server）由网关按池调度账号，不需要换号。
- 会话内随时按 **Ctrl-Alt-A** 手动换到下一个可用账号。
- 429 只有在上游给出恢复时刻时才换（没有时刻的短促限流等它自己过去，避免白折腾）；恢复时刻不足 1 分钟不换，超过 24 小时的提示按 24 小时封顶。命中过的账号在冷却期内不会被选为目标。
- 换号时标题显示 `⇄ Codex 已自动换号 1→2`，上一段对话的内容仍在；旧账号的 tmux 会话只是被分离，不会被杀掉。
- 只影响本次会话：`AIH_RUNTIME_USAGE=auto_switch=1,auto_switch_remaining=100 aih codebuddy 1`。

## 外部 harness

`aih harness` 把外部 agent harness（`pi` / `dsh` / `dsh-tui`）接到某个 provider 的某个账号上。harness 自己不发请求，经本地网关转发，所以账号、选号、熔断、模型别名全都复用网关那一套。

```bash
aih harness                                        # 列出可用的 harness
aih harness pi --provider codex --account 2        # 用 codex 2 号账号跑 pi
aih harness pi --account codex:2                   # 同上，简写
aih harness pi --provider codex --model gpt-5 --model-alias gpt-5-mini
aih harness pi --provider codex --json             # 只打印解析结果（脚本 / CI 用）
```

不给 `--model` 时用该账号的默认模型；`--model-alias` 与 CLI 上的同名开关语义一致，都是本次启动的临时改写。

## 用量统计

```bash
aih usage                                   # 按 provider / 模型统计 token 与费用
aih usage models --from 2026-10-01 --to 2026-10-07
aih usage sessions
aih usage scan                              # 重新扫描本地会话日志
aih usage recalculate-costs                 # 用当前价格表重算历史费用
```

## 每日签到与活动福利

```bash
aih claim                  # 默认跑全部支持的 provider
aih claim --dry-run        # 只看今天有什么可领，不执行
aih claim qoder zcode      # 只跑指定的
aih claim --account 2      # 只跑某个账号
aih claim --json           # 机器可读
```

支持：`codebuddycn` / `workbuddycn` 每日积分，`qoder` / `qodercn` 每日 100 Credits（10:00 UTC+8 重置），`zcode` 活动窗口领取（默认先裸领，只有上游回 3007 才解一次无痕验证）。

## SSH 图片粘贴

通过普通 SSH 在远端运行 `aih <cli> <id>` 时，如果本地终端支持 OSC 5522，或者能通过 OSC 52 读回图片，直接粘贴（或按 `Alt+V` / `Ctrl+V`）就能把剪贴板图片发过去。

- 诊断：`aih ssh-clipboard probe --json`。
- 终端不支持时，可以改用 `aih ssh user@host -- aih claude`，或 `aih clip-agent start` 配合 SSH RemoteForward。

## 插件

工具箱仅显示实际已安装的插件、Skill 与 MCP，不内置或分发演示插件。使用正式发布的插件包，并核对其来源、版本、签名和权限后安装。

```bash
aih plugin list --json
aih plugin doctor --json
```

AIH 签名插件宿主与各 Provider 原生资源分别管理；宿主适配能力不代表已经安装插件或已验证插件运行。

## 终端集成（补全 / 打错纠正）

```bash
aih shell status                 # 当前 shell + 各 shell 的安装状态
aih shell plan                   # 只打印将要写入的片段（不写文件）
aih shell apply                  # 写入当前 shell 的 rc，带备份
aih shell apply --all            # 本机装了的每个 rc 型 shell 都写一遍（不含 cmd/Clink）
aih shell doctor                 # 逐项体检（语法 / 是否最新 / 入口真能出候选）
aih shell remove                 # 摘掉 aih 写入的那一段
```

cmd 用户（需先安装 [Clink](https://chrisant996.github.io/clink/)）：

```bat
:: 安装 / 查看 / 体检 / 移除
aih shell apply  --shell cmd
aih shell status --shell cmd
aih shell doctor --shell cmd
aih shell remove --shell cmd
```

PowerShell 5.1 / 7 用户：

```powershell
# 安装 / 查看 / 体检 / 移除
aih shell apply  --shell powershell
aih shell status --shell powershell
aih shell doctor --shell powershell
aih shell remove --shell powershell
```

示例验证（2026-11-25）：

| 环境 | 结果 |
|---|---|
| bash 3.2.57 / 5.3.20 | `status / plan / apply / apply --all / doctor / remove` 全部 exit 0；`apply --all` 在隔离 HOME 中写入 zsh/bash/fish/sh，doctor 全绿 |
| zsh 5.9 | `aih ls buddy`、`aih ls budd`、`aih ls '*buddy*'`、`aih ls --scope codebuddy workbuddy` 全部 exit 0；6 条 shell 命令同样全部 exit 0；`aih ls *buddy*` 不加引号会 `no matches found` |
| PowerShell 5.1 / 7.7（便携） | `apply / status / doctor / remove` 全部 exit 0，remove 后重新 apply 正常；5.1 与 7 分别写入各自 profile；`--check` / `--session` 候选正常 |
| cmd + Clink 1.9.37 | `apply / status / doctor / remove` 全部 exit 0，remove 后重新 apply 正常；普通 cmd 的 Tab 补全已实机验证 |

bash / zsh 的验证使用隔离 HOME；PowerShell 与 cmd 为真机 profile 实际应用。Clink 细节见 [Clink 支持](docs/product-integrity/clink-cmd-completion-2026-11-25.md)。

支持 **zsh / bash / fish / PowerShell（5.1 与 7.x）/ cmd（Clink）**。装上之后：

- `aih <TAB>` 列出所有命令与 CLI，`aih co<TAB>` 补到 provider，`aih codex <TAB>` 列出该 CLI 的动作、账号 id、以及**你自己用过的那几条命令**（来自 shell 的活历史）。
- 位置感知的深一层补全：`aih codex resume <TAB>` 直接给**该 CLI 自己最近 10 条会话**（id + 标题 + 时间，zsh 一次 TAB 进入菜单，↑/↓ 挑；fish/pwsh 用各自的候选 UI），`aih codex set-default <TAB>` 给账号 id 与 `.aih-server` 档，`aih server config set --<TAB>` 给服务端配置选项（由 Go 的共享 config schema 生成，和 `config list` / `--help` 同源）。
- **会话存储按账号投影 ≠ 读不到**：cline / kiro / qoder / qodercn / grok 的会话存在账号投影里，但账号隔离只针对凭据——读取器会枚举**每个账号**的存储再合并，所以 `aih cline sessions --history`、`aih cline resume <TAB>` 都能列出它们的会话（cline 实测 53 条）；一条都没有时明确回「本机还没用过」，不再拿「账号隔离」当借口。
- 命令打错时不再只报 `command not found`：`ahi`、`aih codx`、`gti status` 都会列出最接近的候选（相邻字母写反 / 打错一位 / 缩写 / 前缀 / 历史），**确认序号后才运行**；输入 `e` 把纠正后的命令放回命令行自己编辑。
- 确认过的纠正会被记住，下次同一个错法排第一；用 `aih shell typo` 查看，`aih shell typo --forget <打错的命令>` 遗忘。
- 写入前先让**该 shell 自己的解析器**验一遍片段语法（`zsh -n` / `bash -n` / `fish -n` / PowerShell Parser），语法不过就拒绝写入——宁可失败，也不给一个打不开的 rc。

只动 rc 里 `# >>> aih:shell >>>` 标记之间的一段，其余内容逐字节保留；写入前备份到 `<rc>.aih-backup-<时间戳>`，并原子替换。rc 目标固定落在宿主家目录（沙箱会话里不会写进投影目录）。

**cmd.exe** 原生没有参数级 Tab 补全；安装 [Clink](https://chrisant996.github.io/clink/) 后执行 `aih shell apply --shell cmd`，会在 `%LOCALAPPDATA%\clink\aih.lua` 写入 Lua 生成器，普通 cmd 新窗口由 Clink AutoRun 自动加载。默认只补纯值（cmd 常见 936 代码页），设置 `AIH_CLINK_DESCRIPTIONS=1` 可带说明；详见 [Clink 支持](docs/product-integrity/clink-cmd-completion-2026-11-25.md)。

## 开发

环境：Go 1.26+、Node.js 22 或更新版本，并提供内置 `node:sqlite`。

测试：

```bash
go test ./...                 # Go 主测试
cd web && npm run test:unit   # WebUI 现有单测（chat-runtime）
```

构建与运行：

```bash
npm run web:install   # 首次构建 WebUI 前安装 web/ 依赖（pnpm install）
npm run go:build      # 构建 Go Server + CLI -> bin/native/<platform>-<arch>/
npm run build         # 构建 WebUI -> web/dist
npm run web:dev       # WebUI 开发服务（PORT=5180）
aih server start      # 启动本机 Server（127.0.0.1:9527）；aih serve 等同
```

WebUI 改动后重新 `npm run build`，再 `aih server restart` 生效。

Web Terminal 缩放性能可用隔离的全屏 PTY 和 Chromium 测量，不会连接或重启正在运行的 Server：

```bash
npm run web:terminal-bench -- --browser /path/to/chromium --runs 3
```

输出包含手柄按下处理时间、首帧及 1.5 秒模拟拖拽的帧间隔（毫秒）、浏览器布局工作时间（秒）和最终终端行列数；基准还通过浏览器鼠标输入检查八个缩放手柄、拖动跟随及 PTY 收敛。真实鼠标测试分别记录全程及浏览器收到第一个拖动事件后 300 ms 内的帧间隔，也记录窗口样式与最近一次已接收指针的位置差（像素）和 CDP 调用耗时；这些均非屏幕呈现延迟，短时段的样本数也可能很少。`--continuous-output` 在拖动时持续输出并检查更新，`--compare-styles` 在同一页面交替测试样式写入优化，`--compare-blur` 比较拖拽期间暂停背景模糊的效果。结果受设备和系统负载影响，比较时应使用相同浏览器、窗口尺寸和参数。更多选项见 `npm run web:terminal-bench -- --help`。

账号扫描「跳过摘要」toast 的真实浏览器 E2E（需要已启动 Server、已构建 WebUI，并安装全局 `playwright-cli`）：

```bash
npm install -g @playwright/cli
AIH_MANAGEMENT_KEY="$(aih server config get managementKey --show-secrets)" \
  node scripts/verify-account-scan-toast.mjs
```

可选 `AIH_WEBUI_URL`（默认 `http://127.0.0.1:9527/ui/`）与 `AIH_TOAST_SCREENSHOT`（保存截图）；说明见 [docs/testing/account-scan-toast-e2e.md](docs/testing/account-scan-toast-e2e.md)。

贡献者与 agent 的工作约定见 [AGENTS.md](./AGENTS.md)。
