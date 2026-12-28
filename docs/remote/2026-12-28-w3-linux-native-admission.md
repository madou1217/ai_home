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
