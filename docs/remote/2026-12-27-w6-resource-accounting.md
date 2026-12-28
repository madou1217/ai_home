# W6 静态资源生命周期账本与参数化上界

状态：**固定源码的静态资源账本。测量原件范围单列；本文不宣布 W6 或总体工程预算通过。**

- 固定源码：`d7f4e5f14d0b6b76cc9444d70d35f4a4549b39b8`。下列取证文件已逐字节与该提交比较；当前 `internal/adapters/networkidentity` 相对该提交的 diff 为空。
- 作者：Arendt；实际 thread `01a2b222-3d46-7ab1-be02-899c081b6c5b`。
- 本次仅分析分配大小、文件、对象所有权、调用生命周期、已有观测；**不作加密算法、安全强度或密码学基础分析**。
- 原始推导见 `.test-artifacts/w6-resource-accounting-20261227/derivation.md`，SHA256 `a725842b934085653d90206931c674497c824b134a781d2ddf0e948166e2ac4e`。主 owner 将其整理为本持久文档，并补核下面的 A/B 交付原件；该整理未运行产品、候选或测试，不改变原始证据。

## 1. 原 5.3 的边界，不另造门禁

原件 `/Users/model/Downloads/AIH-remote-network-handoff-2026-12-06.md`，SHA256
`ff2235642a2803a51cf8524bef94057b55912fda38ad2cba5f793fd5b4ac408b`，第 136–150 行：

1. 5.3(2) 要求量化 RSS/峰值、磁盘预留、句柄预算及耗时回归；特别指出行缓冲不等于 RSS、parser scratch/分批与链级 runs/归并/member 缓冲需合并记账。
2. 5.3(3) 的同版本 Windows 大容量、AWS 完整 32 代、负例/取消/异常清理和 release 构建是按必要性补足，不凭本推导新增固定八次或全形态笛卡尔积要求。
3. 本文不设一个原件没有规定的 RSS 硬阈值，不要求先证明所有环境的精确瞬时峰值才承认已有成果，也不把 W7 容量设计/W8 长跑倒灌为唯一 W6 门禁。
4. 静态上界、已观测数和工程预算接受是三种不同结论。本文完成前者及后两者的对照，不代签后两者。

文内源码短名均指 `internal/adapters/networkidentity/`；文末绑定完整路径/SHA。行号是本固定字节的行号。

## 2. 记号、适用域和现有配额

设当前加载顺序为 `g=1..G`（baseline 加 append generations）：

- `n[g,k]`：五类记录的行数，顺序 disposition/exchange/confirmed/receipt/outbox。
- `N_g = Σ_k n[g,k]`，`O_g=n[g,4]`，`B_g` 为该代原 JSONL 字节数。
- `P_g = 144 × max(2, nextpow2(2×(N_g+O_g)))`：**一个 parser disk index 的逻辑文件长度**。
- `R_g = 232 × (N_g+2O_g)`：该代完整 sorted runtime run 的逻辑长度。
- `S_i = Σ_{g≤i} R_g`；`S_0=0`。
- `H_B` / `H_F`：当前调用方仍保留、但不由本次 loader 关闭的 scratch 文件逻辑字节 / 唯一 FD 数。不能因为它不在当前函数局部变量里就省略。
- `F_base(t)`：未列入 pair/source-pins/scratch 的所有进程 FD，包括安装与 witness 的 lease、DB/SQLite VFS/WAL/SHM 实际打开文件、源 image、日志、stdio、网络和其他并发工作。**DB 一个逻辑对象不等于恒定一个 OS FD**。

`loadRuntimeRuns` 的已验证入口配额（不能移用到所有任意内部 helper）：

| 条件 | 数值 | 依据 |
|---|---:|---|
| 单代 `N_g` | ≤65536 | `clipboard_rollover_preview.go:23–24,84–92`；baseline `clipboard_segment_authority.go:184–190`，后继 `clipboard_segment_append_log.go:40–64` |
| 单代 `B_g` | ≤16 MiB | 同上 |
| 总 `ΣN_g`、`ΣB_g` | ≤262144、≤64 MiB | `clipboard_segment_append_log.go:155–174`；`clipboard_runtime_generation_runs.go:199–202` 先调用该 budget |
| `G` | ≤32（baseline + 最多31 append） | `clipboard_segment_directory.go:23–28,77–98`；`clipboard_segment_append_log.go:17` |
| 同主体累计记录 | ≤65536 | `clipboard_segment_append_log.go:20`；归并检查 `clipboard_runtime_generation_runs.go:101–112` |
| 同代 parser 主体约束 | 16384 | `clipboard_external_lookup.go:238–312`，outbox disk counter `clipboard_segment_index.go:159–173` |
| 持久化 source pins | **每副本合计 ≤80，两个副本 ≤160** | `clipboard_segment_append_log.go:21,259–266`；不是每代各80 |

空 baseline 也会产生一个零长度 runtime run 和对应 FD，不可用 `R=0` 推成“无对象/无 FD”。

## 3. 2048×最多3个 key 的真实字节结构

`clipboard_runtime_streaming_generation.go:17–32,65–125`；`clipboard_runtime_disk_index.go:22–33,125–173`；`clipboard_segment_index.go:23–36,72–89`：

| 项 | 结构/大小 |
|---|---|
| `segmentIndexKey` | `[104]byte`；1字节 kind +71字节 node +32字节 ID 区域 |
| `runtimeDiskPayload` | `[96]byte` |
| `streamingRuntimeRow` | 上述两数组按值内嵌，**200 B/元素**；不是指向原 JSON/字符串的指针 |
| 一个普通输入行 | 1个200 B元素 |
| 一个 outbox 输入行 | 主记录 + 全局 sequence key + issuer/sequence page key，**3个200 B元素**；辅助记录也携带完整96 B payload 区域 |
| `rows` 预分配 | `make(..., 0, 2048*3)`，6144×200 = **1,228,800 B = 1.171875 MiB** 的请求元素区 |
| 磁盘 sorted record | 104 key +96 payload +32校验标签 = **232 B** |
| 一个全 outbox 满批的磁盘记录 | 6144×232 = **1,425,408 B = 1.359375 MiB** |

这里数组对齐为 byte，200 B 不依赖字符串指针大小；slice/header、容器本体、allocator 对齐/页及栈临时量另算。`rows` 初始化即保留6144容量，flush 的 `clear` 和 `[:0]` 并不释放此元素区；只在 builder close 时置 nil（流式文件 128–176、51–60）。

`inputRows` 数的是输入行，不是索引元素。它到2048才 flush；parser 在调用 sink 之前检查该类输入计数没有超出声明值（`clipboard_external_lookup.go:147–201`）。原始 `[]any` / `raw` 不留在这些200 B元素里。

