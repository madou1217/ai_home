# W6 容量诊断 CLI：路由预算、耗时评估与当前构建补证

日期：2026-12-28。范围仅为真实 `history-segment-authority-capacity` CLI 路由；**不是完整 W6、W7、最大容量或生产验收**。原交接 §5.3(2) 要求评估实际资源和耗时，不要求先证明加速，也没有规定一个新的 RSS/耗时硬阈值。

## 1. 本次结清什么

| 项目 | 结论 | 不能外推的范围 |
|---|---|---|
| 固定2204行/2代容量诊断路由预算解释 | Curie：`PASS_SCOPED_CAPACITY_ROUTE_BUDGET_EXPLANATION` | 不是全进程最坏资源上限、硬预留或所有调用方验收 |
| 同路由小负载耗时评估 | Arendt：`PASS_SCOPED_CAPACITY_ROUTE_TIMING_EVALUATION` | 已有20–40ms耗时增加，不是性能提升；热路径/大负载/其他平台未据此签收 |
| 当前固定提交三目标官方构建 | `PASS_BUILD_ONLY`，三条原构建命令均exit0 | 不含产品运行、WebUI、手册、签名、安装、部署与生产放行 |

旧 run6 终态中的 `budget_pass=false`、`full_W6_accepted=false` 和其原始 `measurement_accepted=false` **保持原样**。这里新增的是后续独立解释与限定评估，不改写过去回执。总体工作包计数不变。

## 2. 实际入口与所有权

调用为 `SegmentAuthorityCapacity -> openSegmentMaintenance(..., durable=false) -> loadRuntimeRuns`。本路由只有一个根 pair，generation 子对象共享同两个 archive 目录 lease；non-durable 路径不建立常驻 source-member pins。

- 进入 loader 前没有调用方保留的另一份完整 index，故本入口 `H_B=0、H_F=0`。loader 返回的一份 index 用于 reconcile 后关闭。
- 输出中每副本 `primary_pinned_members=4` 等值是验证成员计数，**不是四个常驻 FD**。
- [静态通用账本](2026-12-27-w6-resource-accounting.md)的 `348MiB` 是入口配额域内的逻辑 scratch 包络；`522MiB` 包括另一份 caller-held index。本入口不应机械叠加后一份174MiB。
- generic non-durable单pair公式仍是 `F_process <= F_base + G + 10`（无既存pins、`H_F=0`）。`F_base`必须单列，不把观察到的18个总FD当作所有执行期的硬上限。

## 3. 2204行保留源的可复核账目

`G=2、ΣN=2204、ΣO=0`，单副本归档 JSONL 总字节 `ΣB=339844`。逐代N没有从现有元数据直接取得；下面使用不依赖其拆分的保守计算，不猜测分代内容。

| 量 | 计算/值 | 含义 |
|---|---:|---|
| 单代 parser 长度上界 | `144 × nextpow2(2×2204) = 1179648 B` | 一个私有 parser 哈希表的逻辑文件长度 |
| 全部 runtime records长度 S | `232 × 2204 = 511328 B` | 不含已有权威源数据 |
| primary阶段包络 | `S + P = 1690976 B` | 已完成代run与当前代项按生命周期计 |
| replica阶段包络 | `S + 2P = 2870624 B` | 本输入loader同存逻辑scratch统一包络 |
| 代finish/最终merge包络 | `2S = 1022656 B` | 不把不同阶段的峰值再次相加 |
| streaming rows请求元素区 | `6144 × 200 = 1228800 B` | Go元素区；不是文件、整体heap或RSS |

这些量不包括既有归档、SQLite/日志/其他线程、allocator开销，也不是文件系统的硬预留承诺。不得把逻辑文件长度当作物理分配或RSS。

## 4. 已取得的实际资源观测

以下重用run6四次仪器调用中六个见到目标进程的采样点，不再执行产品：

| 观察最大值 | A map | B streaming |
|---|---:|---:|
| 目标RSS / 截至该点的HWM | 45826048 B | 51691520 B |
| 目标已枚举FD | 16 | 18 |
| scratch逻辑聚合 | 928 B | 1180576 B |
| scratch allocated聚合 | 4096 B | 1183744 B |

