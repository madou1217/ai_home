# 写作与翻译

「灵感工坊」提供 Markdown 与翻译入口；独立 AIH Markdown 和 Lingua 客户端有各自的构建、运行与连接要求。

## Markdown

网页入口为「灵感工坊 → Markdown 编辑器」。独立 AIH Markdown 使用系统 WebView，可离线打开、编辑和保存本地 Markdown；与 AIH 服务联动的能力另需服务可用。

已安装桌面客户端时，可通过以下命令打开文档：

```sh
aih md README.md
```

在文件选择器或应用「打开」中选真实路径，编辑后保存，核对磁盘文件。系统安装位置、文件关联和权限影响启动。[Markdown 桌面版说明](../../markdown-desktop/README.md)提供各系统构建命令；构建成功不能替代目标平台完整操作验收。

## Lingua

Lingua 使用普通推理 API Key 访问兼容的 `/v1/models` 与 `/v1/chat/completions`。不要给 Lingua 填 Management Key；历史说明中要求管理凭据的部分已失效。

1. 打开已安装的 Lingua，或在本机服务提供资源时进入 `http://127.0.0.1:9527/ui/lingua/index.html`。
2. 配置推理入口与普通 API Key；远程连接使用 HTTPS，本机回环允许 HTTP。
3. 刷新模型，选择支持文本 Chat Completions 的可用模型。
4. 输入短文本并翻译，检查完整结果、取消与重试。OCR 识别和翻译请求需分别判断成功。

Web / 桌面手动凭据仅用于当前会话；扩展按其本地存储策略保存，不随配置导出。浏览器扩展需要实际安装与授权，产物生成不代表安装完成。图片 OCR 依赖目标系统的引擎、识别语言和权限。

本页不承诺 PDF / DOCX 原版式翻译、自动跨客户端同步或所有系统上的被动选区捕获。详细实现、构建和各阶段验证范围见[Lingua 说明](../../lingua/README.md)。旧阶段报告按日期阅读，当前凭据规则以 inference-only 实现为准。
