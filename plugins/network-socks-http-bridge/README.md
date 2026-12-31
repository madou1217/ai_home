# SOCKS → HTTP 宿主托管代理桥

## 当前交付边界

1.2.0 源码候选将监听、目标范围检查、SOCKS、DNS、文件读取及原资源回收
移到 Go 宿主；Python 仅回复 lifecycle-v1，不再自行开 socket、线程或读取
`socksUrlFile`。**源码存在不等于已编译、已签名安装、真实权限确认或业务验收。**
不要直接把旧版启用命令的成功记录当作本候选已通过。

## 权限与配置

`permissions.proxyBridge` 是随已签名制品审核、展示和确认的权限上限。
普通配置、配置确认按钮、`confirmed:true` 都不能扩大该权限。

- 默认只允许回环 `127.0.0.1`/`::1` 的3128或显式OS临时端口0。
- 本示例制品的静态端点是 `socks5h://127.0.0.1:1080`。其他端点须在实际
  制品清单中明确声明、签名并重新确认，不能通过配置悄悄授权。
- 显式受管来源 `proxy.serve.current` 跟随宿主自己的
  `<AIH home>/run/proxy/entry.json`，仅接受当前用户私有的回环入口，逐个新连接
  读取当前端口/凭据；原有已建立隧道不因轮换重接。
- 受管来源保留远端DNS：当前producer发布的`socks5://`不意味着改成本机解析。
  只有显式声明的静态`socks5`端点才允许本机目标DNS。
- 当前示例明确申请任意TCP目标（包含本机和局域网），不是只申请HTTPS网站。
  部署时可改为指定域名/端口列表；真实新制品确认前不得启动。
- 静态`socksUrl`和`upstreamRef`只能选择一个；清空另一个字段，不自动覆盖。
- 任意旧`socksUrlFile`路径不会被默认为已授权。外部文件导入/观察迁移仍未接通，
  不能把拒绝它写成完整迁移成功。

实际配置只能通过已有认证管理接口和实例CAS保存/发布。`configure`以及
`autostart-enable/disable`复用现有已确认权限指纹，不设置`acceptPermissions:true`，
不创建第二套状态文件；CAS冲突拒绝覆盖同伴配置。准备失败不写状态；状态提交后
发布失败会明确报告失败，后续依真实desired state恢复，不偷偷回滚。

## 业务与生命周期

- `start`/`stop`/`restart`操作宿主原监听与连接；只有收完旧原资源后才能重新bind。
- `probe`接受可选JSON `{ "host": "example.com", "port": 443 }`，默认目标仍需在
  已确认范围中。真实SOCKS CONNECT成功只证明协议应答，不是TLS或应用流量验收。
- `autostart-enable/disable`是插件恢复/宿主启动时的配置，不谎称已安装OS系统服务。
- prepare/activate不提前监听。旧代回收后，lifecycle-v1 published中的真实宿主
  bind完成才允许Runtime READY；失败停止新代且保留原回收义务。
- 支持HTTP CONNECT和绝对地址HTTP；只做TCP字节转发，不终止TLS，不直连fallback。
- 双向流保留半关闭，不用短隧道寿命替代长连接。停用、代次退休或真实trust撤销时
  关闭原监听与原连接；有界等待超时返回UNKNOWN，不当作已收完。

有限容量为4个原服务、32个原客户端、4个受管读取；在途/迟到/UNKNOWN资源均计数。
过载原socket关闭同样有界且保留原收据，不建立无限拒绝队列。

## 平台与验收

当前受管文件安全读取源码实现Darwin/Linux；Windows必须补齐真实私有ACL及
reparse后端，不能用Unix mode替代。整个process sandbox的各平台实际资格、签名helper、
新制品真实确认、页面检查、真实应用字节、轮换/撤权/回收/恢复及生产门均须分别验收。
详见`docs/plugins/proxy-bridge-authority.md`。未完成这些门前不得声称本插件已可投产。
