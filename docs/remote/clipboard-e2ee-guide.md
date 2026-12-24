# 跨设备加密文本：从发送到接收

把一段文字从电脑 A 安全地送到电脑 B。正文加密后经中继传递，解密密钥留在配对设备上；中继仍保存投递所需元数据。

**当前为实验功能**：已验证 Mac、Linux、Windows 前台运行。手工输入、手工解密；不自动同步系统剪贴板，也未完成开机自启和生产发布。

![加密文本传递流程示意图](../assets/clipboard-e2ee/flow.svg)

## 1. 已配对？三步开始

前提：管理员已完成设备配对、密钥交换并成功 commit、证书签发、私有网络及中继路径登记，且中继已启动（初次部署见下方）。

先正常停止占用同一安装的其他 Fabric 进程，确认退出、租约释放。在发送或接收电脑的**本机交互终端**运行：

```text
aih network clipboard-e2ee sync-console-path <中继NodeID> mail-https mail-token <CA绝对路径> <本机证书绝对路径>
```

替换尖括号内的值；这里假设登记的路径名是 `mail-https` 和 `mail-token`。证书路径有空格时加引号。

1. 打开终端显示的本机网页地址，输入该终端里的会话凭据。
2. 填对方的 NodeID 和文字（最多 1 MiB），点击 **确认入队**。记下消息 ID。
3. 对方打开自己的控制台，刷新收件箱，选择对应消息并读取。

不要分享终端凭据、转发控制台端口或关闭 TLS 验证。保持两端及中继进程运行；Ctrl+C 正常停止（Windows 使用原生交互控制台）。

![真实发送控制台：入队、消息ID与回执](../assets/clipboard-e2ee/console.png)

*真实界面：Mac mini、Chrome、ab43ddfe 功能基线，2026-12-03；使用独立演示身份。上方查询状态比尚未刷新的下方列表更新。*

![真实收件箱：选择并读取文本](../assets/clipboard-e2ee/inbox.png)

*同一次真实演示，内容是示例文字。*

## 2. 看懂发送状态

| 页面状态 | 你需要做什么 |
|---|---|
| 已入队 / pending | 等待发送 |
| 中继已接收 / accepted | 对方刷新收件箱；不代表已读 |
| 提交结果未知 | 用原消息 ID 查询，或点击刷新回执；不要重发 |
| blocked | 正常停止同步，检查阻塞原因 |
| expired | 消息过期，不再尝试发送；核对该回执 |
| retired | 已人工终止，不再尝试发送；不代表对方一定未收到 |

## 3. 第一次部署（管理员）

准备 A、B 和独立中继 R；每个角色设置自己的 `AIH_HOME_DIR`，后续命令始终使用该目录（不要复用正在运行的生产身份）。示例使用已经可达的私有 TCP 网络，不是自动组网教程。

**① 交换身份。** 在三个角色上运行 `aih network identity`。通过可信渠道核对并交换公开的 NodeID、publicKey，绝不交换私钥。对每一条双向关系，在两端分别执行：

```text
aih network pair-begin <对方publicKey>
aih network pair-confirm <对方NodeID> <独立核对的对方NodeID> <待确认epoch> <权限>
```

| 关系（双向） | 权限 |
|---|---|
| A ↔ B | clipboard-sync-key |
| A ↔ R、B ↔ R | clipboard-e2ee-sync |

新配对的 epoch 通常为 1；以当前待确认记录为准。不要照抄未经核对的 NodeID。

**② A、B 建立加密密钥。** B 先监听，A 再连接；按 stage → confirm → commit 顺序每阶段各建一次连接。

```text
# B：监听；A：拨号（B 的私有 IP 和同一个可用端口）
aih network clipboard-e2ee key-listen <A的NodeID> <B私有IP:端口> stage 0
aih network clipboard-e2ee key-dial <B的NodeID> <B私有IP:端口> stage 0
```

初次 generation 为 0。核对两端返回同一 exchangeId 后，把两条命令的 `stage 0` 先换为 `confirm <exchangeId>`，再换为 `commit <exchangeId>`。各阶段都成功才能继续；不是把六条命令在一台机器上运行。

**③ 签发证书。** 各角色运行 `aih network clipboard-e2ee csr <本机私有IP>`，将 CSR 交给管理员的受信 CA。外部 CA 为各角色现有 Ed25519 身份签发证书；A、B 用 clientAuth，R 用 serverAuth，各证书包含本机私有 IP 的 SAN。把公开 CA 和本机签发的 PEM 证书链部署到本机私有目录；CA 私钥留在签发方。

**④ 启动中继并登记两条路径。** 在 R 的终端运行：

```text
aih network clipboard-e2ee relay <R私有IP:HTTPS端口> <R私有IP:Token端口> <CA绝对路径> <R证书绝对路径>
```

在 A、B 各自运行：

```text
aih network clipboard-e2ee mailbox-path-add mail-https <R的NodeID> <R私有IP:HTTPS端口> tcp
aih network clipboard-e2ee mailbox-path-add mail-token <R的NodeID> <R私有IP:Token端口> tcp
```

**⑤ 回到第 1 节**，分别在 A、B 打开控制台，互发一条示例文字，确认真实读取成功。若使用 Tailscale，不套用 TCP 示例；先核对 [注册路径和证书运维](../architecture/clipboard-e2ee-resident-operations.md) 与 CLI help 的 daemon、socket、peer 参数。

## 4. 日常维护

先正常停止占用同一 AIH_HOME_DIR 的所有 Fabric 进程，确认退出及租约释放，再运行：

```text
aih network clipboard-e2ee capacity-status
aih network clipboard-e2ee capacity-prune-expired
```

第一条看容量；第二条明确清理已过期且未被发送进程占用的密文。释放的是逻辑密文容量，保留的历史 ID 仍计入记录数。80% 提前计划维护；95% 尽快排查。不要删除数据库或锁来腾空间。

需要审批启动、证书更新或查看阻塞原因？见 [运维命令与限制](../architecture/clipboard-e2ee-resident-operations.md)。技术验收详见 [Network Fabric 验收记录](../architecture/network-fabric-acceptance.md)。

## 5. 备份恢复前：先核对指纹

1. 正常停止可信原安装，确认租约释放，在原安装执行：
   ```text
   aih network clipboard-e2ee backup-checkpoint
   ```
2. 将输出的 `digest` 单独保存在可信位置（不能和备份一起回退）。原安装从生成指纹到备份复制完成须持续离线。管理员按受控备份流程保存私有数据库；如有中继邮箱数据库也须保存。原安装之后若继续工作，旧指纹不能代表最新状态。
3. 保持隔离恢复候选安装离线，设置对应 `AIH_HOME_DIR`，核对原来独立保管的指纹：
   ```text
   aih network clipboard-e2ee backup-verify <可信digest>
   ```

**match:true** 仅表示所覆盖的数据库文件字节及存在性相同，不能验证 SQLite 完整性。若不匹配、存在 SQLite 日志或权限不安全，停止恢复并联系管理员；不要删除日志、重建指纹来绕过拒绝。即使匹配，也不能直接批准启动旧备份。下一节介绍可选的实验性启动校验；历史安全轮换及正式灾难恢复仍未完成。

## 6. 自动拒绝旧数据库（实验门禁）

![独立见证启动检查流程](../assets/clipboard-e2ee/witness.svg)

管理员先停止所有 Fabric 进程。为每个安装准备一个**独立的私有见证目录**：不得位于 AIH_HOME_DIR 内，也不得与数据库一起恢复旧备份。

```text
aih network clipboard-e2ee backup-checkpoint
aih network clipboard-e2ee witness-init <见证目录绝对路径> <核对过的digest>
aih network clipboard-e2ee witness-status
```

在独立保管的启动配置中设置 `AIH_NETWORK_WITNESS_DIR`，值为该见证目录。Mac/Linux 终端使用 `export AIH_NETWORK_WITNESS_DIR="/绝对路径"`；Windows PowerShell 使用 `$env:AIH_NETWORK_WITNESS_DIR = 'C:\绝对路径'`。每次运行 CLI 或启用 Fabric 的服务端都必须带上这项配置；不能随旧安装目录一起回退。

| 离线状态 | 如何处理 |
|---|---|
| clean | 可尝试正常启动；仍须通过实际指纹比对 |
| running | 上次未正常收尾；停止并联系管理员 |
| disabled / 查询失败 | 未登记或保护不可用；不要启动受保护安装 |

正常退出后会更新见证；旧数据库或缺失见证会拒绝启动。若初始化失败，仅在数据库字节完全未变时恢复 clean；如已发生部分迁移，保持 running，停止并联系管理员。**不要删除保护目录或重新登记来绕过拒绝。** 这是实验性的拒绝门禁，不是崩溃自动恢复；同时回退见证和启动配置、恶意本机写入、断电持久化等仍不在已验收范围。见证状态本身也不是数据库完整性检查。

### 7. 异常退出后的离线核查（不解锁）

先停止所有 Fabric 进程，确认独立保存的 `AIH_NETWORK_WITNESS_DIR` 仍指向原见证目录。若状态为 `running`，执行：

```text
aih network clipboard-e2ee witness-recovery-inspect
```

成功示例（revision 仅为示意）：

```json
{"revision":"4","state":"running","matchesLastAdmitted":true,"freshnessProven":false,"startupBlocked":true}
```

- `matchesLastAdmitted: true`：当前数据库精确匹配最后一次获准启动的指纹，但可能已回退并丢失异常退出前的新数据。
- `matchesLastAdmitted: false`：当前数据与该指纹不同；不能据此认定数据更新或损坏。
- 两种情况都不能证明新鲜度，也不会解除门禁。命令失败时没有 JSON 核查结果；保持停机并联系管理员。

