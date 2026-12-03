# 给 AI 发图片：从复制到发送

**截图不用保存、不用手动上传。复制图片，在 AI 输入框粘贴即可。** 本指南适用于已包含本功能的 AIH 版本；源码已合入 main，不代表你已安装该版本。

![三步操作流程：复制图片、打开 AI、粘贴后确认附件](../assets/attachment-use-flow.svg)

## 1. 选一种使用方式

| 你在哪里使用 | 怎么做 |
| --- | --- |
| 本机 AGY | 终端运行 `aih agy`，复制图片后按 Ctrl+V |
| 网页聊天 | 打开聊天输入框，直接粘贴图片 |
| macOS 原生快捷聊天 | 在输入框按 ⌘V |
| SSH 远程 AGY，不保留会话 | `aih ssh --clip-frames user@host -- aih agy` |
| SSH 远程 AGY，断线后继续 | `aih ssh --clip-tmux user@host -- aih agy` |

远程命令在**你面前的电脑**上执行。把 `user@host` 换成平时 SSH 登录的用户名和地址。两端都需要包含此功能的 AIH；持久会话还需要远端能执行 `tmux`。

## 2. 确认图片已经加进去

远程模式先等终端显示 `remote attachment transport ready`，再按 Ctrl+V（也支持 Alt+V）。看到附件数量才按 Enter 发送。

![真机终端输出节选：AGY 显示 2 media attached](../assets/attachment-agy-verified.svg)

*真实 AGY 1.5.23 的终端文字节选，已去除账号及路径；非桌面截图。*

## 3. 断线后怎么继续？

使用 `--clip-tmux` 时，断开 SSH 不会结束 AI 会话。重新连接：

```bash
aih ssh --clip-tmux user@host -- aih ss --all
```

选择原来的 AGY 会话，或者在命令末尾加会话名直接进入。等就绪提示再粘贴。切换到另一个 pane（终端分屏）时，图片不会误发到那里。

## 粘贴失败怎么办？

| 现象 | 解决办法 |
| --- | --- |
| 远程没有就绪提示 | 确认两端 AIH 都已更新，使用上面的命令；不要直接用普通 ssh |
| 提示找不到 tmux | 在远端检查 `command -v tmux`；或改用 `--clip-frames` |
| 提示 `attachment_pane_unavailable` | 切回启动 AGY 的原分屏；必要时重新连接 |
| 图片无法读取 | 确认剪贴板里是图片而不是文件路径或文字；试试 PNG/JPEG |
| 图片太大 | 单张限制 10 MiB、5000 万像素；聊天每次最多 8 个附件 |

正常退出会清理临时图片。macOS/Linux 异常退出后，超过 24 小时且确认已失效的临时图片目录和连接文件会在后续使用时回收；聊天历史中的附件不会因此删除。

本机 AGY 已由用户确认可用；远程直连与 tmux 已在 Mac 上真实 SSH 回环验收。Windows/Linux/WSL 真机、其他 CLI 的 AIH 附件接管、正式发行版安装及模型视觉推理仍待验收。其他 CLI 原有粘贴方式不受影响。

[技术原理、开发流程与验收记录](../architecture/attachment-runtime.md)
