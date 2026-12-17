# Process 插件运行时（语言无关）

> 目标：插件语言不限定，宿主框架保持 Go。Node 插件继续走 Node 宿主；
> Python / Go / Rust / 任意可执行程序走本协议。

## Manifest

```json
{
  "manifestVersion": 1,
  "protocolVersion": 1,
  "pluginId": "demo.account",
  "version": "1.0.0",
  "engines": { "aih": ">=1.0.0" },
  "runtime": "process",
  "entry": "main.py",
  "exec": {
    "argv": ["python3", "main.py"],
    "env": ["DEMO_TOKEN"]
  },
  "permissions": {
    "network": [],
    "filesystem": { "read": ["state"], "write": ["state"] },
    "secrets": [],
    "environment": ["DEMO_TOKEN"]
  },
  "contributes": [
    { "id": "account.login.demo", "capability": "account.login", "version": 1 }
  ]
}
```

- `runtime`: `node`（默认）或 `process`。
- `exec.argv`: 进程命令；相对路径以插件目录为 cwd。
- `exec.env`: 只允许引用 `permissions.environment` 中声明的变量。
- process 插件只允许控制面能力：`account.*`、`pricing.*`、`model.catalog`、
  `model.metadata`、`quota.probe`、`usage.scan`、`provider.descriptor` 等；
  `ui@1` 的签名自带界面与 Node 使用[同一套视图契约](ui.md)。

## 线协议

stdin/stdout 行分隔 JSON，一行一个请求/响应：

```json
{"id":"1","method":"prepare","params":{"generation":1,"plugins":[{"instanceId":"demo","manifest":{}}]}}
{"id":"1","result":{"state":"prepared"}}
{"id":"2","method":"invoke","params":{"generation":1,"contributionId":"account.login.demo","value":{"schemaVersion":1,"kind":"start"}}}
{"id":"2","result":{"status":"waiting_user","verificationUri":"https://..."}}
{"id":"3","method":"dispose","params":{"generation":1}}
{"id":"3","result":{"state":"disposed"}}
```

- 方法：`prepare` / `activate` / `invoke` / `dispose` / `status` / `ping` / `shutdown`。
- 错误：`{"id":"2","error":{"code":"account_login_failed","message":"..."}}`。
- 日志只能写 stderr；stdout 只放协议 JSON。
- 插件进程按 `(generation, instanceId)` 启动；宿主销毁代次时可能直接结束进程，不保证收到 `dispose`。
- 已验签且读写 `state` 都获准的进程在 `prepare.plugins[0].stateDir` 收到独立状态路径。勿写入制品目录。若 `prepare` 回执含 `lifecycleVersion: 1`，必须支持发布后的 `published` 与退役时的 `retiring`，分别在 5 秒内返回 `{ "ok": true }`。准备或激活时不能开始后台工作；退役时停止派发、持久化检查点并释放写锁后才确认。崩溃、超时或强制退出可能没有退役通知。
- 没有沙箱：安装并启用插件等于以服务端用户身份执行任意代码；权限声明只用于
  安装确认，不是执行隔离。

## account.login 约定

process 插件与 Node 插件使用同一份 account 合同（`lib/plugins/account/contract.js`）：
`start` / `poll` / `submit` / `cancel` 的请求值包含 `schemaVersion:1` 与 `kind`，
返回 `{status, jobId, message, verificationUri, ..., files?, credential?}`。
宿主（Go）负责写投影文件与登记账号；插件不要直接写账号库。