命令只在持有安装与见证排他租约时核查，不打开、修改或恢复受保护数据库，不更新见证，不输出两份指纹。不要删除 SQLite 日志、修改见证或重新登记来绕过限制。真正恢复仍需要独立可信的新鲜度证据及经审核的恢复流程。

### 8. 有限的启动准入恢复（不是运行期灾难恢复）

新版在独立见证的同一持久事务内登记 running 和一次性准入标记，在任何受保护数据库打开前持久消费该标记。仅当已完整提交的标记仍未消费、没有任何相关 SQLite 日志、独立配置与安装绑定正确、当前数据库精确匹配最后一次获准镜像时，管理员可以显式取消这次未进入写入阶段的准入。

先按上一节停机核查并核对当前 revision。以下以 revision 2 为示意，须替换为实际值：

```text
aih network clipboard-e2ee witness-recover-admission 2
```

成功仅返回新的 revision 与 clean（例如 `{"revision":"3","state":"clean"}`），不修改受保护数据库。之后正常启动仍须通过独立见证及精确指纹检查。标记只能消费一次，旧 revision 不得重复使用。若标记已消费、旧版本没有标记、镜像不同、见证或数据库有日志、任一租约不可用，命令失败且继续保持保护；不要删除日志或手工修改标记。若命令响应丢失或清理返回错误，重新离线查询状态，不假定恢复失败或再次盲目执行。

该能力仅证明新版的一个已完成见证事务、尚未允许任何受保护写入的边界，不证明运行期崩溃的新鲜度。共同回退、恶意同用户写入、整机断电及见证日志恢复均不在范围内。

### 9. 实验性设备、前台 Relay CLI 和 AIH Server 运行期恢复

仅在独立见证已经登记且需要实验验证时，为支持的设备或前台 Relay CLI 显式设置：

```bash
export AIH_NETWORK_WITNESS_DIR="/独立见证绝对路径"
export AIH_NETWORK_RUNTIME_WITNESS=1
```

Windows PowerShell 对应设置为 `$env:AIH_NETWORK_WITNESS_DIR = 'C:\独立见证目录'` 和 `$env:AIH_NETWORK_RUNTIME_WITNESS = '1'`。无效开关值拒绝，不能静默降级。目前支持设备、前台 Relay CLI（含 relay-tailnet 和相应 resident 入口）及显式启用 Fabric 的 AIH Server。旧模式仍支持其原有功能。

设备 Manager 初始化成功后才激活运行期检查点；Relay 还须完成 mailbox schema 和 owner 校验事务。每次可能写入的 identity 或 mailbox 事务执行前，先独立持久撤销旧检查点；事务确认提交或确认回滚后，在同一写入栅栏内重新计算精确镜像并发布新检查点。中途错误或不确定事务结果保持阻断；不是定时备份。

```text
上一份有效见证 → 持久撤销 → 数据库事务 → 持久发布最新见证
                         └─ 中断 / 不确定 ─→ 保持阻断
```

异常退出后，先停止全部 owner，并保留原独立配置与见证。用 `witness-status` 核对 running revision；以下以 4 为示意：

```text
aih network clipboard-e2ee witness-recover-runtime 4
```

只有当前精确镜像匹配同一 running revision 的最新完整独立检查点、没有相关 SQLite 日志、两个租约均已获得时，才会原子消费检查点并返回新的 revision 和 clean。更早的同会话镜像也拒绝；成功不修改受保护数据库，下一次启动仍完整核验。普通核查仍不证明新鲜度。若命令失败，保持停机并核对状态，不手工删除日志、重建见证或重试未知写入结果。

启动迁移及尚未激活的离线维护没有运行期恢复保证。该机制依赖协作者遵循租约、独立保存且未回退的见证及配置、SQLite DELETE/FULL；不承诺共同回退、恶意同用户写入、主机掉电、外部网络效果 exactly-once 或完整灾难恢复。每次写入需要对镜像进行哈希并更新独立 SQLite，可能带来明显额外延迟；没有生产性能或发布批准。

#### Relay 双库共享检查点

前台 Relay 使用同一独立见证与同一写入栅栏保护 identity.db 和 clipboard-mailbox.db。首次 mailbox 创建必须在运行期见证激活前完成；未初始化或 owner 错误时不发布检查点。已有运行期见证激活后不允许再打开新的 mailbox。查询使用专用只读连接；关闭时等待两库事务和查询结束，再关闭全部 SQLite 句柄并重新核验精确镜像。

```text
identity 写入 ─┐
               ├─ 共享栅栏 ─ 撤销旧证明 ─ 事务 ─ 两库指纹 ─ 发布新证明
mailbox 写入 ──┘
```

异常后的恢复命令与上一节相同。只有最新的一对完整数据库镜像才能恢复，单独回退任意一库、混用不同提交的镜像，或同时恢复到同一运行会话内较早的一对完整镜像均会被拒绝。不要通过删除 mailbox 或 SQLite 日志绕过保护。跨库见证证明已完成的单库事务及其联合镜像，不提供跨库业务事务原子性，也不保证网络请求 exactly-once。仍需生产容量与性能验收；本功能默认关闭。

#### AIH Server 的 Fabric 运行期见证

Server 仍默认关闭实验性运行期见证。仅在独立见证已登记、正常停机且已有管理员批准的实验环境中开启：

```bash
export AIH_NETWORK_FABRIC_ENABLED=1
export AIH_NETWORK_WITNESS_DIR="/独立见证绝对路径"
export AIH_NETWORK_RUNTIME_WITNESS=1
```

Windows PowerShell 分别设置 `$env:AIH_NETWORK_FABRIC_ENABLED = '1'`、`$env:AIH_NETWORK_WITNESS_DIR = 'C:\独立见证目录'` 和 `$env:AIH_NETWORK_RUNTIME_WITNESS = '1'`。之后沿用该安装正常的 Server 启动方式，不额外启动第二个 owner。开关值无效、Fabric 未启用或未指定绝对独立见证目录时拒绝启动；不能静默降级。

```text
Server 装配 → HTTP/gRPC 绑定 → 持久激活见证 → 开放 Fabric 服务
                    └─ 启动失败 ─→ 未激活时 AbortOpen
停止准入 → 排空服务与事务 → Manager/Store 关闭 → 核验并消费见证
```

持久化激活使用独立有界超时；若取消信号先到达，禁止继续开放服务。已经完成的激活检查点仍须按正常关闭路径核验，而不将有效证明误当作启动未完成。内部超时或事务结果不确定不是普通取消，保持错误和保护门禁。异常终止后使用本节同一个离线恢复命令；务必停止全部 owner 并核对真实 revision。恢复不写入受保护数据库。

Server 当前保护 Fabric 的 identity.db（身份、信任、路径等），若存在未打开的 mailbox，联合精确指纹也覆盖其镜像。它不是 Server 全部 aih.db、模型账号、业务文件、bulk 文件或网络效果的备份/事务保护。未验收生产性能、见证日志恢复或整机掉电。不要把实验开关直接用于未批准的常驻生产服务。


### 10. 安全释放历史收件处置容量（离线实验功能）

仅用于旧的收件处置审批（Inbox Disposition），不是清理普通收件回执、发件记录或密钥历史。先正常停止所有 Fabric owner，备份并核对独立见证（第 6～9 节），使用已登记的绝对见证目录。

```bash
export AIH_NETWORK_WITNESS_DIR="/已登记的独立见证绝对路径"
aih network clipboard-e2ee disposition-archive-status
aih network clipboard-e2ee disposition-archive
```

PowerShell 对应设置 `$env:AIH_NETWORK_WITNESS_DIR = 'C:\独立见证目录'`。沿用该安装已启用的见证模式；运行期模式仍要求 `AIH_NETWORK_RUNTIME_WITNESS=1`，离线维护不激活运行期服务。

```text
停机 + 独立见证 → 查询容量 → 选择旧审批（游标已超越、退休满24小时）
                                  ├─ 未过期/该issuer归档已满 → 保留
                                  └─ 校验本机身份、审批和摘要 → 同库复制
                                     → 逐项核验 → 移出活跃表 → 提交前时钟复核
                                     → 独立见证 clean → 返回结果
```

`active` 为活跃记录数，`archived` 为完整归档记录数，`candidates` 为满足退休年龄/游标条件的候选（不是保证可移动数）。`archivePeakIssuer` 是归档最多的 issuer 记录数；归档上限为每 issuer 16,384 条、全安装 262,144 条。每次至多移动 256 条；满额 issuer 不阻塞其他有余量的 issuer。结果的 `moved` 为实际移动条数，`deferred` 为本批检查到仍未过期的合法审批。若还有候选且有进展，可再次运行；`moved=0` 且全部候选仍未过期时等待其自然过期，不需循环重试。命令仅输出数量，不返回审批、ID、摘要、密钥或密文。

同一个 identity.db 内保留原审批和摘要，释放活跃行数预算，不保证物理磁盘缩小。当前 cursor、普通去重回执、交换历史、信任和审批内容不变；旧信封仍未重新认证。归档同样纳入独立见证。归档容量仍有限，不自动覆盖/清除历史，不要降级旧二进制或直接编辑 DB 绕过归档和见证门禁。

错误时先看 `witness-status`：明确业务拒绝且已确认回滚可以 clean；例如时钟回拨，校准后再手动操作。意外 SQL/提交/回滚/见证错误保持阻断或结果不确定，停止全部 owner 并核对状态；不要盲目重试、删除日志或重建见证。离线事务没有运行期异常恢复检查点。正常 CLI 仅在见证成功关闭后返回 JSON；响应丢失时重新离线核查，不能凭没有结果断言未提交。


