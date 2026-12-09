# Lingua 原生桌面端回归

## 本地执行

在仓库根目录运行：

```bash
node lingua/build.mjs
cargo test --locked --manifest-path lingua/desktop/src-tauri/Cargo.toml
cargo build --release --locked --manifest-path lingua/desktop/src-tauri/Cargo.toml
```

`node lingua/build.mjs` 必须先执行：Rust 通过 `include_bytes!` 嵌入 Desktop、Chromium 与 Firefox 扩展资源，直接运行 Cargo 测试会因为缺少 `lingua/dist` 文件而编译失败。

## macOS GUI 会话预检

在目标 Mac 的**已登录桌面用户会话**中运行：

```bash
scripts/testing/lingua-macos-gui-preflight.sh
# 可选：指定 JSON 报告路径
scripts/testing/lingua-macos-gui-preflight.sh /tmp/lingua-gui-preflight.json
```

脚本使用临时隔离的 Swift/Clang Module Cache 编译原生探针，退出时清理临时编译目录。JSON 报告保留在指定位置（默认写入带时间戳的 `/tmp` 文件）。

预检只读取以下信息，不会修改系统设置、申请 TCC 权限、模拟按键、写入剪贴板或读取剪贴板内容：

- 当前进程是否处于活动控制台登录会话，以及登录是否完成。
- 主显示器是否活动及其分辨率。
- Lingua（`com.meadeo.translation`）进程、PID 和屏幕可见窗口数。
- 当前前台应用名称。
- 当前 Runner 自身的 Accessibility 授权状态。
- 剪贴板是否包含纯文本及其类型数量（不读取文本值）。

退出码：

- `0`：检测到活动 GUI 会话且 Lingua 进程存在，满足进入人工 GUI 验收的前置条件。
- `2`：当前不是可用 GUI 会话、Lingua 应用没有运行，或应用没有可见窗口。
- `1`：探针编译、运行或报告写入失败。

**重要边界：** `runnerAccessibilityTrusted` 是探针进程自己的 TCC 状态，不代表 Lingua 应用的授权状态。Lingua 的真实权限应通过应用自身的原生能力接口确认。预检的 `ready_for_manual_acceptance` 也只代表环境就绪，不代表 GUI 功能已验收通过。

不要从 Desktop Commander 的隔离后台 HOME 或 CI 执行环境来判定 GUI 结果。应从已登录桌面的 Terminal 启动；如需无人值守，可由该用户自己的 LaunchAgent 启动，并将报告写入独立路径。

## 自动化覆盖

`.github/workflows/lingua-desktop-tests.yml` 在 Lingua 源码或桌面端变更时运行 macOS、Windows、Linux 三平台矩阵：

1. 构建 Lingua 前端及扩展资源。
2. 执行原生 Rust 单元测试。
3. 构建 Release 原生可执行文件。

当前原生单元测试覆盖：

- API Base URL 协议、Loopback HTTP、凭据、路径和资源白名单。
- 普通 API Key 格式校验。
- 直连与 Server 路由请求体字段边界。
- OpenAI SSE 分片、结束标记、无效数据、输出上限。
- OCR 多引擎共识与大输入保护。
- 图片收件箱 PNG 签名、文件名白名单、大小限制与落盘。
- 单实例、版本激活与升级交接。
- 浏览器扩展资源完整性和重复安装幂等性。

## macOS GUI 人工验收清单

只有在 GUI 预检退出码为 0 后执行。每项需要记录通过/失败、系统版本、Lingua 构建版本和证据路径。

| 场景 | 操作 | 通过标准 |
| --- | --- | --- |
| 主窗口启动 | 从应用正常启动 | 主窗口显示完整，无空白 WebView 或崩溃 |
| 窗口焦点 | 主窗口与其他应用间切换 | 激活/失焦正确，不抢占不相关输入 |
| 最小化与恢复 | 最小化后从 Dock 恢复 | 窗口恢复且状态保留 |
| 关闭行为 | 关闭主窗口 | 按产品约定退出，不遗留孤儿浮窗/进程 |
| 剪贴板读取 | 复制普通文本，触发剪贴板翻译 | 原文读取正确，原剪贴板内容不被意外清空 |
| 剪贴板写入 | 完成翻译并触发复制 | 剪贴板内容与最终译文一致 |
| 图片粘贴 | 复制 PNG 图片并粘贴 | 图片进入收件箱，尺寸/格式边界有效 |
| AX 权限 | 在系统设置中检查 Lingua 辅助功能权限 | 权限状态与应用能力接口一致；拒绝授权时给出明确指引 |
| AX 选区 | 在支持 Accessibility 的第三方文本控件中选中文字并触发快捷键 | 只读取当前选区，不读取整篇文档或安全输入框 |
| 全局快捷键 | 在其他应用触发配置快捷键 | 只触发一次；停用后不再触发 |
| 划词浮窗 | 触发选区翻译 | 浮窗位置合理、内容可见、不会出现空白窗口 |
| 流式输出 | 使用可用测试 Provider | 首个 delta 到达后立即显示，不等待完整响应 |
| 取消/重试 | 翻译中取消，再重试 | 取消请求不继续覆盖 UI/剪贴板；重试使用当前配置 |
| OCR | 对测试图片执行 OCR | 识别结果可用；无引擎时提示可操作原因 |
| 权限弹窗 | 在未授权状态触发需权限功能 | 弹窗归属正确，拒绝后应用仍可使用剪贴板路径 |
| 升级交接 | 安装较新测试构建并启动 | 旧版本按约定退出，新版本单实例接管成功 |

不得使用生产 API Key 或生产用户数据进行验收。建议使用本地 Mock Provider 和专用测试图片。

## 平台能力边界

自动化单元测试和原生 Release 构建不等同于 GUI 真机交互验收。以下行为仍需在真实登录桌面会话中验证：

- 主窗口显示、焦点、最小化、关闭和版本升级交接。
- 剪贴板读写及图片粘贴。
- macOS Accessibility 权限与 AX 选区读取。
- Windows UI Automation 选区读取。
- Linux X11 Primary Selection；当前 Wayland 会话明确不提供全局选区读取，需使用剪贴板翻译。
- 全局快捷键、原生划词浮窗、OCR 引擎与系统权限弹窗。

不要把交叉编译、CI Release 构建、GUI 会话预检或 Rust 单元测试报告为上述 GUI 行为已通过。
