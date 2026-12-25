# 2026-12-25 W6原生parser关闭错误与运行中取消

**本轮仅补Linux/WSL的两个负例，完整W6及全局门禁仍未签收。** runtime关闭错误、真实存储硬件关闭故障、全部库内ctx路径、最高配额、AWS、W7及RemoteFS全矩阵没有由本记录完成。

## Owner、版本与作用范围

- owner：Codex `01a2a883-391b-7241-8b80-a81cd6cc89d4`；primary cwd `/Users/model/projects/feature/ai_home`，文档使用原隔离worktree。
- 产品源码候选仍为`d7f4e5f14d0b6b76cc9444d70d35f4a4549b39b8`，原Linux CLI SHA256 `776bf0e66c5d9571e947a741d838fd95a281b2982a951593581c1f35f3001267`。
- 原WSL私有安装保持2266行真实协议历史，五类计数`[0,1133,1133,0,0]`。没有生成/改写SQL历史、复制identity、重发旧ID、新增单元测试或修改产品源码。
- 下文证据相对primary `.test-artifacts/remote-network-closure-20261224/w6-close-cancel-20261225/`。辅助程序、原始回执与trace不提交。

## 1. 首次预检停止，不放宽保护条件

原方案拟在首次关闭时向指定数字FD施加进程局部seccomp拒绝。正常原生capacity的真实trace显示，FD13/14先用于metadata manifest，随后才复用为runtime spool；只凭数字FD无法正确隔离runtime关闭。

因此首次操作在`Baseline first-close FD attribution insufficient; no policy installed`处停止，**没有执行关闭拒绝或取消**。完整失败状态保留在`original-receipts/`，事后原文件/checkpoint不变，native capacity成功，见证clean。该停止是验收前置条件失败，不是产品关闭错误实测通过。

后续没有放宽FD归属条件，也没有利用ptrace伪造返回值或修改产品函数。独立review批准一份新证据目录中的窄续接：只执行可归属的parser关闭错误及独立CLI取消；runtime固定记录为uncovered，最终状态强制保留`partial-coverage-runtime-close-still-open`。

## 2. 真实内核关闭拒绝

C辅助入口仅接受本任务原Linux CLI路径、只读`network clipboard-e2ee history-segment-authority-capacity`及64位checkpoint参数。它设置`PR_SET_NO_NEW_PRIVS`，只在其子进程内增加seccomp过滤：对已由正常trace确认的数字FD的`close`返回内核EACCES。它不增加权限，不修改宿主策略或产品函数，不关闭其他进程的FD，不绕过进程隐私。

实际运行记录：

| 项目 | 原始证据 |
|---|---|
| parser临时文件 | `bulk-spool-974592871.tmp`，FD12，trace已见`ftruncate` |
| 失败调用 | `1798140063.657707 close(12) = -1 EACCES (Permission denied)` |
| 原生CLI退出 | **1**，stdout为空 |
| stderr | `aih: close .../bulk-spool-974592871.tmp: permission denied` |
| 进程清理 | 原操作及后代已退出，后续才允许新owner |

这是**实际内核策略拒绝关闭**的产品错误传播，不是存储硬件故障，也不代表runtime spool关闭错误被覆盖。数字FD在后续重用中的语义没有被外推。

## 3. 实际开始spool后的取消

独立原生capacity进程PID **101108** 启动后，任务私有identity目录的inotify收到`IN_CREATE`：`bulk-spool-3435365939.tmp`。仅停止该精确子进程并以有界`WUNTRACED | WNOHANG`观察到SIGSTOP（19），随后发送SIGINT、SIGCONT，并join同一原进程。

原生CLI **exit 130**，stdout/stderr均为空；原操作及后代已退出。它证明本次CLI已实际进入spool阶段后的进程取消及清理，不是仅启动后立刻杀进程的推断。**没有输出`context canceled`，不能扩大为全部库内ctx错误传播矩阵通过。**

## 4. 事后数据与证据边界

