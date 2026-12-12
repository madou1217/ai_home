# 网络插件连接工作区验收

本轮针对 WireGuard、Tailscale、Cloudflare Tunnel 的配置与操作体验重构。主仓库负责工作区、配置字段与状态展示；三个独立插件负责保存、应用配置及返回公开配置摘要。Logo、正式核心指南与 Pages 内容未在本轮修改。

## 交互与信息结构

- 每个插件独立显示「连接概览 / 连接设置 / 诊断与维护」，顶部说明用途、当前状态与下一步操作；准备组件、连接设置、启动连接、检查结果随真实状态变化。
- 概览优先提供当前可执行的操作，安装、补全配置、浏览器授权、应用配置与业务检查有各自入口。系统诊断与业务连通性分别标明来源；握手快照过期不等于业务断开。
- WireGuard 按本机身份、对端设备分组；UDP 与 SSH 方案只显示各自需要的字段。支持粘贴含单个对端的标准 `.conf`，不执行脚本，不支持的字段与多对端会阻止导入；导入只填写草稿，仍需检查并保存。
- Tailscale 常规设置只显示设备名称，Auth Key、代理和运行方式置于高级设置。连接结果中的登录入口可打开浏览器，不强迫普通用户先理解 Auth Key。
- Cloudflare 先选固定隧道、临时分享或凭据文件方案；分别显示令牌、本地服务地址，或凭据路径、域名与回源地址。切换方案保留已存凭据，只提交当前方案可见的修改。
- 普通已存参数可查看编辑；密钥只显示「已保存」，留空保留。保存与应用分开，失败不会清除待应用状态。草稿不进入 URL 或浏览器存储，离开页面前提醒，允许继续编辑或放弃。
- 卸载、断开、系统握手授权及高级维护从常规配置中移开。操作进行中显示经过时间、禁止重复提交；业务检查与连接变更互斥。
- 根据实际内容宽度调整插件列表、方案选择和表单列数。390 px 宽度下 WireGuard 表单为 314 px 单列，页面与视口均为 390 px，无横向溢出；768 px 也无横向溢出。保持原有全局主题，未使用大块 Alert 或左侧状态装饰条。

## 配置可靠性与修复

配置摘要是通过认证的显式投影。宿主按 schema 白名单、secretFields 和敏感字段名再次过滤，限制字段长度并拒绝多行内容。凭据文件只返回路径，不读取其内容。插件返回配置是否完整、字段是否已保存及配置是否待应用。

真实页面验收曾发现：`not-an-address` 能被旧实现保存。验收已将 Windows 地址恢复为原值，并核对已存配置与原 `.conf` 一致后恢复本次产生的待应用标记；未重启运行中的隧道。随后在前端与 WireGuard 插件同时补充 IP/掩码、网段、端口、密钥与 endpoint 校验。页面复验显示字段旁错误并聚焦错误项；插件拒绝错误值时不修改状态文件。

WireGuard 版本为 **0.2.27**，Tailscale 为 **0.3.5**，Cloudflare 为 **0.1.16**。双端已启用的插件均通过可信签名升级，权限声明保持一致；Windows 原来没有启用 Tailscale 插件，本次保留该状态，其 Tailscale 系统业务路径仍可达。

## 验收证据与边界

采用 self_review：复核主仓库精确变更范围、公开配置投影、密钥不回显、草稿清理、目标设备隔离、重复操作限制与三个插件的应用语义。TypeScript 检查、前端正式构建、Python AST、三个插件 validate、`git diff --check` 通过。没有新增测试用例。

真实浏览器检查了 Cloudflare 三方案字段切换、缺少令牌阻止保存、Tailscale 草稿离开保护与继续编辑、WireGuard 无效地址就地校验、390/768 px 布局。Mac 的 Tailscale 与 WireGuard 概览分别通过真实对端业务检查，最终 Windows 与 Mac 的 WireGuard 页面均显示「对端业务可达」。双端业务探测此前均返回 8/8 available，随后最终复测为 **6/8**：Rendezvous 与 Fabric 中继暂时不可用，WireGuard、Tailscale、QUIC、私网地址、SSH、Server Relay 保持可达。8/8 仅是此前采样结果，不能当作当前保证。插件 doctor 的 issues 均为空；Windows 仍有 4 个 warnings，Mac 仍有 6 个 warnings，包含既有插件签名和 installer 声明告警，未将其写成全部无告警。

四个仓库已提交并推送到各自 `main`：主仓库 `2ae68fdff`、WireGuard `c8bb2c0`、Tailscale `a4463dc`、Cloudflare `d4c8d06`，远端分支均已验证包含对应提交。本轮没有新建分支或 worktree。双端最终前端的 221 个文件逐项匹配，HTTP 入口 SHA-256 均为 `86a063dcf56d90ea5416f4ad454dc86a8a97dc8758f58094c68fb15d0e3577c1`。临时 SSH 管理转发曾断开，Mac 服务未退出；恢复转发后最终页面业务检查通过。该管理转发不属于 WireGuard 数据面。

本轮探测证明当前配对业务入口可达，不代替任意大小文件实传、长期稳定性、独立双出口聚合或精确输入到显示延迟验收。Cloudflare 的进程运行也不等于公网源站验收，页面保留路径未验证状态。首次安装与未登录设备的新授权分支未在现有已登录网络上强制复现，以免打断当前业务。

原始记录保留在双端 `.test-artifacts/network-plugin-ux-20261212/`：`configuration-acceptance.json`、`typecheck-acceptance.log`、`web-build-acceptance.log`、`plugin-delivery-*.json`、`server-delivery-*.json`、`web-delivery-*.json`、`business-reviewed-*.json`。验收脚本与二进制不提交。其他会话的资源预压缩、Service Worker 及 HTTP 资源处理改动，以及已有未跟踪 `SHA256SUMS`，保留原状。
