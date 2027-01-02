# 2027-01-02 本地磁盘恢复检查点

Owner：Main。范围：用户明确要求的本机缓存、已不用的构建中间物及可安全释放的临时 worktree。**不是 W4/W7/W8/W9 业务签收。**

## 为什么构建移到远端后，本机仍缺盘

1. 盘点时本机 Go build cache 约 24.58 GiB；只把后续构建移走不会自动删除旧缓存。本轮还实际看到共享工作区短暂本机 Go 编译进程，因此不能假定本机已经完全停止构建。未杀同伴进程。
2. yibi 总目录约 100.26 GiB，其中 `.runtime` 约 98.43 GiB，`ui-fidelity-20261225` 约 91.60 GiB。这里不是单一构建缓存：包含大量 APK/HAP、截图、日志、验收原件及归档。
3. yibi 的历史脚本曾把远端 `ModuleCache/Index/Intermediates` 打成归档下载回本机；部分还把 `Build/Products` 一起打包。远端清掉缓存、本机长期保留备份，会继续积累容量。最初只授权缓存时不能按名字整包删；本轮用户随后明确授权本机 APK/HAP、截图、日志及验收包也可删除，扩展清理按该新授权执行，不再以旧证据保留要求阻塞。
4. ai_home 的 `scripts/postinstall.js` / `scripts/postinstall-go-core.js` 仍有缺制品或具备工具链时自动本机构建的入口。这是需要后续迁移的风险入口，不代表已证明本轮所有新增缓存都由它们触发；本次未执行 install，也未擅改这些产品脚本。
5. 原 W4 资源 gate 约 33.375 GiB，其中 32.25 GiB 为保留 floor，另有 1.125 GiB scratch/output 预算；**不是一个任务实际要消耗 33 GiB**。本轮不降 floor、不用清盘结果冒充资格构建或真实运行成功。

## 已实际执行的清理

| 范围 | 实际结果 | 边界 |
| --- | --- | --- |
| 冷 Go build cache | 精确删除 22,965 个旧叶，原 allocated 合计 13,430,947,840 B（12.509 GiB） | 保留热缓存、module/fuzz、活跃缓存、原制品/BUILD_INFO；不是整目录 clean |
| 已合 Main 临时 worktree | 删除 3 个 clean、无占用的实体树；移除 16 个目录已不存在的登记 | 不使用 force/prune/reset/rebase |
| 已合临时 branch | 删除 17 个已合临时分支 | 仍保留 Halley/Curie 未合提交及无法证明 clean 的 relay 树 |
| yibi 纯缓存与 Java 中间物 | 已删 68,555 叶，1,649,610,752 B（1.536 GiB） | 4 个纯缓存归档 + 68,551 个旧 `.class`；原 native14501 exit0，stop/pending/close_errors 无 |
| yibi 本机历史安装包/截图/日志/验收归档（新授权） | 已删 31,556 叶，89,132,437,504 B（83.011 GiB），原 native27880 exit0 | 仅 Yibi 指定历史产物与两个 generated build root；源码、输入集、SDK、密钥、活跃文件排除 |
| yibi 生成验收报告/结构化日志 | 已删 3,384 叶，358,936,576 B（0.334 GiB），原 native9531 exit0 | 仅历史 report/verification/manifest 等生成结果；36 个源输入 manifest 已精确排除并核 SHA 保持 |

Go r5/stage2 因新 producer 或占用快照过期严格 stop，原 native outer exit1 保留；stage3 exit0。不能将三段都表述为 exit0。stage2 的 pending intent 未执行 unlink，后续名单排除该名字，没有重放。3 个已删缓存名字后来被同伴以新 inode 重建，未二次删除。

yibi 本轮三段合计删除 **103,495 叶，91,140,984,832 B（84.882 GiB）**；加上冷 Go cache 合计约 **97.390 GiB**，不含 worktree 清理，均为删除前 allocated 块数估计。

## 保留范围

- yibi 主工作区源码、当前未提交/未跟踪改动、Git index、密钥、输入数据与 SDK。纯缓存阶段还保护了全部安装包/截图/日志/验收归档；用户后来明确授权这些**本机历史产物**也可删，因此不再将旧阶段的保留范围冒充当前禁止删除要求。远端机器不在删除范围内。
- ai_home 原 W4 两 binary、两 BUILD_INFO、七冻结 driver 输入；未合 Git refs、当前业务运行数据、活跃 owner 证据。
- `.test-artifacts/` 不进行整目录清空。总交接 CLEAN-01/02 仍保留未完成状态；已完成本轮子集不等于所有闭环后最终清理已完成。

## 后续执行位置

