# AIH 最新 main 原生协议与路由回归 — 2026-11-29

## 1. 构建与网络

验证基线：`54b785ccf56e959b6b8028deaf025d53fc7f2411`。Mac mini darwin/arm64，Go 1.27.3。

- AIH 已有 mixed 入口 127.0.0.1:17890 的 HTTP 与 SOCKS5 TLS 探针均失败；新建受管租约需要当前执行环境未提供的 Management Key。未修改全局代理、全局出口、系统网络或服务配置。
- 单次构建使用第三方 Go 模块镜像 GOPROXY=https://goproxy.cn,https://proxy.golang.org,direct。go mod download 退出 0；GOSUMDB=sum.golang.org；go mod verify 返回 all modules verified。
- aih 和 aih-server 均成功编译；协作、Responses 及 CLI 相关包 Vet 通过。完整宿主 Vet 发现既有 webui_clipboard_routes.go:151/168 cancel 路径告警，未修改其他 Agent 模块。
- CLI SHA256: `9768eaf853e10590fc979df1d7cec964387c442039f46b02d1fccaa835488afe`。
- Server SHA256: `fab131dd15936eca6efbc9652adb0476fb86beaf7608dd4a87d4452ed6308294`。

## 2. 隔离 Gateway 路由验收

实际新编译 Server、官方账号管理命令、同名模型的两套本机确定性 HTTP fixture。这里不使用真实推理，不能计作模型成功。

| 请求 | 实际结果 | Claude 上游 | Codex 上游 |
|---|---|---:|---:|
| 指定 Claude 账号 | 200，服务账号匹配 | 1 | 0 |
| 不存在的账号 | 503，无新增上游调用 | 1 | 0 |
| 重复指定 Claude 账号 | 200，服务账号匹配 | 2 | 0 |

此前单独一次隔离验证也通过。证据 cross-pin-e10948a8、cross-pin-79b4c1e4。

## 3. 原生协议两轮回归

Pi MCP SDK、Codex App Server、DSH Cordis 使用当前 main 的 MCP 服务和新房间。实际六方向收发、同 request_id 幂等、冲突拒绝、第三方越权拒绝、原子 Reply+ACK、离线重连全部通过。没有发起模型推理，不能与 Claude #25 历史 38 条模型协作消息合并统计。

两轮共 14 条初始消息（12 条收发，2 条离线重连）、12 条回复，26 条全部 ACK。以下保留实际账本内容和 UTC 时间。

### 第 1 轮 — native-protocol-current-1-067dd4b4

