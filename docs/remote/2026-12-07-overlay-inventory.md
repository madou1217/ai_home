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
