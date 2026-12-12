# 历史资料与原始证据

当前使用说明从[文档目录](README.md)进入。本页资料记录特定日期、设备和版本；设计、计划、编译与局部验收不能直接转换成当前产品承诺。

## 本次重写前的文档

旧版本可在 Git 历史中直接追溯，无需另建 archive 或源码副本：

- [重写前的 README](https://github.com/madou1217/ai_home/blob/ca6bc747dbc33b67f1cafbdb89d4feca3f9e6429/README.md)
- [重写前的产品页](https://github.com/madou1217/ai_home/blob/ca6bc747dbc33b67f1cafbdb89d4feca3f9e6429/site/index.html)
- [原始 R01–R18 详细核对表](https://github.com/madou1217/ai_home/blob/ca6bc747dbc33b67f1cafbdb89d4feca3f9e6429/docs/remote/requirements-audit-2026-12-03.md)
- [原始 A01–K05 实施子项](https://github.com/madou1217/ai_home/blob/ca6bc747dbc33b67f1cafbdb89d4feca3f9e6429/docs/remote/implementation-checklist.md)

## 最近业务验收

| 资料 | 用途 |
| --- | --- |
| [设备路由、插件页面与内容](reports/2026-12-12-device-routing-acceptance.md) | 七路径复测、严格选路失败、页面与桌面统计 |
| [插件与传输](reports/2026-12-12-plugin-transport-acceptance.md) | 启动与取消、单出口、多路径内容 |
| [WireGuard 授权续验](reports/2026-12-12-wireguard-authorization-followup.md) | 早期授权失败与回执实现；后续状态看设备路由报告 |
| [P2P 与桌面](reports/2026-12-11-p2p-desktop-acceptance.md) | 调度、空闲宽带窗口与较早实流 |
| [归档成果正向整合](reports/2026-12-11-archive-forward-integration.md) | 来源、保留、主线落点与证据缺口 |

## 远程开发专项

- [Connector 限定范围验收](remote/2026-12-08-workspace-connector-r02.md)
- [AWS Agent 开发 Mac 项目](remote/2026-12-08-aws-agent-mac-dev-r03.md)
- [RemoteFS](remote/2026-12-08-remotefs-r04.md)
- [RemoteWatch](remote/2026-12-08-remotewatch-r05.md)
- [RemoteExec / PTY](remote/2026-12-08-remoteexec-pty-r06.md)
- [跨客户端与平台](remote/2026-12-08-multi-harness-r07.md)

`architecture/`、`plans/`、`superpowers/`、`migration/`、`reviews/`、`testing/` 与日期命名的 `remote/` 文档保留原记录。旧 SVG、截图和设计稿只作为原记录附件；当前首页与指南不再使用旧首页图和虚构 UI。

图片粘贴的旧阶段资料保留在[附件指南](attachments/README.md)；它不构成本轮逐客户端、逐模型重新验收。当前翻译凭据规则以[Lingua inference-only 说明](../lingua/README.md)及[写作与翻译指南](guides/writing.md)为准。