两项完成后，只读native checkpoint、capacity与witness检查成功；原identity、guard、witness和当前两副本的所有已枚举文件hash/dev/inode/size与原始快照一致。Checkpoint仍为`f63d07f922a3c4109b096935ed714c831ff74880e9f548814cebbc18cf921869`，capacity reconciled且计数不变，witness revision6901、state clean。

控制器的统一退出屏障覆盖编译、普通运行、失败、取消以及postflight；没有确认整组进程退出前不会启动下一个owner。异常清理只继续终止/reap，不启动新的产品操作；原始失败保留，不能重跑旧状态文件。

独立native review固定`codex:44 / gpt-6.1-sol / xhigh`，先审查控制器安全边界，再按精确hash批准parser/cancel-only续接。它的静态批准不等于本记录的实际执行回执，更不等于全W6批准。

## 5. 待继续的原目标

- runtime关闭错误及真正存储关闭故障仍开，不用parser EACCES替代。
- 最高配额、完整平台/故障矩阵及真实AWS仍开。
- 既有disposition自然24h观察仍需到点原生命令裁定；不是R17合格24/48h soak。
- W7仍须按顺序先完成设计/迁移审查；RemoteFS全链和R16/R17/R18不因本项关闭。

### 证据索引

- `summary.json`：机器可读部分覆盖结论、未覆盖项与原始trace位置。
- `original-receipts/state.json`及`original-receipts/baseline-trace.trace.*`：原首次FD前置失败和正常基线，不覆盖为成功。
- `continued-receipts/state.json`、`continued-receipts/parser-close-denial-outcome.json`、`continued-receipts/parser-close-denial.trace.101103:2302`：真实关闭拒绝与清理。
- `continued-receipts/mid-spool-cancel-outcome.json`、state中的`inotify_and_signals`：原生创建spool、SIGSTOP观察、SIGINT/CONT与130退出。
- `original-receipts/transfer-manifest.json`、`continued-receipts/transfer-manifest.json`：本地回执/trace与远端SHA256一致；只传日志/元数据，不传身份库、密钥或源码树。
- `continue-final-review.log`、`continue-approval.json`：精确控制器/launcher hash的独立操作范围批准。

## 6. 07:30私有FUSE能力探针：close成功，不增加runtime关闭覆盖

为寻找不合成errno的真实关闭故障入口，另在**不访问产品、identity或见证**的独立目录`/tmp/aih-w6-fuse-close-probe-20261225`运行了一次OS能力探针。它不是前述原生capacity的再次调用，也不是runtime关闭负例通过。

- 仅下载现有APT目录中的bindfs `1.14.7-1` amd64软件包，核对30540字节及SHA256 `22a1e0f43a6ae348f779c0a18090bda96b0285dd13c5c092d363b42bed57ba80`，只提取可执行文件。没有执行安装、更新或改变系统依赖的命令。
- 私有user/mount namespace内将64MiB tmpfs作为backing，运行前台bindfs且禁止allow-other。先对一个新建的25字节探针文件正常close、重新打开并保留该次打开的FD，再只对本任务的FUSE后台发送PIDFD SIGKILL。
- **实际结果：后台退出码为-9，随后保留的FD执行`os.close`仍返回0，errno为空。** 没有使用通知响应、ptrace或替换函数来制造错误，也没有因为结果不符合预期而重跑或修改bindfs。
- 两次私有卸载均exit0；父mount namespace不变、无探针mount或数据泄漏到父目录，记录的PID随后均不存在、owned handles为空。28份原始回执共8556字节经本地/远端逐文件SHA256核对一致。

因此**这条入口已停止，runtime关闭失败仍未覆盖**。不能把“FUSE后台被杀”当作“文件关闭失败”的证据；也不从此推断其他文件系统或真实存储故障的行为。原parser EACCES和CLI取消的限定结果不变，W6和全局门禁仍开。

