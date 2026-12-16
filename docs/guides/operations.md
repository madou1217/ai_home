# 运行管理

Server 状态、模型调用用量和客户端凭据分别反映不同内容。操作前确认当前 Server；CLI 的部分命令直接读取本机数据库，需要区分数据来源。

## 查看服务与用量

```sh
aih server status
aih usage --help
aih usage stats
```

Web 工作台从「模型用量」按页面支持的时间、Provider 和模型查看记录。`aih usage` 读取本机历史与用量投影；切换远程 Server 不会将远程历史自动复制成本机记录。

Token 与成本取决于已采集记录、上游返回的 usage 以及价格表。缺少上游用量或价格时，不能把空值当成零费用；它不是上游账单。

## 让一条外部命令走代理

在已配置 AIH Server 和代理出口的主机上，直接在命令前加 `aih`。不带 `--proxy` 时自动选择可用出口；末尾加 `--proxy` 也表示自动选择。工具仍需安装在本机，权限与原命令相同。

```sh
aih git pull --proxy
aih brew install wget
aih apt update
aih npm view react version --proxy=us,sg
aih curl -I https://example.com --proxy http://127.0.0.1:7890
```

- `--proxy` 后按 Tab 选择节点、地区或当前代理池 `pool`，也可指定节点名称或稳定 ID。`AIH_COMMAND_PROXY` 可设置默认选择器；命令行参数优先。自有 HTTP(S) 代理地址不需要 Server；含密码时请用环境变量传入，避免写进命令历史。
- 简写从 `PATH` 查找可执行程序，AIH 内置命令和 Provider 优先。遇到同名命令、路径或工具自身的 `--proxy` 参数，用 `aih exec --proxy=auto -- <命令> [参数...]`。也可用 `aih -- <命令> [参数...]`。简写中的 `--` 及其后续参数会保留给工具。
- 代理只作用于本次进程及其子进程，不修改系统或 Git 配置。AIH 不自动提权、不重跑外部命令；需要管理员权限时在已获授权的环境中运行。指定出口失败不会由 AIH 改为直连。
- 支持读取 HTTP(S) 代理环境的程序，并适配 Git HTTPS、Git SSH 和 OpenSSH。受管出口限公网 80/443；GitHub SSH 默认 22 端口会连接到其 443 端点。已有自定义 Git SSH 命令时不会静默覆盖。忽略代理变量、另有强制网络配置或交给独立守护进程下载的程序，不能保证流量经过代理。

Windows 可用 `aih winget search --source msstore --id 9P7VBBBC49RB --proxy` 查询商店。WinGet 不读取通用代理变量，AIH 自动传入它的 `--proxy`。使用受管节点时，仅 WinGet 使用短时、随机端口的匿名本机 HTTP 入口，存续期间其他本机进程也能连接；结束即关闭。不要同时传 `--no-proxy` 或含认证信息的代理 URL。AIH 不会为它修改机器级策略。商店授权、系统服务及外部安装器的网络不由这个参数保证。

`aih ssh` 是内置剪贴板命令，使用原生 OpenSSH 代理时请写 `aih exec --proxy=auto -- ssh -T git@github.com`。使用带认证的 Git 代理时，请不要再通过 `-c` 覆盖 `credential.helper`，避免临时密码被保存。

更多用法见 `aih exec --help`。

## Windows 商店与应用启动记忆

在 Windows 桌面会话中，进入「应用看台 → 启动应用」，搜索「商店」或 `Microsoft Store`。打开后在商店中选择软件并获取。安装完成后，回到启动窗口点「刷新应用目录」，不用等缓存过期。也可以运行 `aih app 商店`、`aih app --list --refresh`。

- 商店通过 **Windows 系统网络** 联网和安装，无需记住代理。AIH 不改变系统代理，也不把商店下载标成已走 AIH。需要代理查询或下载时，用上面的 `aih winget`。
- 看台和 `aih app` 按应用共享网络设置，默认在成功启动后记住。取消勾选「记住本次网络设置」或加 `--no-remember` 只是不覆盖原设置；想临时直连，用 `aih app <应用> --network-mode direct --no-remember`。也可在看台「只保存设置」，不启动程序。
- `aih app --profile <应用名、别名或 ID>` 查看，`aih app --profile <应用> --proxy=jp` 编辑，`aih app --forget-profile <应用>` 重置。只保存网络选择，不保存代理凭据；节点与地区会重新解析。严格隔离须从看台启动，CLI 不会自动降级。
- `aih git`、`aih npm` 等外部命令仍是单次代理，不读取应用启动记忆。要给这些命令设默认出口，用 `AIH_COMMAND_PROXY`。

## 客户端 API Key

```sh
aih client-keys --help
aih client-keys list
```

当前 CLI 支持创建、轮换、启停、删除、命名与统计。创建或轮换只显示一次完整 secret；列表展示前缀。先准备客户端配置，再进行会中断现有客户端的轮换或停用。

当前实现的客户端 key 限流字段用于存储和展示，CLI 明确标为尚未执行。不能将 `max-concurrency`、`rpm`、`tpm` 或每日 token 字段写成已经强制生效的配额保障。Server 的全局与账号限制是另一套配置，查看 `aih limits --help` 后按实际支持的字段使用。

## 排查一次请求

记录当前 Server、客户端运行方式、Provider、模型、时间与实际错误；再核对账号状态、服务状态和对应日志。对外分享时遮蔽密钥与用户内容。短请求返回完整响应后，继续用自己的真实任务确认工具调用、长上下文与恢复行为。
