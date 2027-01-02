# 2027-01-02 原生 QUIC 反向发起真实检查点

## 本次有限业务结果

- 固定 **Windows dial → Mac accept**，新 request/root `3a545374-7f65-4754-9e87-5904559acf45`；原 Main native **79514 exit0** 已收，原 result SHA256 **`89931c74654eaf5af9e5b9f3947da6c18f94ccdf0b8aa886dc00103002da2d8a`**。没有重放已消费29a、r2/r3/r4构建或cleanup claim。
- 两端通过原生认证 QUIC 各发送并收到 **65,536 B**，sameSocket gather/punch/QUIC、32 B 确认、双方 receivedEOF；payload SHA256 **`d870e0a995f0c13035294280b62b2999aceb9e6c5f6ae692718d2870576927be`**。SSH/SCP 仅部署及控制，未承载验收 payload。
- 原合同仅要求 **dial 侧观察正常关闭**：本次 Windows dial `peerNormalCloseObserved=true`，Mac accept `false` 原值保留，不写成两端均true。
- Main 先持有 Mac accept 原 Popen/PID，再派发 Windows dial；`readiness_ack_observed=false` 保留，**不把 PID/存活记成 accept-ready ACK**。
- 实际不同公网出口只是观测，不证明所有 NAT 类型、全矩阵的不同网络归属或三台物理主机；Mac coordinator 是另一 identity，不是第三物理端点。

## 原始收尾和资格边界

- 本地原 **17 child / 34 份 raw** 双 EOF/close、字节数/SHA 全核：**16×wait0 加 coordinator 预期 SIGINT wait130**，不是17全0。
- Windows setup 原5个 child 加 probe 原1个 native dial 均wait0、原流闭合；两原owner `WINDOWS_RELEASED`、owner_exit0、all_original_children_collected、journal_closed 齐全。不是由后观察者补原wait。
- data及retirement **2.343s**，发布前总耗时 **12.087s**，严格 gate 35,836,133,376 B / active floor 34,628,173,824 B 未降低。
- 复用原 c85 commit `c85e0d40976c676d6d969b91625c69f1ee41f58a` / tree `b43658bd3f7dfb051d0c4ad6d189e2f1cbe66472` 两制品及 BUILD_INFO，**没有新build，不重标最新Main或新远端Darwin/Windows资格**。运行前相关 CLI/core/network/networkfabric/go.mod/sum 共63 tree rows 与该资格相同，不替旧制品增加不相关Main功能。
- source manifest SHA `f1ef8b9f84709bc91a2ce048347d803086225ff44852c40ebed0713ed7aad6d9`，source 独审 `29fffb98b18e27071f095c434eb333f8ad227516bcc72d75d0503a3bb7740440`，bound manifest `e335b1a5c281e852d16183b2b65780bdb0b9d730879dcd7782ff53fd6b56b9d2`，bound 独审 `f9dd33c04aad515ef34d3b8f8ecac6d9d0d50bd11abb86dee91ad74abeb501ae`。这些 SOURCE_ONLY_PASS 不是 actual；本次独立 actual `original-once.actual-review.faraday.json` 已 **PASS / blockers[]**，SHA `d454f7e35b895bf5e688bd3c16131af57ee6e5a1d8fdf07cc9b0a10d1a85c06e`，只签本次反向 cell，不签全矩阵。

证据根：`.test-artifacts/grouped-closure-20270102/w4/native-reverse-candidate-20270102/3a545374-7f65-4754-9e87-5904559acf45/`，含 `original-once-receipt.main.json`、`once.original.stdout.private` / `once.original.stderr.private`、`preflight-source-and-resource.main.json`、fresh admission 与原source/bound reviews。原私有 runtime root/raw/result 保留。

## 与总目标的关系

- 现在已有 Mac dial→Windows accept（29a）及本次 Windows dial→Mac accept 两个独立发起方向的实际数据证据；双向 payload 本身不补任何反向格。**W4-09 仍不勾**：Mac↔Linux、Windows↔Linux 四个方向尚未运行，第三物理端点及网络/NAT归属尚未签收。
- Linux第三目标 c85 真机远端构建已独立actual PASS，详见 `docs/remote/2027-01-02-linux-remote-qualification-checkpoint.md`；不把build升级成上述四格runtime。临时源回收因`/proc`保护检查安全停止、0删除仍pending，独审只签安全停止，不写已清理。
- 原Todo仍 **37项/7组/13完成或历史限定/24未完成**；本次是现有 W4-09 的细分推进，不创建重复待办。原临时Edge连接不可用、Default支持式重连超时，本轮反向结果只先写仓库总账，未成功同步当前UI；不宣称服务端/常用配置永久留存。
- 下一步是 Linux worker/实际物理拓扑与四方向，再同业务 direct→relay→direct 续传与统一入口。**W4/W7/W8/W9仍OPEN，24/48h尚未开始**；不由两方向或Linux编译签整包/生产完成。
