# H04 · WireGuard 握手和 Cloudflare Tunnel 现场盘点

北京时间 2026-12-07 01:06:53–01:07:36，对 AIH 已登记的四台主机进行只读检查。Mac 与 Ubuntu Desktop 均报告零个 WireGuard 接口和零个已配置 peer。AWS 和 Ubuntu Desktop 上共有三个运行中的 cloudflared 进程，其各自持有的回环 `/ready` 均返回 HTTP 200。H04 的当前 WireGuard 握手与指定应用回源仍待验收。

| 主机 | WireGuard 现场结果 | cloudflared 现场结果 |
|---|---|---|
| Mac mini M4 | `wg` 可用。接口 0，已配置 peer 0，近 180 秒握手 0 | 工具可用，运行进程 0 |
| Ubuntu Desktop x86_64 | `wg` 可用。接口 0，已配置 peer 0，近 180 秒握手 0。内核同类接口 0 | 两个进程。各自的回环端口 18083、18084 返回 HTTP 200，`readyConnections` 分别为 1、4 |
| AWS Ubuntu ARM64 | 当前命令路径无 `wg`，主机网络命名空间内 WireGuard 接口 0 | 一个进程，systemd 服务为 active/running。该进程的回环端口 20241 返回 HTTP 200，`readyConnections` 为 4 |
| Windows 原生 | 当前命令路径及标准安装目录均无 `wg.exe`，运行中的 WireGuard 隧道服务 0 | 进程 0，系统未登记同名服务 |
| Windows 上的 Debian WSL2 | Windows 查询显示该发行版当时已停止，来宾数据未采集 | 同左 |

`readyConnections` 表示该 cloudflared 进程报告的就绪连接数。此次请求只到达本机进程的健康端点。三个端点各自对应的域名、授权应用 origin 和端到端身份校验仍缺当日请求回执。2026-11-23 曾在 AWS 的 credentials 模式下验证具名隧道的完整域名回源。另一次 WireGuard 实验曾通过 SSH 承载两端握手，临时接口、密钥及中继随后已回收。[既有具名隧道记录](./2026-11-23-cloudflare-named-tunnel-acceptance.md) · [既有 WireGuard 实验](./2026-11-23-wireguard-tunnel-acceptance.md)

## 复核

本机证据目录为 `.test-artifacts/r01-r18-h04-readonly/`。各机结果见 `mac.json`、`ubuntu.json`、`aws.json`、`windows.json`、`wsl.json`。Unix 主机在目标端聚合 `wg show all latest-handshakes` 的时间列，仅输出 peer 数和最近握手时间。Cloudflared 检查先按进程归属筛选现有 TCP 回环监听，再查询 `/ready`，只保存 HTTP 状态和就绪连接计数。

```sh
inventory=.test-artifacts/r01-r18-h04-readonly
python3 "$inventory/probe.py"
python3 "$inventory/dispatch.py"
```