### 11. 安全释放历史交换 ID 容量（离线实验功能）

密钥交换次数接近上限时，先停止全部 Fabric owner，备份并核对独立见证（第6～9节），设置已登记的绝对独立见证路径（第10节），沿用安装的见证模式。

```bash
aih network clipboard-e2ee exchange-archive-status
aih network clipboard-e2ee exchange-archive
```

```text
同一永久 Exchange History（原主键 + aborted_epoch）
       │
       ├─ 当前 key / stage / commit / recovery 引用 → 保持活跃
       └─ 无上述引用的历史 ID → 每批最多256条标记归档
                                      │
                     同一事务 + 独立见证 clean
                                      ↓
                 仅释放活跃预算，所有历史 ID 仍参与防重放
```

`active` 是活跃数（每 peer 4,096、全安装65,536）；`archived` 是归档数（每 peer 16,384、全安装262,144）；`total=active+archived`。 `candidates` 是未被上述当前记录引用的活跃 ID 数，`archivePeakPeer` 是归档最多的 peer 记录数。`moved` 是本次完成的分类数量。满额 peer 不阻塞其他有余量的 peer；仍有候选且有进展可继续执行，全部满额时拒绝，不删除旧 ID。

归档只增加原表的逻辑标记，不搬走、覆盖或删除任何历史交换 ID、aborted_epoch、密钥、confirmed history、信任和恢复记录。历史 abort 重试、恢复及旧信封审批仍使用原账本。旧版本读取全部历史 ID，可能因原容量上限拒绝新交换；本变更不会因旧版本不理解归档标记而放行重放（不代表整体产品允许降级）。不承诺物理缩容、无限历史容量或自动轮换。异常处理沿用第10节：只有确认回滚的业务拒绝才可 clean，SQL/事务/见证结果不确定时保持阻断，不能盲目重试。成功 JSON 只在独立见证关闭成功后输出。


### 12. 已确认历史（Confirmed History）安全归档（离线实验功能）

已经完成双端确认的历史交换，包含两端 epoch、generation 和有效期。它不是密钥备份，也不是第二份容量账本。使用第10～11节相同的停机、备份、独立见证配置。

```bash
aih network clipboard-e2ee confirmed-archive-status
aih network clipboard-e2ee confirmed-archive
```

```text
Confirmed History：原确认元组（不修改）
                │ 精确匹配永久 Exchange ID
                ▼
Exchange History：同一 archived 分类与容量
                │
                ├─ 当前 key/stage/commit/recovery 引用 → 保持活跃
                └─ 已确认且无引用 → 每批最多256条标记归档
                           ↓
              原历史审批、代际校验、防重放继续有效
```

`total/active/archived/candidates` 只统计已确认子集；`exchange` 显示第11节同一个共享容量账本。已有 Exchange 归档自动体现在这里，不用重复迁移。 `moved` 表示本次归档数量；只处理已确认子集，不移动未确认交换。沿用同一归档上限（16,384/peer、262,144/安装）和批次上限，不额外增加配额。

每次先检查全部确认元组（含已归档）与非 aborted 永久 ID 的匹配、SQLite 类型、两端代际和有效期格式。缺失或不一致拒绝，不补造历史。正常完成不修改确认元组和历史审批查询；不重新认证旧信封或恢复旧密钥。已确认历史的逻辑归档不是删数据、物理缩容或长期外部轮换。错误处理及独立见证 clean 后才输出成功，沿用第10节。


### 13. 收件回执（Inbox Receipts）长期去重治理（离线实验功能）

收件回执是永久去重证据。先按第10节停止全部 Fabric owner、备份、核对独立见证并设置已登记的绝对见证路径。若需清除到期密文，先单独执行已有 `prune-expired`；归档本身不清除任何密文。

```bash
aih network clipboard-e2ee receipt-archive-status
aih network clipboard-e2ee receipt-archive
```

```text
永久 receipt：sender + message_id + digest + expiry
             │
             ├─ 密文仍存在（包括到期未清除）→ 保持活跃
             └─ 密文已清除（NULL）→ 最多256条标记归档
                                   ↓
                   同一原表、同一永久去重主键
                                   ↓
               相同密文不重复入库；同ID不同密文拒绝
```

`total=active+archived`；`candidates` 是密文已清除的活跃回执数量；`payloadBytes` 统计全部仍存密文字节。活跃额度每 sender 4,096、全安装65,536；归档额度每 sender 16,384、全安装262,144。每批最多256条；满额 sender 不阻塞其他有余量 sender，全部满额拒绝。归档不改变原始摘要、有效期、密文、issuer 游标，不重新推断过去时钟。即使时钟回拨，已经清除的密文也不会因归档或精确重复消息恢复。旧二进制仍能看到所有回执，可能因原容量上限拒绝新消息；不代表允许整个产品降级。

已知业务拒绝且确认回滚才可 clean；SQL/事务/见证不确定时保持阻断，先按第10节核对见证状态，不盲目重试。成功 JSON 只在独立见证成功关闭后输出。归档释放的是活跃行数额度，不额外释放密文字节、不物理缩容、不承诺无限历史或自动删除。


### 14. 发件终态（Outbox）安全归档（离线实验功能）

先按第10节停止全部 Fabric owner、备份并核对独立见证，设置已登记的绝对见证路径。归档不发送消息、不处理阻塞队列、不清除密文。

```bash
aih network clipboard-e2ee outbox-archive-status
aih network clipboard-e2ee outbox-archive
```

```text
永久 Outbox：issuer + message_id + seq + digest + 发送结果
       │
       ├─ pending / blocked / 仍存密文 / 租约或重试 → 保持原样
       └─ accepted / expired / retired 且无密文、租约、重试
                    ↓ 校验终态元组，每批最多256条
            同一行 archived=1，Revision+1
                    ↓
       原发送结果、顺序、分页锚点、永久去重均保留
```

`total=active+archived`；`candidates` 是满足终态与无密文/租约/重试的活跃记录，仍需通过字段校验。每 issuer 活跃4,096、归档16,384；全安装活跃65,536、归档262,144。每批最多256条，满额 issuer 不阻塞其他有余量 issuer；全部满额拒绝。 `moved` 是本次分类数量，`payloadBytes` 是所有仍存密文字节数。

归档只改变分类和一次 Revision（保留原 CAS 触发器，Revision 溢出拒绝），不改变原 seq、摘要、有效期、issuer epoch、尝试次数、服务端 cursor 或原因。已有分页锚点继续有效，旧版仍看见所有历史，可能因原容量上限拒绝新发送。accepted 仅表示服务端存储，不等于收件方已收到；expired/retired 不表示未送达，不能自动重发。已归档终态不会重新进入发送队列。

错误处理沿用第10节；仅已知业务拒绝且确认回滚可 clean，SQL/事务/见证不确定保持阻断，成功关闭后才输出 JSON。不承诺无限历史、物理缩容、自动删历史或完整产品降级。


### 15. 外部历史元数据副本与恢复（离线实验功能）

先停止所有 Fabric owner，按第10节配置已登记的绝对独立见证路径。使用独立于安装目录和见证目录的、预先创建的私有归档目录与第二份私有副本目录。Unix 目录权限0700、文件0600且无额外ACL；Windows目录需仅当前用户和System、受保护DACL。不同目录不等于不同故障域，实际应使用独立存储并保护其隐私。

```bash
aih network clipboard-e2ee metadata-export /absolute/private/archive
aih network clipboard-e2ee metadata-archive-list
# 将 REV 替换为 list 返回的 revision 字符串
aih network clipboard-e2ee metadata-archive-verify /absolute/private/archive REV
aih network clipboard-e2ee metadata-archive-replicate /absolute/private/archive /absolute/private/replica REV
```

```text
已关闭源库 + clean独立见证（精确指纹相同）
             ↓ 固定只读字段，绑定原文件句柄
私有 metadata-REV.jsonl → SHA-256核验 → 独立见证登记
             ↓                                │
历史副本 / 第二存储 ← 原摘要复核 ← 独立历史目录
```

文件只包含已归档的处置、交换、确认、收件回执、发件终态元数据，不包含私钥、密钥材料、密文、令牌或活跃消息；仍含设备ID、时间、审批及摘要等敏感元数据，请勿公开。返回的 `counts` 顺序即上述五类，`revision` 是见证版本，`checkpointDigest` 是源精确指纹，`digest` 是外部文件SHA-256。每个clean revision最多登记一份内容；目录最多512条、单份最多1GiB，并遵守原见证文件容量。已有记录不覆盖、不自动清除。独立见证目录须与历史文件一起分别妥善保管；仅文件自己的摘要不足以证明登记。

丢失原历史副本时，把有效第二副本复制到新的私有目录，再 verify。即使源DB缺失或不匹配，已登记历史副本也可验证/复制；这**不是恢复源DB、证明最新状态或允许服务启动**。不接受未登记的孤立文件、损坏文件、符号链接或硬链接。中断可能留下未登记或不完整文件；不得盲目覆盖、删除或重试。先 list 再 verify，确认结果；需要时使用新的私有目录。发布不确定或发布后清理失败错误均须按此核对。目录登记使用 SQLite synchronous=EXTRA。Unix 额外同步见证目录（publicationMode=sqlite-extra-unix-directory-sync）；Windows 的目录项断电持久性未获证明（publicationMode=sqlite-extra-windows-directory-sync-unproven）。目录同步失败时发布状态不确定，先 list/verify；不承诺硬件断电原子性。