单 parser hash-table scratch：`clipboard_segment_index.go:38–70` 用 `N+O` 为最坏需要量（outbox 主体 counter 按最坏每行一个预留），2倍且向2的幂上取整，`Truncate(P)`；slot 144 B =104 key +32摘要 +8整数。`P` 是实际逻辑文件大小，不等于已分配物理块，也不是 Go heap 中一个144×slots大数组。

单 runtime run 的通用 helper 限制是256 MiB，最多 `floor(268435456/232)=1,157,049` records，完整记录字节最多268435368；这只是**每文件**限制（`clipboard_runtime_disk_index.go:25,50–70`），不是整个流程预算。

## 4. 所有权图：哪些活着，哪些只是别名

### 4.1 一代加载

`clipboard_runtime_streaming_generation.go:268–285`：

1. 创建一个 builder（一个 rows backing array、32个 level 槽）。
2. `loadGenerationWithSink` 先验证 primary；其 parser scratch[0] 留到这个函数的 defer。
3. primary 的 sink 可边解析边 flush/二进制压实；这个时刻 parser、rows、level runs、incoming run 和 merge output 可以并存。
4. 再验证 replica；scratch[0] **未关**，scratch[1] 打开。replica 不再调用 builder sink，已有 level runs / rows 仍保留。
5. 两副本全部结束，`loadGenerationWithSink` 的 defer 先关两个 parser scratch。
6. 才执行 `builder.finish`：剩余批次 flush，level runs 与完整代输出 run 并存。
7. 返回前 builder 的 defer 关所有 level runs；完整代输出移交上层。

因此不是“所有时刻只有一个 parser 文件”，也不是“2P 总与所有压实输出同时达峰”。依据：authority 350–480；streaming 128–176、242–285。

### 4.2 多代加载

`clipboard_runtime_generation_runs.go:199–251` 的 `runs` **保留每一已完成代的完整输出**直到该函数退出；处理下一代时不会关掉前面的 runs。最后 `mergeGenerationRuns` 新建总输出，`G`个输入仍活着；defer 关闭输入，输出移交给 caller。`verifyRuntimeRuns` 返回前再关闭自己的总输出（282–287）。

### 4.3 明确对象计数

- 每次一代加载：1 builder、1 rows 元素区；每次解析1个活动 parser、1个活动 delta 累加器；最多2个**仍持有 FD**的 parser disk index。前一 parser/delta 的 Go 对象可已不可达，但 GC 未收的物理内存不据此计零。
- `levels[32]` 是32个槽，不是恒有32个文件；`run` / `prior` / `heads` 中指针是已有对象别名，不能多计同一个 FD。
- pairwise compaction 额外创建1个输出，两个输入在该调用成功返回之后才关闭。
- 每次 `mergeGenerationRuns`：输入指针切片、每输入1个 head、新输出1个；head 仅保存 key/payload/next/ready，不缓存该代全量数据。64位常规 Go 布局下 head 请求元素区为216 B/输入（200+8+1再按8对齐），不是另一个 `R_g`。
- `runtimeHistoryDisk` 每对象1个文件 FD，64位常规布局本体128 B（不含 `os.File` 与分配器）；磁盘内容不常驻该 Go struct。

## 5. 分批 frontier：32槽、实际 run 数与合并复制

设已 flush `b`批，未处于合并调用时，非空 level 数是 `popcount(b)`（二进制进位压实）。每个 level 持有其 batch weight 的独占 run。

- 单代通过现有入口最多65536行，所以总批次数 `ceil(N_g/2048)≤32`。
- `0≤b≤32` 的稳态 level 数最多5（如31）；b=32时是1个，不是32个。
- 压实当口：保留旧 level run、incoming run，并打开 output run；通用安全计数是 `k+2` 个 run FD（k为压实前非空level总数）。成功后关闭两个输入并继续进位。
- 字节不能按 `k`×同一最大尺寸估计为实际值：稳态 frontier 内容是已处理记录的一份；压实时同一子集临时有输入+输出两份，所以该代这组 run 的逻辑长度保守≤`2R_g`。
- `finish` 的残余批压实也有这个双份窗口。随后 level runs 与最终代输出同时存在，仍≤`2R_g`。
- 若脱离已核入口、只看32槽代码，通用槽数上限是32，压实时至多34个 run；不能把这个弱上界写成每个正常单代必有32个 run。本文后面的较紧数字依赖第2节真实入口配额。

依据：streaming 132–176、181–265；generation-runs 38–170。

## 6. G代同存字节账本与可证明局部上界

以下是**临时 scratch 文件逻辑长度**，不含已有归档/DB/日志，不是 RSS。每行再加 caller-held `H_B`。

| 阶段（当前第i代） | parser scratch | retained sorted inputs/outputs | 该阶段安全上界 |
|---|---:|---:|---:|
| primary 解析及批压实 | `P_i` | 旧代`S_(i-1)` +当前frontier/incoming/output≤`2R_i` | `S_(i-1)+P_i+2R_i` |
| replica 解析 | **`2P_i`** | 旧代`S_(i-1)` +primary frontier≤`R_i` | `S_(i-1)+2P_i+R_i` |
| 两parser关闭后的 finish | 0 | 旧代`S_(i-1)` +残批/代最终归并≤`2R_i` | `S_(i-1)+2R_i` |
| 全G代最终归并 | 0 | 全代输入`S_G` +新总输出`S_G` | **`2S_G`** |
| `loadRuntimeRuns` 成功返回后 | 0 | 仅移交1个总输出 | `S_G` |

可复核总公式：

```
L_loader = max( 2*S_G,
                max_i { S_(i-1)+P_i+2*R_i,
                        S_(i-1)+2*P_i+R_i,
                        S_(i-1)+2*R_i } )
L_scoped_total <= H_B + L_loader
```

`mergeGenerationRuns` 不删除重复记录来获得这个预算；遇冲突会拒绝。成功完整输出的长度是各代加和，错误前写出的前缀也不超过其输入集合预算。不是把所有阶段峰值盲目相加。

### 6.1 现有入口配额的数字包络

由第2节、`0≤O≤N` 得：

- `P_i≤144×262144 = 36 MiB`。
- `R_i≤232×3×65536 = 43.5 MiB`。
- `S_G≤232×3×262144 = 174 MiB`。
- primary阶段≤`174+36+43.5=253.5 MiB`（用`S_(i-1)+R_i≤174`）。
- replica阶段≤`174+72=246 MiB`。
- finish阶段≤`174+43.5=217.5 MiB`。
- G代最终归并≤**348 MiB =364904448 B**，从而该受审 loader 的上述局部临时文件逻辑长度统一包络为348 MiB。

