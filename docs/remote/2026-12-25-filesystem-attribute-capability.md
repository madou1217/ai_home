# 2026-12-25 W6文件系统属性能力核验

**最新补充：精确的mergerfs 2.33.5产物已取得私有OS属性兼容及真实Close错误的正向结果；此前unionfs负结果继续保留。这不是完整AIH Close验收；后续仅错误清理路径的原生传播下界已另行实证并恢复，详见关闭记录第13节。没有修改产品源码、ACL校验或原始身份数据。**

## 1. 范围与前序边界

- owner：Codex `01a2a883-391b-7241-8b80-a81cd6cc89d4`；主工作区`/Users/model/projects/feature/ai_home`，文档在临时worktree中编辑。
- 前序stock unionfs产品集成在runtime spool创建前返回`operation not supported`；该次操作、claim和失败结果均保留，未重放，见[关闭记录第10节](2026-12-25-native-close-cancel.md)。
- 为分开“没有编译xattr支持”和“实际挂载协议不满足ACL语义”，本轮只构建原版文件系统并使用新的私有OS目录验证。未运行AIH命令、未访问identity DB、未改变原来的容量/消息/老化任务。
- 本轮所有脚本、依赖输入、二进制与原始回执均在主工作区`.test-artifacts/remote-network-closure-20261224/`下记录，不提交这些文件，不新增单元测试或模拟返回值。

## 2. 先失败、再独立纠正的构建记录

首个已审查构建于12:44 +08:00执行，configure成功发现`sys/xattr.h`；编译因临时include搜索路径缺一级而报：

`fatal error: fuse/fuse_common.h: No such file or directory`

该构建exit1，未生成可交付artifact；43份回执合计10,184字节已核对。临时源码/依赖/构建目录删除、owner退出；源归档和失败日志保留。它没有到达成功构建的源码完整性及宿主后置核验阶段，不能补称这些门禁已通过。

随后在**新的任务根和claim**中，仅修正临时`CPATH`，同时包含`sysroot/usr/include/fuse`和`sysroot/usr/include`，并预检两个头文件。原版源码未编辑，前一失败根未重用。

2026-12-25 **12:47:25–12:47:31 +08:00**第二次独立构建结果：

| 检查项 | 实际结果 |
|---|---|
| 依赖 | 8个固定版本包、合计8,668,332字节；绑定到已验证签名的2个InRelease与3份Packages索引，下载后逐包校验size/SHA256 |
| 执行 | configure、compile、外层均exit0；无系统包安装、无全局配置修改 |
| 原版源码 | 58个文件的构建前后摘要一致，原归档保留 |
| xattr编译 | `WITH_XATTR=ON`、`HAVE_LIBC_XATTR=1`，实际定义含`-DLIBC_XATTR`且没有`DISABLE_XATTR`；产物存在相关动态符号 |
| 运行库 | 清除构建环境后解析为已记录的宿主libfuse2、libc与ELF loader；路径/摘要匹配，没有临时目录依赖 |
| 宿主与清理 | 所列包状态、工具/库摘要前后相同；临时源码、依赖、构建树均删除；清理及时、无deadline或剩余句柄 |
| 回执 | 54文件、166,598字节逐文件摘要匹配；收集时原owner和临时树不存在 |

产物是**任务自行构建的、启用可选xattr的原版源码artifact**，不是之前Ubuntu的stock binary。大小126,656字节，SHA256：

`e9e1ab5f9434639c6465f0cf81d0bcb19d06a6ad37932ae18b3e58b46dbbe5a5`

构建有界：并行job=2、总时间600秒、每进程地址空间1GiB、单文件64MiB，以及工作/证据/artifact逻辑字节预算。外部子进程的空间增长按采样观察，**不是总内存或物理磁盘硬峰值保证**。编译warning原样保留，不称warning-free。

## 3. OS属性前置失败，故未进入关闭故障阶段

