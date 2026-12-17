# 自带界面：签名的 `ui@1` 贡献

宿主只负责制品、目标设备、隔离页面和调用。插件提供单一入口脚本、可选样式、动作描述和实现。处理器可以使用 Node 的 `ctx.aih.register`，也可以使用 [process 协议](process-runtime.md) 的 `invoke.params.value`。类型见 `lib/plugins/sdk/ui.d.ts`；可运行示例见 `examples/plugins/text-stats`。

## 发布与安装

清单 v1 在 `contributes` 声明 `{ "id":"example.text-stats.editor", "capability":"ui", "version":1 }`。将已打包的 UTF-8 脚本（自执行，无运行时导入）放在 `ui/example.text-stats.editor/main.js`，可附带 `main.css`。每个界面合计最多 4 MiB。没有对应 `main.js` 的旧贡献不加入浏览器协议。浏览器不接收制品路径、HTML、URL 或任意文件名。

```sh
# 发布者：密钥放在插件源码之外，私钥不得随包分发。
aih plugin keygen --out /private/keys
aih plugin pack examples/plugins/text-stats /tmp/stats.aih-plugin --signing-key /private/keys/private.pem
# 使用者：从可信渠道独立核对发布公钥指纹后再安装。
aih plugin install /tmp/stats.aih-plugin --trust-key /verified/public.pem
aih plugin enable example.text-stats
aih plugin doctor
```

跨平台发布时可为 `plugin pack` 指定 `--target win32-x64` 等清单目标。该选项只影响打包时的兼容性检查，不会修改清单、交叉编译插件或绕过安装设备检查。

在目标的「插件管理 → 功能」打开界面。安装、启用、恢复均需有效的受信签名；宿主核对制品、清单、文件表与解压内容，页面资源来自已核验快照。撤销信任会使后续访问失败；要终止正在运行的插件还须停用。已加入协议的贡献不允许通过调试接口或 `plugin call` 直接调用。

## 动作协议

候选代次先发送 `{schemaVersion:1,kind:'describe'}`。须在 3 秒内返回最多 64 KiB 的纯数据；此时不要启动程序、写数据或联系外部服务。

```js
({
  schemaVersion: 1, title: '编辑器', retireAction: 'summary',
  actions: [
    {name:'summary', label:'未完成事项', mode:'read'},
    {name:'save', label:'保存草稿', mode:'write'},
    {name:'publish', label:'发布内容', mode:'confirm'}
  ]
})
```

最多 128 个唯一动作，名称须匹配 `[A-Za-z][A-Za-z0-9_.-]{0,95}`。`title` 和 `label` 使用非空纯文本，最多 256 字节。可选 `retireAction` 必须引用只读动作，以 `{}` 参数调用，返回 `{summary: string}`；摘要应说明未完成事项和中断后果，不含凭据。摘要不可用也允许紧急停用。

页面只有 `#root`、`document.documentElement.dataset.theme`（`light`/`dark`）和 `window.aih.call<T>(action, params = {})`。例如：

```js
const result = await window.aih.call('count', {text: '你好'});
document.querySelector('#root').textContent = `${result.characters} 个字符`;
```

- 帧内不提供管理凭据、外部网络、同源存储、剪贴板、终端历史、任意 HTTP 代理、弹窗或导航。样式放在打包的 CSS 中。仅通过专属消息通道传递 JSON，禁止把密钥写入界面、日志和异常。
- 处理器收到 `{schemaVersion:1,kind:'call',action,params,requestId,phase,revision}`。`params` 必须是对象；插件仍须验证字段、权限和业务版本。`read` 无副作用，`write` 仅用于可撤销的编辑，二者直接进入 `execute`，返回 JSON 值。
- 启动程序、使用外部资源、删除等操作必须使用 `confirm`。只读 `preview` 返回 `{summary,revision}`，明确目标、影响及执行内容，版本须绑定真实状态。父页面显示纯文本摘要并征求确认；服务端签发的单次票据绑定句柄、请求 ID、动作、参数摘要和版本，2 分钟过期。只有确认后才进入 `execute`。执行前重新核对版本，以请求 ID 做幂等处理。页面不能用参数自证已确认。
- 每视图至多 8 个并发调用，请求/响应含封装各最多 256 KiB、每次至多 10 秒。长操作先持久化意图并返回引用，使用只读动作按游标查询进度。关闭界面、取消确认或传输超时不能作为已启动操作停止的依据；先核实结果，不自动重发。

## 宿主边界与生命周期

父页面通过设备绑定的管理鉴权访问 `POST /v1/management/webui/plugins/ui`（`list`、`open`、`asset`、`call`、`close`）。只有 `describe` 和 `call` 到达插件。句柄绑定主体、端点和特定代次视图，空闲 15 分钟过期；切换设备、换代、停用后需重新发现。浏览器逐块校验完整资源摘要后以受限脚本帧加载。不把句柄、确认票或管理密钥交给子帧。

签名的 `process` 插件在同时声明并获准读写 `state` 后，使用 `prepare.plugins[0].stateDir`，其路径在目标数据根 `plugins/state/` 下，按发布公钥指纹、插件及实例隔离，跨版本稳定。仅选择 `lifecycleVersion:1` 的进程接收 `published` 和 `retiring`；确认交接前不能派发，退役须先释放写锁，必须支持进程突然退出后的恢复。卸载制品不清除实例数据，也不负责回收外部资源。**签名和浏览器隔离不是 OS 沙箱**：启用进程相当于信任它以服务账户身份执行代码。
