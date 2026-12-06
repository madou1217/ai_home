# F09 原生收件方断线、跨机队列重投与 WebUI 拓扑

Pi 把消息发给已经离线的 DSH，DSH 重启后在同一原生会话读到原消息并回信，双方的原生 ACK 都进入了房间账本。另一路从 Mac 到 Ubuntu 的专用 SSH 转发中断两次，Ubuntu 的 Canonical Runtime 对恢复后的重投返回同一队列条目。两项分别覆盖原生信箱与跨机队列。任意远端原生客户端直接加入本机房间仍待产品支持。先前双向在线实测见[原生 Harness 矩阵](2026-12-07-harness-matrix.md)。

## 原生收件与 ACK

Mac 使用 AIH `b4c406f5f` 的 CLI 和 Server。Pi 1.4.0 与 DSH 0.2.1-rc.5 分别通过 `aih collab pi-extension`、`aih collab dsh-extension` 登记在私有房间 `f09-890c2e528`。Pi 会话 `01a24cbe-58ee-77c1-88a3-949810913adf`，DSH 会话 `7c963102-99a8-4130-a583-ea54f96ab26b`。两端的推理链路固定到 Claude #25 的 `deepseek-v4.1-flash`。计入验收的原生回合共收到 24 个上游模型 POST 200。单独通过同一任务转发入口取得的服务回执包含 `x-aih-server-provider=claude` 和该账号的 `x-aih-server-account-ref`。

以下时间为 2026-12-07 北京时间。

| 时刻 | 操作 | 回执 |
| --- | --- | --- |
| 03:05:38 | 向任务专属 DSH 进程组发送 SIGKILL | 进程退出值 −9。最后租约在 03:05:46.171 到期，管理 API 和浏览器随后显示收件方已过期 |
| 03:05:50.425 | Pi 原生调用 `collab_send`，在 DSH 离线时以同一参数再投一次 | 两个不同的 tool-call ID 得到同一消息 `46ee3781-3353-4b06-a90e-493ac9f5ed25` 和创建时间。DSH 待确认数始终为 1 |
| 03:06:16 | 新 DSH 进程用官方 `session/resume` 恢复上述会话 | 原会话 ID 保持一致，绑定 generation 的 SHA-256 前缀从 `e2991cddda` 变为 `ad91cc10ec`。此时该消息仍待确认 |
| 03:06:35 | DSH 实际调用 `collab_inbox`、`collab_reply_ack` | 原消息在 03:06:35.328 收到 ACK。关联回复 `a979e683-f8bf-498d-8827-3b48ba5f218c` 的创建时间为 03:06:35.327 |
| 03:07:03.124 | Pi 调用 `collab_inbox`、`collab_ack` | 回复收到 ACK。DSH 重复回复、Pi 重复确认各有不同的原生 tool-call ID，返回的消息 ID、时间和正文与首次回执完全一致 |

最初登记的另一个 Pi 会话通过 `--tools read` 启动，模型返回没有协作工具，账本没有新增记录。该会话改工具集后返回 HTTP 400 `unsupported_parameter`。后续用新登记的 `courier-pi` 从首轮启用协作扩展、关闭内建工具，完成上表操作。房间因此保留四个登记成员。三组幂等调用以各自的原生工具结果核对，见忽略区 `.test-artifacts/r01-r18-harness-reconnect/native-verified.json`、`confirmed-account.json` 和 `03-immediate-after-crash.json` 至 `12-clean-eof.json`。

## Mac 至 Ubuntu 的队列恢复

登记主机 `Linux - desired.cn:22008` 使用其安装的 1.0.16 Linux x64 Server，二进制 SHA-256 为 `8986f74bb574a1ad24f9f8b53d6ce74fb708851e3edcfdc21e2917ad843144d8`。独立进程使用新建的私有目录和回环端口。空账号创建会话返回 HTTP 400 `chat_session_execution_account_required`。仅向该实例登记任务专用推理转发账号后，正式 API 返回 201，生成 Claude Canonical 会话 `session-bc50a341-e0a6-4eec-93bf-6ad4e5e19f6b`，命令目录声明 `queue.add`。厂商凭据保留在 Mac 的既有账号服务中。

Pi 的真实 `collab_send` 生成消息 `7d588c1e-a413-4959-8f78-402408080e67`，目标为本地登记的 `ubuntu-queue`。操作员通过正式的 `aih collab canonical-bridge` 将其投递至上述 Ubuntu 会话。

| 任务专属 SSH 转发 | 桥接结果 | Ubuntu 会话快照 |
| --- | --- | --- |
| 首次投递前关闭 | 桥退出 1，连接被拒绝。恢复转发后首次取得投递前快照 | 队列 0 |
| 建立转发 | 桥退出 0，`duplicate=false` | 队列 1，策略 `after_turn`，状态 `queued` |
| 再次终止转发 | 新桥退出 1，连接被拒绝 | 本地仍有原消息 |
| 用新的 SSH 及桥进程重投 | 桥退出 0，`duplicate=true`，返回同一 commandId 和 queueId | 队列仍为 1，创建和更新时间未变 |

队列 ID 为 `queue-6a32e278-12eb-48ab-addc-088b80fb5b26`。远端会话保持 `idle`，本地消息保留待确认状态。此次中断的是两台实机之间的任务转发。原生 Pi、DSH 的会员身份及 SQLite 账本归属同一可信操作系统用户，远端 Canonical 队列的入队回执单独记账。原始四次桥回执、远端快照和两次 SSH 进程号见 `physical-bridge.json`、`ubuntu-canonical-setup.json`。

## 浏览器自动更新和房间切换

使用已合并的 `7679dc48b` 在独立工作树构建正式前端，以 Chrome 打开 `/ui/terminals` 的“协作拓扑”。基线在两端原生客户端 EOF 退出后多次正常轮询，后台及节点表均已归零，顶部仍显示“活跃租约 2”。修复后，当前房间的顶部和选择器使用最新详情摘要。浏览器在前台自动显示租约 0 → 1 → 0 → 1 → 0、待确认 1 → 2 → 1，逐阶段与正式 API 和账本相符。切换至仅有一名成员的第二房间时，页面显示一名成员、零消息，切回后恢复原房间数据。

迭代中还观察到旧房间的成功响应覆盖新选择。通过 Chrome 暂缓 A 房间原始的两个 HTTP 200，待 B 房间的两个 HTTP 200 已经渲染，再放行 A 的响应。修复前 B 标题下出现 A 的四名成员和四条消息。最终版本保持 B 的一名成员和空账本。同房间并发也做了实测，较早的“活跃租约 0”响应晚于新 Pi 进程上线后的“活跃租约 1”响应返回，页面保持 1，直到 Pi 真实 EOF 才自动回到 0。正式构建、单文件 ESLint 及运行 `max setup` 后的全量 TypeScript 检查均通过。

修复提交为 `7352376b8`，最终页面源码 SHA-256 为 `758e562f0f7e835e1c3df77a1ee4c232f58db1e0003335a50c1939cb3ec252ae`。浏览器截图、DOM、请求时序与每阶段的真实后端数据见同一忽略区的 `visible-auto-after-close.json`、`candidate-0*.json`、`webui-candidate-*.png`、`race-original.json`、`race-final.json`、`race-final-same.json` 和 `final-offline.json`。任务 Server、浏览器、原生进程和 SSH 转发均已退出，端口复核见 `cleanup.json`。
