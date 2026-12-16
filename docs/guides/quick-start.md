# 开始使用

AI Home 通过 CLI、Server 与网页工作台管理账号、模型、会话与工作区。开始前先分清你正在使用的版本。

## 选择版本

本套文档的源码基线为 `624eaab4b1c1900c20bb04e2b4eaccfa702e3648`（2026-12-12）。[公开发行页](https://github.com/madou1217/ai_home/releases)最新版本在本轮核对时为 v1.0.0，发布于 2026-12-09；它早于部分 main 修复。

普通安装请在发行页选择系统与 CPU 对应的完整安装包，核对同名 `.sha256`。Windows 使用 `.exe` 安装器，macOS / Linux 使用对应的 `.run`，也有便携包。单独的 `aih-server-*` 文件仅是服务端组件，不包含完整 CLI、网页和桌面客户端。不要用旧安装包的版本号推断已包含本轮修复。

macOS / Linux 下载 `.run` 后，在终端对实际文件执行：

```sh
chmod +x ./aih-1.0.0-darwin-arm64.run
./aih-1.0.0-darwin-arm64.run
```

上面以 macOS Apple Silicon 的 v1.0.0 文件名为例；其他平台必须使用发行页上真实存在的对应文件。需要本轮改动时，从当前 main 构建或使用后续明确包含这些提交的发行包。

## 检查已有安装

```sh
aih --help
aih server status
aih desktop
```

`aih desktop` 用于查看桌面组件信息，不是主仓库 Git 提交证明。源码使用者另以 `git rev-parse HEAD` 核对代码；服务、网页和插件需要分别核对。已有活跃任务时，先检查运行状态。

## 启动并配置第一个账号

1. 运行 `aih server start`；已有服务则先查看 `aih server status`。
2. 打开 `http://127.0.0.1:9527/ui/`，按页面要求配置本机 Server 和 Management Key。只在可信设备上查看或填写该密钥。
3. 在「账号管理」为需要的 Provider 登录或添加账号。OAuth、API Key 和桌面登录的可用方式由相应 Provider 决定。
4. 到「模型目录」刷新并选择该账号实际可用的模型。模型存在于目录不代表推理已经成功。
5. 用 CLI 或「AI 会话」发送一个短请求，确认收到完整回复。遇到失败先查看账号、模型与连接状态。

```sh
aih ls
aih codex models --json
aih codex
```

需要在可信本机终端查看已有管理配置时可执行 `aih server config show`；只有确实需要查看密钥时才使用 `--show-secrets`，输出不得贴到公开问题、截图或日志。Management Key 用于管理；普通推理 API Key 用于模型调用。两者不可混用。

## 从源码构建

在仓库根目录准备 Go 1.26+、Node.js 22+（含 `node:sqlite`）与 pnpm 10.11.0。Node 用于构建与部分工具；正式 CLI 为 Go。以下命令会安装构建依赖并生成产物：

```sh
pnpm install
pnpm --dir web install
npm run go:build
npm run web:build
```

macOS / Linux 构建后先运行 `./bin/aih --help`，Windows 使用 `bin\native\win32-x64\aih-go.exe --help`（ARM64 使用相应目录）。需要全局命令时再执行 `npm link`。不要仅运行 `npm link` 就假定原生二进制已存在。

此流程是构建说明；本轮文档重写没有重建或重启正式业务服务。Web 依赖首次安装和 Go 模块下载需要网络。CLI、Server 与网页产物需要分别核对。

## 添加另一台设备

在「Server」页面添加其 URL 与 Management Key，点击「探测并保存」，再选择该设备。跨网使用匹配身份的 HTTPS、Tailnet 或受控隧道入口。探测通过后再进入插件功能页，确认设备名称和清单都已切换。

Server 能连接不代表桌面、文件监听和协调中继都可用；继续按各业务指南验证。

## 卸载本机 AIH（包含 `uninstall` 的版本）

先在宿主终端运行 `aih uninstall`（等同 `--dry-run`，可加 `--json`），核对数据目录、命令路径和受影响的集成。退出正在运行的会话、独立代理和使用临时代理的应用。确认后执行 `aih uninstall --yes`。这不是远程命令，不会根据网页当前设备卸载另一台 Server。

- 先核对安装凭证或指向本版本 `bin/aih` 的软链，核对自启服务和活跃任务。缺少归属证据会停止，不按端口杀进程。Windows 受管服务需先用原注册入口单独卸载。自定义服务名称和非标准 Shell 配置路径请在移除命令前手动核对。
- 移除默认目录下的 AIH Provider Hook 与 Shell 托管区块，保留其他 Hook、共享指令、第三方 CLI 与源码。自定义数据目录不清理宿主共享集成。最后移除安装入口；账号、密钥、会话、配置、发行缓存和备份仍在磁盘上，**卸载不是数据擦除**。
- 新版 `aih proxy serve --system` 会在接管前保存原配置。只在当前设置仍属于该次接管时恢复，手动更改或不可核实的旧配置不会被重置。若中断，请核对已完成步骤和系统网络设置后重试。重开终端和应用，检查手动配置的 `HTTP_PROXY`、`HTTPS_PROXY`、`ALL_PROXY` 和指向本地网关的客户端地址，避免继续访问已停止的监听端口。
