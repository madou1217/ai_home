# ZCode CLI 集成对齐（官方仓库实跑核对，2026-12-25）

目的：以官方开源仓库 `https://github.com/zai-org/ZCode`（HEAD
`82a618d43999f50b22115cfba5d602ec2c6b9e8b`，根 package 4.2.0、
`apps/zcode-cli` package 0.18.4）为事实源，核对 aih 的 ZCode 凭据、投影、
登录、模型配置、模型目录/额度请求头和会话读取是否与当前官方客户端一致。

## 官方实现事实（源码与实装）

- 凭据文件：`<ZCODE_DATA_BASE_DIR 或 HOME>/.zcode/v2/credentials.json`。
  官方 3.18+ / 4.x 使用 `enc:v2:<os|env>:<fingerprint>:<iv>.<tag>.<ciphertext>`，
  兼容旧 `enc:v1:`；key = `sha256(secret)`，v2 指纹是 `sha256(key)` 前 12 字节 hex。
  `source=os` 的随机密钥存在系统凭据库；`source=env` 来自
  `ZCODE_CREDENTIAL_SECRET`。
- 配置分层：个人模型配置是 `.zcode/v2/provider_config.json`，运行/扩展配置是
  `.zcode/cli/config.json`，会话库是 `.zcode/cli/db/db.sqlite`。
- 官方 CLI 0.18.x 的 standalone coding-plan OAuth 账号还需要 credentials 中的
  `account-provider:account:<zai|bigmodel>-individual-coding-plan:identity` 与
  `:auth-source=oauth`，且 `provider_config.json` 的
  `config.defaultModelSelection` 指向对应内置 provider / `GLM-5.4`。
- Z.AI 登录在写入 `oauth:zai:access_token` 前，必须把 OAuth access_token 用
  `POST https://api.z.ai/api/auth/z/login`（body `{"token": ...}`）换成业务 token；
  BigModel 则保存 poll 返回的原始 access_token。
- 官方 0.18.x 不再把 `ZCODE_API_KEY` / `ZCODE_BASE_URL` 当通用模型配置入口；
  `ZCODE_BASE_URL` 是产品服务端点。API Key 账号应由启动器写入 personal
  provider rule（`api-key` + `anthropic-messages` + `api.baseUrl`）与默认模型选择。
- personal provider 的 `api.type` 由官方 schema 限定为
  `anthropic-messages` / `openai-chat-completions` / `openai-responses` /
  `google-interactions` / `google-generative-ai`；`personalModelIds` 接受任意模型 ID。
- 客户端元数据头：`X-Release-Channel` 为 `production`（不是 `stable`），
  `X-Title: Z Code@electron`，`HTTP-Referer: https://zcode.z.ai`，
  `X-Device-Mid` 必填。
- 独立 CLI 发行包（官方 `pnpm build:zcode` + install.sh）安装到
  `~/.zcode/runtime/current` 并写包装器 `~/.local/bin/zcode`；Desktop 分发路径仍是
  `ZCode.app/Contents/Resources/glm/zcode.cjs`。
- 会话 schema 的 `session.time_archived` / `time_deleted` 与 `message` / `part`
  表名和 aih 读取 SQL 一致。

## 本次对齐改动

- `internal/adapters/accounts/zcodecred`：支持 `enc:v2:env` 指纹校验解密；
  所有 `enc:` 前缀不再被当作明文；明确 `v2:os` 在 Go 侧无 keychain 时失败关闭。
- `internal/adapters/providerstorage/zcode`：OAuth 投影补齐 CLI 所需
  identity/auth-source 键并生成缺失的 `provider_config.json` 默认模型选择；
  API Key 投影写 personal provider rule；Capture 支持 v2 解密、API Key 跳过回写。
- `internal/adapters/zcode/clilaunch`：API Key 启动改走 FakeHome 投影（不再注入旧
  `ZCODE_API_KEY`/`ZCODE_BASE_URL`），两类启动都清掉宿主同名环境并注入受控
  `ZCODE_CREDENTIAL_SECRET`。
- `internal/adapters/accountauth/zcodeoauth`：Z.AI server-flow 登录补业务 token
  兑换；登录 artifacts 写官方 CLI account-provider 身份键。
- `internal/adapters/accounts/nativeaccount`：zcode 身份校验按 active region 读取
  `oauth:zai:user_info` / `oauth:bigmodel:user_info`，接受 bigmodel access token，
  拒绝所有 `enc:` 密文；generation 补 bigmodel token。
