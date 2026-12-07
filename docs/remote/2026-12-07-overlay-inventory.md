# H04 · WireGuard 握手和 Cloudflare Tunnel 现场盘点

北京时间 2026-12-07 01:06:53–01:07:36，对 AIH 已登记的四台主机进行只读检查。Mac 与 Ubuntu Desktop 的运行接口均报告零个 WireGuard peer。AWS 和 Ubuntu Desktop 上三个 cloudflared 进程各自的回环 `/ready` 均返回 HTTP 200。随后用当前 AIH 受管配置核实了指定 AWS 应用，经公网具名域名成功读到相同的 AIH 健康响应。H04 仍缺当前 WireGuard 握手。

| 主机 | WireGuard 现场结果 | cloudflared 现场结果 |
|---|---|---|
| Mac mini M4 | `wg` 可用。接口 0，已配置 peer 0，近 180 秒握手 0 | 工具可用，运行进程 0 |
| Ubuntu Desktop x86_64 | `wg` 可用。接口 0，已配置 peer 0，近 180 秒握手 0。内核同类接口 0 | 两个进程。各自的回环端口 18083、18084 返回 HTTP 200，`readyConnections` 分别为 1、4 |
| AWS Ubuntu ARM64 | 当前命令路径无 `wg`，主机网络命名空间内 WireGuard 接口 0 | 一个进程，systemd 服务为 active/running。该进程的回环端口 20241 返回 HTTP 200，`readyConnections` 为 4 |
| Windows 原生 | 当前命令路径及标准安装目录均无 `wg.exe`，运行中的 WireGuard 隧道服务 0 | 进程 0，系统未登记同名服务 |
| Windows 上的 Debian WSL2 | Windows 查询显示该发行版当时已停止，来宾数据未采集 | 同左 |

`readyConnections` 表示该 cloudflared 进程报告的就绪连接数。Ubuntu Desktop 两个进程本轮的证据到各自的健康监听为止。11 月 23 日的 WireGuard 实验曾通过 SSH 承载两端握手，临时接口、密钥和中继随后已回收。[既有 WireGuard 实验](./2026-11-23-wireguard-tunnel-acceptance.md)

## AWS 具名隧道的应用回源

11 月 23 日记录过 `proxy.meadeo.com` 至 AWS 回环应用的具名隧道。12 月 7 日先核对当下的归属和路由，再发出一次公网健康请求。[既有具名隧道记录](./2026-11-23-cloudflare-named-tunnel-acceptance.md)

1. AWS 的 AIH 数据库仍有一个与该 HTTPS 域名精确匹配的受管 profile，并登记了 `http://127.0.0.1:9527` 的本机 profile。服务器配置端口为 9527，实际监听属于 `aih-server`，只绑定回环。
2. 针对 root 所有的 `/etc/cloudflared/config.yml` 执行 cloudflared 的离线路由匹配。已登记域名的 `/readyz` 精确命中该域名和 `http://127.0.0.1:9527` 的 origin。
3. 北京时间 01:12:46，Mac 使用系统信任的 TLS 证书验证，向该域名执行一次 `GET /readyz`。该请求未携带凭据，未跟随重定向。AWS 本机与公网均返回 HTTP 200、`service=aih-server`、`ready=true`、`ok=true`。两份 522 字节原始正文的 SHA-256 同为 `b141f8dd46b47c6fb7c19623699d458e7a195ddd5344e10239d4870c6cafe945`。
4. 公网响应带有 CF-Ray，缓存状态为 DYNAMIC。请求前后的 AWS cloudflared 计数显示转发请求增加 1、HTTP 200 增加 1、请求错误增加 0。这些计数覆盖整个进程。结合精确匹配的当前路由和相同的应用正文，本次验证了这个 AWS origin 的公开健康端点。Cloudflare Access、mTLS 和需要登录的业务接口仍需各自的证据。

## 复核

本机证据目录为 `.test-artifacts/r01-r18-h04-readonly/`。各机结果见 `mac.json`、`ubuntu.json`、`aws.json`、`windows.json`、`wsl.json`。Unix 主机在目标端聚合 `wg show all latest-handshakes` 的时间列，仅输出 peer 数和最近握手时间。Cloudflared 检查先按进程归属筛选现有 TCP 回环监听，再查询 `/ready`。AWS 受管 profile、离线路由和本次公网回执分别见 `aws-bindings.json`、`aws-rule.json` 和 `origin-health.json`。

```sh
inventory=.test-artifacts/r01-r18-h04-readonly
python3 "$inventory/probe.py"
python3 "$inventory/dispatch.py"
python3 "$inventory/origin-health.py"
```