这些是按最昂贵的 outbox 权重放大的**保守包络**，不声称能构造同时顶满行数、16 MiB编码、主体配额等全部条件的真实数据，也不是本机已观测峰值。

若调用方另保留1个本配额域内的完整runtime index，其`H_B≤174 MiB`，那么这部分文件的共同保守包络是**522 MiB =547356672 B**，还没有算原归档、DB、日志、候选image或其他spools。实际`H_B`应按该调用路径确定，不是每次强加174 MiB。

**诸如`2P+2R=260 MiB`的局部代入不是全流程上界**：它没有说明已完成代`S_(i-1)`、caller-held对象，也没有说明逻辑长度/物理块/RSS口径。

## 7. FD完整分账：source pins、lease、caller与scratch

FD按仍打开的唯一文件描述符计，不按指针数、逻辑目录数或历史累计open次数计。

### 7.1 当前 loader 的 scratch FD

第i代之前有`i-1`个已完成代 run；k为当前非空level数。

| 阶段 | parser FD | 当前代run FD（不含旧代） | 加旧代后的算式 |
|---|---:|---:|---:|
| primary普通解析 | 1 | k | `(i-1)+k+1` |
| primary压实当口 | 1 | ≤k+2 | `(i-1)+k+3` |
| replica解析 | **2** | k | `(i-1)+k+2` |
| finish残批压实 | 0 | ≤k+2 | `(i-1)+k+2` |
| finish最终代merge | 0 | 输入k+输出1 | `(i-1)+k+1` |
| 最终G代merge | 0 | 输入G+输出1 | `G+1` |

由正常入口`k≤5`，上述当前 loader 统一取 **`K_loader≤G+7≤39`**。这包含primary压实时的parser，但不含已有source members/lease；也不等于进程总FD。member读取若另有短暂打开句柄，下一节单列，不偷偷算成零。

### 7.2 每副本80个 pins，而非每代80个

- `remainingPins` 把baseline和全部children在同一副本的既有pins相加扣除；再次检查当前generation时加回其自身数量（append-log 259–266）。
- authority 424–430 在pin前检查预算；`syncMembers` 266–305 每代至多64成员、只在尚未pin时打开；不会每次验证都重新制造80个。
- 所以一个pair的总 source成员FD `M_pin≤80+80=160`。这些文件是原manifest/segment成员，与sorted scratch不是同一类。
- `child()` 使用`dirs:p.dirs`共享两个archive目录lease（append-log 144–153），不是每代再开两个目录lease。一个pair的`L_pair=2`。
- non-durable `readSegmentMember` 一次打开一个成员，返回byte slice前defer关闭（history-segments 152–194）；durable `readPinned` 使用原句柄，不重开（authority 310–338）。pin中尚未入切片的句柄、目录Sync等一次辅助open保守记为 `δ_io≤1`；`syncMigrationParents` 91–112 顺序调用Sync，不沿父链累积一串defer。

### 7.3 参数化进程总量，而非只报scratch

```
F_process(t) <= F_base(t) + H_F(t) + L_pair + M_pin(t)
                + K_loader(t) + delta_io(t)
```

一个已核入口的单pair范围：

- durable：上述pair/loader相关部分≤`2+160+(G+7)+1 = G+170 ≤202`。
- non-durable且没有以前保留的pins：≤`2+0+(G+7)+1 = G+10 ≤42`。
- caller另持一个runtime index再加1 FD；例如第8节维护场景的表达式为`F_base + 1 +202`，**不是“全进程203 FD已证明”**。
- 一个曾durable的pair随后以non-durable重验，不会因此自动释放既有pins；此时仍按实际`M_pin`算，不能一律用42。
- 两个不同pair（如old/next）可以共存，各自的pins/lease必须按真实共享关系求唯一集合；不得只保留一个160预算。其他spools/源image/DB/log属于`H_F/F_base`，不能因本表没展开就省略。

安装/witness lease、DB连接、WAL/SHM、日志、stdout/网络与并发协程打开的文件，其OS层准确数量取决于VFS/driver/调用方。这是`F_base`的明确待填参数，不假定全是0或每类恰好1。以上正常关闭路径有defer；若底层Close返回错误，结果是错误/清理不确定，不能把未知FD状态用于“已全部释放”的成功证明。

## 8. caller-held、delta与旧map：为什么不能只看loader

### 8.1 append预测，不把非重叠对象相加

`clipboard_segment_append_apply.go:341–375` 保留prior的runtime disk，预测callback建立typed delta；`verifyPredictedSegmentAppend`（generation-runs 293–312）先造delta run，再造合并结果，验证image后关闭这两个内部run。

此窗口的sorted文件：

```
prior(R_old) + delta_run(R_delta) + predicted_output(R_old+R_delta)
= 2*(R_old+R_delta), 3个run FD
```

还须加delta typed maps、`plan.encoded`、预测image/DB等caller资源。prior随后在append-apply 371–375显式关闭；不能声称post-stage同时仍保留它。

post-stage重新load的`idx`在413–417移交给caller并defer；421、445调用`verifyRuntimeRuns`时这个idx仍活着，故必须加`H_B=R_idx,H_F=1`。466–470后它才关闭。compaction 75–95、170、216、240、266有同样的“caller保留idx + 内层重验”情形。

### 8.2 map路径仍在

`buildGenerationRun`（generation-runs 18–35）新增outbox sequence map和issuer分组；`buildRuntimeRun`（disk-index 266–357）读原typed maps并写run。它**不释放原maps**；仅`spillRuntime`的成功分支调用`releaseRuntimeMaps`（254–264、358–367）。预测delta不是“进入函数就已经磁盘化”。

64位通常Go布局下，下列仅为map条目的key/value有效元素字节，不含bucket/控制字节/装载率/成长旧表/字符串实体：

| map | key+value字节/项 |
|---|---:|
| disposition `[2]string → [32]byte` | 64 |
| exchange `[2]string → int64` | 40 |
| confirmed `[2]string → 5*int64` | 72 |
| receipt 两string key → `[32]byte+int64` | 72 |
| outbox `[2]string → outboxIndexEntry` | 144（value112） |

另有sequence set的8 B/键有效载荷、issuer映射和`externalOutboxRow`序列（id string16 +outbox value112 =128 B/元素）。`sortedRuntimeGroup` 的key临时元素为104 B编码key +32 B原key =136 B，按该组长度一次分配；各组顺序调用。还有`seqs`的8×O、issuer切片的16×主体数请求元素区。依据disk-index 211–252、286–335；types见history-index 18–38、receipt-index 45–59。