本功能不改变原永久防重放账本，不替代完整备份/见证恢复；当前不删除原历史、没有跨存储权威去重查询、不释放源库物理空间。长期权威迁移及轮换仍需单独验收。

### 16. 外部历史点查与收件回执对账（离线）

沿用第15节的私有归档目录与已登记独立见证；先停止 Fabric owner。使用实际 list 返回的 revision 字符串、完整 NodeID 和精确 ID（处置记录使用十进制 cursor）。

```bash
aih network clipboard-e2ee metadata-archive-lookup /absolute/private/archive REV receipt SENDER_NODE_ID MESSAGE_ID
aih network clipboard-e2ee metadata-receipt-compare /absolute/private/archive REV SENDER_NODE_ID MESSAGE_ID
```

lookup 可选择 disposition、exchange、confirmed、receipt、outbox；disposition 的 key 为 cursor，其余为对应消息/交换 ID。历史命中返回该行 canonical JSON（不含行尾换行）的 SHA-256、归档文件 SHA-256、revision、kind、nodeId、key；不返回原行、密文、密钥。只有完整文件摘要、格式、绑定、行数、键顺序、唯一性和相关历史元组通过验证才输出结果。历史缺失仅指这一个快照内未找到，不代表可以使用新 ID。

compare 同时要求当前源库与 clean 独立见证精确匹配，并通过回执表结构与完整性检查。历史命中必须仍对应唯一、字节精确、已归档且无 payload 的本地回执，并具有相同 digest/expiry，否则拒绝。agreement 为 identical_archived_receipt、local_only 或 neither；后两项仅用于诊断。两命令 admissionAuthorized 永远 false。lookup 可在源库缺失时查询可信历史；compare 不可。文件篡改、租约冲突、源库不一致及异常表结构均拒绝，不自动修复。

```text
独立目录登记 → 同一字节流解析 + 全文件SHA → 历史命中/缺失
                    ↓
当前 clean 见证 + 固定源句柄 + 回执表完整性 → 单条对账
                    ↓
仅离线证据；原永久账本仍是在线权威
```

不修改数据库、不开启实时外部查询、不授权删除或迁移。每次全文件扫描；不能把这一离线实现直接用于高频在线去重。未证明权威外迁、降级阻断或容量缩减。

### 17. 旧版本冷启动屏障（显式、不可逆）

用于外部权威历史迁移的前置保护，**本阶段不迁移或删除历史**。不要在生产安装上试运行。所有会访问本安装的旧版 CLI、Server、常驻角色必须先停止；准备新版程序及可信精确备份，保留独立见证和 guard 策略目录。沿用前文的 AIH_NETWORK_WITNESS_DIR。

```bash
aih network clipboard-e2ee schema-fence-status
aih network clipboard-e2ee schema-fence-enable TRUSTED_CURRENT_CHECKPOINT_SHA256
aih network clipboard-e2ee schema-fence-status
```

先看 status：version=1/fenced=false 为尚未启用；确认 checkpointDigest 与独立可信审批一致后才执行 enable（替换示例摘要）。成功返回 version=2/fenced=true/changed=true。重复启用须提供当前摘要，changed=false，完全只读。新版继续使用原 NodeID、密钥及历史；任何使用原建表语句的旧版 Fabric 冷启动被数据库拒绝，不会创建替代身份。没有关闭屏障命令。

```text
停止所有 owner / 独立 clean 见证 + 精确摘要
       ↓ 双租约、固定只读句柄、完整性/容量/权限预检
旧身份表 ── 单个 SQLite 事务 ──→ 原身份表改名 + 同名索引
       ↓ 固定句柄复验 → 独立运行时检查点 → clean
新版 Fabric 使用原身份；旧版 Fabric 启动报错
```

预检失败不改变两个数据库。若返回 outcome_uncertain 或 committed_report_failed，先检查 witness-status / schema-fence-status，绝不能盲目重试、删除索引、替换旧库或降级。running 且已登记精确运行时检查点时，沿用 witness-recovery-inspect / witness-recover-runtime 的显式流程；没有可信检查点则保持阻断，人工调查。突然断电、权限变化或磁盘故障不保证可自动恢复。

屏障仅针对同一升级后数据库的已停止旧版 Fabric 冷启动；不抵抗同时替换旧程序和旧库的恶意操作者，不覆盖已经运行的不合作旧进程或 Fabric 关闭的无关服务。Windows 目录项断电持久性尚未证明。此阶段无实时外部权威索引、物理缩容或历史删除权限。

### 18. 外部收件回执索引（可选在线双重保护）

前提：所有旧 owner 已停止，已启用第17节屏障及运行时独立见证；第15节已登记归档必须完整覆盖当前所有 archived 收件回执。**本功能不删除任何原始历史，也不是外部权威迁移。**

在准备启动新版 CLI 或 Server 的同一进程环境中设置：

```bash
export AIH_NETWORK_WITNESS_DIR=/absolute/private/witness
export AIH_NETWORK_RUNTIME_WITNESS=1
export AIH_NETWORK_RECEIPT_INDEX_DIR=/absolute/private/archive
export AIH_NETWORK_RECEIPT_INDEX_REVISION=REV
aih network identity
```

用实际 metadata-export 返回的 revision 替换 REV；Server 还须启用 AIH_NETWORK_FABRIC_ENABLED=1。两个索引变量必须成对设置，目录须为规范绝对路径。CLI 检查成功后才能用相同配置启动 Server。错误不回退到无索引启动。

```text
独立见证登记归档 + 完整 SHA/格式校验
      ↓ 全量回执精确对账
不可变内存索引 + 原永久账本
      ↓ 同一收件事务（先验证 AEAD / 信任 / 当前密钥）
索引命中：本地必须唯一、已归档且摘要/有效期一致
索引未命中：仍查本地永久账本
      ↓
正常重复不再插入；冲突拒绝；仅合法新 ID 才写入
```

每次启动全量验证，最多262144条归档回执；运行中使用已认证内存快照，不反复读外部文件。文件在运行中丢失不会改变已验证快照，但重启必须有有效归档。新归档维护：先停 owner、取消两个索引变量、按前文离线分类并重新 export，再用新 revision 启动；启用索引的 Store 不允许改变回执归档分类。缺失、损坏或不完整归档与不支持的源 schema 均拒绝启动。异常 SQL 结果仍按见证门禁阻断，不自动修复。

该配置目前为进程级可选项。未配置时原永久账本仍完整生效；不允许据此删除回执或迁移其他历史。持久化强制配置、外部主权威、迁移与轮换必须另行验收。

### 19. 强制绑定收件回执索引（v3，不可逆）

先停止所有 owner（CLI、Server、常驻进程）。准备可信精确备份、独立见证，以及第18节完整登记归档。须已启用 v2 屏障，绑定操作只接受无 sidecar 的 DELETE 格式数据库。预演需额外空间容纳身份库及可选 mailbox 副本。

```bash
aih network clipboard-e2ee schema-fence-status
aih network clipboard-e2ee receipt-index-bind /absolute/private/archive REV TRUSTED_CURRENT_CHECKPOINT_SHA256
aih network clipboard-e2ee schema-fence-status
```

替换 REV 和摘要为实际可信审批值。成功后 version=3，receiptIndexBinding 返回目录、revision、归档摘要。按第18节设置两项索引环境变量和运行时独立见证，再启动新版。此后遗漏配置、不同目录（包括其他副本）、不同 revision 或摘要均拒绝启动；旧版即使带正确配置也拒绝同一升级镜像。无解除绑定命令。同一绑定再次执行须有当前审批摘要并通过归档校验，changed=false。

```text
clean v2 + 完整归档 → 私有副本预演 → 删除预演副本
                          ↓
独立见证 running + 预先批准的旧/新完整摘要
                          ↓
原库一个 SQLite 事务写入绑定和 v3 屏障
                          ↓
精确目标摘要一致 → 消费标记 → clean v3
```

中断时先运行 `aih network clipboard-e2ee witness-status`，保留全部文件。若为绑定事务的 running revision，执行 `aih network clipboard-e2ee receipt-index-recover RUNNING_REVISION`（替换实际 revision）。只允许预登记的完整旧或新镜像：返回 version=2 时仍未绑定，可核对后显式重试；version=3 时使用已绑定配置启动。其他摘要、有 journal/WAL/SHM、无绑定标记或错误 revision 均拒绝。不要删除 journal、替换旧库或盲目批准新摘要。普通 runtime/admission 恢复不能代替此命令。

预演在 private 安装内进行，正常进入 running 前已删除副本；若在预演时进程被强制终止，可能残留 .receipt-binding-preview-* 私有目录（含敏感数据库副本），在确认所有 owner 已停止、见证 clean 且确认为本次废弃预演后，由管理员按私有备份要求清理；不要复制或分享其中内容。仍不承诺任意磁盘故障、非合作写入、恶意整库回滚或 Windows 断电原子性；若实际提交不等于预演或存在 sidecar，保持阻断。绑定后的回执归档分类暂被冻结，等待安全轮换；不得删除本地永久记录。

### 20. 五类历史在线保护（沿用第18/19节配置）

新版索引启动同时读取已登记归档的五类历史，无需新环境变量。原收件回执仍须完整对账；其余四类必须保留快照中的每个精确历史成员，允许快照之后合法新增的本地记录。旧 v3 程序仅支持原收件索引，不具备新增四类在线检查。

```text
登记归档 → 完整 SHA / 格式验证 → 五类内存索引
                     ↓
                本地账本对账
                     ↓
实际密钥、收件、处置、发件事务
    命中：历史不得复用，矛盾则拒绝
    未命中：仍由本地永久账本判断
```

