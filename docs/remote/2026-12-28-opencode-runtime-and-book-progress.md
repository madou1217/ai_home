# 2026-12-28 OpenCode 私有运行时与 Book 原任务推进

## 验收边界

这是原远程网络交接的增量进展，不是 W3、W6 或整个 handoff 签收。原件只定义 W1–W9；W2 保留历史限定通过，其余 8 包的完整闭环口径不变。没有新增测试用例、重启/重放 Book 原任务、部署生产或清理历史证据。

## 1. OpenCode 原生 API 凭据分流修复已送达

提交 `10c20e650a0c52e746d30734d66a4a743ab42058` 只修改：

- `internal/adapters/opencode/clilaunch/strategy.go`：接受已被账号域校验的原生 `api-key` 凭据，保留完整原生投影及正确凭据类型；其它不支持类型继续拒绝。
- `internal/host/aihcli/opencode_credential.go`：只有 OAuth 原生账号进入 OAuth active-row 切换，原生 API grant 不再误入该分支。

独立源码审查 `SOURCE_ONLY_PASS`；隔离完整 CLI 构建及版本入口回执通过，不包含真实账号或模型认证验收。临时索引提交后仅对本人两条索引记录对齐 HEAD，其它索引项与同伴源文件保留。

13:54:37，经本次命令专用受管出口推送与 `ls-remote` 核验，远端 `main` 为 `6ac1842ea754a76373b0f1822a770f926c7ba1c7` 且包含该提交。先前自动出口及直连失败原件仍保留；未改全局代理/Git/SSH 配置。

证据：`.test-artifacts/w3-opencode-api-grant-fix-20261228/{source-review.json,build-receipt.json,candidate-version.receipt.json,commit-receipt.json}`。

## 2. 13:59 安装阶段：固定 OpenCode 制品已到位，当时尚未执行

使用原已验证的 `v2.4.3` Linux x64 baseline 归档，只经原严格 SSH 路由传输一次。未重下载、未覆盖全局 CLI，也未改全局 PATH。

| 项目 | 实际结果 |
|---|---|
| 新私有目录 | `/home/model/.aih-w3-opencode-runtime-20261228-d2dd05aee56c`，0700 |
| 归档 | 130429864 B，SHA256 `1bf509e8055b00693bf14d1623fd74712a7c6c107565e2acf38044944e7535d7` |
| 可执行文件 | 275695792 B，SHA256 `a96b460eb050b92ae49ab6598d6652790870c8e211c325ad907f89ebd54ea184`，0700 |
| 安装观察窗口 | 13:58:57–13:59:15（UTC+8） |
| 完成与收尾 | SSH99722 wait0、双 EOF、同 FD 封口及 claim 释放；外父99719实际 wait/reap transport99721，exit0，无晚失败 |
| 独审结论 | `INSTALL_ONLY_NOT_EXECUTED` |

远端文件哈希来自已绑定 receiver 的同 FD 验证，不冒称独审再次联网重读。远端 `receipt.json` 是预终态，签收依据另含实际进程退出和本地收尾。外父两个空输出文件为0644，无凭据内容；安装目标目录/制品的私有权限另有验证。

安装前拦下了 v1 的许可标志矛盾：实际许可必须 `approval_issued=true`，不能从 proposed-only 复制 false。v2 仅修复该校验并重新绑定、独审和签发；旧源码、旧 PASS 及补充阻断均保留。没有执行旧候选或沿用旧票。

**在13:59安装签收时，尚未运行此 OpenCode，未创建 auth/config、未复制现有 secret，也未证明版本入口、完整 ABI、模型认证或 ACP 业务链。** 后续单次版本执行见第5节。

证据：`.test-artifacts/w3-opencode-private-install-20261228/`；结果独审 SHA256 `f6ba853d5c00caff9a6c377b0ffd89751d7f13388e9d299766cee13fdd43b6d6`。

## 3. Book 原任务的真实存活已重新观察

13:58:50.919404（UTC+8）以新只读许可查询原任务，不启动产品命令、不发送信号、不改远端文件或锁：

- 原 boot `ab091d28-ef8c-4adb-b320-79b212083a99` 不变。
- 原 supervisor743374/start1084033592、controller743376/start1084033597 均匹配且 live。
- 当前 batch0021 为3834584/start1092689155，匹配且 live；不是因旧观察过期而重启的任务。
- handle 报告累计120008行、当前批2888/3000；`supervisor-final.json` 尚不存在。

**这些计数是 handle 自报，不是独立数据库/日志复验，不证明批次已成功退出，也不构成262144容量或完整W6签收。** 此次未读取原生 progress/receipt 内容。已保留旧观察指针并将最新指针更新到本次独审；已独审日志进度仍以原19批记录为准，不用handle值覆盖。

