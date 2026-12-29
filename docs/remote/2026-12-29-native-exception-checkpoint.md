# 2026-12-29：当前模型、原生业务实测及异常收尾检查点

## 总结与边界

`/Users/model/Downloads/AIH-remote-network-handoff-2026-12-06.md` 尚未全部闭环。原文件 SHA256 为 `ff2235642a2803a51cf8524bef94057b55912fda38ad2cba5f793fd5b4ac408b`，工作包为 W1–W9，不是 W1–W12。延续上一检查点的口径：W2 仅限定验收，其余8包仍未完整关闭。本次实际进展不能替代完整 W3、W6、容量、部署或生产验收。

用户已明确旧 `gpt-5.4` 下架，后续不再请求该模型、不把目录仍显示它当作实际可用，也不以新模型成功改写历史失败。

## 1. 当前模型真实预检，不是业务验收

- 2026-12-29 08:44:19，使用精确已审 helper 字节、新 UUID `9b6b898b-34b0-48c7-b58c-f912a0976b79`、新单次许可，实际调用 `/v1/responses`；未重用旧审批或旧 prompt。
- `gpt-6.1-sol` 实测 HTTP200、4.433秒、typed completed/status/model 正确、全新 nonce 原文精确匹配、响应 EOF；原工具25902真实 exit0。Arendt 离线核私有 SSE 和许可/dispatch/原等待回执，`RESULT_CURRENT_MODEL_PREFLIGHT_ONLY / PASS`。
- Dirac 只读精确 trace `req-1667a6602dfd802c`，账本唯一归因到 `provider=codex`、账号 `acct_4a833dc13a62526ef5ab`、同模型/Responses/stream/HTTP200，21 output tokens。它只证明这一请求，不保证后续账号选择或可用性。

证据：`.test-artifacts/w3-current-model-preflight-20261229/`。原始响应、凭据及 marker 不在本文中。

## 2. OpenCode 原生业务：文件通过，命令与正常退役未通过

使用全新 request/namespace；源审发现并修正旧清单/旧 Hub 许可绑定、公开 raw-stream digest 路径、旧 marker digest 及实际目录身份绑定。旧 FAIL/BLOCKED 和冻结源均保留，未以旧 PASS 批准新字节。

本次原工具：Hub32154、Mac Connector35170、Gateway4232、Tunnel46777、Stage61512、native76092。独立 watchers 由真实 Dirac 执行，不由 main 执行后冒署其名；两原 watcher 工具52048/98560真实 exit0，分别只签收 Gateway binding 和 Stage 前置条件。

- Stage 原工具61512真实 exit0，原 transport/parent complete，`staged=true`、`executed=false`。随后的原 native76092进入 `opencode>`。
- Mac 权威目录的 `task-result.md` 从0B变为118B；本机只读核验其包含本次 fresh nonce 与实际 Mac-only marker，marker hash 未变，main没有代写业务结果。原始内容未放进 prompt 或本文。
- 第一份文件阶段提示包含多行，native CLI 将其解释成5个真实用户 turn；没有把它冒称一次推理或单 turn 验收。文件读回的完整工具归因仍按独审边界记录。
- 命令阶段要求仅执行只读 `/usr/bin/stat -f %z task-result.md`。模型的实际回复为未找到符合要求的远程执行/终端桥、未执行；没有实际 Harness/authority approval 提示，也没有任何自动 `APPROVE`。后续 clarification 未在验收窗口内返回，排入 `/exit` 不能证明正常 Close。
- 本次私有 Gateway 既有账本的12条匹配已落账请求均为 HTTP200、error_code 空；09:32:31之后没有匹配终态，不能据此推断后续是在途、排队还是客户端等待。不能把模型可用或 HTTP200 等同于工具/命令通过。

**结论：本次取得真实文件层结果，但 Mac 命令、真实审批及正常退休没有完成，完整 W3 不通过。** 未复活旧 runtime、未模拟真人批准、未重放旧业务请求。

## 3. 异常收取与尚未关闭的 Hub

本阶段对异常取消采用单独记录的 main 许可及 Halley 限定独审；不冒称符合旧正常 NoSignals 契约，不把异常结果改为业务通过。

