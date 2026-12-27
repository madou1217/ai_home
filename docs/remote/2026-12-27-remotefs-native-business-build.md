# 2026-12-27：RemoteFS 用于 ai_home 跨机原生构建

## 范围与当前状态

本记录把 RemoteFS 落到实际项目工作流：Mac 保留固定版本的 ai_home 源码，WSL 经原生 FUSE 读取，使用 Linux Go 编译 CLI 与 Server，产物只写回源码根下本任务的 ignored 输出目录；Mac 再直接读盘核对产物。不是 Mirror、源码打包上传、模拟文件操作或测试用例。

第三轮于 **2026-12-27 08:13:40–08:29:04（UTC+08:00）** 完成，外层执行器实际退出0。两个真实目标均构建退出0，WSL 与 Mac authority 的产物大小及 SHA256 一致，自有链路已收尾。结论仅为本固定提交、Mac→WSL 路径的真实原生构建闭环，不能把源码审查、mountready 或本次结果推广为其他业务与平台通过。

- 固定源码：`bf8fe3655244ae9f220b5e57c5ce64fde73e7cda`。
- 目标：`./cmd/aih`、`./cmd/aih-server`；Linux AMD64，`CGO_ENABLED=0`。
- Mac：原生 Connector，`--no-command`，不开放 authority RemoteExec / PTY / Provider。
- WSL：普通宿主 UID/GID 1000，私有 loopback Hub，`fuse.aih-remotefs`，`rw,nosuid,nodev,noexec`。
- 运行固定摘要的连接基础设施、经校验的 SDK 与隔离工具；新业务产物不执行、不部署，不替换现有服务。

本记录属于受限真实业务切片，不修改正式能力清单；不代表 W6、W7、完整 RemoteFS、AWS、R16–R18 或所有平台通过。

## 先满足身份与权限边界

### 一个导出根必须对应原来的状态与 workspace

Mac 原生写 authority 在导出目录自身的 `com.aih.remotefs.authority` xattr 保存身份绑定，绑定覆盖实际 root/state/workspace 及 journal/retained 身份。相同 Git commit 不意味着可用另一套状态接管相同目录；目录路径别名也不是新身份。

- 对已有项目持续工作：保留原来的物理根、私有 state、workspace 和 journal，不能只建新 home 后重新注册接管。
- 对本次独立业务验收：用 `git worktree add --detach` 建立同提交的独立物理 worktree，另建同卷、位于导出根之外的私有 state。新根必须有不同 inode 且没有旧 authority 绑定，不能使用 symlink 别名或旧根的子目录。
- 遇到 `authority binding differs; original private state and journal required` 必须停止。不要删除 xattr、数据库、WAL/SHM 或 retained 目录，不自动 adopt/ack/replay。
- 共享 Git object store 不等于共享 authority 身份。本次没有复制或解包整棵源码树；worktree 未获明确清理许可前保留。

依据：`internal/adapters/remotefs/{identity_unix.go,binding_common.go,binding_unix.go,mutation_unix.go,lease_unix.go}`、`internal/adapters/workspaceconnector/write_lifetime.go`。

### Linux 工具与挂载必须使用同一宿主用户

第一轮 Windows Go 经 WSL UNC 在 Set-Location 阶段实际返回 AccessDenied，构建未开始；本次不将其提升为所有 Windows/UNC 场景都不支持，也未归因全部鉴权细节。不要为绕开 AccessDenied 添加 `allow_other`、放宽 chmod 或使用宿主 root。本轮改用挂载所属 Linux 用户下的 Linux 工具链。

本轮使用任务私有的官方 `go1.27.5.linux-amd64.tar.gz`，70771336 B，SHA256：

```text
174b28eaedab04ef98bf14ee72d24122d14f66fcde618c76028b61d9f88fff91
```

官方 release 元数据和实际 archive 摘要已交叉核对。SDK 不安装到系统目录，不改全局 PATH。依赖只准备受校验的模块缓存；`github.com/zeebo/blake3` 的 local replacement 来自固定源码的 `third_party/blake3`，仍经 FUSE 读取，不另传项目源码。

## 实际操作入口

以下仅是全新、未绑定导出根首次注册的参数模板，不包含本次已消费的注册 code 或凭据。已有根的日常续接必须保留原 state/workspace，不能照此重新 enrollment。操作前分别确认实际 profile、独立目录和 workspace，不能把旧票据或本次目录直接重放。

