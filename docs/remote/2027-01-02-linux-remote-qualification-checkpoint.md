# 2027-01-02 Linux 真机远端资格构建检查点

## 本次真实结果与范围

- 为后续 W4-09 选定 c85 统一源码的第三目标资格，实际在已配置 `model@www.desired.cn:22008` 的 Linux/amd64 真机执行一次 compiler；**没有本机构建、交叉编译、隐式 go test/vet 或新测试用例**，没有替换任何机器已安装 CLI。
- 精确 source commit `c85e0d40976c676d6d969b91625c69f1ee41f58a` / tree `b43658bd3f7dfb051d0c4ad6d189e2f1cbe66472`。这是同源历史资格，不重标最新 Main；不能把编译通过写成 Linux 网络 runtime、三物理节点或整 W4 验收通过。
- Go **1.27.5 linux/amd64**，使用远端已存在的工具链、module/build cache；`GOENV=off`、`GOWORK=off`、`GOTOOLCHAIN=local`、`GOPROXY=off`、`GOSUMDB=off`、`-mod=readonly`、CGO0 / linux / amd64、`-p 1`、GOMAXPROCS2 / GOMEMLIMIT2GiB，600s compiler / 900s owner / 8GiB 远端 floor 均保持。
- 新私有 HOME 磁盘 root：`/home/model/aih-build/aih-w4-linux-qualification-7c38ca49-6a43-46d6-87a0-4f6df4865306`。仅流式转运 c85 commit 加完整 tree 的 9,250 个 Git 对象，pack 82,385,269 B / SHA `4815732b50d06408998432898e83e7d412266155e26f4fd31cf4be5d344ba064`；不在本机保存 pack 或整树源码副本。新远端 bare Git 加 detached worktree，源码前后 clean。
- 原 Main native **5185 wait0** 已收；pack/SSH 两原 Popen wait0、pump joined、pipe/file close/fsync、group empty。远端 **14 个 helper 加 1 个 compiler，共 30 份原流**均原 wait0、双 EOF/close/fsync、原组空及 SHA 匹配。compiler 仅 **1 次，40.397s**；全过程约 57.464s，不把先前两个拒绝准入的 scope 算编译。
- ELF64 / amd64 产物 **104,188,684 B**，SHA256 **`e993367ec11d92f6f7b753f3e9fbcf939142bbc1e8d4593e79561ab286ef2b23`**；远端 `BUILD_INFO.json` SHA **`6c23e396d6870c1b4af8a78f77239e5963c631ebfac9c7a7cc3a31a743ed062b`**。BUILD_INFO 是资格判定前元数据，必须结合原最终 facts、SSH/dispatch/outer exit0 和实际独审，不能单凭该文件提前签成功。
- 远端初始 free 263,974,408,192 B、最终 263,530,741,760 B；Main 本机资源准入仍保持 35,836,133,376 B gate，不因远端构建或清盘而降门槛。

## 两次先前拒绝准入及根因

1. **r2 / original native72392 exit1**：pack wait0、SSH wait1、remote builds0/helpers[]，`remote disk floor` 拒绝。只读 mount 原件确认 `/tmp` 总量 8,063,012,864 B，本身低于 8GiB floor；HOME/`aih-build` 是另一真实磁盘挂载，可用约 265.6GB。修正为新 HOME root，不降低门槛、不清 peer cache。原已消费 r2 不重跑。
2. **r3 / original native84399 exit1**：原 **11 个 helper、22 份流**成功，不是14个；source/tree/fsck/clean 已核，但原 ps 实际存在 4 Go 加 9 compile producer，因此 builds0、严格拒绝 compiler，未杀同伴。随后有限只读四次样本自然降至一个 Go，再在新 r4 dispatch 前 fresh 实证 Go0/原 SSH wait0 后才准入；r4 内部也重新核 producer。原已消费 r3 不 resume。

r2/r3 的失败与原字节全部保留，不能回写成 PASS。r4 source 独审 SHA `b39e9b672ea40cad860099b6ffd918c0a4c29053a2f9e9aee05d1c0f21a15936` 是 SOURCE_ONLY_PASS，独立 actual 另行签收。

## 当前交付与剩余边界

- 独立 actual 审查 `r4/remote-build.actual-review.faraday.json` **PASS / blockers[]**，SHA `6d15006f52d832640792affd90cbe47c05369fd39dbd4ce7f5efe29cd1baadb8`；仅签本次 c85 Linux 真机远端资格，不签 Linux 网络 runtime、三节点或最新 Main。证据根 `.test-artifacts/grouped-closure-20270102/w4/remote-linux-qualification-20270102/`，r4 的 `dispatch.actual.json`、`ssh.original.stdout.private`、`original-build-receipt.main.json` 与 `remote-build.source-review.faraday.json` 绑定。
- binary/BUILD_INFO 保留供后续绑定；仅回收三 owned scope 内 7 个精确 source/repo/pack 的候选，经独立 SOURCE_ONLY_PASS 后实际执行，但同用户 `/proc` cwd/fd 受保护进程检查出现 `PermissionError(13)`，于删除前安全停止。原 Main native76438 exit1、SSH 原 wait1、输出原件闭合；`actions=[]`、`removed=[]`、`pending_action=null`，**实际删除0项**。没有绕过权限、重放 claim、清远端共享 Go cache 或同伴目录。三 scope 的临时 source/repo/pack 仍保留、回收未完成；不为清理而破坏所有权检查。
- Windows↔Mac 29a 的 W4-06/07/08 限定签收与总账已经 scoped commit `4076066032e523894d95dab3543edb385e21abca` 并真实推送、核远端包含；原交接只追加，历史失败保留。
- Todo 仍 **37 项 / 7 Group / 13 已完成或历史限定 / 24 未完成**。此前在原连接 Edge 已真实通过产品 UI 更新并刷新回读；该临时会话后来不可连，本轮 W4-09 最新 Linux 备注未成功写入 UI。对常用 Default 的支持式扩展连接尝试 30s 超时；未新开浏览器、重建重复任务、登录或使用 OS 自动化，也不把旧临时回读当永久留存/服务端同步。
- 接下来按单一原子推进：先保留明确阻塞的临时源回收项，继续 Windows dial→Mac accept 角色反转与 Linux worker 接线/物理拓扑核实。角色反转新候选 `3a545374-7f65-4754-9e87-5904559acf45` 已冻结、manifest SHA `f1ef8b9f84709bc91a2ce048347d803086225ff44852c40ebed0713ed7aad6d9`、runtime_binding=null，source 独审待签，0运行；不能把候选或 PID 存活签成 accept-ready ACK 或反向通过。PUBLIC 出口不同不等于 NAT 类型证明，双向 payload 不补反向 dial 格；coordinator identity 不算第三物理主机。
- **W4/W7/W8/W9 仍 OPEN，24/48h 尚未开始。** 不用构建或两端 once 替代全部有序方向、不同网络/NAT、同业务 direct→relay→direct 续传或生产交付。