| 类型 | 发送方 → 接收方 | 实际消息原文 | 消息 ID / ReplyTo | 发送 UTC | ACK UTC |
|---|---|---|---|---|---|
| 发送 | pi-dev → codex-review | live 55680c1c-0373-4302-9963-9217c8ca4405 | `7d945f8d-6665-451f-8c63-5e3a16b89816` | 2026-11-29T07:11:45.954Z | 2026-11-29T07:11:45.969Z |
| 回复 | codex-review → pi-dev | reply live 55680c1c-0373-4302-9963-9217c8ca4405 | `f416c1ce-4623-4bb0-a4a2-39b1a71bbb72` / `7d945f8d-6665-451f-8c63-5e3a16b89816` | 2026-11-29T07:11:45.968Z | 2026-11-29T07:11:45.972Z |
| 发送 | pi-dev → dsh-agent | live 8dd57ba1-13f9-4cfd-a33b-b54699c72721 | `cb884492-8094-400f-88c3-2db7ad96ea77` | 2026-11-29T07:11:45.973Z | 2026-11-29T07:11:45.978Z |
| 回复 | dsh-agent → pi-dev | reply live 8dd57ba1-13f9-4cfd-a33b-b54699c72721 | `c78dbf04-36cc-4dbe-879d-4685d20c5b3c` / `cb884492-8094-400f-88c3-2db7ad96ea77` | 2026-11-29T07:11:45.978Z | 2026-11-29T07:11:45.981Z |
| 发送 | codex-review → pi-dev | live 2714fc76-8296-4cf0-9832-9acfbceccdd8 | `95ad5c1a-eb9d-4b24-aec8-824e69bda653` | 2026-11-29T07:11:45.982Z | 2026-11-29T07:11:45.986Z |
| 回复 | pi-dev → codex-review | reply live 2714fc76-8296-4cf0-9832-9acfbceccdd8 | `c8106a35-3986-4ce8-91f7-cc162827423d` / `95ad5c1a-eb9d-4b24-aec8-824e69bda653` | 2026-11-29T07:11:45.985Z | 2026-11-29T07:11:45.987Z |
| 发送 | codex-review → dsh-agent | live e927ffd6-f630-4b18-aa22-9e0c25d1e47c | `f325d77d-084b-4317-9c6a-8d7e8fc42fd9` | 2026-11-29T07:11:45.988Z | 2026-11-29T07:11:45.991Z |
| 回复 | dsh-agent → codex-review | reply live e927ffd6-f630-4b18-aa22-9e0c25d1e47c | `8a56c36d-4c09-4fc9-9baf-fb1888804b62` / `f325d77d-084b-4317-9c6a-8d7e8fc42fd9` | 2026-11-29T07:11:45.991Z | 2026-11-29T07:11:45.993Z |
| 发送 | dsh-agent → pi-dev | live 5ede03cd-38f1-400e-bbac-54ad71f670df | `78304acd-4df5-46b1-9cde-8e1797b3a45d` | 2026-11-29T07:11:45.994Z | 2026-11-29T07:11:45.998Z |
| 回复 | pi-dev → dsh-agent | reply live 5ede03cd-38f1-400e-bbac-54ad71f670df | `3635a203-c896-4c31-84b9-dc7aeb313f46` / `78304acd-4df5-46b1-9cde-8e1797b3a45d` | 2026-11-29T07:11:45.998Z | 2026-11-29T07:11:45.999Z |
| 发送 | dsh-agent → codex-review | live e7d1f78c-41d0-48a6-8aa1-72ca964b083f | `40227866-460b-4ef0-9ee8-2f97f1b4fff0` | 2026-11-29T07:11:46.001Z | 2026-11-29T07:11:46.003Z |
| 回复 | codex-review → dsh-agent | reply live e7d1f78c-41d0-48a6-8aa1-72ca964b083f | `7c59e8d6-8e1e-4c37-b9f0-91b5b7abb0e0` / `40227866-460b-4ef0-9ee8-2f97f1b4fff0` | 2026-11-29T07:11:46.003Z | 2026-11-29T07:11:46.005Z |
| 发送 | dsh-agent → pi-dev | offline 6a4f64d1-a3a7-45dd-8734-4b8bc1f8d0ba | `c24cdfdc-e46f-4446-96d2-23af499040ae` | 2026-11-29T07:11:46.008Z | 2026-11-29T07:11:46.026Z |

### 第 2 轮 — native-protocol-current-2-354010c1

