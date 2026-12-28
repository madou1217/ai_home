# 2026-12-28 独立鉴权推理入口：实现与隔离运行证据

## 范围与当前结论

本变更补齐 W3 业务接入前置：在同一个 Go Server owner 内，提供默认关闭、仅数值 loopback、强制 client-key 鉴权的独立 HTTP 推理入口。它复用原有协议、账号路由、插件、用量与限额链，不把主端口的管理/UI router 搬到新监听器。

本轮已完成源码独审、固定集成候选的离线构建和 Darwin 隔离真实运行；不是生产启用、真实模型/流式生成、远端 Agent、W3 或整个交接验收。原 W1–W9 仍有8包未完整签收，W2历史限定通过不变。

## 配置及接口

现有独立 Server 启动命令可显式追加：

```text
--inference-listen 127.0.0.1:0
```

`0` 请求系统分配端口，实际地址从本次 Server 输出的 inference listener bound 记录取得。也可配置已确认可用的数值 loopback 固定端口。默认空值不创建额外监听器；非 loopback、DNS主机名和非法端口拒绝，不能悄悄降级为关闭。

使用者须事先配置正确的数据根和客户端密钥；本选项不会创建业务账号或放宽原端口权限。不要把现役共享数据根当成临时运行目录，也不要用管理密钥代替 client key。经 SSH 等跨机传输时只选择这个独立推理端口，不转发混合管理端口。

| 新入口允许的请求 | 行为 |
|---|---|
| `GET /v1/models` | 原模型目录及查询验证 |
| `POST /v1/chat/completions` | 原 Chat 处理链 |
| `POST /v1/responses` | 原 Responses HTTP 处理链 |
| `POST /v1/messages` | 原 Messages 处理链 |

- 即使来源是 loopback，也必须通过原 `clientauth.Authorize`；不依赖只装饰身份的 fail-open middleware。
- 缺失/错误 client key 为401。未知路径为404，错误方法为405。没有管理面、bootstrap、UI、通用反向代理或未知路径 fallback。
- 合法查询原样交给原协议 validator，不自造一个通用 query 白名单；本轮实测了 models 的 `include=modalities` 与 Messages 的 `beta=true`。
- 新入口仅此四路 HTTP；不承诺 WebSocket、Gemini、图片或旧 SDK 路径别名支持。原混合端口既有路由保留。

## 生命周期修复

两路 HTTP 共享同一 request/stream owner。正常取消与非预期 listener 失败分开记录；所有非空 Serve 错误保留为 fault，不因为停止标志已置位而吞掉。

Shutdown 仍给推理留出原有排空窗口、取消非推理 SSE，普通非SSE/非推理请求保留 `http.Server.Shutdown` 的优雅等待。最终 Close 在关闭 socket 后，必须等所有已登记 handler 及其同步 finalizer 返回，才释放共享资源。取消 context、socket Close、Serve 返回均不替代该最终 join；未知时保留原 owner 和资源。

这次运行验证的是请求均结束后的正常合作停止。未通过故障注入复验所有超时/崩溃竞态，也不把该源码修复升级为 W9 全局生命周期验收。

## 固定集成候选与真实运行

- 集成基点：`c23647fe9faf214f9ade682d2aeac753a81554bf`。
- 候选 tree：`e0381426f4d3dc29ebb5a3105271b22ad8e85bf5`；相对基点仅八个 owned 源码路径。
- 构建 binary：107020258B，SHA256 `b70ba79ed0c5197a4a9d20edd2367dd0d0a95e5596c6b5a4012ce7d23927694c`。
- 构建在隔离 worktree 离线完成，真实 wait0；选定构建输入前后hash一致，不冒称完整系统SDK/工具链隔离证明。
- 真实运行使用全新私有 HOME、AIH_HOST_HOME、AIH_HOME_DIR及随机环境密钥；只复制单一 binary，不复制源码树。关闭 Fabric/外部hooks/Go desktop 装配，独立 binary 的七级包根查找范围内没有 package.json，未装配自更新服务。普通私有housekeeping允许；不是OS沙箱或全局网络审计。

| 新运行分支 | 已核实结果 |
|---|---|
| enabled | 16个新HTTP请求匹配审定合同；三监听器均绑定本次PID的loopback socket；原进程wait0、双EOF、两路Serve join及inference close记录一致 |
| disabled | 未传新选项；仅原HTTP/gRPC监听，无第三监听；原进程wait0、双EOF |
| nonloopback_rejected | 在监听前配置拒绝；无listener，原进程exit1且双EOF（该1是预期拒绝，不是成功启动） |

这些请求只读取空/内建模型目录或触发本地鉴权、路由、JSON解析拒绝，没有有效生成请求、上游模型验收或用户现有凭据复制。当前共享Server未重启或替换。

## 原失败保留与错误分类边界

首轮固定旧基点候选在第10条保留 `expected400 / actual408`，整轮仍为 `FAILED_NO_RETRY`。后续只读源码和同request-id日志确认，完整一字节HTTP实体 `{` 在原 native Responses 链中被归类为不完整JSON前缀并返回 `408/request_timeout`，不是新入口引入的真实上传超时。

没有修改协议源码或篡改旧结果。另行审定的新对照同时保留：同实例原入口/新入口的 `{` 分类一致，以及新入口对明确语法错误 `!` 返回 `400/invalid_request_body`。旧基点的9条历史证据与7条新续接证据没有假称一次16/16；本节上表的完整16请求属于另一个固定集成binary的新运行，独立记录且不借用旧结果。

## 证据索引

均位于 `.test-artifacts/w3-inference-ingress-20261228/`：

- `implementation-dirac/integrated-c23647fe9/manifest.json`、`build-result.json`：固定源码、tree、依赖和构建。
- `integration-source-review.halley.json`：有限集成源码独审，不继承旧binary运行结论。
- `integration-runtime-plan.json`：新16请求及3分支的明确范围。
- `integrated-runtime-4869f22d-bffe-40c5-9200-335032528448/`：新binary全部原始请求、Popen/socket、wait/EOF及关闭证据。
- `integration-runtime-result-review.curie.json`：新binary独立结果核验。
- `runtime-b5452ccc-aef7-4603-a762-f24650ccf487/`：首轮失败原件，完整保留。
- `runtime-continuation-d0659ff8-df92-41c0-86b0-f92518cb1e2f/`、`runtime-result-review.curie.json`：旧基点续接及精确复用边界。

下一步仍需经授权的真实模型身份、跨机可达路径，以及通过产品原生工作区完成 marker→编辑→Mac命令→回读→正常退休。源码或本地入口验收不能替代该业务回路。历史产物、原任务及未完成门禁继续保留。


## 主线交付检查点（2026-12-28）

八个源码文件已经形成独立提交`bb7da47a5ae5681628fa6133bd29e64934137f88`，parent为`c23647fe9faf214f9ade682d2aeac753a81554bf`，tree为上述已审定`e0381426f4d3dc29ebb5a3105271b22ad8e85bf5`；已在主工作区安全快进。合入不改变登录模块同伴文件或其索引项。未重跑请求、未更新现役Server、未删除分支/worktree或任何原始验收产物。

主线保护与合入回执位于`.test-artifacts/w3-inference-ingress-20261228/handoff-checkpoint-20261228/main-ff-receipt.json`。提交/合入是源码交付，不是远端部署或完整W3签收；远端送达须另以实际push及`ls-remote`回执确认。
