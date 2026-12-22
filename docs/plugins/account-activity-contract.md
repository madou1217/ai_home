# Account Activity V1（账号周边业务扩展）

状态：宿主初版，独立插件制品三平台隔离验证通过；正式迁移门禁尚未完成。

## 职责

`account.activity` 是账号周边操作（查询权益、签到、领取等）的能力契约；与 `account.source/login/refresh/materialize` 的认证生命周期以及 `scheduled.task` 的非账号通用任务相互独立。Scheduler 只根据活动目录的 schedulable 声明触发原 AccountActivity Service。既有账号范围、队列、Guard、ExecutionGate 和任务记录继续由宿主管理。

插件声明 `capability: account.activity`、`version: 1`、明确的 Provider scope、`failurePolicy: deny` 和 permissions。每项 contribution 声明一个 `(provider, actionId)`，候选代次执行 describe 后验证并原子发布。内置及插件动作不允许重名。示例独立仓库：`madou1217/aih-plugin-codebuddycn-checkin`。

## 当前 wire contract

- describe 请求：`{schemaVersion:1, kind:"describe"}`。结果包含 schemaVersion、provider、actionId、label、description、readOnly、supportsProbe、schedulable、scheduleDebounceMs、timeoutMs、params、requests。宿主自动补齐 accountRefs（留空=全部）。
- probe / execute：`{schemaVersion:1, kind, provider, actionId, accountRef, params}`；插件一次仅处理一个账号。账号选择字段不传给插件。
- `requests`：最多 16 个 `{id, method, url, readOnly}`。请求 URL 必须为已授权 HTTPS origin 下的固定地址；宿主复核 Provider 的官方认证 origin。读取阶段只开放声明为 readOnly 的操作。注意 readOnly 是可信插件的声明，不能自动判断上游 POST 的业务副作用。
- Node 插件使用 `context.account.request({operation,body})`；通过已有 Reverse RPC 路由 `account.activity.request`。宿主将本次账号和 Provider 固定在父调用中，插件不能提供 URL、账号引用或认证头来覆盖绑定。返回 `{status,ok,json?,error?}`，不返回认证头。请求/响应受体积限制；禁止 HTTP 重定向。生产请求走既有账号出口解析器，出口解析失败关闭。
- 结果：`{schemaVersion:1,status,message?,error?,auth?,credits?,activity?,claimable?,metadata?}`。新增 `completed` 表达不涉及领取的普通成功，保留既有 claimed/already_claimed/nothing_claimable/not_applicable/dry_run/skipped/error。宿主重建结果的 provider/accountRef/actionId。
- 当前认证请求适配覆盖 CodeBuddy/WorkBuddy 家族；其他 Provider 可以声明非网络活动，接入认证请求前须增加宿主认证适配器。插件可执行权限不等同 OS 沙箱，不应声称此接口隔离恶意插件。

## 批量调用（v1 兼容扩展）

动作可在 describe 结果里声明 `batch: {maxAccounts}`（2–200）。声明后，宿主在一次
execute 里最多传入 `maxAccounts` 个同 Provider 账号；probe 与未声明 batch 的动作
仍逐账号调用。`readOnly` 动作不能声明 batch。

- 输入：`{schemaVersion:1, kind:"batch", provider, actionId, accountRefs:[...], params}`。
  账号集合、Provider 与参数都由宿主固定，插件不能扩大或改写。
- 反向请求：`context.accounts.request(accountRef, {operation, body})`；`accountRef`
  必须属于本次 `accountRefs`，宿主再次复核，越界拒绝。单账号调用仍是
  `context.account.request({operation, body})`，不能点名账号。
- 结果：`{schemaVersion:1, status:"batch", results:[{accountRef, status, ...}]}`。
  每项字段与单账号结果相同；必须恰好覆盖请求账号，重复、越界或缺失都按插件结果
  无效处理（缺失项由宿主记为 `activity_batch_result_missing` 失败）。序列化上限
  256 KiB。
- 批量调用整次占用一个 ExecutionGate 槽位；插件内部的逐账号请求由插件按顺序发起，
  宿主不再为其中单个请求排队。

## 迁移与发布门禁

CodeBuddyCN 既有 `activity:codebuddycn:daily_checkin` 保持稳定。当前 worktree 已移除内置活动目录条目，并阻断 NativeExecutor 的 CodeBuddyCN 旧别名回退；WorkBuddyCN 内置业务保留。独立插件同时贡献 daily_checkin 和 checkin_status。停用后目录消失，已有计划任务保留并显示不可用。

正式合并前仍须完成：SDK 公共类型；参数严格校验（尤其非法账号选择不能扩大为全部账号）、单账号参数接口、probe 通用结果、活动目录与执行绑定一致性审查；真实 CodeBuddyCN 用户授权账号探测/签到验证。不得在真实业务门禁未完成时推送移除内置能力的主程序改动。

## 权限及参数契约补充（v1.0.1）

带认证请求的活动必须声明 `permissions.accountRequest: true`；该字段参与权限指纹，未确认不得启用。无认证请求的活动不需要该字段。SDK 公共类型位于 `lib/plugins/sdk/account-activity.d.ts` 并由 SDK 入口导出。参数严格校验，非法 `accountRefs` 不能回退全量账号；只有省略或显式空数组才表示全部。单账号活动 API 支持 `{params:{...}}`，禁止覆盖路径账号。只读探测支持账号子集及参数，未知参数/类型错误拒绝。现有账号绑定出口依赖共用 resolver，其当前平台限制仍适用：绑定模式仅在 macOS 支持，Windows/Linux 有绑定时失败关闭，不声称跨平台绑定出口已支持。

CodeBuddy 家族认证头构造已与签到协议分离；CodeBuddyCN 原生路径拒绝执行，WorkBuddyCN 不受影响。CLI 完整安装、显式权限确认、升级、启停、重启、卸载及重装的隔离 Server 验收通过。