只读采集的 SSH99503 wait0、双 EOF、同 FD 封口及 claim 释放通过；外父99492实际 wait/reap runner99494，exit0。独审 `PASS_CURRENT_BOOK_LIVENESS_AND_FINALIZATION`。

证据：`.test-artifacts/w6-book-capacity-safe-parent-20261227/status-refresh-20261228-2586819b/`；结果独审 SHA256 `d2e1f46a638b518bd1e607fbec8a9cdb621dc25e62a1ce65a701c8426c51d329`。

## 4. 真实业务仍需继续的最小路径

1. 在隔离环境中验证新运行时的真实版本入口；不把安装哈希当运行成功。
2. 绑定 Book 可访问的真实模型网关与新受限合法身份。Mac loopback 地址不能直接当作 Book 地址；控制面GET成功也不等于推理路由成功。
3. 确定专用 HOME/XDG 与实际数据库位置；新 auth.json 必须在所依赖的首次迁移之前准备，不能用空文件或伪造OAuth通过本地检查。
4. 经产品原生工作区完成真实 marker→编辑→Mac命令→回读→正常退休，并独立核验模型/key归因。
5. AWS同版互补、其余原包和最终生产/清理门禁仍独立保留，不能由以上限定进展替代。

## 5. 14:08 单次私有 HOME 版本执行已通过

在另一个独占新建的私有 HOME 中，仅通过已核验的原 binary FD 执行一次 `--version`；没有重跑安装或复用旧票。14:08:23–14:08:25 的操作回执中，原生子进程5573实际退出0，stdout为16B的 `opencode v2.4.3\n`，stderr为空；子进程耗时0.112376535秒，二进制执行前后身份、大小和哈希不变。

原生子进程、SSH和外父三层的真实wait均经独审；原生子进程与SSH的双管道EOF/封口及claim释放已核对。外父17380实际wait/reap transport17383，exit0；其两个空regular输出文件不作为管道EOF证据。结果为 `PASS_PRIVATE_HOME_VERSION_ONLY`。

**这个结果不等价于产品的 `cwd=/`、`HOME=/` exact-env guard，也不是完整ABI/模型/ACP或W3验收。** 本次环境重定向不是内核沙箱。没有创建业务凭据或调用模型，后续仍需真实授权和网关归因。

证据：`.test-artifacts/w3-opencode-version-only-20261228/`；结果独审SHA256 `9207d2348bd8d7a4cc81fcecd75f95ac249e738642a6d64fedaec9398c2da5b6`。

## 6. 安全业务入口仍须先打通

Book控制面与SSH的成功，不能替代Book到Mac模型网关的真实通路。源码核对发现，直接反向转发现有整端口不能保持推理面与本机管理面的权限边界；该候选已在执行前阻断，未建立转发、未暴露凭据、未新建key或调用模型。

下一步先核实并复用现有的强认证、仅推理接口入口；没有这样的产品入口时，在独立范围内补齐再验收，而不是用裸转发或放宽原生检查绕过。参考 `.test-artifacts/w3-private-gateway-route-20261228/`。全handoff及8个未完整闭环包的计数不变。


## 7. 已合入源码对应的 Linux 原生 CLI 制品已构建

2026-12-28 15:09，在现有隔离 worktree 以官方 `scripts/build-go-cli.js` 完成 Linux amd64 构建，原构建进程实际 wait0；未新增或运行测试用例。固定源码为 `bb7da47a5ae5681628fa6133bd29e64934137f88`，tree 为 `e0381426f4d3dc29ebb5a3105271b22ad8e85bf5`；与当前 main 的差异仅为后来提交的文档，没有混入共享工作区的登录模块改动。

- `aih-go` 为 **75,018,400 B**，SHA256 `c006a170e90f9ba9aba73e39bad7cbdbda542f7102d013f9972e1ac7a66a6eb9`。
- ELF64/x86-64、Go buildinfo 的 `GOOS=linux`、`GOARCH=amd64`、`CGO_ENABLED=0`、固定 vcs revision 与 `vcs.modified=false` 均已静态核对；旁附 BUILD_INFO。源码归档仅流式求 hash，没有复制或解包源码树。
- **尚未把该新 CLI 传到 Book 或执行，不等于 native/ACP 或 W3 验收通过。** 原私有 OpenCode 2.4.3 安装与版本结果继续保留，不能替代这一新 CLI 的运行证据。

证据：`.test-artifacts/w3-native-business-continuation-20261228/linux-cli-build-{manifest,result}.json`、`linux-cli-static-verification.json`、`linux-cli-buildinfo.txt`。

## 8. 当前目录准入与受限入口方案的真实边界

