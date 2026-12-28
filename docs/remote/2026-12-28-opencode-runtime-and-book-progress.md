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