这解释“旧map与新run可同存”，不是完整Go heap上界；GC未收的前组数组不保证立刻离开RSS。`loadGenerationRows`/初次绑定/旧兼容（authority 340–480、772、825、852、999、1039）仍可选择空scratchRoot并收typed maps，不能把本流式入口的348 MiB文件结论冒用为旧map的RAM预算。

repack还有显式caller spools（repack-apply 75–112），单次capture最多32个file对象；其字节、old/next两个pair和源image必须另列实际plan参数。本文没有伪造这些分支全形态的统一精确峰值。

## 9. 历史累计chain验证是另一条账，不是32个runtime runs

`VerifyHistorySegmentChain`（chain 130–286）：每个选中记录是累计历史快照，与runtime baseline+append delta的`N_g`口径不同。

- primary阶段持有prior/current两个`segmentDiskIndex`，一名活动parser与一个delta摘要对象；delta只引用prior，不自建第三个索引。
- primary完成后先关闭prior，才为replica再开索引；此时是current+replica，不是prior+current+replica三个。
- replica结束关闭其索引，把current移到prior槽。被delta引用但已关闭的Go对象不算打开FD。
- 成功返回只留下最多32项的chain元数据；defer关闭最后prior。没有保留32份scratch表，也不创建runtime sorted run。

令这条路径每个累计记录的大小仍按`P_j`计算，源码预检：

```
max_j { P_previous + P_j, 2*P_j } <= 640 MiB
```

（chain 155–163、214–247）。由于P是144×2的幂，实际可通过`2P≤640MiB`的最大P为288 MiB；两个scratch更紧的量化包络为**576 MiB**。640 MiB是代码预算常量，不是测出的实际占用。

对应已打开文件为两个scratch +两目录lease +至多一个member读取临时FD，即`F_base+H_F+5`；不含外部预先持有的其他对象。选中的G代输入字节预算为每副本`Σ(B_j+2×512KiB+1)≤512MiB`，不是把所有输入读成512 MiB Go byte slice；member逐个读取，单个≤2 MiB（chain 155–163；history-segments 205–276）。

generic `newSegmentDiskIndex` 的单表640 MiB常量也不是双表640：单独lookup没有chain预检时，可能的离散P最大576 MiB；必须由调用场景选择正确的限制。

## 10. Go存活内容、物理块与RSS四层不能混用

### 10.1 活动内存内容

流式路径不建立全量row typed maps，但仍有：

- 固定rows元素区1,228,800 B，builder/指针/merge heads/临时record（232 B）等。
- 1个活动parser的行buffer逻辑len≤8192；JSON `RawMessage`、`[]any`、解码字段、canonical重编码及排序/摘要临时分配。`len≤8192`不意味着capacity恰好8192，更不意味着整个parser只占8192 B。
- `verifyHistorySegmentsUsingReader` 读入完整member byte slice（≤2 MiB），并保留splitter的`buf≤2 MiB`、`line≤8193`及manifest元数据（history-segments 29–99、205–276）。
- 当前/上次副本的manifest字节、解码manifest、canonical副本和最终复读；每份合法encoded manifest≤512 KiB，records≤2048。durable还先读一份发现用manifest（authority 405–430）。

为了不遗漏命名byte内容，可对单个活动验证调用保守记 `2×2MiB +8×512KiB +2×8193` 的**合法byte内容长度**包络，再加rows、`O(K_manifest)`结构、JSON临时对象、heads与caller-held内容。这是容忍重叠的账目包络，不是对Go分配容量/非法JSON分配次数的硬保证；不以它代替allocator与现场测量。

### 10.2 物理文件占用

- P使用Truncate，可以是稀疏逻辑地址空间；R用WriteAt形成记录。两者物理块不由逻辑len直接确定。
- Unix spool创建后立即unlink，close前仍占块（spool_unix 7–17）；目录`du`/清单可能看不到它。必须把打开但无目录名的文件纳入预留口径。
- 对无压缩/无COW/普通块分配模型，可另按`Σ ceil(L_file/block_size)×block_size +文件系统元数据`做估计；这不是跨文件系统定理。COW、压缩、快照、日志、quota、其他进程竞争均可能改变物理保留要求。
- 当前选中原source两副本的逻辑数据另计：`2ΣB_g +2Σmanifest_g`，现有上界可粗写128 MiB+32 MiB=160 MiB；它是已有权威数据，不是都要重新申请的临时空闲空间，也不涵盖目录中的其他orphan或业务文件。

### 10.3 Go heap/RSS/机器内存

把P/R文件长度加到Go heap，或把rows的200 B元素数当RSS，都不正确。ReadAt/WriteAt路径没有在上述代码把整个scratch mmap进Go；但页缓存/脏页会影响机器可用内存。RSS还包括栈、runtime、GC尚未回收分配、SQLite/cgo/VFS、库、其他协程。具体Go编译版本/GC配置/OS分配器不在这些常量里。

因此能静态证明的是结构尺寸、输入/文件长度与所有权生命周期的参数化上界；**不能从这几份源码推出完整进程RSS精确峰值或一个跨平台RSS硬上限**。这是口径边界，不是新加的W6否决条件。

## 11. 已有观测与耗时：保留，不能升级为硬上界

本地已复核2204行校准独审：
`.test-artifacts/w6-resource-calibration-20261227/result-independent-review.json`，SHA256
`9dc41c23573eff8fccbd52b8e2b029d4fec8a1562bba693d39fe1c6f390e455f`，结论`PASS_SCOPED_SINGLE_SOURCE_RESOURCE_CALIBRATION`。

| 指标 | 已签收观测，不是上界 |
|---|---:|
| VmRSS最大样本 | 52232192 B |
| VmHWM读数 | 52498432 B |
| FD目录样本最大值 | 16 |
| 非原子逻辑文件和 | 2835360 B |
| 非原子allocated和 | 2838528 B |
| GNU time wall | 0.12 s |

原报告仅4个目标样本，最大样本间隔26311779 ns、最大scan时长656623 ns；不是原子全进程树峰值，也不是所有生命周期已覆盖。VmHWM是当时读数，不擅称最终生命周期HWM。原报告明确未签预算/性能/最大行数/完整W6，全部保留。

主 owner 已重新读取保留的 d7 A/B 交付原件 `.test-artifacts/remote-network-closure-20261224/w6-comparison-builds-20261225/calibration-final-delivery.json`（SHA256 `2ebe8068c94fa88957f6482398ed93b7fdd37c5469e615484bb013f29c97cc59`，记录时间 2026-12-25 06:07:28 +08:00）：同一2266行历史上，map 为0.10/0.09 s、streaming 为0.12/0.13 s。该原件明确 `comparison_performance_accepted=false`、`max_resource_acceptance=false`；本次没有重新运行，也不替它补写性能签收。逐对差0.02/0.04 s只能作为原样观察，不能凭两次数据指定性能阈值、称无回归或推断最大资源。对应 comparison-build-manifest 的 SHA256 为 `314061bc1dacf1d0f9bab6ebf12088e0023df1ece64a25c45eb1f4c2f2f516f4`，不能与12-24的另一份五轮历史对照混为同一实验。