1. 在私有 Mac home 中配置并选定能够通过认证访问目标 Hub 的 profile，然后发起一次新的 native enrollment。
2. authority 侧使用固定 bootstrap CLI，导出批准的根，显式禁用命令执行：

   ```sh
   "$MAC_AIH" workspace connect --native --server "$PROFILE" \
     --root "$PROJECT_ROOT" --state-dir "$STATE_DIR" \
     --no-command --approval all --code "$FRESH_ENROLLMENT_CODE"
   ```

   Mac 使用 `$MAC_AIH`、私有 Mac `AIH_HOME_DIR` 与目标 Hub profile；WSL 使用 `$WSL_AIH`、另一个私有 Linux `AIH_HOME_DIR` 与本地 Hub profile。`AIH_ENABLE_NATIVE_WORKSPACE=1` 等开关仅针对各任务进程配置，不能遗漏后使用默认个人配置。code 仅用于本次注册，不写日志、文档或 Git。成功后从实际 inventory 取得本次 workspace ID。

3. 在 WSL 同一普通用户的私有 home 中使用本地 Hub profile，启动原生 mount-only：

   ```sh
   "$WSL_AIH" workspace native --mount-only --ack-experimental \
     --server "$LOCAL_PROFILE" --workspace-id "$WORKSPACE_ID" \
     --mount "$MOUNT"
   ```

   `--no-command` 禁用 authority 命令执行，不等于只读挂载；`--approval all` 不是系统沙箱。输出目录限制由本次执行器与审查负责，不能理解为 FUSE 自动禁止其他目录写入。

   核对 `/proc/self/mountinfo` 确为 `fuse.aih-remotefs` 且保留 `nosuid,nodev,noexec`。`shadowPath` 的存在不是源码实际读取路径或 Mirror 的证据；编译 cwd 必须是这个真实挂载。

4. 输出只允许位于已核对非 symlink 且为空的本任务目录 `.test-artifacts/business-remotefs-native-output/`。不允许删除既有输出后当成新一轮，也不覆盖历史产物。构建参数由下一节约束；`$OUTPUT` 必须从本次 `$MOUNT/.test-artifacts/business-remotefs-native-output/` 和两个固定文件名生成，不接受任意路径。
5. 每件产物实际构建退出0后，分别在 WSL 与 Mac authority 直接读取相同文件，核对大小与 SHA256，再核对源码状态未变。
6. 不执行业务产物。先等待当前真实写者退出，再停 mount 并确认卸载，最后回收私有 Hub、Connector 和转发；保留每个实际退出码及真实 EOF。没有证据时继续持有收尾责任，不能用观测超时替代退出。

## 构建约束

本轮执行的每个 target 使用以下参数；`TARGET` 只允许 `./cmd/aih` 或 `./cmd/aih-server`，第二个 target 仅在第一个实际成功且控制通道仍有效时启动。

```sh
cd "$MOUNT"
env -i PATH=/usr/bin:/bin HOME="$TASK_HOME" LANG=C.UTF-8 \
  GOROOT="$SDK" GOMODCACHE="$MODCACHE" GOCACHE="$BUILD_CACHE" \
  GOTMPDIR="$BUILD_TMP" TMPDIR="$BUILD_TMP" GOENV=off \
  GOTOOLCHAIN=local GOPROXY=off GOWORK=off \
  GOOS=linux GOARCH=amd64 CGO_ENABLED=0 \
  GOMAXPROCS=2 GOMEMLIMIT=768MiB \
  /usr/bin/unshare --user --map-root-user --net -- \
  "$SDK/bin/go" build -mod=readonly -buildvcs=false -p=2 -trimpath \
  -o "$OUTPUT" "$TARGET"
```

- 上述可读模板不替代固定摘要执行器的身份校验与收尾控制。实际执行器还通过文件描述符绑定已校验的 Go 与 unshare 可执行文件，固定 SDK archive、VERSION、Go binary、go.mod 和 bootstrap 摘要，不仅依赖 PATH。
- 仅 Go 子进程进入新 user/net namespace。里面 UID0映射到宿主 UID1000，不是宿主 root；Hub/FUSE 留在原网络。现场已观察到 Go 与 Hub/FUSE 的网络、用户 namespace 分离，Go 的 cwd 是实际 FUSE mount。
- 不设置 `GOSUMDB=off` / `GONOSUMDB` / `GOPRIVATE` 绕过校验。缺少模块或校验材料时失败，不撤销网络隔离重试。本次 Go 日志中的 `downloading` 提示不被当作已联网成功的证据；隔离状态以实际 namespace 和固定执行路径核验为准。
- `-buildvcs=false` 避免把 Mac worktree 的外部 `.git` 路径当作 WSL 内可用的 VCS 环境，不修改源码或 Git 数据。
- 每 target 前要求 MemAvailable 至少2GiB；`GOMEMLIMIT` 是 Go 软限制，不是进程树/cgroup 的硬上界，不作为 W6/R16 资源验收。
- 当前 target 未退出时，取消只阻止后续 target；不发进程组信号，不在写者仍不确定时卸载。

## 本次尝试与结果边界