已归档交换 ID 不得重新预留或成为现用密钥；确认历史须与本地精确一致才可用于陈旧审批；已处置游标不得重新使用；发件终态只允许原已认证消息的幂等结果，不得重新发送。正常启动时若报 clipboard_external_history_index_conflict，请停止 owner，检查原库及绑定归档，勿删记录或修改见证来绕过。此阶段不迁移、不删除永久账本，也不把旧快照未命中视为新消息许可。完整外部权威、轮换、迁移及新版兼容屏障仍需另行完成。

### 21. 五类完整归档强制屏障（v4，不可逆）

停止 CLI、Server、常驻 owner。准备独立见证及可信精确备份。只支持已绑定 v3 安装，当前绑定归档必须精确覆盖全部五类已归档记录；不能替换目录、revision 或摘要。

```bash
aih network clipboard-e2ee schema-fence-status
aih network clipboard-e2ee history-index-enforce /absolute/private/archive REV TRUSTED_CURRENT_CHECKPOINT_SHA256
aih network clipboard-e2ee schema-fence-status
```

使用已有绑定目录和实际 REV、可信当前检查点摘要。成功后 version=4，原绑定及身份不变；旧 v3 及更早程序拒绝冷启动。同一绑定重复执行须通过全量对账，changed=false。使用第18节相同环境配置启动新版。

```text
v3 已绑定归档
   ↓ 五类已归档记录逐条完整一致（缺少/多出均拒绝）
私有预演 → 独立见证登记旧/新摘要 → 原子 v4 屏障
   ↓
强制索引启动；保留原永久账本；五类归档分类冻结
   ↓
正常新增活跃本地记录仍可写入
```

中断沿用第19节 receipt-index-recover：仅允许无 sidecar 的预登记 v3 或 v4 镜像；v3 表示尚未升级，核对后可显式重试；v4 按原绑定启动。旧版恢复命令不能消费该转换。不得自行删除 journal 或更换见证。预演中强杀仍可能留下需离线核查的私有副本。

v4 暂时禁止五类归档分类操作，直到安全轮换实现。绑定旧快照后若已新增归档成员，不可强行启用 v4；当前无安全换绑命令，保持 v3 并保留全部账本。v4 不赋予删除、缩容或外部唯一权威权限，不保证恶意整库回滚或任意断电故障可恢复。

### 22. 安全换绑归档（v3→v4 或 v4→v4）

先停止所有 owner，保留可信备份、旧绑定目录与原归档文件。旧归档必须仍可验证。新目录须为符合私有目录要求的规范绝对路径，且与安装及见证目录分离。

```bash
aih network clipboard-e2ee metadata-export /absolute/private/new-archive
aih network clipboard-e2ee schema-fence-status
aih network clipboard-e2ee history-index-rotate /absolute/private/new-archive NEW_REV TRUSTED_CURRENT_CHECKPOINT_SHA256
aih network clipboard-e2ee schema-fence-status
```

使用实际导出返回的新 revision（须严格大于旧绑定 revision）及可信当前检查点。若当前见证 revision 已登记归档，按原绑定配置正常启动并 clean 关闭后再导出；不能覆盖原登记。成功返回 version=4 和新 receiptIndexBinding。将第18节两个索引环境变量同时改为新目录和 revision，再启动新版 CLI / Server。

```text
旧归档 → 验证原绑定及每条历史
             ↓ 同一精确本地账本
新归档 → 验证完整五类已归档集合
             ↓
预演 + 独立见证登记两镜像 → 原子换绑
             ↓
新版绑定生效；原归档、登记及永久历史全部保留
```

中断按第19节使用 receipt-index-recover RUNNING_REVISION；核对返回 receiptIndexBinding（不能只看 version，因为 v4→v4 版本不变）。恢复到旧绑定可显式重试，恢复到新绑定则更新启动配置。缺失或损坏旧文件时先恢复原绑定位置的已验证副本，不可直接绕过。旧/同 revision、缺失成员、错误审批、损坏归档均拒绝。当前只轮换已归档集合，解决 v3 过时归档升级阻塞，也支持 v4 更换目录或更新快照；尚未开放 v4 新归档分类、删除或外部唯一权威。旧文件和登记不得删除，目录与登记容量仍有既有上限。此功能不是自动轮换。

### 23. v5 收件回执外部权威迁移（不可逆）

仅在隔离验证及可信备份完成后，停所有 owner。必须已有完整 v4 绑定且含至少一条已归档回执；原绑定文件及独立见证保持可用。另建一个私有归档目录，最好位于独立可靠存储（两个文件不等于两个独立磁盘）。

```bash
aih network clipboard-e2ee metadata-archive-replicate /absolute/private/archive /absolute/private/replica REV
aih network clipboard-e2ee schema-fence-status
aih network clipboard-e2ee receipt-index-migrate /absolute/private/archive REV TRUSTED_CURRENT_CHECKPOINT_SHA256 /absolute/private/replica
aih network clipboard-e2ee schema-fence-status
```

替换为实际绑定 revision 和可信当前检查点摘要。两份归档须字节一致、文件身份不同（非硬链接），迁移前重新校验并同步文件、目录及父目录链。成功返回 version=5。仍用原绑定环境变量和新版启动；旧程序不得启动。迁移只移除原库已归档且无载荷回执；原活跃回执、游标、其余四类历史及归档文件全部保留。

```text
v4 精确账本 + 两份已认证归档
  ↓ 双文件及目录链同步，私有预演
独立见证预登记旧/新摘要 + 冻结旧目录发布
  ↓ 一个 SQLite 事务：移除已归档回执 + v5 屏障
真实收件先验证 AEAD / 信任 / 游标
  → 外部命中：原摘要去重，冲突拒绝
  → 未命中：本地活跃账本校验
```

缺失绑定文件时拒绝重启；通过 metadata-archive-verify / metadata-archive-replicate 将同 revision 的可信副本恢复至原绑定位置。receipt-archive-status 的 externalArchived 表示外部永久回执数，total 含本地活跃及外部已归档回执。独立历史归档点查仍仅代表对应快照；旧的本地对比接口及新版新导出/轮换均禁止。旧版离线导出即使留下文件也无法登记或通过验证；不可把孤儿文件当备份。

中断按第19节 receipt-index-recover RUNNING_REVISION；精确 v4 前镜像恢复后可重试，精确 v5 后镜像恢复后用原绑定启动。其余摘要、有 sidecar 或未知写入结果保持阻断。旧版恢复程序拒绝迁移见证门禁。预演中断仍可能残留私有副本。当前不支持 v5 新归档分类、再轮换、其余四类迁移或物理 VACUUM；SQLite 文件大小不保证下降。Windows 目录断电同步仍未获保证，不承诺任意断电、整库恶意回滚或非合作写入可恢复。

### 24. 物理缩容预演（不修改原库）

停止全部 owner，在独立见证及 v5 绑定均可用时执行：

```bash
aih network clipboard-e2ee schema-fence-status
aih network clipboard-e2ee identity-compact-preview TRUSTED_CURRENT_CHECKPOINT_SHA256
```

返回 identityBytes（当前文件）、previewBytes（私有副本实际 VACUUM 后）、reclaimableBytes（预计节省）、freePages 与 pageSize。beforeDigest 为当前完整检查点，previewDigest 为重建后 identity 与未变 mailbox 的完整检查点（同一输入与 SQLite 构建/配置下可重复），**不是恢复授权**。即使 freePages=0 也实际重建；无节省时 reclaimableBytes=0，previewBytes 仍为实际重建大小。预演限制 identity 不超过 64 MiB、identity+mailbox 不超过 128 MiB，SQLite 重建临时存储为内存；仍需预留足够内存和私有副本/回滚日志的磁盘空间。仅在隔离副本执行 VACUUM；不修改原库、见证或归档，不执行生产缩容。中断可能留下私有 .receipt-binding-preview-* 目录，停 owner 后检查再清理。

### 25. 正式离线物理缩容（v5）

停所有 owner，保留独立可信完整备份及两份已验证归档。先按第24节预演，再明确批准当前及预演摘要：

```bash
aih network clipboard-e2ee identity-compact-preview TRUSTED_CURRENT_CHECKPOINT_SHA256
aih network clipboard-e2ee identity-compact TRUSTED_CURRENT_CHECKPOINT_SHA256 APPROVED_PREVIEW_SHA256 /absolute/private/replica
```

两个摘要分别取可信当前检查点和同一输入的 previewDigest；任何改变均需重新预演。无节省时返回 changed=false，不写库。确有缩容时复核原 schema、全部已知表的逻辑值、身份、归档及序列，原子登记两份完整检查点后才执行 SQLite VACUUM；成功返回 changed=true 和新的可信 checkpointDigest。保留新检查点与原备份。

```text
原库 + 两份归档 → 私有精确预演 → 独立见证 running (前/后摘要)
                                     ↓
                               实际 VACUUM + 同步
                                     ↓
                           精确后镜像核验 → clean
```

中断或 uncertain 时不要重试或删 journal。停 owner，查询 witness-status，使用该 running revision：

```bash
aih network clipboard-e2ee identity-compact-recover RUNNING_REVISION /absolute/private/replica
```

仅允许无 sidecar 的预登记精确前/后完整镜像，需原绑定归档及有效独立副本；普通恢复和旧版 receipt-index-recover 不适用。changed=false 表示恢复前镜像，changed=true 表示后镜像；其他摘要保持阻断。仅限 identity 64 MiB、合计 128 MiB 输入，未知表拒绝；需要足够内存及磁盘。缩容不是安全擦除，不删除历史归档。Windows 目录断电持久性限制不变。

