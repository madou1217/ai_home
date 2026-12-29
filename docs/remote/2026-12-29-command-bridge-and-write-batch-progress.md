# 2026-12-29：命令桥接根因、原30批签收及写批处理实际交付

## 当前结论

原 `/Users/model/Downloads/AIH-remote-network-handoff-2026-12-06.md` **仍未整体闭环**。原件SHA256 `ff2235642a2803a51cf8524bef94057b55912fda38ad2cba5f793fd5b4ac408b`；仅定义W1–W9，W2保留原包历史限定通过，其余8包未完整关闭。本文不是生产部署、全W3/W6或全部清理签收。

本阶段未请求下架的 `gpt-5.4`，也未重新发起模型推理；新工具通路尚不能凭代码或构建冒称实际Agent命令通过。前阶段原Hub异常进程收取结果仍保留：正常lease ACK UNKNOWN、原失败终态及持久凭据未销毁的边界不变。

## 1. W3命令缺桥的固定版本根因

固定官方OpenCode `v2.4.3`，tag解析到commit `4e517ca4987fd57daffef1b47dd16c31c165b114`。有界获取的该版本ACP入口源码闭包显示：client capability parser不消费terminal，connection接口没有createTerminal/terminal-create方法。AIH虽提供 `Terminals: w.Terminals()` 并声明Terminal=true，该运行时并不调用这条通路；AIH此前又在ACP new/load/resume中固定传空MCP列表。

因此，真实文件层可经FUSE挂载访问Mac，并不意味着Mac命令桥存在。不能归因为“用户没有APPROVE”，也不能用任意绝对可执行路径取basename或放宽审批来修通。旧诊断中的 `execute` 只是tool Title，不能替代真实工具名/参数/terminal RPC证据。

固定版本已核正向配置链：`OPENCODE_CONFIG_CONTENT` 经server-process、standalone及options.config进入core Config.configured；native结构为复数 `agents` / `permissions`，专用非builtin primary mode可独立声明deny-default和精确MCP action。`aih_authority` / `exec` action为 `aih_authority_exec`。saved approvals可能消解上游ask，因此真实authority命令审批仍不可省略。

未采用存在raw-loader范围问题的Landlock allowlist；不宣称应用层工具策略是OS沙箱。嵌入式loopback HTTP MCP与专用策略/严格broker的OpenCode候选仍在隔离工作树实现，**尚未完成独立源码审查、构建或业务验收**；不能把以下通用plumbing提交当作该候选已生效。

证据：`.test-artifacts/w3-native-business-continuation-20261228/closure-20261229/` 中Curie fixed-runtime / D1结论及Dirac policy-install-chain / final-policy-links；固定源码保留于 `.test-artifacts/w3-opencode-api-consumption-20261228/collection-v4-*` 至 `collection-v9-*`。失败方向及历史候选均未覆盖。

## 2. 通用ACP受信MCP传递已落主线并送达

Owner Curie提交 `fd680400839b91951b234df1190c06961a46af58`：仅 `internal/adapters/agy/acpclient/runner.go`，+70/-4。

- 新可选 `Config.McpServers []acp.McpServer`；Start/StartTransport先深复制union指针、headers/env/args及各层Meta原字节，再传给全部4处new/load/resume请求。
- 没有ambient MCP发现、凭据日志、JSON重编码或新caller启用。默认new/load仍是空数组，resume仍按SDK omitempty省略。
- Laplace独审 `SOURCE_ONLY_PASS`；官方Linux CLI构建原等待exit0。与fresh main在隔离树合入后再次构建exit0，随后main核对只有该单路径净差异，以FF落地；同伴磁盘源码与索引保留。
- 实际push及fresh ls-remote已核远端main包含原source commit。仅本进程SSH443和原github.com known-host pin，未改全局Git/SSH/代理，未强推或改写历史。

证据：`.test-artifacts/w3-acp-trusted-mcp-plumbing-20261229/`，重点 `source-review.laplace.json`、`final-merged-linux-build-result.curie.json`、`main-integration-receipt.json`、`delivery-verified.main.json`。此为必要协议plumbing，不是MCP工具/模型/审批/W3通过。

## 3. 原Book第27–30批完整原件和日志已独立签收

仅采集原停止任务留下的20份固定原件，未重启producer、未操作原DB/锁/票据。新collector r2原工具49735真实exit0，原SSH wait0、双EOF、同FD seal/fsync及close/claim收取通过Halley独立传输审查。

Arendt严格导出原20文件并对4份gzip逐行核CRC/ISIZE、单member/EOF/无尾随、7事件协议顺序、peer角色、同轮exchange ID、generation连续性；完整重解析既有1–26批原始日志，新增逻辑ID与历史/互相重叠均为0。

| 原批次 | 实核轮数 | 实核事件数 | 已提交generation区间 |
|---|---:|---:|---|
| 27 | 3000 | 21000 | 12004–15003 |
| 28 | 3000 | 21000 | 15004–18003 |
| 29 | 3000 | 21000 | 18004–21003 |
| 30 | 3000 | 21000 | 21004–24003 |

**累计已核原日志推进到30批：89534轮、626738条事件、89534个唯一逻辑ID。** 这是真实原日志证据，不是数据库持久行数、262144容量目标、缺失native wait或整个W6完成。through26旧aggregate未改，新增through30检查点。