证据相对primary `.test-artifacts/remote-network-closure-20261224/w6-filesystem-close-probe-20261225/`：`operation-candidate-v3.json`、`operation-review-v3.log`、`approval.json`；`run.stdout`、`receipts/summary.json`、`receipts/probe-result.json`及`transfer-manifest.json`。先前未获批准的探针版本未上传执行，原始审查意见保留。

## 7. nil-error短写的静态可达性边界（非动态故障验收）

针对[五类历史续验第4节](2026-12-25-five-history-natural-expiry.md)记录的、仍未动态覆盖的nil-error短写防御分支，本轮另做源码可达性核验，而不是替换writer来制造结果。范围严格限定在冻结候选`d7f4e5f14d0b6b76cc9444d70d35f4a4549b39b8`与原Linux CLI的Go `1.27.5`工具链；本轮重新计算原WSL CLI的SHA256仍为`776bf0e66c5d9571e947a741d838fd95a281b2982a951593581c1f35f3001267`。

- `clipboard_runtime_disk_index.go`的`runtimeHistoryDisk.file`为具体`*os.File`，不是可替换writer接口；三个runtime构造入口直接保存`CreatePrivateSpool`返回的文件，Unix实现最终来自`os.CreateTemp`。独立审查未在非测试生产源码中发现替代writer赋值。
- 对应Go源码`os/file.go:239–261`中，`WriteAt`在尚有输入时继续调用`pwrite`；实际错误经`wrapErr`返回。按照该API语义，**正常终止且error为nil，意味着原始输入已全部写完**。假设零字节且nil的底层结果也不会构成“正常终止的nil-error短写”。
- 因而该固定原生调用链不能用一个合规的`*os.File.WriteAt`返回来动态命中后续`n != len(b)`保护分支。保留防御代码，不覆盖返回值、不替换文件系统或writer，不把静态判断写成动态故障通过，也不外推到未来工具链或不同writer类型。

独立review返回`APPROVE_STATIC_REACHABILITY`；这是源码边界判定，不是额外运行测试。该记录中的底层部分写入、随后ENOSPC的既有观察保持原限定结论，不是`os.File.WriteAt`返回nil-error短写。**runtime关闭错误、真实存储关闭故障、最高配额/资源、AWS、Disposition自然老化、W6及后续全局门禁均未由此关闭。**

证据相对primary `.test-artifacts/remote-network-closure-20261224/w6-writeat-contract-review-20261225/`：`candidate.json`记录冻结blob与工具链源码SHA256；`independent-review-result.md`明确为review响应摘要而非原始transcript；`review-receipt.json`记录reviewer与摘要hash；`current-fixed-binary-and-aging-owner.json`记录原CLI重算摘要与原老化观察进程存活。

## 8. 10:08 stock unionfs能力探针：观察到真实ENOTCONN，尚非产品覆盖

新探针仅用于核对另一种现成文件系统的关闭语义，不重跑或改写第6节的bindfs结果。外部源码审计显示：bindfs 1.14.7操作表没有`flush`回调；Linux v6.6的FUSE实现对该操作的ENOSYS有后续直接成功路径。这是与旧观察一致的机制说明，**不是对旧调用已完成的trace归因**。另一个stock实现unionfs-fuse注册了真实`flush`，因此提出新的OS能力假设，而不是修改文件系统代码或构造errno。

Ubuntu当前APT元数据中的`unionfs-fuse 1.0-1ubuntu2 amd64`包为48692字节，SHA256 `01baf5418e533fd023715304941c7b5d2017896fe2521334ead05b4c8cea2c2c`。源码包摘要与`.dsc`一致，upstream `unionfs.c`与v1.0 tag相同，Debian补丁仅涉及man/build安装。下载后只提取可执行文件，不运行安装脚本；未安装或更新系统依赖。

独立审查先要求补齐子/父清理标记传播、目录存在及dev/inode/uid/gid/mode/type基线；修正后的v2才获得操作批准。10:08:29–10:08:32 +08:00，在新私有user/mount namespace和64MiB tmpfs上实际观察：

