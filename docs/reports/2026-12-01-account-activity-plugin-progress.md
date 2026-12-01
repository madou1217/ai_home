# Account Activity 插件开发阶段验收

基线 origin/main 07ce92cc73a14cdd2fb31f45dcb322875617df0a，独立 worktree /tmp/aih-account-activity.zfg0gi。

独立私有 GitHub 仓库：madou1217/aih-plugin-codebuddycn-checkin，main 417f4c404abc4568dfd4178787175e5d1cb2b35c。TS 编译通过，CLI validate --load 通过，pack 成功；制品 SHA-256 5156f69291f720a9b98d3094fc51754bb7bb7898ef268599f00b4bee81c31bb0，22744 bytes，unsigned。

真实运行：macOS arm64（Node 26.13.1）、Windows amd64（Node 22.22.2）、Debian WSL2 linux/amd64（Node 24.12.0）均退出 0。实际解包制品，启动真实 Node Plugin Host，验证两项能力自动发现、Reverse RPC、实际本地 HTTP 协议服务上的状态查询、probe、领取、重复领取识别、两账号聚合、计划任务、停用与重新启用；生产 requester 在账号不存在时拒绝且未访问网络。日志 .test-artifacts/account-activity/acceptance-{mac,windows,linux}.log。当前真实业务验证使用隔离的本地上游协议 fixture，并未使用真实用户账号或访问真实上游，成功凭据注入及实际账号出口尚未验证。

已有回归命令：go test ./internal/adapters/accountactivity ./internal/runtime/pluginhost ./internal/runtime/scheduledtasks ./internal/transport/http/webuiaccountliveapi ./internal/host/aihserver -run 'Test(NativeExecutor|ScheduledTask|ScheduledPlugin|ServiceReconcile|.*Activity)'。前三个包实际测试通过，后两个包编译通过、无匹配测试。Server/CLI macOS 构建通过。尚未执行本轮完整 WebUI 生产构建及原生 GUI 验收。

第二批参数校验、SDK 类型等强化写入被远程工具安全检查拦截，未应用。核心工作区保留未提交，不发布主程序。没有覆盖并行会话或部署现有服务。下一步完成上述正式迁移门禁后，再对主程序做 scoped commit/push。

## 第二轮：发布门禁强化

独立插件 v1.0.1 已推送 main，commit `495573cf33d45c689bc369090bb187157b48ed9b`。最终制品 SHA-256 `f487068d9d8ec4a2b816be3c8cebeed39776996556f7872a7ba40adbdfaedce9`（26254 bytes，unsigned）。

- SDK 类型、严格参数/账号范围、单账号参数 API、显式 accountRequest 权限及结果校验已完成，生成契约检查与 WebUI 生产构建通过。
- 新版实际 Plugin Host/隔离协议服务三平台验收通过：`acceptance-v101-{mac,windows,linux}.log`。测试后仅做共享认证 helper 分离及入口校验收口；macOS 全包相关回归、Server/CLI 构建及最终 CLI 生命周期通过。最后封装文件 README/build script 与三平台运行制品略有不同，运行 JS 未变化。
- 标准 CLI 真 Server 安装、未批准权限拒绝启用、批准后发现能力、测试版本 1.0.2 升级、停用、服务重启、卸载/重装、保留计划任务 ID：`lifecycle/acceptance-final.log`。
- 实际 AccountRequestBroker 使用合成账号库、两个账号的认证头绑定、跨 origin 拒绝、只读限制、重定向阻断、响应上限、本地代理选路：`broker-mac.log`。没有访问真实上游；macOS 账号专属出口选路通过，Windows/Linux 绑定出口受既有 resolver 平台限制。
- `final-regression.log` 相关包通过；Server 全包测试中既有 `TestBuildWebUIPluginRoutes_ServeMuxAndFailClosedDoctorWithHostService` 期望 15 实际 20 条路由，在基线 07ce92cc7 同样失败，未改其他会话代码。未做真实浏览器逐项验收。
- 三平台默认账号库探测均无 CodeBuddyCN 已导入账号（`live-probe*.log`），真实上游业务门禁仍阻塞。没有向真实账号发起签到写操作，没有更改生产服务。主仓库保留未提交的隔离 worktree，等待实际目标账号验收和最新 main 集成审查。

## 账号库路径纠正及真实上游验证

上一轮无账号结论无效：Desktop Commander 的 HOME 是独立账号投影目录，并不是物理宿主 HOME。Mac 真正的 AIH 数据根为 `/Users/model/.ai_home`。只读聚合核实 codebuddycn 12、codebuddy 8、workbuddycn 1，均有非空凭据记录。投影账号库上述三种 Provider 均为空。live-probe 验收脚本改为要求显式 AIH_HOME_DIR、AIH_HOST_HOME，禁止从执行 HOME 静默推导。

以真实 AIH 数据根运行隔离 Plugin Host 与生产 AccountRequestBroker，通过独立 v1.0.1 插件执行真实上游只读状态查询：`PASS real CodeBuddyCN read-only upstream status: active=true todayCheckedIn=true; no claim issued`（`live-probe-corrected.log`）。未写入生产数据或重复领取；已签到账号的实际领取成功和积分变动仍未验收。Windows/Linux 默认账号库结论亦不可视为生产账号库事实。

## Toolkit 浏览器交付
- /ui/toolkit?panel=native-resources&resource=aih 深链直接定位 AIH 能力插件。
- 首次安装实例为空时正常展示启用；按精确版本与 revision 提交权限确认；授权取消无写入；停用/启用按钮实例分离避免复用防抖锁。活动插件不提供脱离账号范围的 JSON 调试入口；已激活时显示账号管理及计划任务业务入口。
- 浏览器生命周期写入切换至 Go /v1/management/plugins/*（安装/上传/实例启停/卸载）；真实宿主负责 Node 版本判定及 accountRequest 授权判断。
- 真实 Chrome + 独立 Go Server + 构建 WebUI，合成账号库。最终日志 `.test-artifacts/account-activity/toolkit-browser/acceptance-final.log`：上传、首次启用、取消授权、确认启用、真实实时账号目录、签到/状态查询两个可见按钮、计划任务选择器、停用/重启用全部通过。截图 installed.png / permission.png / enabled.png / account-activities.png / scheduled.png。非生产数据库；未重复执行真实签到。
- 生产构建最终日志 `.test-artifacts/account-activity/web-build-toolkit-final2.log`，相关 Go 回归 `toolkit-regression.log`。
- 独立私有仓库 v1.0.1 预发布已上传 26254 字节制品及 SHA256SUMS，远端制品 digest 与本地一致：f487068d9d8ec4a2b816be3c8cebeed39776996556f7872a7ba40adbdfaedce9。https://github.com/madou1217/aih-plugin-codebuddycn-checkin/releases/tag/v1.0.1 。无发布者签名；须使用可信本地包安装并确认权限。
- 本机运行发行版及并行主分支涉及其他会话变更，未经合并验证不覆盖当前 Server/应用制品。真实首次领取积分仍未执行。