新的只读 GET 已收到本机账号第一页30条、37条全部来自 pool 的代理候选及156个模型广告；当前候选中没有 SSH/AWS 出口。旧本机 SQLite 仅选取 `ssh_connections` 的六个公开字段交叉核对，仍为3条且没有 AWS；没有扫描整库、读取凭据或据此宣称实例不存在。已有 `cp-1vcagwg` 的 `workspace ls` 真实 exit0、空列表；CLI 回显的 serverId 不用来证明远端身份或 native enrollment 已启用。

私有 Gateway 的源码路线现已收敛为：只在新私有 Server 内创建非 master、具有 provider/model 白名单及正值准入限制的 managed key，Book 只接收这把下游 key；现役9527、其可写数据根和既有上游身份不变。当前固定源码中限流及 ScopedRoutes 确有实现，不能用已安装 CLI 的旧 help 将其说成“仅存储展示”；但**本轮尚未创建该 key 或运行该私有 Gateway**，不证明实际限制生效。没有原生 TTL，不把关闭进程或 token 窗口准入说成自动到期或精确预付成本上限。

OpenCode 的正式自定义 provider/auth/config 消费链已完成源码交叉核对：不需要添加 shared gateway registry 或新 native bridge；真实 auth/config 须先于首次 DB bootstrap。Mac Connector session-store 的整文件更新存在跨进程并发边界，Book 也不保证自动存在 local profile；最终执行仍须冻结允许的状态写入、真实配置和原生审批链。

证据：同目录 `current-admission-catalog.json`、`ssh-legacy-catalog-readonly.json`、`book-hub-workspace-list.*`、`dirac-architecture.json`、`opencode-consumption-plan.curie.json`、`architecture-safety.halley-v2.json`、`native-workspace-plan.gauss.json`。这些源码方案不授予执行权限，不当作已创建身份、已打通 SSH 或已发生模型调用。

## 9. Book 新鲜状态与第20–22批原件已独立签收

**15:13:47.550002（UTC+8）**，对同一个原任务的新只读观察确认 boot、supervisor743374/start1084033592、controller743376/start1084033597 均匹配且 live；batch0023 pid297943/start1093511605 在该时点匹配且 live，`supervisor-final.json` 当时不存在。handle 的131076行、b65537/c3和202/3000仅是自报，不当成数据库容量或最终退出证据。原外父41129实际 wait/reap runner41130为0，runner41130实际 wait SSH41132为0；两层双EOF、封口及本次runner的claim释放均已独审。未将外父自身的上层wait纳入该结论。

随后仅收取原任务已有的第20–22批原件，没有重启或重放产品：

| 批次 | 原 request start → 原 receipt last | 已验轮数 | 已验事件 |
|---|---|---:|---:|
| 20 | 57003 → 60003 | 3000 | 21000 |
| 21 | 60003 → 63003 | 3000 | 21000 |
| 22 | 63003 → 65537 | 2534 | 17738 |
| 新增合计 | | **8534** | **59738** |

15个成员共4,184,201B，长度/SHA256、gzip单成员CRC/ISIZE/末尾LF、逐轮七事件状态机、phase/endpoint/ID/ordinal/时间及receipt/stdout已独审；新增ID与前19批57,000个ID无交集，A/B身份与generation连续。至此原件和日志语义已验至22批，累计 **65,534轮、458,738事件、65,534个唯一exchange ID**，不误报成新增9000轮。

收取链独审仅确认外父52549实际 wait/reap runner52556为0，runner52556实际 wait SSH52558为0，以及两层双EOF、封口与本次runner的claim收尾；不包含外父自身的上层wait，也不替代原producer/batch的完整退出或数据库容量签收。语义审查保留首次本地gzip偏移校验中止及修正说明，未修改原件或远端重跑。

- 状态独审：`status-refresh-20261228-next/result-independent-review.json`，SHA256 `73e9ace27fa389652db4641d0d78d1d2a9826da25008a09eabd0a173bffe8ab1`。
- 收取独审：`batches20-22-collection/transport-result-review.arendt.json`，SHA256 `30c2bd709ddb084818e9462badc95bc459304fed35cb81fa8eae04ebfb66e1f7`。
- 语义独审：`batches20-22-collection/result-semantic-review.gauss.json`，SHA256 `c56875a92a52ef22841d5c6646484913a88f724751c4a0a42fdedcfdd4492cc3`。

上述路径均相对 `.test-artifacts/w6-book-capacity-safe-parent-20261227/`；累计检查点为 `accepted-original-batches-20261228-through22.json`。**完整W6、W3和原交接仍开放，8包未完整闭环计数不变；没有清理历史证据、自然源或工作树。**
