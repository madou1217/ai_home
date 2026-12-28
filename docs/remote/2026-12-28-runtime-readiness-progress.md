# 2026-12-28 运行时准入推进：W3 / W4 / AWS 路由

本报告记录真实新增观察及其边界，不是全handoff、单个W包或生产签收。原W1–W9口径仍有8包未完整闭环；没有因新的状态读取或制品准备而改成“已完成”。

## 1. W3：从执行视图到真实账号主表

[W3实查第7节](2026-12-28-w3-linux-native-admission.md)记录了三项不同结论：执行视图的账号0不能代替主表；独立主表API在13:14:16返回HTTP200、空data、has_more=false；13:01:40单独检查的`/home/model/.opencode/bin/opencode`不存在。这仍不证明其他AIH_HOME/CLI原生登录不存在。

OpenCode native无需bridge-helper，不能套用Claude前置。新授权身份、实际可达网关、私有配置和工作区仍须真实准备；没有写空auth.json或跳过native校验，也没有把账号准备版`--version`潜在auth switch冒称只读操作。

### 13:23官方运行时归档已到位，尚未安装或执行

选取的是现有native合同要求的明确版本2.4.3，不是未经核对的latest。官方公开发布API记录了以下资产；本次仅下载一次并流式校验，没有解包到文件系统：

| 内容 | 字节 | SHA256 |
|---|---:|---|
| `opencode-linux-x64-baseline.tar.gz` | 130429864 | `1bf509e8055b00693bf14d1623fd74712a7c6c107565e2acf38044944e7535d7` |
| 包内唯一regular成员`opencode` | 275695792 | `a96b460eb050b92ae49ab6598d6652790870c8e211c325ad907f89ebd54ea184` |

归档无链接成员或路径穿越，成员静态头为ELF64LE。独立完整性复核`PASS_DOWNLOAD_ARCHIVE_AND_MEMBER_INTEGRITY_ONLY`，SHA256 `25854fd6c6f348d299205d0c245c24676ee629769bb955f07597bc67eea6f74c`。它不是发行方签名认证、版本命令执行、目标ABI兼容、安装或W3通过。

原件：`.test-artifacts/w3-opencode-runtime-source-20261228/`。Linux OS/libc及安装准入仍需实查；私有安装计划仅SOURCE_ONLY，不改全局CLI/PATH，不覆盖既有账号或复制Mac现存秘密。尚未新建受限client key、导入账号或调用模型。

## 2. W4：两端管理profile与Fabric节点的当前公开投影

两次均使用既有profile认证，只GET `network-fabric/snapshot`，未调用`/sessions`或`/health`，未注册路径、配对、改授权、启动/停止receiver或主动probe。后两种状态读取会有取消旧watch的可能，不能混入本次只读范围。

| 观察窗口（+08:00） | profile / 节点 | peer投影 | 注册路径投影 | P2P |
|---|---|---|---|---|
| 13:30:17 | Live `cp-1punknr` / `aih:n1:65e198fcd0bd216fe619890f48c4f589c08b315a2dbf7ad066284105310607fe` | 原4，保留4，其中一条声明revoked | 原47，保留30，省略17 | enabled |
| 13:32:57 | Linux `cp-1vcagwg` / `aih:n1:a05f99c56d7c99894bcf82d941826629cba8601bffb71351c98cf6a12cbb5477` | 原2，保留2 | 原12，保留12 | enabled |

- 省略数不是“缺失/无效路径数”。未知、未选字段不能当零；注册候选也不是现役连接或成功传输。
- Linux两条peer声明trusted、允许probe/relay/rendezvous；注册的clipboard-text候选不等于该服务已获授权。不得擅自改peer epoch或解开revoked条目。
- 两端本次投影中的P2P IPv4 listener均为私网地址；顶层clipboard listener为loopback。没有公网IPv4直连、双向数据或三节点不同NAT/fallback-resume的新实证。
- Linux到Live的5条保留候选端口没有出现在较早Live listener集合中。两次观察不同时，不据此判根因、不可达或恢复失败。
- 此时只完成了profile到返回nodeId的观察映射，不把旧主机标签、profile名或公钥存在性当作独立物理资产证明或握手认证。

Live独审`PASS_LIVE_PUBLIC_SNAPSHOT_ONLY`，SHA256 `6e56943f55c04775b845ac269e6b54e41cf284dd1e5aeed95668a513d08e9973`；Linux独审`PASS_LINUX_PUBLIC_SNAPSHOT_ONLY`，SHA256 `55f8c5b175422b03974962bec5949a6c638609ada56188eebacbb596d52605f1`。父进程分别真实wait0/reaped及双EOF；没有用JSON success字段替代退出证据。

原HTTP body未落盘；仅保存经字段/值校验的`public-projection.v2.json`。投影不是raw响应，独审没有声称重新计算或还原未保存原文。原v1曾因整体raw响应可能含凭据性URL被拦下，没有执行；v2改变的是安全取证表示，不缩减W4最终业务验收要求。

原件：`.test-artifacts/w4-fabric-snapshot-v2-20261228/`。任何真实传输/receiver或权限修改仍需精确新scope和许可。

## 3. AWS：专用SSH目录当前确实没有原目标匹配

13:29:08，读取Mac Live主Server的正式`/v1/management/webui/ssh-connections`一次。完整读取与关闭HTTP200后仅保存7字段公共投影：Local Mac、Windows、Linux共3条。与原记录的Sydney AWS hostname、port22、user ubuntu逐字匹配为0。

这比之前11:19的本地保存快照更新，但仅说明本次此Server目录未含该目标；不证明所有Server/所有数据根都没有AWS连接，也不证明实例关机。没有DNS解析、SSH连接、猜connection ID、替换目标或凭空建立转发。既有AWS入口仍未补得可用连接身份，不能据此调用重连并宣称32代互补已过。

独审`PASS_PUBLIC_PROJECTION_AND_FINALIZATION_ONLY`，SHA256 `66e18df030dbbde10aca3452503f98d16dd2403ba6b2d5870d1966e6f9ee8b92`。父进程真实wait0/reaped，HTTP原文不保存、未声称独立重算原body；原件`.test-artifacts/w6-aws-current-connection-catalog-20261228/`。

## 4. 不变的界限

没有重启、重放或取消原Book/W6任务；本报告不声称刷新了它们的当前活态。三消息的真实退役确认和自然窗口不由本报告替代。没有改产品或同伴源码、没有新增测试用例、没有部署，也没有清理任何历史证据/工作树。完整交接仍开放。