- stock `fuse.unionfs`只有一个私有RW backing，未启用allow_other/allow_root；正常warmup关闭返回0。
- 第二个25字节文件写入、fsync及可见unlink后，**同一个FD6仍成功读取原payload**；不声称backing链接数已为0。
- 只向本任务daemon PID110423发送PIDFD SIGKILL并观察exit -9；随后FD6执行一次真实`os.close`，得到**返回-1、errno107 / ENOTCONN**。没有seccomp通知、ptrace返回替换、重复close或文件系统代码修改。
- child初末清理及时、两次私有卸载exit0，无残留mount；parent namespace、两目录身份和权限均与基线一致且为空。10:09:31 +08:00收集后置记录时，全部记录PID不存在，dpkg-query确认未安装unionfs-fuse包。27份回执共6052字节逐文件远端/本地SHA256一致。

独立review返回`APPROVE_OS_CAPABILITY_EVIDENCE`。**只证明这个新私有OS场景可以返回真实close错误；没有调用产品或身份库，runtime关闭错误传播仍未验收。** 下一步必须另行审查产品集成，不把OS errno、WSL结果或临时文件系统外推为真实存储硬件故障、AWS、W6或RemoteFS通过。

证据相对primary `.test-artifacts/remote-network-closure-20261224/w6-unionfs-close-probe-20261225/`：`source-audit/manifest.json`、`source-audit/distro-source-check.json`、v1/v2操作候选和审查修正、`approval.json`、`receipts/probe-result.json`、`receipts/summary.json`、`transfer-manifest.json`、`result-review-receipt.json`。

## 9. 11:33真实无故障产品trace前置（不是关闭故障通过）

对原2266行私有安装只执行一次固定d7原生capacity跟踪：原生命令exit0，原数据/checkpoint/快照不变，witness clean；原观测封装把Go的`F_GETFL/F_SETFL`误归FD复制而exit1。保留该失败和原trace，不重跑命令。独立审查后仅以另存解析器离线校准同一真实trace，确认7个232字节runtime生命周期正常close0。见[完整原始记录与限定结果](2026-12-25-native-trace-calibration.md)。

这一步只完成最终trace与无故障生命周期前置；实时触发、产品runtime close错误传播及本文件开头列出的门禁仍未验收，不能把正常close0或OS探针ENOTCONN相互替代。

## 10. 12:00产品集成提前退出：未进入runtime spool，未触发故障

在第9节无故障前置之后，按独立审查通过的精确revision 5执行了一次新的私有挂载集成。原身份目录锁由外层保持；子进程使用独立user/mount namespace、64MiB tmpfs和原stock unionfs，绑定的是同一个原始`identity.db` inode。没有复制身份或修改产品/文件系统源码，也没有放宽权限或属性校验。

实际窗口为**2026-12-25 12:00:22–12:00:24 +08:00**：

| 观察项 | 实际结果 |
|---|---|
| 原生capacity | exit **1**；stderr为`aih: operation not supported`；stdout无成功结果 |
| 运行阶段 | 完整trace中有原身份目录打开/关闭，但**0个runtime spool生命周期** |
| 故障触发 | **未触发**；没有为制造故障向daemon发送SIGKILL |
| 操作封装 | exit **1**，`inconclusive-target-not-observed-original-preserved` |
| 原始数据 | 前后checkpoint不变；原生计数仍`[0,1133,1133,0,0]`；witness clean；受保护快照相同 |
| 清理 | 父/子containment检查通过；无剩余私有挂载、无未回收句柄、无cleanup deadline；外层namespace及原目录保持 |
| 证据 | 48份回执、35,039字节逐文件远端/本地SHA256一致；收集时原操作owner PID111695已不存在 |

这不是一次成功的关闭故障：原生操作在可归属的232字节runtime写入之前就退出，故**不能把exit1、错误输出或清理成功当成Close错误传播通过**。本次结果、源码、trace和操作claim保留，未重跑。

### 10.1 属性能力线索，不冒称已定位失败系统调用

