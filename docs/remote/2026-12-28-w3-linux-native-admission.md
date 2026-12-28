# W3 Linux原生Harness：资格事实与采集策略边界

2026-12-28。本阶段只检查已配置Linux连接上的公开元数据，不安装、不执行Harness、不读凭据正文、不创建投影/绑定。**W3完整远程Agent回路未通过**，不能把本报告当产品启动或真实推理验收。

## 1. 实际目标及第一次资格检查

沿现有连接`conn_efea6ab47ee7ea02`（`model@www.desired.cn:22008`），保留原主机密钥校验与单次SSH策略。新request `4e638081-84d8-4a6f-8e7c-49f655995bd6`在 **12:18:14.299–12:18:14.976 +08:00**真实执行：

- Linux x86_64、uid/gid1000、boot `ab091d28-ef8c-4adb-b320-79b212083a99`。
- 此次非交互SSH的PATH中，`aih`、`claude`、`opencode`、`aih-remote-command`四项`which`均返回null。**只证明不在该PATH，不证明整机未安装。**
- 后续固定路径校验遇`directory_permissions_or_owner`即停止，hash字节为0，账号投影检查没有完成。**不能将未检查的投影判为不存在，更不能宣布native能力已经合格。**
- 原SSH和runner均真实exit1，SSH双EOF、close无错误、本机claim释放已核对。原stdout1187B，SHA256 `3210de899f7f528806129e38f045dca58d8ba2b00a2d53d39e062824b8267406`；stderr0B。
- Halley独审`PASS_FAILURE_FINALIZATION_ONLY`，SHA256 `a9979d928d2400687e1b464fab5ae020d0dde35be1ffcecb0bd50e486a7d6520`：仅接受真实失败及收尾，不接受完整资格。

先前v1源码候选因120秒期限未覆盖最终编码/写出而被挡回，未执行。v2保留原期限，增加sticky失败和写出前后检查后才获新独审/新票；v1及其BLOCKED记录均保留，没有重放旧请求。

## 2. 单独五祖先诊断：当前拒绝点是`.local`的0775

为定位而不是放宽校验，另取新request `3561e05c-c247-4b31-8e24-2b3661c54ff4`，只对五个列定祖先逐级no-follow取元数据；不读任何目标文件内容、boot或目录项。**12:26:07.009914 +08:00**结果：

| 路径 | uid/gid | mode | 本采集策略判定 |
|---|---:|---:|---|
| `/` | 0/0 | 0755 | 通过 |
| `/home` | 0/0 | 0755 | 通过 |
| `/home/model` | 1000/1000 | 0750 | 通过 |
| `/home/model/.local` | 1000/1000 | **0775** | 因group-write被拒绝；未打开、未进入后代 |

`/home/model/.local/bin`未到达。此诊断只证明新观察时点的元数据，与旧失败相符但**不是旧时刻唯一根因的追溯证明**。原父8909/runner8914真实wait0/reaped、SSH双EOF、claim释放、close无错误；原stdout2023B/SHA256 `c27c230c1a402b09899dcbad5b25b5945b4f5f879aa7da4796f63b938f430bb6`。结果独审`PASS_CURRENT_COLLECTOR_POLICY_OBSERVATION_ONLY`，SHA256 `755c0ca69fbaa941150c27f22bd695abfc047734dccbd033d013d613fecc9313`。

## 3. 不能把采集策略当产品门禁，也不能自动chmod

本probe的`directory_ok`要求祖先由root/model持有且无0022写位。实际产品`trustedStrictExecutable`校验最终可执行文件的regular/execute、owner、无0022和无setuid/setgid；它不是同一个祖先目录策略。依据`internal/runtime/remoteworkspace/agent_isolation_linux.go:63–80`，当前引用文件SHA256 `a71886a4cda8f66e7ad94e465a683180d303503dafec42013aab7066369d959c`。

因此本结果**不证明产品必定无法启动，也不授权修改`.local`权限**。本轮没有chmod、chown、删除、安装或配置变更。后续若继续取证，必须另审精确读取范围及结果的可信等级，不能为得到绿灯默默放宽已批准probe；若需部署，应使用明确批准的私有任务路径和固定制品，不擅自改共享目录。

## 4. W3真正仍缺什么

- 已验证的Linux原生aih、目标Harness及必要bridge-helper制品/路径，不靠目录名或声明状态代替。
- 该Linux上既有、授权且满足产品约束的独立账号投影与模型映射；不能把Mac保存的账号或目录存在当作Linux鉴权成功，不能手工复制秘密补齐。
- 指向新隔离Mac任务根的真实native workspace/binding，以及一次真实Agent读取marker→修改文件→审批并执行Mac命令→回读→正常退休证据。

此时不调用模型、不安装新程序、不创建绑定或投影。原W6/Book/natural任务及W7核心门禁不受此诊断更改；不以SSH/helper预先完成上述Agent步骤。

## 5. 原件

- `.test-artifacts/w3-linux-native-admission-20261228/`：未执行的v1候选与BLOCKED审查。
- `.test-artifacts/w3-linux-native-admission-v2-20261228/`：v2新票、原输入/输出、原wait/EOF、失败收尾审查。
- `.test-artifacts/w3-linux-native-path-diagnostic-20261228/`：五祖先诊断的独立新票、原件及限定审查。

所有历史票据、失败和原始字节保留；未新增测试用例，未改产品或同伴源码。


## 6. 12:46新用途元数据观察：找到aih，仍非native资格

新request `8d6939a4-e661-41b0-836f-2889c8674b49`仅执行一次，于 **2026-12-28 12:46:00.163174 +08:00**返回当前元数据。它使用单独审查的元数据范围，不更改旧probe的规则，也没有重新消费旧票。