- `internal/adapters/zcode/modelcatalog` / `accountactivity`：`X-Release-Channel`
  对齐为 `production`。
- `internal/runtime/toolkit/apps`：发现 `~/.local/bin/zcode` 独立 CLI 包装器。
- `internal/sessionscan/sessionread`：跳过官方 schema 中 archived/deleted 的 ZCode 会话。
- `lib/account/zcode-credential.js`：Node 侧同步支持 `enc:v2:env` 解密。

## ZCode API Key 表单扩展（任意模型 / OpenAI 协议）

- Provider 合同新增 `apiKeyClientProfile`（`core/providers`）：ZCode 声明五种官方
  `api.type`、默认协议 `anthropic-messages` 与默认模型
  `GLM-5.4 / GLM-5.3 / GLM-5.3-Flash`；`provider-manifest` 把它投影到
  `web/src/providers/provider-contract.generated.ts`，表单选项不再手写名单。
- 静态凭据 `StaticAPIKeyAuth` 增加可选的模型列表与协议（`model_ids` / `protocol`），
  不参与身份种子：同一密钥与 Base URL 仍是同一账号，改模型/协议是原地编辑。
- 创建/编辑接口用同一份合同校验：不支持该配置的 Provider 携带模型/协议会被拒绝；
  没有默认接入点的协议（OpenAI / Google）必须填写 Base URL。
- ZCode 投影按账号写入 `personalModelIds` 与 `api.type`；默认模型跟随列表首项，
  旧默认值不在列表内时自动改选，避免 CLI 指向不存在的模型。
- WebUI 添加/编辑弹窗对声明了 `apiKeyClientProfile` 的 Provider 渲染「协议」与
  「模型 ID」字段；账号行回显 `modelIds` / `protocol` 供编辑预填。

## 实跑验证（无真实上游消费）

1. Go 校验脚本（临时放在 `.test-artifacts/zcode-cli-alignment/`，不入库）：
   - v2 env 夹具由与官方 `systemCredentialCipher.ts` 相同的 seal/指纹算法生成，
     aih 的 Go `zcodecred` 与 Node `lib/account/zcode-credential.js` 均正确解出，
     错密钥、v2:os、未知 enc 前缀均拒绝；
   - 合成 BigModel OAuth 凭据经 Materializer 生成 credentials/provider_config，并模拟
     客户端改写为 v2 env 密文后 Capture 成功恢复身份；
   - API Key 凭据生成 provider_config 且二次物化幂等、Capture 不回写。
2. 官方实装：从官方安装页下载 ZCode 4.2.1 macOS arm64 DMG，直接运行其
   `Resources/glm/zcode.cjs`（`node zcode.cjs --version` → `0.18.4`）。
   - API Key 投影指向本机 mock Anthropic 服务，官方 CLI 实跑
     `--prompt ... --mode yolo --json` 返回 `mock-ok`，并确实向
     `POST http://127.0.0.1:18991/v1/messages` 发出 `Bearer sk-test-key` 请求
     （证明 provider_config schema、默认模型选择与免登录链路被官方 CLI 接受）。
   - OAuth 投影（BigModel）配合本机 HTTPS mock 的 customerInfo / api_keys /
     access_tokens 端点，官方 CLI 按 `account:bigmodel-individual-coding-plan`
     解析到我们的 credentials.json 与 provider_config，发出
     `Authorization: bm-login-token` 并成功换取合成 PAT；随后因合成 PAT 不是
     官方签名格式被请求签名层拒绝（真实 PAT 才能过签名握手，属测试替身边界）。
3. 相关 Go 测试：`go test` 覆盖 accountauth / providerstorage / nativeaccount /
   zcodecred / sqliteaccount / zcode / sessionread / providercli /
   accountprojection / core/providers 全部通过。

## 已知边界

- `enc:v2:os` 依赖本机系统凭据库随机密钥，Go/Node 暂不解密；aih 账号投影启动时
  注入 `ZCODE_CREDENTIAL_SECRET`，客户端新写入的密文走 `v2:env`（可读回）。
- 历史上由旧登录写入的 Z.AI 原始 OAuth access_token 需重新执行
  `aih zcode login` 才会换成业务 token。
- 官方 CDN 的 Built-in provider 配置刷新仍由官方 CLI 自身负责；aih 只做启动器。