| 尝试 | 实证 | 结论 |
| --- | --- | --- |
| 第一轮：Windows Go 经 WSL UNC | 原生挂载成功，Windows Set-Location AccessDenied，构建未开始；原生链已收尾，Connector 退出1保留 | 失败，不放宽 FUSE 权限 |
| 第二轮：Linux Go，新状态但复用旧 authority 根 | Connector 退出1，报 authority binding differs；未挂载、未构建；worker/Hub/转发已回收 | 编排身份错误被安全门禁阻断，不是业务通过 |
| 第三轮：独立物理 worktree 与全新身份 | 两目标真实退出0，双端大小/摘要一致，源码状态未变，journal 无未决，自有链路收尾 | 本次固定提交的 Mac→WSL 原生构建切片通过 |

针对第二轮失败，第三轮采用独立 worktree 隔离身份，产品校验没有改变。旧 root 的 xattr、journal、consumed code 和失败原件保留。第三轮本地准备曾因 Python 无 `os.listxattr` 退出1；在同一已创建 worktree 上用系统 xattr 只读检查完成准备，未再建树或清除属性，该异常另有记录。

## 真实产物与收尾

本轮总时长约 **15分25秒**（含连接与收尾，不是性能验收）。CLI 于08:22:19、Server于08:28:54记录实际退出0，未向两个构建进程发送终止信号；没有自动重试业务构建。

| 实际业务产物 | 字节数 | WSL 与 Mac 相同的 SHA256 |
| --- | ---: | --- |
| `aih-business-linux-amd64` | 96,665,043 | `1c5327c82ce4efdb407daaaba6ec41797cd8e2d831c77404a3e344b7411d78c0` |
| `aih-server-business-linux-amd64` | 131,658,520 | `ade6e4284011cc41edb8117c0eea2031b7f86ffc1caea5af41e50a9dce6446d4` |

本轮 Mac 实际存放目录：

```text
/private/tmp/aih-business-native-v3-20261227.doto2o2d/source/.test-artifacts/business-remotefs-native-output/
```

这是本轮专属产物位置，不是下次复跑入口，也不是发行或部署目录。预构建 bootstrap 与以上业务产物单独记账；构建完成后仅读取文件校验，未执行业务产物。

收尾与最终取证：

- mount、Hub、worker SSH 和私有转发的实际退出均为0。Connector在所有者发出SIGTERM后实际退出130，按预审规则接受；**没有把exit1普遍放行**。外层真实退出0，事件记录无失败、无记录缺失，SSH stdout 实际EOF。
- 后续只读快照确认6个已知远端 wrapper/worker/Hub/mount/Go PID已不存在，目标挂载行及本次两个监听端口均无；4个已知本地PID亦不存在。这是限定本任务身份的检查，不声称整台机器无其他活动。
- Mac再独立读取两件产物核对摘要；authority worktree的HEAD仍为固定提交，Git状态仍为空。没有更改主仓库并行会话的代码。
- 在Connector已退出后，用固定Mac bootstrap与本任务私有home运行 **`workspace recovery binding`**（不是`recovery inspect`、adopt或ack）。真实退出0，`status=bound`、workspace匹配、marker等于expectedMarker；journal为version3、operations225、unresolved0。
- version3报告中`unclosedWriters`按源码的`omitempty`规则省略，表示计数为0；不是凭缺字段推断任意旧schema也无未关闭写者。该inspection可能取得短暂协调锁及维护SQLite读视图sidecar，不宣称绝对零文件系统副作用；没有逻辑journal修改或重放。
- 两个build stderr分别1519B、248B，保留原件，不以stderr非空认定构建失败，也不删除其中的下载进度信息。完整结果以真实exit和产物核验为准。

关键结果摘要：`business-result.json` SHA256 `4edfa76611b4e2f7942f0f3ae75239871ece1f4712a2b22ab9ca8ccb16822b15`；`business-events.ndjson` SHA256 `226aef5cb01c32b0e89fe7ff85966733c7253bc79d5f709c3179265f1746c03a`。Halley独立最终审查为限定业务切片PASS，报告`halley-native-business-review.json` SHA256 `04852875fb1022ee922e27b06cab24f95b9d304d5f6f238efb8c482042dd85de`；本次没有部署、没有运行Provider，也没有执行任何测试用例。


## 证据位置

证据根：`.test-artifacts/remote-network-closure-20261224/business-continuation-20261227/`。

- 父目录：固定源码/四件 bootstrap 构建、第一轮实际失败与收尾证据。
- `native-build-v2/`：第二轮固定源码审查、真实 events、失败 stderr、outer-exit/local postflight 与独立结果审查。
- `native-build-v3/`：新物理根记录、官方 SDK 元数据、工具链准备的真实退出/双EOF、运行输入摘要、固定 controller/worker 与独立源码审查、现场 namespace/cwd 快照及构建过程原件。

这些目录受 Git ignore 保护，不提交源码副本、凭据、SDK、二进制或临时脚本。待最终审查通过后，正式交付仅提交本说明及 closure 台账的本任务新增 hunk；不触碰并行会话的修改。