### 26. v6 退休处置记录外部权威迁移

完成 v5 且两份绑定归档有效后，停所有 owner，保留完整备份。先查可信当前完整摘要，再执行：

```bash
aih network clipboard-e2ee schema-fence-status
aih network clipboard-e2ee disposition-index-migrate TRUSTED_CURRENT_SHA256 /absolute/private/replica
```

只移走已经归档的退休收件处置记录，不修改当前签发方游标、活跃记录或其他历史。成功版本为 6；查询 disposition-archive-status 可见 externalArchived 及逻辑归档数。外部旧游标仍禁止重放。必须继续配置原绑定归档，旧程序拒绝 v6。没有新分类或轮换授权。

异常中断时查 witness-status，不重试、不删 journal：

```bash
aih network clipboard-e2ee disposition-index-recover RUNNING_REVISION /absolute/private/replica
```

仅接受独立预登记的精确前/后镜像，旧恢复命令无效。需两份有效归档；无 sidecar、64 MiB identity / 128 MiB 合计输入限制。changed=false 恢复 v5，changed=true 恢复 v6。物理文件大小另按第24–25节缩容，迁移本身不保证释放空间。

### 27. v7 交换与确认历史外部权威

先完成 v6，停止全部 owner，保留完整备份及原绑定的两份独立归档。查询可信当前检查点后执行：

```bash
aih network clipboard-e2ee schema-fence-status
aih network clipboard-e2ee exchange-index-migrate TRUSTED_CURRENT_SHA256 /absolute/private/replica
```

成功为版本7。只迁移已归档交换及其确认元数据，保留活跃交换、活跃确认、密钥、信任、恢复回执、当前游标及其他数据。历史交换仍拒绝重复预留；精确已中止历史支持原有恢复规则，确认元数据仅用于旧信封退休，不提供旧密钥或证明旧密文真实性。exchange-archive-status 与 confirmed-archive-status 中 externalArchived 为外部逻辑记录数。新分类/轮换仍冻结。

中断时查 witness-status；不得重试或删 sidecar。仅专用恢复可接受预登记精确 v6/v7 镜像：

```bash
aih network clipboard-e2ee exchange-index-recover RUNNING_REVISION /absolute/private/replica
```

两份归档租约持有至独立见证完成。迁移不保证磁盘缩小，可继续第24–25节预演/缩容。64 MiB identity、128 MiB 合计输入限制不变。

### 28. v8 发件终态历史外部权威

完成 v7，停全部 owner，保留完整备份和原绑定的两份独立归档。使用可信当前完整检查点：

```bash
aih network clipboard-e2ee schema-fence-status
aih network clipboard-e2ee outbox-index-migrate TRUSTED_CURRENT_SHA256 /absolute/private/replica
```

成功为版本8。只移走已归档且无负载、无租约的终态发件记录，保留所有活跃发件、原序列分配及其他数据。认证后的精确重试返回原终态，不重新发送；历史状态与分页仍可读，在线分页只使用本签发方消息 ID。accepted 仍只表示服务器存储，不表示收件方已接收。

中断时查 witness-status，不盲目重试或删除 sidecar：

```bash
aih network clipboard-e2ee outbox-index-recover RUNNING_REVISION /absolute/private/replica
```

仅接受预登记精确 v7/v8 镜像，其他恢复命令无效。两份归档租约持续至见证完成。全空历史也可依次升级 v4→v8；实际磁盘缩容仍按第24–25节操作。新分类/安全轮换仍冻结；64 MiB identity、128 MiB 合计输入限制不变。

### 29. 累积归档只读预演（v8）

完成 v8，停止所有 owner，保留可信完整备份及原绑定归档的独立副本：

```bash
aih network clipboard-e2ee history-rollover-preview TRUSTED_CURRENT_SHA256 /absolute/private/replica
```

输出 priorCounts / deltaCounts / candidateCounts 按处置、交换、确认、收件回执、发件终态顺序显示旧量、新量、累计量。changed=false 表示本轮无可分类增量；changed=true 表示私有镜像已完成模拟分类与迁出、累积候选通过完整对账。candidateDigest 绑定该候选；simulatedPurgeDigest 仍带旧绑定，只是私有模拟结果，**不是可启动或恢复的检查点**。classificationTime 是本轮捕获的分类时刻，下一次预演可能改变候选摘要。

不发布候选、不改变绑定、见证、生产 identity/mailbox 或旧归档内容；仍保留旧分类/轮换冻结。双份独立归档须可验证。当前预演限 identity 64 MiB、合计128 MiB；候选及前代归档各至多16 MiB、累计65536行，原分类每类最多256（确认随交换）。超限拒绝而非截断；不是操作系统内存配额。正式轮换另需发布及恢复协议。

### 30. 正式累积轮换（v9）

停止全部 owner，保留可信备份、原绑定目录及独立副本目录。先运行第29节预演；仅当 changed=true 时，复制该输出的 checkpointDigest、candidateDigest、classificationTime，执行：

```bash
aih network clipboard-e2ee history-rollover CHECKPOINT_DIGEST CANDIDATE_DIGEST CLASSIFICATION_TIME /absolute/private/replica
```

两份新归档先完整验证和同步，再由独立见证登记候选及前后完整摘要。分类、迁出、绑定切换同一事务。成功为版本9；后续继续使用同一命令轮换。更新每个 runtime 的 AIH_NETWORK_RECEIPT_INDEX_REVISION 为返回的 receiptIndexBinding.revision，再启动（目录不变）。旧配置或旧二进制不得启动。旧归档全部保留，不自动删除。

若候选文件已存在：只复用完全匹配的独立文件，绝不覆盖不匹配文件。未登记候选不可信；先检查 witness-status、metadata-archive-list，离线人工检查残留，不盲目删除或重试。

若见证 running，使用专用恢复：

```bash
aih network clipboard-e2ee history-rollover-recover RUNNING_REVISION /absolute/private/replica
```

仅接受精确前/后镜像，前代和新代各两份都必须完整可读。恢复前镜像时已登记候选保留但不绑定；恢复后镜像时采用新绑定。按 schema-fence-status 更新运行配置。存在 sidecar 或任意第三状态时拒绝，不承诺任意断电自动恢复。旧发布屏障保持；容量上限同第29节，catalog 512条、独立见证1 MiB，不自动淘汰历史。

### 31. 长期归档容量检查

在停止 owner、确认独立见证 clean、保留双归档的条件下：

```bash
aih network clipboard-e2ee history-rollover-capacity TRUSTED_CURRENT_SHA256 /absolute/private/replica
```

看 metrics 的 used / limit 和 warnings。80% 预警，达到上限停止扩张；每次轮换前先检查容量，再预演。registeredArchiveBytes 是全部登记长度之和（单份理论总量），不是实际磁盘占用；双份归档至少要规划两倍的登记长度并留出候选及备份空间。reconciled=true 表示完整对账；若旧归档或源镜像超过轮换工作预算，reconciled=false，仅验证精确见证、绑定及双归档字节，省略未对账的主体峰值；不能据此启动或轮换。旧历史永久保留，不删除目录项、记录或旧代来突破上限。

当前轮换边界：16 MiB、65536累计行、每类每主体16384行、512登记、独立见证1 MiB（轮换预检另留64 KiB）、identity64 MiB、合计128 MiB。按实际业务增长量规划；80% 时安排扩容设计/停机维护，不能承诺无限累积。单主体达到上限可能使当前批次整体拒绝。已达到上限的安装需保留全部历史并设计新的权威存储格式，不能删除防重放账本。

### 32. 单主体满额时继续轮换其他主体

轮换命令不变。预演会先扣除各主体已归档的永久记录，再使用各自剩余额度；满额主体的记录原样留在本地，其他主体、其他类别仍可轮换。确认历史跟随对应交换，不单独迁出。

查看 `principalQuotaBlockedCandidates`：按处置、交换、确认、收件、发件的顺序，表示本批分类后仍匹配筛选条件、且所属主体已无归档额度的记录数（处置仅年龄/游标筛选，不保证已过期）。它不是允许删除的记录数，也不是全部待迁出记录数。若 changed=false 且该字段非零，说明还有单主体额度阻塞，勿执行正式轮换。若 changed=true，可以批准候选继续迁出其他主体。旧记录、受阻本地记录及防重放检查全部保留。

注意：16 MiB、65536累计行、目录登记、身份镜像及见证等全局限制不变；全局满额仍可能拒绝整批，不能用拆分主体绕过。单主体持续满额需新权威存储方案，不删除历史、不改身份来清额度。

### 33. 分段历史候选（离线复制与校验）

停止 owner，保留原独立见证和已登记归档。准备一个新的、独立私有目录：

```bash
aih network clipboard-e2ee history-segment-stage /absolute/archive /absolute/segments REVISION
aih network clipboard-e2ee history-segment-verify /absolute/segments REVISION
```

每个 part 文件最多2 MiB、8192行（含首段归档头）；manifest 列出固定顺序、长度、行数和 SHA256。验证必须依靠独立见证的原始 catalog 记录，重新串联所有分段、核对完整原归档摘要及生产解析规则。仅分段摘要自洽不算通过。验证不需要原 JSONL 文件，但仍需可信见证及完整分段。目标文件不得已存在，失败可能残留未登记候选，使用新的私有目录，不盲目覆盖。

**这是历史复制格式，不是新运行期权威。** 不改变原绑定、见证、目录登记或数据库，不解除任何原容量限制；不要删除原归档、切换运行配置或使用分段启动。长期扩容还需分段目录承诺、全局查重与查询、精确绑定切换和异常恢复。旧格式的1 GiB、各类行数、主体限制及解析器内存限制仍存在；分段字节缓冲有界，不是全程 RSS 配额。