静态复杂度解释：每代batch写出一次；binary compaction每条记录至多参与`ceil(log2(batch_count))`层，另有代最终merge和跨代merge。全局merge每轮线性扫描G个heads（generation-runs 87–92），不是heap优先队列；之后父项/二级索引验证调用二分read。实际时间还受缓存、IO与并发影响，不能把输入总字节或这个复杂度直接换成秒数承诺。

### 11.1 原Book第四批原生生产器的10个真实离散样本

2026-12-27 **16:58:27.399210–16:58:36.451647 +08:00**，新request `b03f225d-c07f-4b10-99a9-165d3adb0495`只执行一次固定进程只读采样。原Book op `6e5c2520-ae8b-4b37-a890-bb8cb0c2f9ba`、boot `ab091d28-ef8c-4adb-b320-79b212083a99`，supervisor743374/start1084033592、controller743376/start1084033597及第四批1711970/start1085268679/parent743376在各样本前后匹配；不动态追下一批、不读取DB/私钥/FD内容、不调用业务。固定二进制实际读取17,359,747B，摘要与既有producer相符；这不是源码到二进制可复现证明。

独立结论 **`ACCEPTED_LIMITED_TEN_SAMPLES_WITH_PARTIAL`**，报告`.test-artifacts/w6-book-resource-observation-20261227-v2/result-independent-review.json`，SHA256 `f19200b38e1d50e1462dfdc243907c4feda6d5e58b17905ba3ec8ca6d8b91b29`。原stdout91,840B，SHA256 `ed232021437f9bb8883d8fec4edfeeffca49b68bb7d7957ed4cde7b0de0b4121`；stderr0B；实际父wait0/reaped、SSH双EOF、封口与claim释放经核对。

| 指标 | 本次已审历史观测，不是上界 |
|---|---:|
| 完成身份守卫的样本 | 10，实际跨度9.052441 s |
| 相邻样本起点间隔 | 约1.000081–1.000158 s |
| VmRSS最大样本 | **24,092,672 B（22.9765625 MiB）** |
| VmHWM读数 | 各样本25,010,176 B（23.8515625 MiB） |
| VmSwap读数 | 各样本0 B |
| FD数字目录项范围 | 24–29，非原子枚举 |

原index5（第六样本）枚举29项，metadata成功28/失败1，`errno=2/ENOENT`，故整体保持 **PARTIAL**；不重新采样去掉失败。63份原stat与10份status的字节及单位已独立解析；`kB×1024`、`SC_CLK_TCK=100`、page=4096。VmHWM仅为该时点进程高水位读数，不称最终生命周期峰值。

regular-FD逻辑length/allocated聚合由observer按`(dev,ino)`去重产生；原响应没有逐FD inode/size/blocks明细，结果审查只能核聚合算术与源码规则，**不能独立重建去重集合**。这些聚合不是独立scratch、整个目录、实际保留空间或物理峰值，不据此填写预留额度。fstatvfs只给所在卷的瞬时剩余空间，不是本任务的独占reservation。

采样对象是同进程调用原生服务API的Go producer，**不是CLI/Server进程**，且没有同期直接清点DB/归档容量；不能把这组约23MiB读数与2204行CLI校准作等条件A/B或推算262144行资源。没有采到加载/归并全生命周期峰值、CPU性能对照或正式资源预算。这次补上实际在途观测，不关闭原5.3资源/互补验收。

## 12. 给主owner的预算填写项与必要互补（非新增契约）

1. 用实际`G,N_g,O_g,B_g`计算P/R/S，把当前路径的`H_B/H_F`逐项列出；区分临时新增、已有权威数据和其他业务占用。
2. FD预算填写source pins≤160、两archive lease、当前loader≤G+7、caller-held和`F_base`；观测16不能代入所有未来场景。
3. 磁盘预留应与打开FD的逻辑/allocated观测、文件系统剩余空间及并发占用对照；不能只扫目录名或只看单run256 MiB。
4. RSS/峰值和耗时用原5.3要求的同版必要互补证据解释覆盖范围；不新增固定八次、未定RSS阈值或全形态精确峰值契约。已有校准/专项保留其有效范围，不清零；未实证组合不补写PASS。
5. 本文不足以单独给出总体工程预算PASS：`F_base`/caller分支、真实物理占用、Go/DB/RSS及必要同版性能/异常路径覆盖仍需主owner据证据说明。本持久文档须经独立审查后才作单路径scoped commit/push；不把文档交付当作未执行的业务验收。

### 12.1 按原W6退出条件定位的最小补证与输入可用性

独立复核原handoff 5.3(1–3)与W6行，记录`.test-artifacts/w7-archive-design-20261227/w6-exit-gap-audit-after-resources.json`，SHA256 `204e18daf520259e1c14df90c17cfa5885277385a03ee4042d03259e603eda26`。原三文件独审/提交、V7 Close-only及Windows 32代/repack的既有限定结果不被清零，也不因W7/W8或生产未完成而自动否决原W6包。当前仍缺所选**CLI加载/归并**路径的生命周期资源量化、可复核FD/预留分账，以及考虑波动和测量开销的耗时判断；producer的10个样本不能替代这些证据。AWS完整32代尚无对应补充通过原件，须明确互补必要性，不以“全平台全部重验”作为默认扩张。

下一最小真实工作是独立审查后的固定版本/冻结输入只读CLI对照；不新增RSS阈值或固定次数硬门槛，不把262144目标、自然24h、三节点与生产当作本包唯一退出条件。任何年龄、源owner/boot、原件保护及新操作许可要求仍保留。一次对照也不预先保证W6签收。

**实际前置检查未通过，不是A/B结果。** 2026-12-27的新只读request `ec0f4487-5a9c-4179-bba1-acc19f58ac9b`沿原SSH/WSL入口执行，原helper/SSH均exit1，父wait/reap、双EOF和claim释放已核对；诊断保留`BLOCKED`。旧2266输入的18个指定路径及两份A/B二进制路径返回ENOENT；共同祖先缺失不等于20次独立删除，不能推断文件在整台机器上无备份。没有重造旧历史或重跑旧票。

