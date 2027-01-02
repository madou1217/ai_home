# 2027-01-02 · Windows ↔ Mac 原生双向传输实际检查点

Owner：Main。原始运行开始：**2027-01-02T17:59:00.307332+08:00**；本检查点整理：2027-01-02 20:18:14 CST。

## 结论和任务范围

**W4-06 / W4-07 / W4-08 三个既有小项按独立复核的有限范围完成。W4 整包仍 OPEN。**

| 小项 | 已实证 | 不包含 |
| --- | --- | --- |
| W4-06 | 新鲜29a入口原始流立即留存、本地原工具及子进程收齐、Windows 两 role 原 owner 释放 | 不修补或升级旧 b154 失败原件，不重放 consumed claim |
| W4-07 | 原 c85 两 binary/BUILD_INFO/source/bound 独审绑定及本次 fresh 严格资源准入 | 不代表最新 Main 资格、不代表新远端构建、不保证未来容量 |
| W4-08 | 本次 Windows accept / Mac dial 原生认证 QUIC，两端各收发 65,536 B、SHA 一致、32 B 确认和 EOF | 不代表反向 dial/accept、三物理节点的所有有序组合或全 NAT 类型 |

总账仍 37 项，现为 **13 完成/历史限定，24 未完成**；这不是 W 包完成率。W4/W7/W8/W9 四包仍 OPEN，24/48h 验收未开始。

## 原件与收尾

- 新 request：`29a817fe-3217-4d42-81d9-698725d96f34`。原 native 外层工具 **48213 / wait0** 已收；stdout 433 B、stderr 0 B。原事实文件不回写外层 session，而以独立收据绑定。
- 原结果：`/private/tmp/aih-w4-native-pair-29a817fe-3217-4d42-81d9-698725d96f34/result.json`，SHA256 `489ff2a0c398e2b61e29c8dc6e8965934b3a7a1d9b117f7fd0ac2693f10f09cc`。
- 本地 17 个原子工具均双 EOF、原 stdin/stdout/stderr close，无 overflow、deadline/abort 或 close error；34 个原流文件逐项 bytes/SHA 核实。**16 个 wait0；coordinator 为预期 SIGINT 收尾 wait130**，原 terminal `ok/controlOnly=true`。不能写成 17 个都 exit0。
- Windows 原 5 个 setup 子工具及 1 个 native 子工具均 wait0/双 EOF/close。setup 和 probe 各有原 `WINDOWS_RELEASED`、`owner_exit=0`、`all_original_children_collected=true`、`journal_closed=true`，分别基于已绑定 marker 和 probe 原件收齐；不是后来观察者替代原 wait。
- 两端实际数据路径复用各自同一 UDP socket 执行 gather/punch/认证 QUIC，SSH 只承载控制；双方载荷 SHA256 `5681894e5dc38b4d8bfb1057e9bbdb5cd63c08d36802130d56f16b5f5c68f5db`。
- 两端都收到 EOF；按原冻结合同，**Mac dial 观察到 peer normal close 为 true，Windows accept 该标志为 false**。该非对称原值保留，不能描述为两端该标志均 true。
- 实际观测到不同公网 IPv4 出口，只是本次观测，不推断全部 NAT 类型或后续网络稳定性。coordinator 是 Mac 上独立身份而不是第三物理主机。
- 数据及收尾窗口 **2.697 s**、发布前总时长 **13.212 s**。初始 free 134,344,028,160 B、最终 134,342,205,440 B；既定 gate 35,836,133,376 B / active floor 34,628,173,824 B 未降低。

## 资格与证据链

- 复用原资格 commit `c85e0d40976c676d6d969b91625c69f1ee41f58a` / tree `b43658bd3f7dfb051d0c4ad6d189e2f1cbe66472` 的两制品。它们仍是历史本机构建/交叉编译产物，本次**没有新构建**，不能改标签声称最新 Main 或远端 Windows 资格。
- 当前实际运行前 Main `de901274d33bf056533712672a161b1106e5a61c` 的相关 CLI、`core/network`、`internal/runtime/networkfabric` 和 go.mod/sum 与上述资格源一致。只证明相关源一致，不把不相关新功能追加到旧制品资格。
- 冻结 source 独审 `d810c911c4270d188113b02fc989b67293288b643dd6f90b6401158aa61a357a`；bound 独审 `49677491032ef359e96d1344d3bdf2adce05d1bd4a644a0c45c390238e71d165`。两者为 SOURCE_ONLY_PASS，不单独代替实际验收。
- 本次独立实际审查 `original-once.actual-review.faraday.json` SHA256 **`812261f335fd9b85a866bfcdd3d1a10a4ec138c8f025493fdaadee2f3ade1c7e`**，PASS/blockers[]，逐项限定 W4-06/07/08。
- Confucius 原独审尝试实际 503 / No available Codex account，原错误与 request ID 保留，不算其已审；真正签收来自上述 Faraday 实际独审。

证据根：`.test-artifacts/grouped-closure-20270102/w4/continued-after-disk-20270102/`：

- `preflight-readonly.main.json`、`network-source-equivalence-runtime-supplement.main.json`；
- `once.original.stdout.private` / `once.original.stderr.private`；
- `original-once-receipt.main.json`、`original-once.actual-review.faraday.json`；
- 原结果引用的私有 raw/journal/marker 保留，不提交凭据或私有 identity Home。

## 已继续推进的下一步

1. 清盘维护检查点 commit `8c0f2b104ca3fb04eaf38490261d2e30917c7955` 已通过受管命令级出口推送；原直接 push 网络超时保留，远端 main 包含该提交已实证。未改全局 Git/SSH/系统代理，未回退同伴代码或索引。
2. W4-09 第三物理 Linux 真机已用原已配置严格 host key 登录、只读核实 Linux/amd64，Go **1.27.5** 在 `/home/model/.local/go/bin/go`，现有 module/build cache 可用；不需要重装工具链，不回退本机构建。此前“PATH 无 Go”不等于该机未安装 Go。
3. 正在准备精确 c85 资格 Linux 远端构建：只流式发送完整 Git 对象到新远端临时 bare repo，再用 detached worktree；不复制本地源码树、不重用未证实的远端源码目录、不改已安装 CLI。此检查点时尚未启动 compiler，不能算 Linux 资格或三节点通过。
4. 后续仍需三物理节点/不同网络的全部有序方向、同业务 direct→relay→direct 恢复续传、统一产品入口，然后 W7 接入与 W8 真正连续时钟。不能拿当前两端一次通过代替这些需求。