另做了只读的发行源码/构建规则/原二进制检查：upstream的xattr处理函数受`HAVE_XATTR`条件编译；CMake的`WITH_XATTR`默认OFF，所保存Debian rules没有启用它；同一固定binary的动态符号表没有xattr引用。这些证据支持“所选构建缺少可选属性能力”的解释，**不是说upstream完全没有xattr代码**。

固定产品的Linux私有句柄校验会查询ACL属性并传播非`ENODATA`错误。然而本次trace没有选择`fgetxattr`，因此不能声称已动态证明哪一次属性调用、哪一个errno产生了上述错误；也不能据此直接判定产品存在bug。

下一步应先核对文件系统属性能力与该校验的兼容性，再形成独立操作计划；不删除ACL校验、不伪造系统调用结果、不把本次失败重放成成功。runtime关闭错误、真实存储硬件故障、AWS、最高容量/资源、W6及后续各门禁均保持未完成。

证据均位于主工作区`.test-artifacts/remote-network-closure-20261224/w6-runtime-close-integration-20261225/`：`runtime-close-candidate.json`、`runtime-close-approval.json`、`runtime-close-transport-result.json`、`runtime-close-transfer-manifest.json`、`runtime-close-receipts/`、`runtime-close-source-capability-notes.json`及`runtime-close-readonly-binary-capabilities.json`。原无故障采集与其离线更正未修改。

## 11. xattr启用构建成功，但私有view的ACL语义仍不满足

第10节之后另行构建了未修改源码、启用xattr的unionfs。首个临时include路径错误保留；新的纠正构建exit0，源码完整性、实际编译定义、运行库和清理核验通过。随后独立OS-only操作中，backing ACL返回ENODATA61，但view目录的access/default ACL仍返回EOPNOTSUPP95，所以没有进入正常控制或retained-FD/daemon故障步骤。

该负结果及22份回执经独立复核；没有重跑先前产品操作，也没有放宽ACL规则。内核与FUSE协议源码支持解释本次非initial user namespace中的限制，但不是前序产品syscall归因。详见[文件系统属性能力记录](2026-12-25-filesystem-attribute-capability.md)。runtime-close及完整W6仍待验收，不能拿“xattr已编译”代替真实ACL或关闭故障通过。

## 12. 新候选同时取得真实ACL兼容与OS关闭错误，产品结果仍待验

2026-12-25 13:58:35 +08:00，在新任务根使用独立核验的mergerfs2.33.5静态产物，真实backing/view的六次ACL查询均为ENODATA61，四组user属性往返通过；正常文件close0，另一文件unlink后仍可通过原FD读取，再对本次daemon执行PIDFD终止，FD6的单次close实际返回ENOTCONN107。

32份回执、16,556字节逐项匹配，父子清理证明完整；两次普通umount均0，没有lazy fallback，任务副本恢复0600。独立结果审查通过，后置指定PID和目录检查亦保留。产物来源、原获取封装失败、无发布者签名以及完整操作边界见[属性能力第5节](2026-12-25-filesystem-attribute-capability.md)。

这是**另一个独立OS操作**，没有调用AIH或原身份DB，不改写第10节的产品负结果。截至该次OS操作结束时，可进入新候选的产品集成审查，但尚无产品232字节runtime写入→同一生命周期Close失败→原生错误返回证据；后续独立产品操作与恢复见第13节，完整W6及后续门禁仍未签收。

## 13. 产品错误清理路径Close实证与独立恢复（原封装失败保留）

### 13.1 一次真实原生调用，不重放旧操作

使用新根`/tmp/aih-w6-mergerfs-native-close-20261225`，仅调用固定d7的只读原生capacity。原安装、checkpoint、同一identity.db inode与原目录flock保持既定约束；private view换为已独立验证的mergerfs2.33.5。旧无故障trace和reader按原哈希绑定，没有重采样或注入返回值。

**2026-12-25 14:08:46 +08:00**的封闭原生trace得到以下同一生命周期证据：

