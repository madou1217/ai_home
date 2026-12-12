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

## 客户端 API Key

```sh
aih client-keys --help
aih client-keys list
```

当前 CLI 支持创建、轮换、启停、删除、命名与统计。创建或轮换只显示一次完整 secret；列表展示前缀。先准备客户端配置，再进行会中断现有客户端的轮换或停用。

当前实现的客户端 key 限流字段用于存储和展示，CLI 明确标为尚未执行。不能将 `max-concurrency`、`rpm`、`tpm` 或每日 token 字段写成已经强制生效的配额保障。Server 的全局与账号限制是另一套配置，查看 `aih limits --help` 后按实际支持的字段使用。

## 排查一次请求

记录当前 Server、客户端运行方式、Provider、模型、时间与实际错误；再核对账号状态、服务状态和对应日志。对外分享时遮蔽密钥与用户内容。短请求返回完整响应后，继续用自己的真实任务确认工具调用、长上下文与恢复行为。