| 类型 | 发送方 → 接收方 | 实际消息原文 | 消息 ID / ReplyTo | 发送 UTC | ACK UTC |
|---|---|---|---|---|---|
| 发送 | pi-dev → codex-review | live 6e9cf034-bcc6-4461-889a-38c9f9ad04c7 | `eac132d8-0be3-470a-af16-25dcc2320a3f` | 2026-11-29T07:11:46.553Z | 2026-11-29T07:11:46.560Z |
| 回复 | codex-review → pi-dev | reply live 6e9cf034-bcc6-4461-889a-38c9f9ad04c7 | `874f05cc-0f68-4fe8-9e52-8db9aab90161` / `eac132d8-0be3-470a-af16-25dcc2320a3f` | 2026-11-29T07:11:46.560Z | 2026-11-29T07:11:46.562Z |
| 发送 | pi-dev → dsh-agent | live ab050867-085c-4097-ae4e-2a070f752d6e | `59ef6eea-944e-4d22-b087-6759ce3970a9` | 2026-11-29T07:11:46.563Z | 2026-11-29T07:11:46.567Z |
| 回复 | dsh-agent → pi-dev | reply live ab050867-085c-4097-ae4e-2a070f752d6e | `ba73afaa-69fe-4671-a5af-94fab491239f` / `59ef6eea-944e-4d22-b087-6759ce3970a9` | 2026-11-29T07:11:46.567Z | 2026-11-29T07:11:46.570Z |
| 发送 | codex-review → pi-dev | live 4b82d42b-18df-4b1a-89ac-844f51b25346 | `f3e0fa5c-bb4f-4295-9a0f-666ef4309814` | 2026-11-29T07:11:46.572Z | 2026-11-29T07:11:46.575Z |
| 回复 | pi-dev → codex-review | reply live 4b82d42b-18df-4b1a-89ac-844f51b25346 | `b4da5eb5-2df7-4829-a982-50a3e05fa1cb` / `f3e0fa5c-bb4f-4295-9a0f-666ef4309814` | 2026-11-29T07:11:46.575Z | 2026-11-29T07:11:46.577Z |
| 发送 | codex-review → dsh-agent | live 76101a8f-32e9-4b2d-b094-f4d9e516a058 | `eb87e3ab-e6db-4756-bcda-bf4b7b375e93` | 2026-11-29T07:11:46.578Z | 2026-11-29T07:11:46.581Z |
| 回复 | dsh-agent → codex-review | reply live 76101a8f-32e9-4b2d-b094-f4d9e516a058 | `49f4ed20-60eb-40a3-b751-6a7be33696a8` / `eb87e3ab-e6db-4756-bcda-bf4b7b375e93` | 2026-11-29T07:11:46.581Z | 2026-11-29T07:11:46.583Z |
| 发送 | dsh-agent → pi-dev | live f90f0f06-ca76-4fe8-af6f-73f8835384fe | `f0ddd9ef-e321-4eea-b12a-a84f28e15128` | 2026-11-29T07:11:46.585Z | 2026-11-29T07:11:46.588Z |
| 回复 | pi-dev → dsh-agent | reply live f90f0f06-ca76-4fe8-af6f-73f8835384fe | `f69ea6ed-5fa9-478e-972e-edd890558b8f` / `f0ddd9ef-e321-4eea-b12a-a84f28e15128` | 2026-11-29T07:11:46.587Z | 2026-11-29T07:11:46.589Z |
| 发送 | dsh-agent → codex-review | live eeb19f24-818a-4423-b800-9c7032bbc6bd | `793ebc9b-3a10-4914-8512-2ed3bdf93f8a` | 2026-11-29T07:11:46.591Z | 2026-11-29T07:11:46.593Z |
| 回复 | codex-review → dsh-agent | reply live eeb19f24-818a-4423-b800-9c7032bbc6bd | `d41cbefe-2bdf-4bd3-b885-c234a9154a17` / `793ebc9b-3a10-4914-8512-2ed3bdf93f8a` | 2026-11-29T07:11:46.593Z | 2026-11-29T07:11:46.595Z |
| 发送 | dsh-agent → pi-dev | offline 83b1796d-78f2-45e8-bd19-11af6013acce | `ce1466cb-de97-4fb0-b0a0-2be4545f056c` | 2026-11-29T07:11:46.598Z | 2026-11-29T07:11:46.614Z |

## 4. #25 真实模型回归仍未执行

本次当前授权环境：Native Direct 账号不存在；Relay Gateway Endpoint 无效；账号管理命令缺少 AIH_SERVER_MANAGEMENT_KEY；server env 未提供客户端凭据。共享服务 ready，但这不代表当前执行身份拥有其访问权限。没有尝试读出凭据、绕过授权或换用账号。
因此 Codex #25 真实模型复测、Qoder Family / Kiro 登录后的推理、thinking-on 连续性、剩余原生终态、严格账号钉选和正式生产部署仍未关闭。原有 #25 专项报告保持独立。

## 5. 证据与审查

原始日志、隔离房间账本和构建产物位于 .test-artifacts/collab-account25；未提交任何凭据和原始配置。本次只有验收报告变更，采用自审与实际运行验证，无独立 Agent 审查结论。