另一个2204源仅11项选定metadata、两份claim前后相同，当前boot仍为`b4d94286-bd8b-44fa-ab45-1dad8bc81754`。旧PID缺失和claim文件存在均不证明该源空闲或完整资格，**不能自动切换源或直接运行A/B**；后续须新范围的完整源像/历史/owner保护复核，再另审实际对照和工具布置。

前置结果独审：`.test-artifacts/w6-cli-ab-20261227/preflight-v2/result-independent-review.json`，SHA256 `144e88f5e0c6b804e5b42a5597630906fe7cc876ba91513db80036555b42c3d6`，结论`ACCEPTED_FAILED_PREFLIGHT_ONLY`。原stdout25,076B/SHA256 `d60e78a8c3e2d06068b8ddb3a8bbc58970ce7502727b58a3cac47e5528440c2a`；260B UTF-16LE WSL代理警告原样保留，不改写为失败根因。该操作没有调用CLI、选定合格source、上传工具或执行A/B。

#### 2204保留源的后续完整保护区间观察

2026-12-27 17:38，新request `24894d52-6d54-473c-acba-0419caba661a`完成一次只读观察：原claim同FD非阻塞独占锁及4个目录锁覆盖两次完整快照，**44项源记录（14目录/30文件）、12项历史记录及4工具**与固定输入相符；当前boot仍为`b4d94286-bd8b-44fa-ab45-1dad8bc81754`。只观察已批准保护目录，不把runtime中未列入的证据子树或非合作writer也说成已穷尽；历史owner身份不转换为当前身份。

独审`ACCEPTED_PROTECTED_INTERVAL_OBSERVATION_ONLY`，SHA256 `85bd9c597effad1212db0f2823ab3bdae4227d78161e094b383c629e200fd011`，报告`.test-artifacts/w6-cli-ab-20261227/source-qualification/result-independent-review.json`。原stdout32,780B/SHA256 `b3c7d05fb111884c8e90ab99838ab9f93acd921e005682aab58b066b6edad075`、260B WSL警告保留；observer1907/runner1908真实wait0/reaped、SSH1909 exit0/双EOF、锁释放和晚期收尾相符。**原结果继续保留`source_qualified=false`、`source_selected=null`、`ab_authorized=false`**；这不是永久资格、全局空闲、自然窗口或A/B准入，下一操作必须新许可并重新保护/核验原源。

本机两份历史比较binary已按原build manifest重新逐字节校验：map SHA256 `ca1ef0da467032ea6ffd1842ef8b2625fe2225e0ddfe69ed1edc80bd76e52ed1`、streaming SHA256 `ce4ed80f47c8239d7c3c7c8ae5dcf284b66ef253d6b4e93deb7119592e08d2c9`。仅本机可用性，不意味着旧远端`/tmp`路径恢复；本次未上传或运行。另已确认原W6三核心文件在d7、c2和本次工作区字节相同，限定记录见`.test-artifacts/w6-cli-ab-20261227/core-version-equivalence.json`；不把三文件相同扩大为整个发行可复现。工具上传和真实CLI测量仍须独立审查、固定输入与新的单次许可。

## 13. 尚不能从本静态账本断言的事项

- 当前运行任务全生命周期的真实瞬时FD/RSS/物理块峰值；§11.1仅新增一次10个离散样本的受限观测，不证明全程峰值。
- 所有legacy map、repack及并发caller的一条无参数精确总峰值；已列已知分支和必须加的变量，不以遗漏变量报完整upper。
- 文件系统故障/Close不确定时对象已经释放、或内存已被GC/OS归还。
- 权威source完整性、任何业务结果、自然窗口、容量或W6整体通过。本文与密码学安全强度结论无关。

## 14. 固定源码字节清单

以下每个文件当前字节均与固定提交一致。哈希标识本推导所读的源码；不保存整棵源码副本。

| 路径 | B | SHA256 |
|---|---:|---|
| `internal/adapters/networkidentity/clipboard_runtime_streaming_generation.go` | 7006 | `7bd69307da74d23b315d352c9200bc379da38ad670324b98974b5e9f3ee64109` |
| `internal/adapters/networkidentity/clipboard_runtime_generation_runs.go` | 8533 | `d3b229311e3eb66b40d56f7f450aba563d2af752d3e86b124ae852c326d9c86c` |
| `internal/adapters/networkidentity/clipboard_runtime_disk_index.go` | 12707 | `37498fc9b9b5ae1181721c114d43c3dbe0be8bd74408d6d22d103424e45e3f4b` |
| `internal/adapters/networkidentity/clipboard_segment_authority.go` | 33046 | `4f3d2693a08b87e8eaac0809aea36fdabdf74191190c118635a1535d8a75a86e` |
| `internal/adapters/networkidentity/clipboard_segment_index.go` | 7166 | `4af1b0d37028766cab657da0c7613f4448af7604a99d26a77d70ebdc2e6d734e` |
| `internal/adapters/networkidentity/clipboard_segment_chain.go` | 8081 | `900fbec4a0efd63379129be587fa1435e0d9118b8ec5698196c038aa04ec47ee` |
| `internal/adapters/networkidentity/clipboard_segment_append_log.go` | 8365 | `ac669e690f36cfd2dfa1cc63620ea1f34a873560187a572a2107888d9f5e6260` |
| `internal/adapters/networkidentity/clipboard_rollover_preview.go` | 13113 | `b3176b9e0e91a265ec1d97c1b7720454f9d9346fa1b99ccf73ec8e847bd44be2` |
| `internal/adapters/networkidentity/clipboard_external_archive.go` | 18256 | `0cc9625db7f314e4a6a2682837345738ba1d228971e2c85a4d326dcaac2ac1d8` |
| `internal/adapters/networkidentity/clipboard_external_lookup.go` | 9583 | `6a8c647789277d7c9f3aa8a134b9e0ae772159dc790c1f5185aa952f161d8cc4` |
| `internal/adapters/networkidentity/clipboard_history_segments.go` | 13446 | `118a7aa5ab504d139c8ddb8faa90c50de70193e2b21abdf1d7f2ca51973270b9` |
| `internal/adapters/networkidentity/clipboard_segment_directory.go` | 4564 | `a09b66de022f8a1106f428456d80308ccab0d8af1ab0d7da179131b4eef00eb8` |
| `internal/adapters/networkidentity/clipboard_history_index.go` | 8800 | `d1c323af9bd6351b77f4e7b040d8d857d879d3cc10b640ac7bb13415f17b50b6` |
| `internal/adapters/networkidentity/clipboard_receipt_index.go` | 12801 | `1c90da1260c2d68be230058f844c065ec79202b7f732803f75c42d1731818be9` |
| `internal/adapters/networkidentity/clipboard_segment_append_apply.go` | 17712 | `4fc4b2886dfa2d61320a475a3e0807796d814faa71af0d82d3d8c797b501a734` |
| `internal/adapters/networkidentity/clipboard_segment_compaction.go` | 13235 | `6338c7e9c8b9e61e25303c25dbcfe163445fe2adb1446b67eda7084c92cf3e9d` |
| `internal/adapters/networkidentity/clipboard_segment_maintenance.go` | 6235 | `9b17ca20ec0b409c89d3f426fed61ab36339d6b8df6cd83281b85aa3a310d4b4` |
| `internal/adapters/networkidentity/clipboard_segment_repack_apply.go` | 14463 | `7814782264c8f0f67ed5aa79022664b643ebcb0e2c785ec9ef5dd450f88cdea4` |
| `internal/adapters/networkidentity/storage_privacy.go` | 880 | `3e8db65d29cfd8360e0b03c40b06f0290540e893913a67b971b217bd0d8f11b3` |
| `internal/adapters/networkidentity/spool_unix.go` | 329 | `eec00adfcd4c91248e3bf597af0be721f6e7931bd2adc0162281a7cee9a22600` |
| `internal/adapters/networkidentity/backup_witness_unix.go` | 351 | `1716e3961f732d68d713bc3789e122004fa43e65b91a0258d49fdf7dbfeb9b8b` |
| `internal/adapters/networkidentity/clipboard_receipt_migrate.go` | 6804 | `5c33525d146d9fe3eadca3cd7cc2aa3a500ff664bb0b533eada9a43b61446f1f` |
| `internal/adapters/networkidentity/identity_schema_fence_maintenance.go` | 18955 | `2ffed94e643ca0b8fb801fb9e0d8cad27a5a9615d89a1bd0e33af8877735962b` |
| `internal/adapters/networkidentity/backup_witness.go` | 17302 | `4d4234b14d52cac05e43220c9e7b28ef1e26f960d69d2f3fb8dff8ef2d16237f` |
| `core/clipboarde2ee/history_segments.go` | 3113 | `638cb9d1fc9a60418b06a9d424a66ac894ebbf189769539685afe8d7f23cf40b` |
| `core/clipboarde2ee/metadata_archive.go` | 615 | `470688af46ac230f71b3f1fcd7deb29923e5eb73d528728ff1ef3de48f1d76b1` |