### 34. 分段历史批量精确查询

停止 owner，保留独立见证和第33节完整分段。例：

```bash
aih network clipboard-e2ee history-segment-lookup /absolute/segments REVISION exchange NODE_ID EXCHANGE_ID receipt SENDER_ID MESSAGE_ID
```

每组参数为类别、主体ID、记录ID（处置为十进制游标），支持1–128组。按输入顺序返回，found 为历史命中、rowDigest 为精确行摘要；所有 admissionAuthorized 均为 false。即使早期分段已经命中，也必须验证全部分段、原 catalog SHA、规范边界、跨段唯一性及确认关联。错误时整批无结果。

索引只在本次查询中使用：从分段流重建私有固定槽磁盘文件，Unix unlink-on-open、Windows delete-on-close，不信任外部缓存。需允许该目录临时写入，最多640 MiB逻辑 scratch、128次单键探测；磁盘不足/探测耗尽/取消一律拒绝。无需原单文件，但不可删除它来切换运行权威。该工具只查询一个已登记历史快照，不允许以未命中作为新ID许可。旧全局/主体容量、绑定及恢复协议不变。

### 35. 分段多代目录承诺预演

在两个独立私有目录中，分别准备第33节的同一组已登记累计归档分段。停止 owner，指定严格递增的历史 revision：

```bash
aih network clipboard-e2ee history-segment-chain-preview /absolute/segments /absolute/replica REVISION1 REVISION2 REVISION3
aih network clipboard-e2ee history-segment-chain-verify /absolute/segments /absolute/replica APPROVED_CHAIN_SHA256 REVISION1 REVISION2 REVISION3
```

每代必须完整保留前代所有精确行，新增记录以原规范行顺序计算 deltaDigest（带域分隔，包含每行换行、不含归档头），deltaCounts、deltaBytes 显示新增量；新发件记录的序列必须高于前代水位。每代 digest 绑定安装标识、原登记、规范分段清单摘要、增量和前代 digest；最终 digest 是固定长度链头。两份全流验证、跨代查重及完整性通过才返回。修改、遗漏、重复 revision、空增长、缺失任一副本或错误批准值均拒绝。

这是候选承诺，**没有新见证登记、没有运行期切换**，不证明指定链涵盖全部当前历史。最多32代，每份累计扫描预算512 MiB（归档载荷加每代两次512 KiB清单读取及1字节越界探测预留），两份同时活跃 scratch 总逻辑预算640 MiB，沿用旧格式的单代行数及主体边界。目标目录需可创建临时 scratch；不保证无限增长或任意硬件故障。不要删除旧归档或根据候选启动。

### 36. 正式启用分段历史（v10，单基线）

先停止 owner、确认 v9 clean witness、完成可信精确备份。原绑定目录及原独立副本必须保留；另准备两个独立私有目录，用第33节命令分别复制**当前绑定 revision**的完整归档。第35节预演只传当前 revision，保存返回的 digest（不是原 JSONL 的 SHA256，也不是多代候选摘要）。

```bash
aih network clipboard-e2ee history-segment-chain-preview /absolute/segments /absolute/segments-replica REVISION
aih network clipboard-e2ee history-segment-authority-bind TRUSTED_CURRENT_SHA256 APPROVED_SINGLE_GENERATION_CHAIN_SHA256 /absolute/old-replica /absolute/segments /absolute/segments-replica
```

成功后 schema-fence-status 显示 version=10。启动时仍设置 AIH_NETWORK_WITNESS_DIR，AIH_NETWORK_RECEIPT_INDEX_DIR 改为主分段目录，AIH_NETWORK_RECEIPT_INDEX_REVISION 保持原 revision。双副本及独立见证的链头必须同时完整；启动全量验证、类型化对账，绝不回退到旧单文件。旧版本和旧配置不得启动。保留全部旧文件及备份，不执行降级。

如果切换中断并见证为 running，检查准确 revision，再执行：

```bash
aih network clipboard-e2ee history-segment-authority-recover RUNNING_REVISION
```

恢复需原新两组完整副本，精确前像恢复 v9 并移除未生效 head；精确后像确认 v10 并保留 head；其他镜像、错误 revision、缺失或篡改副本拒绝。收到 outcome_uncertain 先检查见证状态，仅确认为本次 running authority marker 才执行专用恢复；收到 committed_with_cleanup_error 表示 clean 事务已提交，检查 witness/status，不运行迁移恢复。不要用其他 recovery 或盲目重试。普通运行中断仍遵循原运行 checkpoint 恢复，下一次启动严格验证分段。

**第36节仅描述初次单基线格式切换；后续追加及维护见37、38节。** 原归档≤16 MiB、65536总行、各类每主体16384等限制不变；运行期仍使用有界内存类型化索引。旧 rollover/compact/migrate 等维护命令在 v10 禁止；本初始切换版本未包含追加与缩容，现见37、38节；仍无降级协议，必须评估本地活跃账本增长，不在生产自行启用。目录副本需要协作式排他访问；Windows 目录断电持久性及任意硬件故障未证明。

### 37. v10 追加历史（有界增量）

停止 owner，确认当前独立见证 clean，做好备份并保留两份完整分段。执行：

```bash
aih network clipboard-e2ee history-segment-authority-append TRUSTED_CURRENT_SHA256
```

此命令根据可信 checkpoint 的私有副本分类，只生成本代新增历史，不复制或覆盖旧代。每次最多1024条处置、4096条交换（确认随交换）、4096条收件、4096条发件；仍使用原每批256条分类规则。不符合归档条件的活跃记录保留。成功后将 AIH_NETWORK_RECEIPT_INDEX_REVISION 更新为返回 receiptIndexBinding.revision，主分段目录不变。没有可归档记录时拒绝且不改源库或见证。新旧代、双副本全量验证与对账均通过才准入。旧 v10 程序不能读取扩展后的见证，不允许降级。

中断后仅在确认独立见证为本次 running 迁移时，使用第36节 history-segment-authority-recover。精确前像恢复上一代 head，精确后像保留新 head；缺失任一代副本拒绝恢复。未登记候选不得盲目覆盖或删除，先检查文件及见证。提交后输出或清理错误按第36节处理。

当前每份累计归档载荷≤64 MiB、总行≤262144、每类每主体≤65536，最多32代（含基线；第40节）、每代仍≤16 MiB/65536行/16384每类每主体，持久切换最多每份80个固定成员句柄，独立见证单行≤32768字节。实际可用空间受所有预算共同限制，不是RSS保证或无限增长。v10运行期使用磁盘类型化索引，启动与v10离线维护逐代磁盘归并（第41–42节），旧维护命令仍拒绝；容量监测及物理缩容见第38节；长链目录换代及生产验收仍未完成。


### 38. v10 容量检查与物理缩容

先停止 owner，确认独立见证 clean，备份并保留所有历史代的两份分段。使用可信 checkpoint：

```bash
aih network clipboard-e2ee history-segment-authority-capacity TRUSTED_CURRENT_SHA256
aih network clipboard-e2ee history-segment-authority-compact-preview TRUSTED_CURRENT_SHA256
aih network clipboard-e2ee history-segment-authority-compact TRUSTED_CURRENT_SHA256 APPROVED_PREVIEW_SHA256
```

capacity 只读检查已认证完整链（不消耗见证 revision），返回各类记录数、累计字节/行、代数、每类主体峰值、双份成员数、见证空间、源库文件及 freelist；达到80%提醒，到上限拒绝继续增长。registeredArchiveBytes 是已登记归档载荷之和（含旧目录及增量，不是磁盘占用量）。reconciled=false 表示源镜像超维护输入预算，未完整对账；不据此执行写操作。报告不是自动追加授权或 RSS 预测。

preview 使用私有副本，返回准确的 previewDigest 与可释放字节；将其作为 compact 的批准摘要。compact 仅在可缩小时重建 SQLite，保留原所有历史代、绑定 revision、主/副文件、见证链头和活跃数据，原配置不需要更新。不可释放空间时精确无操作。SQLite VACUUM 不是硬件安全擦除。

发生中断，只在确认是本次 witness_segment_compaction running 标记时执行：

```bash
aih network clipboard-e2ee history-segment-authority-compact-recover RUNNING_REVISION
```

专用恢复只允许精确前像或后像，两份所有代必须完整。不会自行重新缩容，也不回退历史代；旧 identity-compact-recover、追加恢复和普通运行恢复不能替代。提交后错误先检查 clean 状态，不盲目重试。仍有32代/64 MiB/262144行及主体、句柄、见证预算限制；真正持续多年增长与生产部署尚未闭环。

### 39. v10 磁盘常驻历史索引（自动）

使用相同主分段目录与 receiptIndexBinding.revision 启动即可，不增加配置。启动验证两份所有代，逐代建立认证有序磁盘段，归并后完成本地类型化对账（第41节）；不再合并累计历史的全量映射。索引包含历史元数据，不包含明文或密文载荷，不是备份；不能用它代替分段目录或见证。查询每条读取均校验记录和位置认证码，读失败、截断、篡改都返回错误，不能当成历史不存在。关闭后删除临时索引；每次启动重新从可信分段构建，禁止复用旧索引。

索引预算为256 MiB，实际232字节/历史记录，发件另有两条辅助记录；该预算与原64 MiB归档载荷、262144累计行、32代等限制同时生效，不代表无限容量或启动RSS上限。启动及v10离线维护的单代解析现使用第45节的有界缓冲与私有磁盘校验；初次绑定、换代分包等旧入口仍有单代有界映射（第41–45节）。Mac、Windows、AWS实体机已真实追加至18,652,013归档载荷字节、114,691条历史，并启动和分页；这是隔离合成历史容量测试，不是生产数据或全链路部署验收。

