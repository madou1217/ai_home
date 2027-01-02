# CodeBuddy 家族显式续聊自动恢复验证（2026-11-26，2027-01-02 修订）

## 范围

验证 aih <codebuddy|codebuddycn> 通过显式 resume（`resume <id>`、`resume` 不带 id
或原生 `--resume <id>` / `--continue`）续接会话时，不向 CLI 参数或会话写入
`continue` / `/goal <condition>` 等用户消息，而是走协议级恢复：

- active goal 被优雅退出暂停（`paused: true`）时，启动后通过 CLI 本地协议
  `GET /api/v1/goal?sessionId=<id>` 检查，再 `POST /api/v1/goal/resume`
  恢复；未暂停的 active goal 由官方 `SessionStart(resume/compact)` hook
  自行续跑。
- 普通会话的 429 中断由本地透明代理保持同一请求体等待/换号重试，会话维持
  进行中状态；进程重启后没有协议级“重发上一轮普通对话”接口，不伪造消息。
- 裸启动 aih codebuddycn **不**自动恢复 goal：同一目录可能同时存在 3-5 个
  会话，按“最近一段”猜测会接错目标。

## 结果

| 检查 | 结果 |
|---|---|
| 家族统一 `resume` 动词参数改写 | 仅生成 `--resume <id>` / `--continue`，不附加 `continue` 或 `/goal` |
| 原生 `--resume <id>` / `--continue` 启动 | 不再注入位置提示词；`--fork-session` 与显式提示词不触发自动恢复 |
| 本地协议探测 | `GET /api/v1/sessions/live`、`GET /api/v1/goal?sessionId=...`、`POST /api/v1/goal/resume` 可用；goal `active.paused` 时恢复 |
| 真实 CodeBuddy CLI | 本地协议接口契约已核对（`GET /api/v1/goal` 返回 `active.paused`；`POST /api/v1/goal/resume` 对不存在会话返回 404）；代码仅在 `active.paused` 时触发，不产生合成用户消息 |
| 桌面端 workbuddy / workbuddycn | 无原生 CLI，不进入该路径 |

## 结论

- 自动续聊改为协议级：只恢复 active goal，不发送可见的 `continue` 消息。
- 显式 resume 才恢复；裸启动不猜测会话。
- 普通会话的请求中断由透明代理在请求级重试；没有协议接口的场景不伪造用户输入。