| 固定观察范围 | 本次事实 | 不能外推 |
|---|---|---|
| `/home/model/.local/bin/aih` | 存在，regular、0755、uid/gid1000 | 未读正文/header/hash，未执行；不能证明版本、完整信任或native可运行 |
| 其余11个固定可执行路径 | 三个bin目录中另外11个精确路径为MISSING | 不是整机未安装Claude/OpenCode/helper的证明 |
| 当前SSH PATH的四个受限查找 | 全部UNKNOWN，原因是先遇越界或相对PATH入口 | 没有跳过未知前缀而冒称完整which；不覆盖或改写旧时点which结果 |
| 固定auth-projections根及两个已知账号候选端点 | 三个精确路径均MISSING | 不证明其他位置没有凭据，也不授权复制Mac秘密或伪造Linux账号绑定 |

本次逐级观察允许记录0775等祖先元数据，但完整产品检查仍为false。没有读取任何可执行/账号文件正文、列举远端目录、调用模型、改权限、创建投影/workspace或启动Harness。下一步必须通过已授权产品路径确认实际Linux Harness/helper和账号投影，之后才能申请真正的隔离native Agent回路；不能用SSH预先完成Agent动作充数。

原SSH50592实际exit0、双EOF；本机runner50591由parent50590实际wait0/reaped，外层工具也返回exit0。parent输出是普通文件，不冒称pipe EOF；close_errors为空，claim释放。原stdout8887B，SHA256 `1601c28bdc064efde0323ee6b09671c1ef0e8b36e1c11798f700a30f01d5c4e4`；stderr0B。原件位于`.test-artifacts/w3-linux-candidate-metadata-20261228/`。Halley独审`PASS_CURRENT_METADATA_AND_FINALIZATION_ONLY`，SHA256 `404787c95818a96e4f5309a1f0536715cc877c27f868248f0a82850c2ad0cc72`，只签收当前元数据和本次收尾；**W3和完整handoff仍未闭环**。


## 7. 执行视图、独立账号目录与OpenCode专用安装位置

2026-12-28继续以真实只读入口补证，不把路径缺失或模型视图当作整机事实：

| 本次范围 | 实际结果 | 明确边界 |
|---|---|---|
| 12:57:10，既有Linux profile `cp-1vcagwg` 的remote-targets视图 | 匹配既有server ID；workspace=0、runner=14、account=0、model=0，Claude/OpenCode均declared | Accounts由`ListAllAccountModels().Sets`构造并跳过失败overview；这不是独立账号主表清点，不能据此宣布账号库为空 |
| 13:01:40，`/home/model/.opencode/bin/opencode`单路径观察 | 必需祖先到`/home/model`后遇missing_component，精确目标MISSING；原SSH及父runner均wait0、收尾完整 | 只补查此前未覆盖的官方安装位置，不证明其他目录没有OpenCode；未读取文件内容、账号或PATH |
| 13:14:16，同一profile固定端点的独立账号主表API第一页，limit=100 | HTTP200，原body70B，`data=[]`、`has_more=false`、空游标；正式客户端解析及真实父wait0完成 | 此次Server账号集合为空；不外推到其他AIH_HOME、CLI原生登录或整个Linux主机 |

**纠正共同前置假设：OpenCode native不需要bridge-helper，且该分支拒绝非空helper参数。** `cmd/aih/workspace_native_linux.go:205–214`与Claude分支不同；不能以`aih-remote-command`缺失阻断OpenCode。真正仍需的是可验证的OpenCode运行时、专用真实授权profile/配置、模型与Mac authority/workspace，以及实际Agent回路。

独立主表读取没有导出profile或管理key：key仅用于内存中的既有管理请求。第一版只读helper因终末deadline检查和JSON转义密钥回显检查不足被独审挡回，**没有执行**。v2单独保留原件并修复后才获得新单次许可；真实请求原body SHA256 `b8d202e4531c5f7a0dcb7e10525c5e4621a57379008262170c49db5ffe7a7912`。这不是通过普通账号启动执行`--version`：该路径可能触发auth switch，未将其伪装成只读操作。

限定结果独审：
- 执行视图：`PASS_CURRENT_SERVER_INVENTORY_AND_LOCAL_FINALIZATION_ONLY`，SHA256 `e19bf643363f403b9da8cda56220d20c115979677aeb732595ba155b56e2601a`；原件`.test-artifacts/w3-runtime-prerequisites-20261228/38cc23bd-8e40-4330-8a38-96193c1677a9/`。
- 单路径：`PASS_EXACT_PATH_METADATA_AND_FINALIZATION_ONLY`，SHA256 `3b995b17d5faaf0fd43803a74af05ed6e1a16505e20c1cc2a13f2096fb9f9637`；原件`.test-artifacts/w3-opencode-install-path-20261228/`。
- 独立主表：`PASS_ACCOUNT_CATALOG_READ_AND_FINALIZATION_ONLY`，SHA256 `a93dd1a1bb3aa71324cf0ec293853e1a16dbd0652e47a53e31d32ea58a938da4`；原件`.test-artifacts/w3-linux-account-catalog-v2-20261228/`。旧版源审BLOCKED和未执行binary保留于无v2后缀目录。

本节13:14检查点仅保留官方2.4.3发布元数据及Linux x64 baseline制品摘要，当时尚未下载/安装或执行；后续13:23归档完整性进展见[运行时准入推进](2026-12-28-runtime-readiness-progress.md)。没有新建client key、导入账号、复制Mac现存秘密、改默认账号、启动Agent或清理证据。**W3完整验收与原handoff仍未完成。**
