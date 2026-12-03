# C03 显式常驻运行与证书运维

本文件是实验性产品能力的操作契约及上线门禁，不是生产安装授权。当前不自动注册系统服务、不切换现有Fabric owner、不触碰操作系统剪贴板。

## 角色与所有权

- Relay：独立安装identity及数据目录，只持有opaque mailbox，无设备pair key。使用既有relay或relay-tailnet命令、明确私有地址和双端口。
- Device：使用已授权的本机identity及成对注册HTTPS/token路径。sync-watch-path同时发送已持久入队的密文并pull到独立密文收件箱。命令参数见aih network clipboard-e2ee help。send-watch-path仍为仅出站模式。
- 同一安装的identity/store是排他的；常驻运行时不能另起同一owner执行enqueue、管理或console。先通过正常停止确认原进程已退出，再执行本地离线管理，然后明确重启。不得删除lease、绕过owner、重复启动或复制identity来规避独占。
- Worker终止错误会取消另一worker并等待退出。恢复前检查阻塞原因，尤其是旧世代head、授权变化、队列或receipt容量；不自动跳过或重置。
- 前台终止使用宿主可验证的正常取消机制（POSIX SIGINT/SIGTERM；Windows原生交互console Ctrl+C）。超时不等于已释放owner。不要将Windows TerminateProcess、SSH断开或非交互ConPTY的退出能力视作已验证的优雅停止。

## 证书与状态

设备/relay使用既有identity生成CSR，明确IP、正确用途，由独立受信CA签发。CA私钥留在签发方；本机只部署公开CA与leaf链。验证签发身份、用途、IP、有效期、chain及相同identity，准备同目录临时文件并原子替换leaf PEM；禁止先截断在线文件。保持目录与文件权限，禁止链接/共享可写目录。

常驻角色向本地stderr发JSON事件clipboard_e2ee_certificate；role区分relay/sync-watch/send-watch。初次、变化及每5分钟heartbeat，检查间隔30秒。字段：

- state：valid（剩余有效期超过7日）、expiring（不超过7日）、critical（不超过24小时）、invalid（不通过本地验证）。
- leafSha256、leafExpiresAt、chainExpiresAt：公开证书摘要、Unix秒有效期。本地当前可用最长验证路径的最早到期时间；不是peer验证或业务成功证明。
- rootFile：unchanged、restart_required（磁盘集合不同）、invalid（磁盘文件无法读取或不满足根检查）。当前已加载根集合仍固定，不能依靠修改磁盘立即撤销CA。
- reason：固定错误类别，不输出证书文件路径、消息、token或私钥。

建议运维系统对critical/invalid/rootFile不为unchanged及heartbeat超过10分钟未到达告警；此为外部运维配置建议，尚未部署。不能只依靠进程存在或单一证书日志判断可用性，另需经授权真实业务probe验证端到端。

leaf续期不改变identity、不需要主动重启relay；验证新指纹、有效期和实际授权业务。relay异常leaf拒绝新认证，保持进程以便合法替换恢复；device发现无效本地证书停止，检查持久队列及阻塞后明确恢复。CA集合变更需独立审核停机重启：先审查预期根及双方兼容性、停止owner并确认退出，再替换批准的根、必要leaf和显式重启；拒绝未知CA的负向验证与原信任撤销确认不可省略。没有自动签发、CA reload或自动撤销运维。

## 宿主上线门禁

目前只提供显式前台角色；尚未安装生产systemd/launchd/Windows service，不声称系统重启恢复或宿主服务停止已通过。生产supervisor必须单实例、固定安装identity与绝对制品路径、最小权限、明确日志保留及健康/告警渠道、正常停止等待join；阻塞或证书失败不允许无限自动重启。需实测各宿主的受限重试、正常停机、崩溃和重启恢复、文件权限及真正业务可达。禁止自动回退旧协议或破坏持久队列。新增CLI完整原生产品验收、在线本地业务操作接口、容量与备份回退防护、独立安全审查和生产迁移均为未完成门禁。
