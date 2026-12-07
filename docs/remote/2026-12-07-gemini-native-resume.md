# R07 · Gemini CLI 真实文件读取与跨进程恢复

2026-12-07，macOS 上的 Gemini CLI 0.72.0 从两组独立 Node 进程打开同一个原生会话。首轮读取 `spectrum.txt`。恢复后只读取停机后创建的 `after-restart.txt`，答复同时给出了两份文件的正确内容。两轮业务的 5 个模型请求均由 Claude #25 承接。另有一次由信任界面发起的附属请求回落到另一账号。

## 入口和账号

本机 AIH Server 的账号目录显示 Gemini #3 已停用，Kimi 的登记数为 0，本机也未安装 `kimi`。本次使用正式跨供应商 relay。Claude #25 的账号目录将 `deepseek-v4.1-flash` 标为 `effective: true`。工作目录、两个宿主 HOME、原生历史和审批文件均为本轮新建。任务专属回环转发器将真实请求送往运行中的 Server，并读取请求 ID 和实际承接账号响应头。

在任务目录通过以下命令启动。首次交互只选择 `Trust folder (work)`。首轮结束后以 `/quit` 退出，再用原生 UUID 恢复。

```sh
aih gemini relay claude 25 -- --model deepseek-v4.1-flash
SESSION_ID=c573ebfd-0128-4adc-a064-c5bb27e89d48
aih gemini relay claude 25 -- --model deepseek-v4.1-flash \
  --approval-mode default --output-format stream-json \
  --resume "$SESSION_ID" -p 'Use the native read_file tool to read after-restart.txt. Return its new mauve token and the cobalt token from the earlier turn. Do not reopen spectrum.txt or use shell.'
```

## 文件和会话回执

原生 UUID 为 `c573ebfd-0128-4adc-a064-c5bb27e89d48`。两轮写入同一个 `session-2026-12-07T01-45-c573ebfd.jsonl`。恢复时原生 `init.session_id`、历史文件头和首轮 UUID 一致。

| 回合 | 实际进程与操作 | 原生和网关回执 |
| --- | --- | --- |
| 首轮交互 | Node PID `58091`、`58627`。模型第一次给 `read_file` 传入 `absolute_path`，收到缺少 `file_path` 的工具错误。第二次自行改用 `file_path`。 | 工具 `read_file__toolu_379a480199054f198216de67` 成功，结果 ID 匹配，答复与 `spectrum.txt` 的 `cobalt-14652277eea8b6` 一致。3 次 `streamGenerateContent` HTTP 200。 |
| 进程更换 | 原进程均已退出，外层终端退出码 0。新文件于 `01:49:37 UTC` 建立，比核实退出晚 11 秒。 | 新原生进程 PID `68356`、`68364`，新 AIH run `ar_18cf1d95065d3e0a269fba359db46ebb`。 |
| 恢复 | 新进程只执行 `read_file(after-restart.txt)`。 | 工具调用及结果 ID 均为 `read_file__toolu_4d30ef73946f419c827e8e26`。最终答复依次为 `mauve-35ed19095a1cd3` 与首轮的 `cobalt-14652277eea8b6`。2 次 `streamGenerateContent` HTTP 200，原生 `result.status=success`，进程退出 0。 |

## 目录批准如何跨进程保留

修复前，Gemini 的交互界面能批准精确工作目录，但其原子保存替换了 AIH 临时投影里的 `trustedFolders.json` 文件链接。退出后该投影获释，任务宿主原文件仍为 `{}`。从同一宿主运行 `--resume` 时，Gemini 在推理前返回 `not running in a trusted directory`。

修复 `d1e60e067` 在 Gemini Gateway 子进程没有显式信任文件路径时，指定原生 `GEMINI_CLI_TRUSTED_FOLDERS_PATH` 为该宿主的 `.gemini/trustedFolders.json`。Gemini 自己显示审批界面并写入选择。相同的批准操作在宿主文件中留下了唯一一条当前目录的 `TRUST_FOLDER`。

| 实机条件 | 原生结果 |
| --- | --- |
| 已修复，当前目录尚未获批 | 请求在推理前被拒绝。 |
| 当前宿主已批准 `work`，显式指定的另一份注册表只批准 `override-work` | `--resume` 仍拒绝 `work`，与显式路径相符。 |
| 同一宿主打开未获批的兄弟目录 | 拒绝信任，0 次模型请求。 |
| 另一任务宿主打开相同目录 | 新会话拒绝信任。按原 UUID 恢复时报 `No previous sessions found for this project`。两次均为 0 次模型请求。 |

## 附属请求的服务账号

5 次业务请求都带 `X-Account-Ref: acct_2201899337de7bbcdd9e`，响应头 `x-aih-server-account-ref` 的值也相同。首轮 3 个请求由原生界面、请求 ID 和工具序列对时，恢复轮的 2 个请求还记录了请求头里的同一新 run ID。

另一次只操作信任界面的进程发出了 `gemini-3.5-flash-lite:generateContent`。请求 ID `req-4180afd11586ca1f`，带相同的 `X-Account-Ref`，HTTP 200，实际承接账号为 `acct_648b04e6c585e5d1bfbd`。请求带一条 `user` 消息，工具声明和结果均为空。现行 Gateway 的普通账号选择先尝试指定账号，有需要时进入账号池回落。回执没有给出第一阶段未承接的具体原因。此笔只核对已有回执和源码。[路由阶段](../../application/inferencegateway/coordinator.go) · [回落账号上下文](../../application/inferencegateway/routing_context.go)

## 可复核证据

原始回执位于 `.test-artifacts/r01-r18-gemini-resume/`。`gemini-first-native-receipts.json`、`first-exit.json`、`resume-verified-processes.json` 和 `resume-proof.json` 可核对进程、工具与两个文件值。`folder-trust-receipt.json`、`candidate-native-grant.json`、`trust-constraints.json` 分别记录修复前后的精确授权范围与拒绝原因。`gemini-wire.json` 与 `auxiliary-receipt.json` 保留服务端请求 ID、模型和实际账号。

`candidate-build.json` 记录两次候选构建。批准界面和恢复使用相同的 `gemini_gateway.go`，两次构建之间主干合入了其他 CLI 改动。完成恢复的候选基于 `32564725a`，二进制 SHA-256 为 `e26c34a51e560bb45bff42629645c1ff225ffc744d7a08e1e574c896665b5c56`。`go test ./internal/runtime/providercli` 与 `go vet ./internal/runtime/providercli` 均通过。