取证方法：有界本地源码读取、行号定位、Git对象字节比较、常数/代数计算及既有校准报告读取；未编译、未运行测试或产品、未触远端。


#### 比较工具上传及测量候选审查（2026-12-27 18:07）

两件比较binary与四件metadata已按固定request上传到新的私有工具根，六件共190,029,969B；Dirac独立复核`ACCEPTED_UPLOAD_ONLY_NOT_EXECUTED`，SHA256 `1fc333d61c5e8b12e19be22c00139f20d828be97950d59415e6c69307f1e815b`。原wait/双EOF和接收后的hash/identity/close均保留；并未执行A/B或授予后续源使用资格。

冻结测量核心v1的三个源码阻断（祖先nlink自失效、Popen前最终guard、collector helper独审绑定）在`.test-artifacts/w6-cli-ab-20261227/measurement/source-review.json`保留，修正版须另审。测量所需GNU time口径可显式保留继承floor未知，不把新增精确F作为原handoff门槛；未知时%M与其差值只能作未获归因的原始观测。真实native RSS/HWM、逐FD去重、静态预算和耗时解释仍须实际执行后结合，上传或源码审查不代替这些原件。源和构建版本的补充字节核对见`native-source-version-evidence.json`；只证明列定源码/树一致，不是运行时副作用已验。


#### 本次实际测量与异常收尾边界（2026-12-27 19:23）

固定A/B任务`ee7dd75b-4e7d-4f22-9b7b-9ae9ad62bc82`只到两个B anchors，随后监护retain；本次**0次capacity**，没有可用的A/B耗时分布、目标RSS/FD样本或资源预算PASS。01原wait0及02的clean witness原stdout保留，但02原native wait没有恢复，不能补判exit0。已定位的静态线程退出竞态/诊断缺口仅为后续候选依据，不认定本次唯一根因。

单独新票完成远端固定owner退出、44项source＋12项history前后像一致与实际锁/FD释放；原SSH实际wait9/双EOF，本机原runner实际wait-9/双EOF，原recorder外层exit1。独审`PASS_ABNORMAL_CLEANUP_NOT_MEASUREMENT`（`local-runner-cleanup-v3/result-independent-review.json`，SHA256 `68c3cbf058c125fffe86fa51ae42fa62442daa4074cc475cade47ef7a6f33146`）只关闭这次异常收尾，不关闭§12.1的真实CLI资源/性能补证。旧失败、原票、源和新诊断均未删除；不重放本次或把后续候选当作已运行。


## 2026-12-27 run3 异常收尾及观察修正版边界

- 新run3在ordinal1前置观察记录ENOENT，未产生capacity结果；checkpoint完成和原native wait仍未证。不能将collector或后续cleanup的exit0替代原生业务结果。
- 19:55远端精确pidfd收尾和19:59本机精确runner收尾均有独审，完整等待链为原SSH **9**、runner **-9**、原工具 **1**；44源/12历史前后相等、四锁/原claim及本机锁收尾已证。原`transport-final.json`缺失错误和失败票保留。仅此异常收尾闭合，测量仍失败，完整W6不变。
- v4有限源码修正覆盖已pin进程的观察链退出竞态，保留未知/close错误及真实wait；Curie与随后Halley本人均仅签源码范围，不冒用审核身份、不等于执行许可或实测修复。后续必须用新的独立合格输入和单次许可，不复用run3票，不以部分资源样本或逻辑预算替代真实结果。
- 原件与独审：`w6-cli-ab-20261227/{run3-remote-cleanup,run3-local-cleanup,measurement-v4}/`（位于`.test-artifacts/`）；无新测试用例、产品修改、部署或证据删除。


## 2026-12-27 run4实际失败与v5限定候选

- run4只到第一B anchor的exe观察：原件定位`/proc/31299/exe` ENOENT；没有capacity结果，原native wait不可恢复。具体exec过渡原因仍未证，不以observer读出或cleanup的exit0替代业务结果。
- 本次新remote/local cleanup均独审闭合，源44项/历史12项完整前后相等；原SSH **9**、runner **-9**、原工具 **1**、缺terminal错误原样保留，锁释放及指定进程退出有实证。异常收尾不是资源验收。
- v5限定原Popen同一对象/句柄/身份，仅exe ENOENT可记partial；预算耗尽停止派发仍等待真实wait/EOF。Halley源码审查通过，不等于实际修复或资源对照通过；原22调用/18capacity范围未增减。
- 证据见`.test-artifacts/w6-cli-ab-20261227/{run4-diagnostic,run4-remote-cleanup,run4-local-cleanup,measurement-v5}/`；完整W6/W7/长期/生产门禁和无删除边界不变。