2026-12-25 **12:56:27–12:56:29 +08:00**，使用该固定artifact，在全新的私有user/mount namespace中挂载64MiB tmpfs与FUSE view。user映射、传播私有化、runtime库和artifact摘要均按操作约束核验。

| 实际检查 | 结果 |
|---|---|
| Backing目录FD：access/default ACL | 都返回真正的`ENODATA`，errno61 |
| Backing普通文件FD：access ACL | `ENODATA`，errno61 |
| Backing目录/文件：user属性往返 | 实际set/get/remove通过 |
| View目录FD：access/default ACL | 都返回`EOPNOTSUPP`，errno95，**不满足产品要求** |
| View目录FD关闭 | 单次close返回0；只是该属性检查的清理，不是后续正常控制文件的测试 |
| View文件、view user属性往返 | ACL门禁已先失败，未执行；不能称user属性往返失败 |
| 正常控制文件、retained FD、daemon故障 | 均未进入；`fault_triggered=false` |

父/子结果均为`inconclusive-os-capability`，外层exit1而非超时。22份回执、7,930字节的哈希已独立核对；父/子清理记录通过、无剩余scoped mount/owned handle、无deadline。唯一显式普通umount回执为backing/exit0；view在daemon清理后未进入卸载分支，不能编造view卸载命令，也未使用lazy fallback。原owner不存在是12:58:06 +08:00收集时的观察，不是后续reviewer重新做的远程检查。

## 4. 协议解释与下一候选边界

实际内核为`6.6.87.2-microsoft-standard-WSL2`。已固定对应Microsoft内核tag的`fs/fuse/acl.c`、libfuse2.9.9协议header/INIT源码，并记录大小、URL和摘要。内核的相关拒绝条件包含**未协商POSIX ACL且处于非initial user namespace**；不能泛化为所有宿主挂载都拒绝ACL。

保存的libfuse2.9.9 header声明协议7.19，INIT路径没有较新的POSIX-ACL能力协商项。该机制与本次私有映射namespace内的errno95结果一致，说明“编译xattr处理函数”不等于“已具备所需协议能力”。这仍不是现场kernel分支/协商trace，更不能倒推前序产品错误已经定位到某个确切syscall。

后续只能选择实际能协商所需POSIX ACL并实现flush的文件系统，再以相同真实ACL谓词验证；不能退出隔离改做宿主全局挂载、跳过ACL检查或伪造ENODATA。Mergerfs2.33.5源码虽然有可选POSIX ACL请求和flush实现，但默认选项关闭；本机APT候选却为2.33.3-1。**不同版本、不同构建不可互相代签能力；截至本节的unionfs核验结束时，没有批准或执行替代候选。随后独立完成的mergerfs验证见第5节。**

这些是辅助挂载工具的能力结果，不是AIH RemoteFS的同等故障结论。runtime Close错误、完整W6、W7、RemoteFS矩阵、R16/R17/R18及生产门禁仍未关闭。

## 5. 证据索引

相对主证据根：

- `w6-runtime-close-integration-20261225/`：计划v1/v2、APT签名/包输入和宿主工具只读核验。
- `w6-xattr-capability-20261225/`：首个失败构建、原始输入与43份回执。
- `w6-xattr-capability-v2-20261225/collected/`：成功构建回执、artifact及`BUILD_INFO.json`。
- 同目录`build-transfer-manifest.json`、`build-result-review.json`：成功构建的独立复核。
- 同目录`capability-receipts/`、`capability-transfer-manifest.json`、`capability-result-review.json`：真实属性检查、失败与清理结果。
- 同目录`protocol-source-audit/manifest.json`、`protocol-capable-package-metadata.json`：精确源码和未验证候选版本信息。

## 5. 精确mergerfs产物的OS前置通过，产品门禁不升级

### 5.1 离线产物与前序失败的边界

使用upstream **2.33.5 static Linux AMD64**发布产物，不是本机APT的2.33.3-1。固定release ID为64356915、asset ID为62452880，归档2,829,155字节，SHA256为`efa4719c0609ee6e612b0bad53335dd99418f2893c792e01617433a7f8adba30`。