FD分类为观察到的基础13个（stdio、Go特殊句柄、witness/identity/目录、输出与继承工具等）＋archive目录2个＋scratch1–3个。**基础13不是全生命周期的固定常数**，也不忽略短暂成员打开。

全16个扫描点中6个partial、9个错过时隙，只有6个点见到目标；不能把离散观测升级为完整生命周期峰值。观测时文件系统可用空间远大于本输入逻辑包络，但那只是当时的快照，不保证将来无其他写者或自动预留成功。

GNU time原始highwater保留为该run的inclusive观测；pre-exec floor未独立取得，不能相减校正，也不能直接断言被Python污染。已有原生GNU time并不缺失；为了这一说明不再先造一套新launcher。

## 5. 耗时结论与工程边界

六对非采样调用中，A wall中位80ms、B为110ms；逐对B−A为40/40/30/30/20/40ms，配对差中位35ms。两次warmup和四次仪器调用不混入基线。这是whole-CLI时间，不是隔离loader时间。

本固定输入中，B静态路径增加双副本parser磁盘索引及每代认证归并/校验；源码计数为4408次parser `WriteAt`、至少6612次parser `ReadAt`，**不是实测syscall、实际物理I/O次数或35ms的精确归因**。A本身也有认证磁盘run及最终跨代归并，不能将全部磁盘/认证开销都归给B。

**本路由耗时评估已完成：明确接受记录这项小负载成本，不宣称无回归或已经加速。** 原要求是评估，不是承诺加速；没有用未证明的内存收益作验收依据。保留流式实现，不为了让小负载数字变绿而省略双副本验证、认证或语义检查。此判断不能代替大负载、热路径、其他平台或业务SLO的独立验收。

## 6. 固定当前版本构建与仍待事项

Mac上在独立临时worktree固定 `c9a7f398dbfaabf711083cdb3312138cefa8eec7`，按官方 `scripts/build-go-server.js` 依次构建 Linux x64、Darwin arm64、Windows x64，包含同源码CLI及官方随附构件；三条命令实际exit0。源码归档流式SHA256为 `e59e23947a95a9b83cb74b4f5de66867b2d727f5d1e44ed58c361a8f444f0144`。Go 1.27.5 darwin/arm64、Node 22.21.0，使用官方 `AIH_SKIP_MANPAGE=1`，所以手册明确未构建；未执行新产品、测试或部署。

Gauss独审`PASS_RECORDED_THREE_TARGET_BUILD_ONLY`，完整重哈希21件二进制共505,996,302B并核对目标格式/构建信息及三份Server stamp；范围仍只为构建。

本次是当前提交构建补证，不否定d7已有三平台构建、Windows32代/repack或真实负例/取消/Close-only成果。AWS完整32代仍未找到对应通过原件，需原有合法可用入口和独立真实执行；不得用WSL或Book替代。既有Windows覆盖无需为凑绿色重做。完整W6仍留开放，不把W7容量/迁移、W8自然24/48h倒灌为本单路由门槛。

## 7. 证据

路径前缀A：`.test-artifacts/w6-cli-ab-20261227/`。

| 原件 | SHA256 |
|---|---|
| A/`next-w6-capacity-route-budget.curie.json` | `0bb06774092a6f61ae252a74833c5c052a8a1677ab817c564bc974d61ac6998a` |
| A/`next-w6-route-budget-timing-review.arendt.json` | `95889e355f7e602600b442472f67a64555bb5c8155e8258634110d634840d801` |
| A/`next-w6-perf-source-review.arendt.json` | `d95597e8dd783ccf8222c52db313f880c775378d4f18344f3a4dc17db8e5349a` |
| A/`next-w6-complement-coverage.gauss.json` | `c2f31df17b220e0d9f45d99bfa1b9af398e9dc642ad8da3e1d72bc2e552e2c1f` |
| `.test-artifacts/w6-current-release-20261228/build-result.json` | `1a519435c0e5a76d64a697ead674488ea347eb76f6afbdcd2240a68fab42c3a3` |
| `.test-artifacts/w6-current-release-20261228/result-independent-review.gauss.json` | `aa442fc3f0aafb1c78ae11590856d0efe56bdeb58c61d4e649a3d558c9bffd0b` |

产物仍在 `/private/tmp/aih-w6-current-release-8j2fw52t/bin/native/`；临时工作树未删除。原始证据及历史票据均保留，正式清理须另核占用与明确授权。