## 2026-12-28 run5新证据与原始未知边界

- run5两条前置命令已有结果文件，02原wait0可核；首次capacity的后代exe观察仍失败，无完整capacity验收。原SSH后来wait255/连接超时，不能把它理解为产品容量错误或远端已退出。
- 新boot下无信号postflight实证原44源/12历史未变、四锁/claim可取得释放；独审通过。原native/owner wait仍UNKNOWN，不按新boot重建旧单调时间。
- 本机旧等待链按独立新票收尾，原SSH255、runner-9、工具1及缺terminal错误保留；只闭合本次异常清理，不闭合W6资源/性能。v6候选尚无真实运行结果。
- Book旧18:00快照、自然确认与有效24h不因日历经过自动通过；证据不删，产品/同伴代码不改，生产不发布。新运行仍需独立审查、新boot/源/工具核验及新单次许可，不重放旧票。


## 2026-12-28 run6：真实CLI对照已取得，不等于资源预算通过

这是上述run5之后的新单次测量，不覆盖旧失败：测量request `09fd4fef-090a-434d-ba42-99a5077b329a`，operation `32cb50e4-b483-49d8-a87d-c364e8284004`，boot `33a2bb6f-03ed-4bdd-98cd-951d08f3820f`。v6固定源码审查SHA256 `944a9ab5a39284e40aec2b6009ec2e01bf9b7f2756f03ad1befa4473834043f0`，源合同SHA256 `7b4c4a43b46334d4740319b34f8c082e341ebe8c8fff2b31f92fb6ae0ea2b4f3`。v6只补有界exe元数据partial观察，不声称旧ENOENT的唯一原因已证。

### 实际原件与完整性边界

- 原runner2640/recorder2637真实wait0、reaped、双EOF、errors为空；原工具7543 exit0。终态报告22次原生命令、18份capacity、38源像，且 `source_final_verified=true`、`cleanup_confirmed=true`、`output_sealed=true`、`late_boundary_ok=true`；保留原 `budget_pass=false`、`full_W6_accepted=false`。
- collection原SSH10273/runner10270实际wait0、双EOF、工具9624 exit0；原wire 1,781,414B/SHA256 `4bdddf16f3ff36657ac9db88f61ecc610e4b3e2bb146323ef8371eff4000c642`。新parser只修collector/boot绑定，实际工具exit0后重组171成员、1,313,693B。
- Dirac实际逐段/逐成员独审 `PASS_OFFLINE_REASSEMBLY_INTEGRITY_ONLY`（`run6-offline-parser/actual-result-review.dirac.json`，SHA256 `00355df357a78354b883cf14cbfd7dd1736e81f3c9ef76c317b5fb28931a817d`）。这不是业务或资源预算签收。parser原stdout展示截断，未独立保存完整stdio字节数/单独PID-wait，不补造其EOF或stderr为0。
- Curie实际业务/资源独审 `PASS_ACTUAL_BUSINESS_AND_RESOURCE_OBSERVATION_ONLY`：22次原Popen wait0/双EOF/无丢输出，18份完整capacity均等于contract；38份源像各44 source/12 history逐项匹配，checkpoint/witness前后一致，收尾与锁释放证据通过。仅签收2204行同源观测，不是资源预算或整包通过。报告`run6-reassembled/actual-business-resource-review.curie.json`，SHA256 `2cfbd05da3200329e38fb057f0cce06877ca8c4af372bc6f95f73dc3ac53ad15`；原终态和重组summary中的 `measurement_accepted=false` 均保留，不通过编辑旧回执变成通过。

### 六对非采样原生CLI结果

固定2204行、2代保留源；A=map、B=streaming。仅用P01–P06的12份原始`*-time.json`，排除2次warmup及4次仪器采样调用；这是whole CLI时间，不是隔离loader时间。

| 指标 | A(map) | B(streaming) | 解释 |
|---|---:|---:|---|
| wall中位数 | 80ms | 110ms | 六对B均更慢；不是收益证明 |
| wall范围 | 70–90ms | 100–120ms | GNU time原值粒度0.01s；小样本、单一小负载 |
| user CPU中位数 | 85ms | 100ms | 不当作系统总资源上界 |
| system CPU中位数 | 30ms | 45ms | 同上 |
| 原始最大RSS中位数 | 50,540KiB | 51,908KiB | 继承floor未知，不归因于loader |
| 原始最大RSS范围 | 49,868–51,768KiB | 51,468–52,700KiB | 不是纯Go heap或目标生命周期峰值 |

逐对B−A wall为 **40、40、30、30、20、40ms**，配对差中位数 **35ms**。不能把“中位数之差30ms”与“配对差中位数35ms”混为一谈。没有新增性能阈值、统计显著性或全量负载结论；本次应如实登记为小负载耗时增加，解释与可接受性尚待结清。

四次采样调用共16个扫描点，其中仅6个点见到目标，6个partial扫描、9个错过时隙；各调用3–5个点、仅1–2个点见到目标。另有4条原Popen exe partial、14次后代exe partial和23次线程观察缺口。缺测不是0；原生RSS/HWM、FD、scratch离散观察不能升级为精确峰值。此前348MiB/522MiB静态逻辑scratch包络也不能改称实测RSS。仍须按原5.3(2)结清资源生命周期/预算和耗时解释，并按必要性补同版覆盖；不把W7长期容量/W8自然24h或全平台笛卡尔积追加为W6独有门槛。

原始文件位于`.test-artifacts/w6-cli-ab-20261227/run6-reassembled/members/`。独立的离线计算为`run6-reassembled/derived-resource-summary-20261228.json`，SHA256 `2b21b3ee7d0fa4e95d3cfab2dda8698b67cbb1ad766a0ef095905af4be42f38b`；计算不重跑产品。证据、源、旧失败和单次许可不清理；当前仍不签完整W6、W7或生产。


## 2026-12-28 后续限定签收

[容量诊断CLI预算与耗时专页](2026-12-28-w6-capacity-budget-and-timing.md)补齐该单pair、non-durable入口的`H_B/H_F=0`、source pins、观察FD分类和2204行逻辑包络。Curie已限定签收路由预算解释，Arendt已限定签收耗时评估：成本为+20–40ms、配对中位+35ms，不是加速或无回归。先前原件中的`budget_pass=false`继续保留，新的限定结论不外推最大负载、热路径、所有平台或完整W6；不因floor未知先造新launcher。c9当前提交的三目标官方构建补证亦在专页，AWS完整32代及全包验收仍开放。