第一次获取封装完成下载后，因为实际归档为GNU tar而非其要求的严格USTAR，原封装exit1；保留其claim和失败回执，**没有重新下载或把该次exit改成0**。随后对同一归档离线检查：9个成员，6目录、3普通文件，无链接/稀疏/扩展成员；仅提取指定mergerfs成员。没有提取或运行归档中mode04755的fusermount helper。

提取出的唯一二进制8,614,024字节，SHA256：

`fb02bb880a3adf8e3100fd4af6f3f903897e995e5803d7e5fe9bb46090028c28`

独立静态核验为ELF64 little-endian x86_64、ET_EXEC、9个program headers、入口0x407890，没有PT_INTERP/PT_DYNAMIC或声明的DT_NEEDED。本地产物一直保持0600。**发布者未提供可用的digest/signature；本地SHA和静态元数据不能冒称发布者签名或运行兼容性证明。**

### 5.2 真实私有OS操作与结果

完成单独的操作审查后，于**2026-12-25 13:58:35 +08:00**在新根`/tmp/aih-w6-mergerfs-capability-20261225`取得以下结果。没有调用产品、没有读取原身份DB，也没有重跑此前产品操作。

- 原uid1000映射到新user/mount namespace内uid0，挂载传播设为private；64MiB tmpfs backing与FUSE view均限制nosuid/nodev/noexec。
- mergerfs单一普通backing参数；显式`posix_acl=true,xattr=passthrough,threads=2,minfreespace=1M`，关闭page/writeback及本次所选属性/目录项缓存。不使用allow_other/allow_root，不替换任何系统调用结果。
- 仅远端本次任务副本在执行前0600→0700，清理证明后恢复0600；不修改本地制品或宿主配置。

| 真实检查 | 结果 |
|---|---|
| backing/view目录：access/default ACL；两端文件：access ACL | 6次都返回真正ENODATA61 |
| backing/view × 目录/文件user-xattr | 四组create/get/remove/缺失复核通过，属性FD关闭均为0 |
| 独立正常文件：write/fsync/unlink/close | 可见路径确已删除，close0 |
| 另一文件：write/fsync/unlink后同一FD读取 | 原始内容仍可读 |
| 终止本次注册的foreground daemon | PIDFD仅指向PID113785，退出−9 |
| retained FD6单次真实close | **−1，errno107 ENOTCONN**；未重试或改写结果 |
| 清理 | view与backing普通umount各exit0，无lazy fallback；父子均无残留挂载/owned handle或cleanup deadline |
| 封装 | native OS、远端外层及SSH均exit0；32份回执、16,556字节完整核对 |

独立结果审查通过。13:58:49 +08:00的另一次只读后置观察中，四个指定PID113780/113781/113782/113785均不存在，两任务目录为空，当前namespace无该任务挂载，制品hash未变且mode0600。该现场观察限于这四个PID；其他辅助进程的回收依据封装的owned-process回执，不能混为额外现场逐PID核验。

证据位于主工作区`.test-artifacts/remote-network-closure-20261224/w6-mergerfs-capability-20261225/`：离线提取`elf-extraction/`、独立静态审查`static-artifact-result-review.json`、OS操作`os-probe/remote-receipts/`、后置`os-probe/postflight-readback.json`、独立结果`os-probe/os-capability-result-review.json`。传输中原样保留SSH/WSL环境warning，不称warning-free。

**本节只补齐了可用于后续产品集成的属性与关闭报错前置。** 截至本节OS操作结束时，尚未把真实Close错误归属到AIH runtime spool并证明其原生错误传播；随后新审批产品操作及独立恢复已给出限定下界，见[关闭记录第13节](2026-12-25-native-close-cancel.md)。原身份/副本/witness保护没有降低。W6、W7、RemoteFS完整矩阵、R16/R17/R18和生产状态均不因此签收。