按用户决定，构建、交叉编译、打包及会隐式编译的命令在已核实的 remote Windows/Linux/Mac 执行。本机只编辑、调度、浏览器验收和必要运行；localhost/本机 SSH 回环不冒称 remote。远端离线明确阻塞，不回退本地。只带回必要制品与不可再生证据，不再长期带回整源码、依赖及远端缓存。

旧 c85 两制品保留原资格身份，不能改标签当作后来 Main 或远端新构建。清缓存后本轮没有自动重建、没有新增测试用例、没有启动新的 24/48 小时时钟。

## 原始证据

证据根 `.test-artifacts/disk-recovery-20270102/`（ignored，不提交原证据）：

- `disk-cleanup.actual-summary.json`：Go 三段实际计数、原 wait/stream 边界、容量及新 inode 保留。
- `worktree-cleanup.actual.json`：精确 worktree/branch 动作、命令结果、保护列表。
- `protected-current-w4-inputs.retention.json`：11 个当前 W4 源/制品/BUILD_INFO 的真实 SHA 保留。
- `yibi/archive-cache-classification.json`、`yibi/pure-cache-archive-content-recheck.json`：完整 tar header 分类，无解压；host 六个精确 cache root 的 431 个文件逐字节 SHA 与原 manifest 一致。
- `yibi/exact-yibi-cache-plan.json`：纯缓存已执行名单、每叶 SHA/inode/元数据与目录身份；SHA `a0e2e4a4f80f78a1b5cd7d6b032ae2989bf9b6d1df20394b5acb860f08cd3e69`。
- `yibi/yibi-cache-cleanup.source-review-r3.faraday.json`：独立 source PASS/blockers[]；原 v1/v2 BLOCKED 报告保留，没有执行被拒脚本。
- `yibi/exact-yibi-cache.actual.json` / `exact-yibi-cache.native-receipt.main.json`：实际 68,555 叶全缺失，168,536 个非目标文件元数据逐项摘要完全一致，Git/dirty/index 字节不变，14 组原 ps/lsof/ps guard 的 wait/流 SHA 逐项核实。
- `yibi/user-authorized-local-artifacts/exact-yibi-local-artifacts-plan.json`：用户新授权后的本地历史产物r2 精确元数据名单（文件名 `exact-yibi-local-artifacts-plan.r2.json`），SHA `988b5a3b403a5c9eb956f0f8d31e4c74f66e7b55e1cfcc2ff580a128c059e1fe`。该阶段是明确丢弃内容，不读取 83 GiB 原文件仅为计算 hash，也不声称继续保留已授权删除的原验收内容；计划 SHA、路径及 inode/mtime/size/blocks 等严格绑定。

最终只读样本：yibi 约 15.38 GiB（原约 100.26 GiB），`.runtime` 约 13.66 GiB；Data 盘可用 134,315,573,248 B（约 125.09 GiB），使用率由约 94% 降到 72%。这是指定时间的共享盘样本，不是容量保留承诺。

- `yibi/user-authorized-local-artifacts/authorized-artifact-disposal.source-review-r2.faraday.json`：新授权范围独审 PASS/blockers[]；原 v1 曾发现 13 个误归类的 `scan-fixtures` 输入文件，r2 已全部排除，0 新增目标。
- `yibi/user-authorized-local-artifacts/exact-yibi-local-artifacts.actual.json` / `exact-yibi-local-artifacts.native-receipt.main.json`：31,556 叶均真实删除；Git/dirty/index 完全不变，137,465 个非目标文件元数据摘要完全一致，13 个输入 fixture SHA 不变；stop/pending/close_errors 无，11 组 ps/lsof/ps 原流已逐项核 SHA。

- `yibi/user-authorized-acceptance-reports/acceptance-report-disposal.source-review-r2.faraday.json`：生成报告范围独审 PASS/blockers[]；旧 v1 BLOCKED 保留，36 个源码输入 manifest 排除。
- `yibi/user-authorized-acceptance-reports/exact-yibi-acceptance-reports.actual.json` / `exact-yibi-acceptance-reports.native-receipt.main.json`：3,384 叶全删，134,081 个非目标文件元数据摘要完全一致，Git/dirty/index 不变，36 源输入 manifest SHA 保持；原 native9531 exit0、stop/pending/close_errors 无。前置检查曾因 review 文件尚未写入而 exit1，未启动 executor、0 删除，拒绝原记录保留。
- `final-authorized-cleanup.actual-summary.main.json`：三段 yibi 与旧 Go/精确 worktree 的实际汇总；各段 wait 与异常边界独立保留。

整盘可用空间是共享、动态观测；每叶 allocated 是删除前账面块数，二者不可直接等同，也不能把所有整盘变化独占归因于本次维护。
