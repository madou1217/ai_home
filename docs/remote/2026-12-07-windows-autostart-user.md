# J04 · Windows 普通用户的服务启动与停止

Windows 11 上，`aih server stop --graceful` 原先会在普通用户的 `tasklist` 被拒绝后报告成功，即使同一 Server 仍在提供服务。改用已登记 Home 的运行记录、原进程句柄和认证关闭端点后，两个独立实例均在命令返回时退出。另行核对了三个驻留角色的启动预览、状态和 Clipboard 候选的按标签启动行为。

## 现有 Windows 注册与身份

登记主机 Windows 11 Build 26300 上，任务 `\com.meadeo.ai_home` 属于 `madou`，以 `Interactive`、`Limited` 和登录触发运行。检查时任务为 `Ready`，最近退出码为 0。`wscript.exe` 运行 `aih-server-launch.vbs`，VBS 异步启动 `aih-server-serve.cmd`。该命令文件设置 `AIH_HOME_DIR=C:\Users\madou\.ai_home`，启动包 `1.0.17-rc.1-win32-x64-82ce1ec37047` 中的 `aih-server.exe`。

真实进程所有者为 `MEADEO666\madou`，PID 6272，父进程 `cmd.exe` 为 PID 3636。运行记录、实际映像和 `127.0.0.1:9527/healthz` 相符，映像 SHA-256 为 `82ce1ec37047c1847c715aa275abe4125acc29563db52a7c0a8a61492940b42b`。Server、Connector、Clipboard 三个标准标签均没有同名 SCM 服务，后两者也没有同名计划任务。普通用户的正式 `autostart status --role server --json` 返回 `windows-schtasks`、`installed=true`、`loaded=true`。这个任务后端按 Home 中的安装标记给出两项状态，运行中的服务另由进程和监听确认。

## 三种角色的预览与启动

实测进程的完整性 SID 为 `S-1-16-8192`，管理员角色为假。三个单独的临时标签经登记观察者查询，计划任务与 SCM 注册数量均为 0。基线来自 `63bd7ca85`，另测 Clipboard 候选 CLI 的 SHA-256 为 `1cd82ac0c933fc2ca6bf3f05fabe5a353301a095f503506127a9c3a59061aecf`。

| 角色 | Windows JSON 中的实际命令 | 基线与 Clipboard 候选的 `start --role <角色> --label <临时标签>` |
| --- | --- | --- |
| Server | `aih-server.exe --host 127.0.0.1` | 两者均由任务计划程序返回标签不存在，退出 1 |
| Connector | 该版本 CLI 的 `workspace connect`，保留选择的 profile、项目、状态目录、原生模式、命令禁用和审批参数 | 两者均到达任务计划程序，退出 1 |
| Clipboard | 该版本 CLI 的 `network clipboard-e2ee resident-run sync-watch-path`，保留角色、路径和证书文件参数 | 基线要求再次提供驻留参数。候选按标签请求任务计划程序，由其返回标签不存在，退出 1 |

两版三种角色的 `status --json` 都返回 `installed=false`、`loaded=false`。Windows 的普通文本 `render` 只列出 systemd 和 launchd。JSON 含 `windowsScm`，即使显式选择 `--prefer-schtasks`，也没有登录任务的触发条件、实际账户或 VBS 操作。当前 SCM 注册代码把角色程序和参数交给 `CreateService`，Home、环境与日志只写入本地标记，进程入口也未接入已有的 SCM 控制分派器。注册代码省略服务账户时，Windows 会使用 LocalSystem。此处依据源码与 Windows 接口契约，现场执行范围为既有注册查询和私有预览。[CreateServiceW 的服务账户约定](https://learn.microsoft.com/en-us/windows/win32/api/winsvc/nf-winsvc-createservicew) · [Windows 服务控制分派器](https://learn.microsoft.com/en-us/windows/win32/api/winsvc/nf-winsvc-startservicectrldispatcherw)

## 普通用户的进程级平滑停止

原版对私有 PID 13840 报告已停止，10 秒后同一 PID 的 `/readyz` 仍然可用。另一个私有实例 PID 28016 的运行记录、映像和端口均匹配。普通用户调用 `tasklist` 查询该 PID 返回 1 和 `Access denied`。CLI 在 5.313 秒后退出 0，原进程仍返回 HTTP 200。向该实例的私有端口提交带本次独立凭据的 `POST /v0/management/shutdown` 得到 202，48 毫秒后原进程退出。

修复后的 Windows CLI 在打开原进程句柄后核对 Home、PID、系统创建标记和运行映像，向运行记录的环回监听发送关闭请求，并等待原句柄确认退出。下面两个同时在线的私有实例使用不同的凭据。CLI 环境中的端口分别保留为另一实例的端口。

| 选中的 Home | 运行记录 | 实际结果 |
| --- | --- | --- |
| A | `127.0.0.1:31646`，PID 52420 | 224 毫秒后 CLI 退出 0，原进程已退出。B 的 PID、创建标记保持一致，健康请求仍为 200。 |
| B | `[::1]:31655`，PID 19000 | 203 毫秒后 CLI 退出 0，原进程已退出。两处私有监听均已关闭。 |

Windows 候选 CLI 的 SHA-256 为 `8fce62fa1c34875aab76808213d37b2ecb897f9187a4f6fd991602c3bdeb609f`。收尾查不到本次进程和监听。正式 Server 的运行映像摘要、PID 6272、任务账户与状态和 HTTP 200 回执均与开始时一致。

原始回执位于 `.test-artifacts/r01-r18-j04-windows-user/`。`registered-before.json` 记录现有任务、实际账户及运行映像，`unregistered-labels.json` 记录三个私有标签的注册状态。`medium-product.json`、`candidate-medium.json` 保留三角色实际输出，`medium-graceful.json` 和 `pair-medium.json` 记录原版与双实例对照。Windows 计划任务的登录触发、SCM 安装和登录前冷启动未在共享主机执行。
