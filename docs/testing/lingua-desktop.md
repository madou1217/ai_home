# Lingua 原生桌面端回归

## 本地执行

在仓库根目录运行：

```bash
node lingua/build.mjs
cargo test --locked --manifest-path lingua/desktop/src-tauri/Cargo.toml
cargo build --release --locked --manifest-path lingua/desktop/src-tauri/Cargo.toml
```

`node lingua/build.mjs` 必须先执行：Rust 通过 `include_bytes!` 嵌入 Desktop、Chromium 与 Firefox 扩展资源，直接运行 Cargo 测试会因为缺少 `lingua/dist` 文件而编译失败。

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

## 平台能力边界

自动化单元测试和原生 Release 构建不等同于 GUI 真机交互验收。以下行为仍需在真实登录桌面会话中验证：

- 主窗口显示、焦点、最小化、关闭和版本升级交接。
- 剪贴板读写及图片粘贴。
- macOS Accessibility 权限与 AX 选区读取。
- Windows UI Automation 选区读取。
- Linux X11 Primary Selection；当前 Wayland 会话明确不提供全局选区读取，需使用剪贴板翻译。
- 全局快捷键、原生划词浮窗、OCR 引擎与系统权限弹窗。

不要把交叉编译、CI Release 构建或 Rust 单元测试报告为上述 GUI 行为已通过。