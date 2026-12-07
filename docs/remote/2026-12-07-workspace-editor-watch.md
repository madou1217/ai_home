# D05 · WSL2 权威端与 Ubuntu 开发工具的文件监听

从 Windows 11 的 Debian WSL2 直接修改、原子保存、重命名文件，Ubuntu Desktop 两轮均通过 `aih workspace watch` 收到对应事件。与此同时，Ubuntu FUSE 挂载上的 GNOME `gio monitor` 和独立的内核 inotify 监听，在这三个操作的观察窗口均收到 0 条对应事件。重新读取挂载时，文件名和 SHA-256 已与 WSL2 权威盘一致。D05 对依赖原生目录事件的第三方工具仍为局部支持。

## 三种写入位置

两个普通用户进程均为 UID 1000。权威端运行 Debian 13 WSL2 `6.6.87.2-microsoft-standard-WSL2`，工作区及 Connector 状态位于 `/dev/sdd` ext4。挂载端为实体 MacBookPro12,1 上的 Ubuntu Desktop `7.0.0-28-generic`，使用 `/dev/fuse` 和预装的 GLib 2.88.0。构建输入为 `3c1f4826fb6da29658fee1b63bbb3afc85dbbf66`，两台机器上 `aih` 的 SHA-256 均为 `dbee895f384447589bcdf050c9ac1d39729f464e17d18c9ffb52b3be4fded08f`。

挂载经 `aih workspace native --mount-only --ack-experimental` 创建，类型为 `fuse.aih-remotefs`。另一个客户端运行 `aih workspace watch --require-source linux-inotify-mutation-v1`。在 Ubuntu 上分别对两个挂载子目录及本机 ext4 对照目录运行 `gio monitor --dir=<目录>`。从每个 GIO 进程的 `/proc/<pid>/fdinfo` 核对了 inotify 登记的设备号与目录 inode。独立观测进程同时监听各目录和初始文件，保留原始 mask、文件名及 rename cookie。

第一轮显式选择 GIO 的本地文件系统后端。第二轮在新目录使用该机默认环境重做三步，启动时同样核实了 GIO 的 inotify 登记。下表为默认环境下 GIO 公开输出的事件行数和独立 inotify **目录**事件数。每一列都是独立目录上的实际操作。

| 操作 | WSL2 修改权威盘，Ubuntu 观察挂载 | Ubuntu 通过同一 FUSE 写入并观察 | Ubuntu 本地 ext4 写入并观察 |
| --- | --- | --- | --- |
| 就地写 `note.txt` 并 fsync | GIO 0，内核 0 | GIO 3，内核 3，有 `changed` 与 `close_write` | GIO 3，内核 3 |
| 写临时文件、fsync、原子替换 `note.txt` | GIO 0，内核 0 | GIO 4，内核 5，含成对的 `moved_from`、`moved_to` | GIO 4，内核 5 |
| 将 `note.txt` 重命名为 `renamed.txt` 并同步父目录 | GIO 0，内核 0 | GIO 1，内核 2，GIO 报告新名 | GIO 1，内核 2 |

## RemoteWatch、Vim 与最终字节

首轮从 WSL2 Watch 的游标 12 开始，连续收到 13–35。就地写对应 13–14。原子保存对应 18–22，临时名与目标名的 rename cookie 均为 4877。最终重命名对应 32–33，cookie 均为 4881。三段观察窗口按 Ubuntu 时钟分别为 12.85、16.69、22.94 秒。在准备第二轮目录时，游标 36、37 分别报告 `watch_unhealthy` 和 `topology_changed`。后续文件事件为 38–61，本轮两次 rename 的 cookie 为 4883、4887。挂载关闭时自身统计了 47 个事件、46 次缓存失效、1 次删除通知和 0 次 Watch 失败。删除通知为全挂载累计值，无法归属到表中某个目标。

首轮 Ubuntu 同时用 Vim 9.1 打开挂载中的 `note.txt` 并启用 `autoread`。就地写和原子保存后，运行 `:checktime` 前缓冲区分别保留上一版内容。执行后触发 `FileChangedShellPost`，缓冲区分别出现新的一行和两行。最终重命名后，以 `:edit renamed.txt` 打开新名，读到相同的两行。

WSL2 原生路径与 Ubuntu 挂载逐阶段独立计算 SHA-256。就地更新后为 27 字节 `dfff8c712b0368e4e5e4e1fe5791d7e43b78f85a0d17987f18cfa136c5c5efc1`。原子保存后为 48 字节 `f8ce9798c513a32684a053d13aa8178c7417c1f1e466e260e765a5d19455a653`。重命名后两端仅新名保有后一个摘要，临时名与旧名均已消失。从 Ubuntu 挂载写入的独立子目录在 WSL2 原生路径也得到相同结果。

本次工作区 `wc-83e837319e9656eb78` 已撤销。Ubuntu 的 FUSE、Watch 与所有监听进程均已退出，两端私有目录清理前均无进程持有。Windows 既有服务仍由 PID 6272 监听 9527，`/healthz` 返回 200，Debian 自然停止。

原始回执位于 `.test-artifacts/r01-r18-workspace-editor-watch/`。`whole-remote-watch.jsonl` 保留协议事件及重置，`observers-ready.json` 和 `default-ready.json` 保留内核登记。`gio-monitor.jsonl`、`kernel-inotify.jsonl` 与 `default-*.jsonl` 记录两轮原始通知，`vim.jsonl` 记录实际缓冲区。`stages.json`、`default-stages.json` 和 `default-final-*.json` 保留写入与独立重读，`mount-retirement.log`、`retirement.json` 和 `windows-final.json` 记录收尾。[RemoteWatch 与 FUSE 缓存契约](./2026-11-29-remote-workspace-v2.md#phase-4--remotewatch)
