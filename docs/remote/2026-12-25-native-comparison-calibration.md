# 2026-12-25 W6原生A/B测量通路校准

**本记录仅关闭旧2266行私有安装上的读取兼容性和测量通路校准，不关闭最高配额、性能预算或完整W6。** 原262144行任务保持运行，W7、RemoteFS全矩阵、R16/R17/R18仍保留原退出门禁。

## 1. Owner、候选与不变边界

- owner：Codex `01a2a883-391b-7241-8b80-a81cd6cc89d4`；primary `/Users/model/projects/feature/ai_home`，文档在原隔离worktree编辑。
- 校准安装：WSL `/tmp/aih-w6-20261224.AN33Ze`，原生命周期已结束、上轮关闭/取消操作已结束。原生历史计数`[0,1133,1133,0,0]`，合计2266行。
- 原冻结CLI SHA256仍为`776bf0e66c5d9571e947a741d838fd95a281b2982a951593581c1f35f3001267`，未被对比制品替换。没有复制identity、修改SQL历史、重放协议或改生产配置。
- 原最大行数安装为另一目录`/tmp/aih-w6-maxrows-bxak64g8`。校准操作不访问其身份、见证、归档或进程；独立只读观察在校准后确认原控制器PID101239仍存活，A已归档24008行，第五批继续，目标仍262144行。
- 本次新增的操作工具与回执仅在`.test-artifacts/`或远端任务私有工具目录；没有新增单元测试或修改产品源码。

## 2. 两份可比制品，不是生产替换

以`d7f4e5f14d0b6b76cc9444d70d35f4a4549b39b8`作为产品源码基准。通过临时Go编译overlay恢复该基准的两个后续CLI列表文件，两份制品均保留跨平台构建修正；只在map对照中换回`c2cec391d^`的两个旧W6文件，并虚拟移除新增流式文件。没有把工作区文件回退或留存整树源码副本，临时overlay已删除。

两份制品均为Linux amd64、CGO0，同一Go工具链、同一依赖和构建参数：`-mod=readonly -buildvcs=false -trimpath -pgo=off -p 4`。独立复核确认构建元信息正文一致，差异限于上述三处W6实现；编译耗时不作性能证据。

| 制品 | SHA256 |
|---|---|
| map对照 | `ca1ef0da467032ea6ffd1842ef8b2625fe2225e0ddfe69ed1edc80bd76e52ed1` |
| streaming对照 | `ce4ed80f47c8239d7c3c7c8ae5dcf284b66ef253d6b4e93deb7119592e08d2c9` |

来源批准与执行批准分开：`APPROVE_COMPARISON_PROVENANCE`只允许保留候选。随后单独的`APPROVE_READ_ONLY_CALIBRATION`批准工具上传及一次只读校准，没有批准最高配额或性能验收。

## 3. 一次执行与保护条件

实际校准时间为2026-12-25 **06:02:30–06:02:31 +08:00**。只上传两份制品、操作器、批准记录和构建清单到新建私有目录`/tmp/aih-w6-comparison-tooling-20261225`；逐文件SHA256一致后才调用操作器。

- 先用原冻结CLI执行`backup-checkpoint`、`history-segment-authority-capacity`、`witness-status`；再以map、streaming、streaming、map顺序执行四次真实capacity；最后用原CLI重复三项检查。**10条原生命令均exit 0**。
- 每条命令使用新进程，并将NOFILE软/硬上限仅对该子进程设置为256。这是实际施加的描述符上限，不是测得的进程FD峰值。
- 每次命令退出、异常或取消均须先回收该次调用的全部后代，再核对受保护文件和目录。操作器使用自身subreaper、内核子进程枚举及PIDFD，仅对自己拥有的进程发信号；不依赖进程组覆盖全部后代，也不向原最大行数进程发信号。
- 状态写入失败也不能跳过清理；protected snapshot核验位于清理后的必经路径，先于结果解析和后续证据写入。任意失败即停止，不自动重放。
- 最初两份操作器审查未批准上传或执行；修正后v3操作器SHA256为`a66d47f393e44d5b0e69b9ab28f490b4dc3f131d1bf21727ccadcbfba29cd0e5`，仅该版实际上传执行。未批准记录仍保留。

## 4. 原始测量值与明确限制

GNU time测量实际capacity子进程；操作器自身在每次派发前的VmHWM均为**17895424字节**，低于四次报告值。原先长任务`wait4`继承高水位的问题不被抹掉，本校准另保留测量来源。

| 顺序 | 实现 | GNU time墙钟秒 | GNU time最大RSS（KiB） | exit |
|---|---|---:|---:|---:|
| 1 | map | 0.10 | 50356 | 0 |
| 2 | streaming | 0.12 | 51296 | 0 |
| 3 | streaming | 0.13 | 51156 | 0 |
| 4 | map | 0.09 | 50640 | 0 |

**该小样本中，两次streaming耗时和RSS均略高于两次map，不能宣称内存或延迟改善。** 这只有四次、2266行，且另一私有工作负载仍在同一WSL主机运行；不是最高行数、冷缓存对照或有统计意义的性能验收。未测物理scratch峰值，不把NOFILE256当成FD峰值，也不据此签收耗时回归预算。

## 5. 真实数据与退出核验

四次对比capacity输出均与原冻结CLI完整结果一致。前后checkpoint始终为`f63d07f922a3c4109b096935ed714c831ff74880e9f548814cebbc18cf921869`，见证revision6901、state clean。

每条命令后及最终快照核对：**11个文件**的SHA256/dev/inode/size/mode/uid与**7个目录**的dev/inode/mode/uid不变。原有双副本、identity与guard没有被替换、修补或清空。原操作器及记录的10个调用PID随后均已不存在；37份回执共34425字节经远端/本地逐文件SHA256核对一致，仅传递日志和元数据，没有传递身份库或密钥。

## 6. 下一门禁

继续原262144行工作负载与真实年龄观察。达到目标且安装释放后，仍须另行审查并执行同数据、同环境的最高规模资源/回归测量；本次四条校准数据不替代该步骤。AWS、runtime关闭故障及完整W6尚未因此通过；W7与RemoteFS全链不能提前签收。

### 证据索引

相对primary `.test-artifacts/remote-network-closure-20261224/w6-comparison-builds-20261225/`：

- `comparison-build-manifest.json`、两份`*-build-info.txt`、`review-receipt.json`：制品来源与独立来源复核。
- `calibration-review*.log`、`calibration-review-candidate-v3.json`、`calibration-approval.json`：未批准版本、最终精确操作范围与批准。
- `calibration-upload-receipt.json`：仅工具文件的远端完整性核对。
- `calibration-run.stdout`、`calibration-run.stderr`、`calibration-receipts/`：真实执行、四条GNU time原值、前后快照和冻结CLI检查。
- `calibration-transfer-manifest.json`：原始回执字节核验、退出PID观察及原最大行数任务仍在运行的独立观察。
