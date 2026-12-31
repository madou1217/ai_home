# Server 与连接

AIH Server 管理账号、模型和推理请求，并提供 Web 工作台。先确认本机服务状态，再选择需要操作的 Server。

## 启动本机服务

```sh
aih server status
aih server start
```

默认本机入口为 `http://127.0.0.1:9527`，Web 工作台为 `/ui/`，兼容推理入口为 `/v1`。默认监听回环地址；远程设备不能直接访问你自己的回环地址。

### 如何确认服务进程

`aih-server` 是 Go 可执行文件，直接处理 Web 工作台、管理接口与推理请求。`/v0/node-rpc/` 是设备节点接口的兼容路径，不是 Node.js 服务。旧的 `--front-door` 参数不会开启反向代理。

在服务所在设备上，用 `aih server status` 的 PID 和端口核对监听进程。以下示例使用默认端口：

```sh
# macOS
lsof -nP -iTCP:9527 -sTCP:LISTEN
# Linux
ss -lntp 'sport = :9527'
```

进程树中的 `node` 可能是共享的 JavaScript 插件宿主、插件启动器或 MCP 工具。插件宿主通过本机 IPC 与 Go 通信。这些进程不能用来推算看台的「运行中」数量；看台按仍存活的受管启动实例计数。

- `aih plugin list` 显示插件配置和能力投影。「已投影」表示实例在当前代次提供能力，「排空中」表示只在旧代次提供能力。两者都不是进程数。
- `aih plugin doctor` 显示插件运行时状态和目标实例数。如有宿主 PID，它可能指向共享的 JS 宿主，也可能是某个独立插件进程。网关 PID 仍以 `aih server status` 为准。

使用管理密钥调用 `GET /v1/management/status`，核对 `backend` 是否为 `go-core`。查看响应耗时请用 `GET /v1/management/metrics`，旧版 `/v0/management/metrics` 不提供 `route_latency` 明细。

`route_latency` 按请求方法和路由模板统计当前进程启动以来的非流式响应。`response_budget_ms` 为 300，`over_budget` 是超标次数，`max_ms` 是最长耗时。`accepted` 统计 202 响应，不代表业务已完成。流式响应另计入 `streams`。浏览器到远程设备的往返耗时需在浏览器里另测。

已有服务运行时先查看状态和活跃任务。重启、停止的具体语义以当前二进制的帮助为准：

```sh
aih server --help
aih server autostart status
```

## 添加和选择 Server

1. 打开 Web 工作台的「Server」。
2. 添加名称、实际可访问的 Server URL 和该 Server 的 Management Key。
3. 点击「探测并保存」，核对连接到的设备与服务身份。
4. 选择该 Server，再打开账号、模型或开发工具，确认标题与清单已更新。

CLI 可以直接选择 Server 并查看账号池，无需先切换默认连接：

```sh
aih server ls                            # ↑↓ / Tab 选择，Enter 或鼠标点击查看
aih ls --server                          # 同一个选择页，也可选本机
aih ls --server "Windows - MeaDeo"        # 直接按名称查看，不更改默认 Server
aih codex ls --server windows             # 保留与本机一致的 Provider 筛选
aih server ls --json                      # 脚本读取配置清单
aih server use <id-or-name>               # 只有需要更改默认连接时才用
```

账号视图内按 `q` / `Esc` 返回 Server 列表，也可点击左上角 `‹ Server`；选择页再次按 `q` / `Esc` 退出。`--server` 支持完整名称、ID 或唯一名称子串；`<id-or-name>` 替换为列表中实际存在的配置。所选 Server 的账号与文件所在设备可能不同于浏览器所在设备。添加配置不会自动安装目标设备的软件或启动其业务。

## 两种凭据

Management Key 用于管理账号、配置和服务。客户端 API Key 用于推理调用；二者应按实际入口分别配置。不要把密钥放入公开命令、截图、问题描述或 URL。

已有本机配置可以用 `aih server config show` 查看，默认不显露秘密。需要修改配置时先查看 `aih server config --help`，按字段设置；不要为查看状态生成新密钥。

## 远程连接

使用受信任的 HTTPS 地址或既有受控隧道。连接先通过认证和身份核对，再验证一项实际请求。Server 管理连接正常仅证明管理面可达；SSH 工作目录、原生工具链和模型上游分别检查。