首次新collector因远端wall窗口拒绝而失败，原件保留；嵌入程序SHA与许可一致，不能据失败推断文件缺失。随后单独clock-only真实观察得到remote−local区间[-642034121,+103113879]ns（有无未观测时钟跳变等条件），不改时间服务。r2用新UUID、fresh permit后本机monotonic至少等待2秒，再复核原输入才发SSH；双端精确wall gate及原expiry均保留，未回填时间、扩容差或重用旧票。clock观察不保证未来同步。

证据：`.test-artifacts/w6-book-original-batches27-30-r2-20261229/{result-semantic-review.arendt.json,result-transport-review.halley.json}`、`.test-artifacts/w6-book-capacity-safe-parent-20261227/accepted-original-batches-20261229-through30.json`；旧失败和clock观察另保留。

## 4. W6有界写批处理：真实业务限定通过后已提交推送

原00479的实际traceback只证明单次native180秒guard触发，底层慢因仍UNKNOWN。冻结d7源码本来已经流式化，不能误判为未流式旧版。源码显示逐条232B spool WriteAt是性能放大候选；没有删校验轮次或调大timeout以获得绿色。

Owner Gauss在独立worktree修改且仅提交四路径：`clipboard_runtime_disk_index.go`、新 `clipboard_runtime_disk_writer.go`、`clipboard_runtime_generation_runs.go`、`clipboard_runtime_streaming_generation.go`（均在 `internal/adapters/networkidentity/`），+144/-9。

- 每个活跃writer固定141条完整已认证记录＝32712B；完成/读取前flush，完成后清零释放。不是全进程RSS上限，不改变原文件/代数/主体验证配额。
- 读取仍为fresh ReadAt及逐记录HMAC/offset认证，无读cache、认证弱化、验证轮次删除、格式/超时变化；短写/取消/flush/close失败为sticky失败。
- Laplace SOURCE_ONLY PASS后，Mac按官方CLI流程构建Darwin arm64和Linux x64；这时明确是base＋未提交已审patch，不冒称clean commit。

### 全新本机真实业务

新独占目录 `/private/tmp/aih-w6-write-batch-fresh-43e4d8c6-3cf9-4ade-8220-2c2838942aca`，request `28cfbf71-66e0-4f94-bbd9-ee0cb557314c`。Halley先审operator，v1两项收尾缺口原BLOCKED保留；v2仅修正晚失败guard及UNKNOWN保留后重新独审、新许可。

原工具58463真实exit0；Arendt独立核 **862/862原CLI wait0、双EOF、流哈希/长度、close，无signal/close error**，以及917/917协议事件、131唯一exchange ID，128轮发生于v10之后。两端append `changed=true`，每端由4到260条记录、新增256>141，最终capacity `[0,130,130,0,0]` / reconciled，witness clean且绑定append后的checkpoint/revision。全流程约60.748秒；不是隔离loader耗时或对照加速证明。

限定结论 `PASS_FRESH_LOCAL_NATIVE_BUSINESS_BOUNDED_INPUTS_ONLY`，SHA256 `89131ada98c1a75fdf39a3f6f61e9c46cd245d2e10b7a4a83cbe5dabf1d86ab9`。历史 `SUCCESS_INTENT_NOT_ACCEPTED / accepted=false` 原结果不改，后续独审单独签收。未发生的取消/异常路径不冒称实测。

### 源码交付

真实业务限定签收后，Gauss scoped source commit **`9e3a98b15c221ef66c7d987cd247628957d18a86`**；fresh main先合入隔离树，四源字节仍与独审一致，官方Darwin/Linux CLI均wait0并核目标格式。main重新核对仅四路径净差异后FF合入 `8b679f1cd9e171271dbabd6b5e1f173685dbf215`，保存同伴源码/索引不变证据。push和fresh ls-remote证实远端main包含source commit。

证据：`.test-artifacts/w6-runtime-write-batch-20261229/` 的source review、原build receipts、`fresh-real-cli-v2/result-independent-review.arendt.json`、`commit-integration/{landing-handoff.gauss.json,main-landing-receipt.json,delivery-verified.main.json}`。

**未宣称旧00479已修复、173k规模性能已通过、原Book容量或整个W6完成。** 业务仅覆盖本次新私有数据的实际规模；没有旧任务重放、SQL注入行、fake provider或新增测试用例。

## 5. 保留的缺口与清理边界

W1 AWS/FUSE实际丢响应、W3各剩余Harness完整命令/真实审批/正常退役、W4公网三节点直连/恢复、W5 LAN/fail-closed、W6 AWS互补/完整签收、W7迁移/产品、W8真实24/48h及故障/性能矩阵、W9安全发布/部署/回滚/恢复仍按原门禁推进，不因以上局部交付缩小。

本轮没有删 `.test-artifacts/`、原运行数据、配置凭据、branch或worktree；也未清理被其他会话标为prunable的工作树。前阶段约7.145GiB及269.3MiB条件缓存只是当时盘点，不当作当前大小或本次释放量；立即删除白名单未因此增加。清理仍需owner、引用、占用及用户“全部闭环后”的条件。

所有产品变更均有原owner提交和限定审查/真实证据；并行会话源码不回退、不混入。本报告的scoped文档交付另记，不等于生产部署或正式安全放行。
