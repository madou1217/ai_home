# Lingua

Lingua 提供网页、桌面与浏览器扩展的翻译入口。当前客户端使用普通推理 API Key，通过 OpenAI 兼容的 `/v1/models` 与流式 `/v1/chat/completions` 调用模型。**不要填写 AI Home 的 Management Key。**

本说明按 2026-12-12 的当前实现重写，旧版本的管理凭据与功能阶段说明不再作为配置步骤。各平台实测范围需要分别确认，构建成功不能代替实际翻译与系统权限验收。

## 连接与翻译

1. 打开已安装客户端；本机 Server 提供网页资源时，也可打开 `http://127.0.0.1:9527/ui/lingua/index.html`。
2. 填入兼容推理入口与普通 API Key。远程连接使用 HTTPS，本机回环允许 HTTP。
3. 刷新模型目录，选择支持文本 Chat Completions 的可用模型。
4. 输入短文本，核对流式结果、取消和重试。上游模型不可用时处理真实错误，不根据目录存在推断推理可用。

网页与桌面手动填写的凭据仅用于当前会话；扩展使用本地 `linguaApiConnection` 存储，不随偏好配置导出。旧管理凭据不会自动迁移到普通推理连接。部分流式结果已经到达后不会自动重放请求。

## 图片、OCR 与划词

图片工作区可打开、粘贴或拖入图片，先识别并校对原文，再交给已配置的模型翻译。OCR 和翻译是两个步骤，识别成功不能证明模型调用成功。

macOS 使用 Apple Vision；Windows 依赖 Windows OCR 与已安装语言；Linux 依赖 Tesseract 及语言包。可选 RapidOCR 需要单独准备 Python 环境。具体引擎是否可用以当前机器检测为准，多引擎结果一致不等于文字绝对准确。

原生快捷翻译的系统快捷键为 Ctrl+Alt+Y。macOS 选区读取需要用户授予辅助功能权限；Windows 使用 UI Automation，排除密码控件；X11 使用显式主选区；Wayland 使用剪贴板。系统权限与实际模型可用性需要逐机验证。快捷键失败不应阻止主工作台打开。

浏览器扩展需要实际安装和授权。Chromium 解压扩展由用户在扩展管理页加载；Firefox 临时扩展在重启后失效，正式分发还需要签名。配置导入/导出转移支持的偏好，不包含凭据或历史。扩展产物存在不能代表已经安装。

## 构建入口

在本目录执行：

```sh
node build.mjs
node build.mjs --publish-web
```

第一个命令生成独立资源；第二个命令还发布到 AI Home 网页资源目录。原生构建前先生成资源，原生程序会嵌入网页和扩展产物。

桌面端使用 Tauri 2 与系统 WebView，Rust 1.89+ 用于原生实例锁。安装目标平台的编译环境后：

```sh
cargo check --manifest-path desktop/src-tauri/Cargo.toml
cargo build --release --manifest-path desktop/src-tauri/Cargo.toml
```

打包入口为 `npm run desktop:bundle`。macOS 使用 WKWebView；Windows 使用 WebView2，打包配置包含其 bootstrapper；Linux 使用 GTK3 / WebKitGTK 4.1，与其他应用的 GTK4 ABI 不能混用。Linux 当前构建目标要求 glibc 2.39+。平台脚本位于 `tools/`，实际执行前检查对应系统依赖。

```sh
lingua-desktop --build-info
```

该命令输出嵌入资源的构建身份，不打开 GUI 或取得实例租约。桌面多开使用用户级锁与认证回环 IPC；相同或更低版本激活已有窗口，新版本请求交接，失败时明确结束。旧版客户端不一定参与该协议。

## 当前验证边界

既有报告包含网页真实翻译、取消、历史，以及 macOS 原生 OCR 与启动结果；Windows / Linux 各有构建和初始窗口记录。不能将这些结果扩展成所有平台、所有输入格式、所有扩展与系统权限的完整验收。

本轮文档重写未重新运行 Lingua 全矩阵，不承诺 PDF / DOCX 原版式解析、自动跨客户端存储同步或所有系统上的被动选区捕获。字体随资源打包，不依赖远程字体服务；具体系统渲染和 DPI 效果需要实机核对。

[项目当前使用指南](../docs/guides/writing.md) · [能力范围](../docs/capabilities.md) · [旧说明的 Git 版本](https://github.com/madou1217/ai_home/blob/ca6bc747dbc33b67f1cafbdb89d4feca3f9e6429/lingua/README.md)
