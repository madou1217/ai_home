# RemoteWatch：文件变化通知与验收

> 本文说明 RemoteWatch 做什么、何时需要重扫，以及当前验证到哪里。

## 它解决什么问题

Agent 在远端工作时，本机文件可能同时被编辑器、Git 或其他程序修改。RemoteWatch 把这些变化通知远端消费者，避免一直轮询整个目录。

它是**变化通知**，不是文件系统审计日志。

## 工作流程

```mermaid
flowchart TD
    A[文件发生变化] --> B[macOS 原生监听 / Linux inotify]
    B --> C{监听连续且目录结构未变?}
    C -->|是| D[发送相对路径和递增序号]
    C -->|否：目录变化、溢出或监听失效| E[发送 Reset]
    D --> F[消费者应用事件]
    F --> G[确认 Cursor]
    E --> H[全量重扫并重建目录监听]
    H --> I[确认新代次和 Cursor]
    G --> J[继续轮询]
    I --> J
```

## 什么时候会重扫

| 情况 | 系统动作 | 消费者动作 |
|---|---|---|
| 普通文件修改 | 发送路径、事件类型和序号 | 应用对应变化 |
| 新建、删除或移动目录 | 重建目录监听并发送 Reset | 全量重扫 |
| 事件队列溢出 | 发送 Reset，不伪造丢失事件 | 全量重扫 |
| 监听源异常或根目录被替换 | 重置或拒绝旧身份 | 重新建立授权范围 |
| 网络暂时中断 | FUSE 侧先失效缓存，保留最后游标 | 重连后从原游标继续 |

消费端的 WatchSubscription 采用 at-least-once（至少一次）交付：未确认的批次会原样重发；只有应用完成后才推进 Cursor。Reset 必须在完成重扫/缓存失效后才能确认。

## 当前验收

| 环境 | 结果 |
|---|---|
| Mac mini M4 / Darwin arm64 | 原生事件、目录重建、溢出、根身份替换；Watch 50 轮、订阅 10 轮、race、vet：PASS |
| AWS Ubuntu ARM64 / Linux inotify | 同一组测试重复 50/10 轮，race、vet：PASS；Linux 7.0 `/dev/fuse` watched mount 内核通知集成 50 轮、race 5 轮 PASS |
| Windows AMD64 | 测试二进制交叉编译：PASS；Windows 真机运行：未验 |

原生 Watch 协议与消费端测试通过 [PR #26](https://github.com/madou1217/ai_home/pull/26) 合并，提交：`ae447445`。Linux FUSE 内核通知集成通过 [PR #27](https://github.com/madou1217/ai_home/pull/27) 合并，提交：`f8138a61`。Connector session replacement 生命周期与 cursor 连续性通过 [PR #28](https://github.com/madou1217/ai_home/pull/28) 合并，提交：`3af3c0c7`。

## 尚未宣称完成的部分

- 不保证 inotify、FSEvents 和 Windows watcher 的事件语义完全一致。
- 不保证事件流是无损、可用于审计的历史记录。
- PR #27 在 AWS Linux `/dev/fuse` 上验证真实内核通知：文件内容/目录项失效、预先缓存的负目录项 create、identity-matched `FUSE_NOTIFY_DELETE`。测试连续 50 轮，Race 下 5 轮；测试中的远端 authority/transport 是进程内模拟。
- PR #28 在 Mac mini M4 / Darwin 与 AWS Ubuntu ARM64 / Linux 分别验证 30 轮：旧 session 关闭不销毁 lifetime-owned native watcher；新 session 对同一 workspace/root 重新绑定后 generation 不变、cursor 单调递增；workspace/root identity 变化、root path 被替换、lifetime closed 均 fail-closed。Race 与 Vet 均 PASS。该测试验证本机 native source 生命周期，不是物理 Mac↔AWS WebSocket E2E。
- Mac↔AWS 真实网络传输与 FUSE 内核通知的端到端故障注入尚未覆盖；PR #27 的 FUSE 测试使用进程内模拟远端 authority/transport。
- Windows/WSL 真机、所有 Harness 的真实 watcher 行为仍需验收；Mac↔AWS Connector/WebSocket 真实事件传输与断网重连 E2E 仍未验收。

**使用判断：** 收到普通事件就处理对应路径；收到 Reset 就重新扫描，不要猜测或补造丢失的事件。