最后一条默认重新核对 AWS 当前的受管配置、离线路由和监听归属，输出本次公网请求数 0。上述单次公网验收回执保存在 `origin-health.json`。

## 专用 Ubuntu 来宾的原生 WireGuard 握手与双向数据

北京时间 12 月 7 日 10:10:23–10:10:24，专用 Ubuntu 24.04 ARM64 来宾的两个网络命名空间通过内核 WireGuard 直接握手。AIH Fabric 在隧道内完成 IPv4、IPv6 两种地址的双向认证探测。单独传输的二进制文件也在接收端逐字节相符。此次使用新建的临时 peer，生产设备之间的 WireGuard 路径仍待验证。

两端各有独立的 WireGuard 接口、密钥、AIH Home 和 Fabric 身份。底层 veth 的 IPv4 UDP 端点为 `10.218.49.1:51831` 和 `10.218.49.2:51832`。隧道内地址为 `10.218.50.1/32`、`10.218.50.2/32` 及 `fd92:8839:a04::1/128`、`fd92:8839:a04::2/128`。两个 WireGuard 接口分别在自己的命名空间里创建，UDP 套接字也位于各自的命名空间。[WireGuard 的网络命名空间约定](https://www.wireguard.com/netns/)

使用干净提交 `1d2519ef3` 构建的 Linux ARM64 CLI，SHA-256 为 `f10a9c7449be76b8ef706b9063157ee7d322f954bb6a9317bf4a205a4903b352`。来宾内核为 `6.8.0-117-generic`。在任务私有目录解出 Ubuntu 的 `wireguard-tools`，包 SHA-256 为 `2f8761955f15fe61e69d7b0352a50421d26da3660b84335d1b01c197438a50fa`，与来宾 APT 索引一致。命名空间配置与探测使用该专用来宾的管理员权限。

| AIH 命令与观测 | IPv4 A → B / B → A | IPv6 A → B / B → A |
| --- | --- | --- |
| `aih network probe-overlay` | 3 ms / 4 ms | 3 ms / 3 ms |
| 接收端 HTTP 状态与逐字节比较 | 两方向 HTTP 200、`cmp` 退出 0 | 两方向 HTTP 200、`cmp` 退出 0 |
| A / B 发出的文件大小 | 131071 / 131073 字节 | 131071 / 131073 字节 |

两端先用 `aih network identity` 独立读取节点 ID，`pair-begin` 后按对方实际 ID 执行 `pair-confirm`，只授权 `fabric-probe`。每个地址单独执行 `path-add-overlay <path> <node> <ip:port> wireguard`。接收端运行 `probe-listen <ip:port> --allow-non-loopback`，发送端运行 `probe-overlay <path> <wg绝对路径> <本端接口> <对端公钥>`。四次均返回目标节点 ID、对应路径 ID、`ok=true` 和 `mode=wireguard-tunnel`。该产品探测绑定指定接口，核对目的地址所属 peer 和 180 秒内的握手，使用认证通道传输 32 字节随机挑战并对照回显。

首次产品探测前两端的握手时间、收发计数均为 0。探测后两端的 `wg show <iface> latest-handshakes` 都为 `1796609423`。另以标准 HTTP 文件服务提供本端文件，让对端的 `curl --interface <wg接口>` 分别经 IPv4、IPv6 下载。A 发出文件的双端 SHA-256 均为 `43b60c2bc38ffd49b723afc695466f01ff865cb851bbb59fc8540d9c756e1d96`，B 发出的均为 `483878ec23dfb5233eb0d86f0bac5e9ab46a7ebd0b00ac6a7f653dd2b138264c`。四次接收的实际地址和路由都指向预期接口。结束时 A 的 WireGuard 收／发计数为 298816／299464 字节，与 B 的发／收计数完全对应。

两套命名空间、接口、临时密钥、Fabric 身份和文件均已移除，本轮自动加载的 WireGuard 模块已卸载。来宾默认网络的接口与路由和开始时一致。原有服务在端口 19556、19656 上保留相同的 PID 和监听，收尾健康请求均为 HTTP 200。完整双端计数、四次产品回执和四次文件回执在 `.test-artifacts/r01-r18-h04-wireguard/dataplane-1.json`，构建和清理摘要分别在同目录的 `build-1.json` 和 `guest-cleanup-1.json`。这次证据覆盖同一来宾的两个真实内核 peer，跨物理主机的原生公网 UDP、NAT 和自动回退仍待验。