普通运行或准入恢复不得处理离线维护标记；错误入口即使存在混合标记也拒绝。增量和缩容独立补审及真实故障回归已完成。AWS大容量专项已在磁盘清理后完整复验通过。

### 40. 紧凑代目录（v10，自动扩展到32代）

无需新配置或额外迁移命令。使用第37节追加命令；当前完整代数可由第38节 capacity 的 generation_count 检查。含基线16代以内保持旧 JSON 目录完全一致；第17代自动采用规范紧凑编码，每个新增代目录记录197字节，省略可精确恢复的重复字段，不改变历史代承诺、旧文件、绑定协议或双副本校验。Mac实测16代9857字节→17代4206字节→32代8146字节。旧程序会拒绝紧凑目录，不能降级。

第17代切换中断仍用原专用 append recovery；精确前像恢复原 JSON 字节，后像保留紧凑目录。第33代或更早达到其他资源预算时安全拒绝，不写候选；capacity 显示上限。原64 MiB/262144累计行、每类主体65536、每副本80成员句柄、见证32768字节、运行期磁盘索引256 MiB预算不变。不是无限增长；启动/离线逐代磁盘归并见第41–42节；跨长期目录换代仍未实现。

### 41. 启动逐代磁盘归并（自动）

不用更改配置。每一代的两个副本通过完整认证后，生成私有 HMAC 有序磁盘段，释放该代映射；所有代采用有序归并，只保留每代一个候选记录，验证全局五类主键、序列、主体上限、确认父项和发件辅助项，再按磁盘索引完成当前源库对账。失败即拒绝见证准入并关闭临时段；不会读取之前进程的索引。

内存不再随累计历史建立全量映射，但单代解析/排序与活跃账本仍有界使用内存；不是严格常量内存。临时磁盘归并期间同时保留输入及输出索引，分别受256 MiB预算，累计归档/代数预算不变。三平台均已实际启动，Mac新版114691行/18,652,013字节及32代启动通过。AWS之前被磁盘容量阻塞的同尺寸专项已完整重跑通过。v10离线维护已改用第42节的逐代磁盘归并；跨长期目录换代、生产验收仍未完成。

构建、交叉编译与打包统一在Mac执行；AWS仅上传成品、运行与验收。验收后立即删除临时包和传输分片，不保留历史部署包，需要旧版本时从Git重建。

### 42. 离线维护逐代磁盘归并（自动）

第37–38节的 append、capacity、compact-preview、compact 和专用 recover 命令不变。v10历史不再加载累计全量map；逐代认证、磁盘归并及本地对账与启动共用同一实现。追加先在私有预测镜像中把旧认证磁盘索引与新代归并，验证全局不重复和精确后像后才发布候选；恢复仍只接受精确前像/后像。写操作保持双副本原固定句柄、同步、见证原子切换，失败不会当作历史不存在。

容量检查仍不修改源库、见证、归档，但现在需要安装私有目录的临时写空间；归并/revalidation期间可同时有输入run与两个合并索引，保守按3×256 MiB索引预算外加私有预测镜像及原维护空间预留。实际受累计262144行/64 MiB等限制。成功或错误均关闭私有索引；不保留索引作为备份。单代解析和本地活跃账本仍有界使用内存，v9→v10初次绑定仍单代map，32代/累计预算没有扩大。

三平台各180项、Mac 114691行/18,652,013字节、32代压力复跑及141项去重CLI专项（新增14项归并故障拒绝与清理）均通过，独立复审PASS。生产尚未升级；长期目录换代及单代解析进一步流式化仍待完成。

### 43. 长期目录无损重组预览（只读）

停掉 owner，用可信当前 checkpoint：
```sh
aih network clipboard-e2ee history-segment-authority-repack-preview TRUSTED_CURRENT_SHA256
```

逐代双副本认证、全局磁盘对账后，把连续完整代的五类规范原始行按原序规则重组为更少的候选包，逐包解析和计算分段摘要；每包仍受16 MiB/65536行/16384每类主体预算，整代不拆分（确认父项留在同包）。输出包含旧权威绑定、原始行摘要、每包完整分段manifest、合计计数及确定性批准摘要。Mac/AWS隔离真实32代→1包，源库、见证和原分段不变。需要临时私有磁盘及最多两组有界原始行内存，非全链map。预览不发布候选、不改变绑定、不授权删除旧代或启动，admissionAuthorized始终false；正式换代及专用恢复见第44节；批准摘要须由当前版本重新生成。

### 44. 正式长期目录换代（v10，离线）

当 capacity 接近32代上限，停止 owner，准备两个互相独立、与旧两份目录及安装/见证目录均不重叠的私有新目录。用可信当前 checkpoint 重新预览；仅在 `reducesGenerations=true` 时采用返回的 `digest` 批准：

```sh
aih network clipboard-e2ee history-segment-authority-repack-preview TRUSTED_CURRENT_SHA256
aih network clipboard-e2ee history-segment-authority-repack TRUSTED_CURRENT_SHA256 APPROVED_PLAN_SHA256 /absolute/private/new-primary /absolute/private/new-replica
```

旧双副本 → 无损分包与双副本校验 → 独立见证 running → 精确绑定切换 → clean → 新目录启动。

成功后把运行配置的 `AIH_NETWORK_RECEIPT_INDEX_DIR` 改为新主目录，`AIH_NETWORK_RECEIPT_INDEX_REVISION` 改为返回的 `receiptIndexBinding.revision`；保持独立见证配置不变。启动并检查 capacity、精确历史查询和追加。旧程序和旧配置均不得启动。旧两份目录不自动删除；只有 clean 且新两份完整、实际启动验收通过后，才可由管理员退役旧目录。不要把预览包或旧目录当成当前权威。

若见证为 running，保留新旧全部四份目录，按记录中的运行 revision 使用专用恢复：

```sh
aih network clipboard-e2ee history-segment-authority-repack-recover RUNNING_REVISION
```

仅接受精确前像（原权威）或后像（新权威），先认证两套完整历史并重建批准计划。普通追加/缩容/运行恢复不能替代。提交错误或取消先核对见证，不盲目重试；并发 SQLite 写锁立即拒绝。已提交但清理错误不等于未提交。

实测32代→1代后第33次增量可追加；18,652,013字节/114691行由6代→2包后仍能真实启动、查询和分页。重复换代已验。每个活跃目录仍≤32代/64 MiB/262144行、每类主体≤65536；单包≤16 MiB/65536行/每类主体16384，整代不拆。无可合并空间则拒绝，非无限增长。换代同时保留新旧四份固定成员（每份最多80句柄）、私有分包spool、预测镜像和磁盘索引，须预留磁盘空间。单代原始行仍有界内存；未部署生产。

### 45. 单代解析流式索引（W6源码阶段，未完成生产验收）

运行期启动和v10离线完整链验证不再先建立单代全部类型化map：两个副本分别通过既有私有`segmentDiskIndex`完成唯一性与父项检查，主副本每2048输入行生成一个有序磁盘run，每行最多编码3条固定记录；有界二路归并后，复用既有全代及跨代计数、确认父项、发件seq/page索引检查。只有双副本、规范清单、原始行承诺和全部对账通过后才准入。

私有scratch不是HMAC认证缓存；逐记录及偏移认证只用于进程私有有序run。旧缓存不复用，关闭/错误/取消均处理本次临时句柄；任何验证、取消或close错误均返回错误，不当作历史不存在。源目录固定成员、原子见证、配额、线格式和恢复门禁不变，没有新增无需审批的迁移命令。

2048是输入行缓冲上限，不是RSS承诺。最多6144条、每条200字节的编码缓冲名义载荷为1,228,800字节；排序运行、两份parser scratch、源成员缓冲/固定句柄、全链归并和数据库仍需计入资源预留。当前单代仍≤16 MiB/65536行，累计32代/64 MiB/262144行等限制未扩大。`loadGenerationRows`的旧调用保留；初次绑定、换代分包与预测delta等有界map入口不因本改动消失。

2026-12-24隔离真实CLI已完成：两新身份原生key stage/confirm/commit、v2→v10迁移、2200行新增历史跨2048边界、32代限制拒绝及32→1换代后继续追加；独立副本清单暂缺时拒绝、恢复后完整对账通过。Windows 11真机同源码制品完成两私有身份的原生协议及v2→v10绑定、启动与容量对账（4条历史，非Windows大容量结果）。三文件独立native review为APPROVE，仅限静态源码。未注入SQL、未新增或执行测试用例。

当前2266条真实历史的五轮交替离线capacity对照中，新候选中位约105ms、基线约66ms，峰值RSS分别约53.6/52.8MB；这是小数据范围的实测开销，不是最高容量、冷启动或性能改善证明。2026-12-25 Windows/WSL已补验真实1100次轮换的大批次、32代、32→1换代及下次追加；最终均为2266行`[0,1133,1133,0,0]`，并用d7固定CLI在Mac/Windows/WSL重开、保持NodeID与checkpoint。AWS真机、其余三类非空历史及更广故障/最大配额资源仍需继续；Disposition归档还需真实24h老化且cursor已被取代，不能用改时钟/SQL造旧数据。本节不关闭W6/R15、R16–R18或生产门禁。完整范围、资源误差注记和证据见[本阶段记录](2026-12-24-clipboard-streaming-generation.md)及[12-25固定候选实测](2026-12-25-fixed-candidate-real-closure.md)。