| 事件 | 实际记录 |
|---|---|
| 原生独占创建 | trace第2343行，FD13，runtime `bulk-spool-3579363939.tmp` |
| 可见路径删除 | 第2346行unlink成功 |
| 故障前真实写入 | 第2744行，同一FD13的pwrite64请求/返回均232字节，offset87696 |
| 故障 | 仅对本次登记的文件系统daemon发出PIDFD信号；daemon退出−9 |
| 后续写入 | 第2894行，同一FD13的pwrite64返回ENOTCONN |
| 原生Close | 第2895行，同一FD13生命周期close返回−1/ENOTCONN |
| 原生命令结果 | 对应write及close错误均出现在stderr；stdout无成功结果；第2916行正常exit1，不是watchdog杀死 |

封闭trace为230,352字节，SHA256 `94239fb8274728d21fefcfaef4558fd4090cc40076c277536cd7156c10516e7e`。最终reader校验完整、无归属问题，live触发前缀与最终trace一致。

**限定结论：runtime的错误清理路径会把真实Close错误传播到原生错误输出。** 本例后续Write与Close同时失败，不能升级为“所有写入成功、只有最终Close失败”的成功路径案例，也不证明其他所有Close入口、真实硬件故障或完整W6。

### 13.2 原封装为何仍然失败

故障后，原DB子挂载的普通及lazy卸载均exit32，报`Transport endpoint is not connected`；父view普通卸载exit32（busy），其窄范围lazy卸载exit0。后续backing/alias卸载成功，最终`remaining_mounts=[]`且owned handles为空，但此前DB路径卸载错误仍保留在`cleanup_errors`。

因此子namespace的containment判定仍为false并exit1，父进程113979按计划保留原目录flock，外层113978等待；没有把`target_verified=true`当作整套操作成功。该阶段只读快照仍与故障前完全相同。

### 13.3 独立恢复，不覆盖失败结果

另行审查新根`/tmp/aih-w6-retained-close-recovery-20261225`下的恢复操作，先冻结15个原始source/receipt输入。实时核验旧owner PID/start ticks及父子关系，确认namespace child113994已退出、inner无子进程、owner均在原namespace且无持有旧namespace的FD、原namespace无任务挂载，原目录及文件快照一致。

然后仅通过预先绑定的PIDFD终止指定保留inner，重新取得原目录flock并再次核对原字节；恢复本次文件系统副本为0600；确认旧outer没有子进程后终止它。没有新增故障、重新挂载、复制数据库、SQL写入、append或prune。

**14:18:20 +08:00**恢复exit0，固定原生postflight确认：

- checkpoint仍为`f63d07f922a3c4109b096935ed714c831ff74880e9f548814cebbc18cf921869`；
- capacity `reconciled=true`、counts仍`[0,1133,1133,0,0]`；
- witness clean；覆盖16项目录/文件的前后快照字节相同；
- 恢复summary在持锁状态下持久化，随后独立guard-release回执确认锁已释放；清理无deadline/owned handle。

13份恢复回执、7,125字节已独立复核。14:18:59的另一次只读观察确认五个指定PID113978/113979/113994/114006/114056不存在，原目录flock可取得，当前namespace无该任务挂载，副本mode0600且hash未变。

**原始失败未改写：** 产品namespace exit1、DB卸载失败，以及恢复终止保留owner后原transport的ssh_exit9、local wrapper exit1和`collection-incomplete`均保留。恢复exit0只属于新的恢复任务，不能写回为原封装通过。

证据：主工作区`.test-artifacts/remote-network-closure-20261224/w6-mergerfs-native-close-20261225/`中的`retained-operation-receipts/`、`recovery-readonly-01.json`、原transport结果；恢复证据在`w6-retained-close-recovery-20261225/remote-receipts/`、`collection-readback.json`和`result-review.json`。独立审查接受“错误清理路径Close传播下界＋原状态恢复”这一限定结论，完整W6、W7、RemoteFS矩阵、R16/R17/R18继续未签收。