| 原资源 | 已实际取得的结果 | 不能声称的结果 |
|---|---|---|
| Mac Connector35170 | 经原 FIFO 一次 retire，原 owner 对自持 connect Popen 一次 SIGINT；connect exit130、所有句柄已收取；外层工具 exit1 | hold deadline 错误保留，不是正常成功；Mac 实现不是 pidfd，不是外部按数字 PID 发信号 |
| native76092 | 原独占前台 TTY 一次 ETX，外层原工具 exit1；打印 mount stats 和 ACP Request cancelled；未重连、重试或模拟批准 | ETX 可能产生前台 SIGINT；外层 wait 和 mountstats 本身不证明 FUSE/协议 lease 正常关闭 |
| Tunnel46777 | 原控制链一次 retire；原 SSH/observer wait0、双 EOF、close errors 空；移除快照为 NO_LISTENER_OBSERVED；外层 exit0 | listener 快照不是端到端业务或 W3 验收 |
| Gateway4232 | 原 task-key disable/readback confirmed；原 server wait0、双 EOF、close/thread-join；外层 exit0 | 私有包装账号 provider 名不是最终上游归因；本次退出不是业务通过 |
| Hub32154 | 原 handle 保留；最新主控 control status 为 RETAINED / HOLD_DEADLINE_RETAINED | 尚未取得消费者关闭前置和 Hub 退休原等待；不能先声称 consumers_closed=true，不能删除/重启/替换原 owner |

Arendt 的有限结果独审为 `LIMITED_EXCEPTION_RESULT_ACCEPTED_HUB_CONSUMERS_CLOSED_NOT_PROVEN`。后续只允许另行审查/许可的固定 Book 元数据读取，以核原 mount/消费者/执行锁是否仍存在；即使 OS 层静止，也不能把未知协议 lease 正常 close 追认为已证。Hub 仍待异常收尾决定。

证据：`.test-artifacts/w3-native-business-continuation-20261228/closure-20261229/`、`book-native-business-b32ef444/`、各原 owner attempt。

## 4. W6 原任务已经停止，不是继续等待

- 已独立签收的原批次仍为26批：77,534轮、542,738条事件、77,534个跨批唯一逻辑ID。不是 archive DB 容量或完整 native 外部 wait。
- 2026-12-29 08:42，按同一已审 observer/Capture、新许可实际只读采样：原 boot 未变，supervisor743374/controller743376的 `/proc` 均 absent；handle 为 `stopped-inspect-without-replay`、has_error=true、pending=null，终态记录 controller exit1/no_remaining_children=true。
- handle 自报173,076/262,144累计行、B65537/C24003、cleanup_all_owned_children_reaped=true；这些只是当时原件自报字段，不升级为数据库实证、完整原生产者 wait 或容量通过。没有重启、续跑或重放原任务。
- 第一次固定两 JSON 私有收取只有一次真实网络尝试，原工具6185 exit1、SSH wait1、双 EOF/close无误，stdout0、stderr固定 RuntimeError；没有取得原件。此前本地写错 verdict 的断言在签票/attempt/SSH之前拒绝，另存失败，不计作第二次网络尝试。
- 后续新 UUID 的元数据-only诊断已实际完成，原工具89114 exit0、SSH wait0/双 EOF/close无误：`live-handle.json` 实际115,157B、mode0600/uid1000/nlink1且元数据稳定，超过旧 collector 的65,536B上限；`supervisor-final.json`为752B，其余已观测祖先策略通过。诊断读取两 JSON body 为0B，未取得停止异常正文。
- 这证明当前65,536B门禁必拒该 handle，不证明原采集唯一失败位置，更不证明 W6 原任务停止的根因。下一步只能新 UUID、精确已观测大小/原 hash/同一路径的独审私有收取；旧失败和原任务保持不动。

证据：`.test-artifacts/w6-book-readonly-refresh-20261229-morning/`、`.test-artifacts/w6-book-stopped-originals-20261229/`、`.test-artifacts/w6-book-stopped-metadata-diagnostic-20261229/`。

## 5. 交付、AWS 与清理

- 上一阶段文档提交 `9946ed6a9d3cca9271eec14d8036eb57d3ecb0a5` 和 `9e6d126eb3e7fe6c8ea1b770d0a39086eea6334a` 已用仅本进程 OpenSSH443、原 known-host 严格校验完成 push，并 fresh `ls-remote` 核远端 main 包含二者。未修改全局 Git/SSH/系统网络、未强推或丢弃提交。
- 今天只读当前 `ssh_connections` 的公开元数据，只有 Local Mac、Windows 和 Book，**没有 AWS 标签连接**；没有使用 skill 中的历史 AWS 地址、猜凭据或对历史主机发起连接。W1 AWS/FUSE 缺证不因旧文档存在而解除。
- 没有删除 `.test-artifacts/`、worktree、原运行目录、凭据或任何同伴代码。异常资源收取不满足“全包闭环后删除”门禁；尚未关闭或需要独立复核的原始证据继续保留。
- 未新增测试用例。源码审查、真实预检、文件实测、异常收取、文档提交/推送及生产部署分别记录；本文没有生产或全交接完成声明。
