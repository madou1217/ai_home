<p align="center">
  <img src="site/assets/hero-banner.svg" alt="AI Home" width="100%" />
</p>

<h1 align="center">AI HOME</h1>

<p align="center">
  <strong>多 Provider 账号池 · 三模式推理网关 · Truecolor 棱镜终端 · Cyber HUD 工作台</strong>
</p>

<p align="center">
  <a href="https://madou1217.github.io/ai_home/"><img src="https://img.shields.io/badge/WEB-GitHub%20Pages-22d3ee?style=flat-square&labelColor=060911" alt="GitHub Pages" /></a>
  <img src="https://img.shields.io/badge/CORE-Go%201.26%2B-a855f7?style=flat-square&labelColor=060911" alt="Go 1.26+" />
  <img src="https://img.shields.io/badge/PROVIDERS-16-10b981?style=flat-square&labelColor=060911" alt="16 Providers" />
  <img src="https://img.shields.io/badge/TERMINAL-Truecolor%20Prism%20HUD-38bdf8?style=flat-square&labelColor=060911" alt="Truecolor Prism HUD" />
  <img src="https://img.shields.io/badge/COMMANDS-641%20%28aih%20man%29-f43f5e?style=flat-square&labelColor=060911" alt="641 Commands" />
</p>

---

## ⚡ 30 秒上手

```sh
# 1. 启动服务并打开 WebUI 工作台 → http://127.0.0.1:9527/ui/
aih server start

# 2. 终端全景操控
aih                 # 命令中心（棱镜字符画 + KPI 瓦片）
aih ls              # 账号池实时 HUD
aih ss              # 交互式会话雷达（1-9 跳组 · ? 速查）
aih usage           # 2×4 Braille 点阵波形 + 成本分布
aih doctor          # 宿主 / DB / 网络健康体检
aih man             # 离线交互式命令手册（641 条，与 TAB 同源）
man aih             # 同源 roff 手册页（aih man / aih install 自动安装）
```

<details>
<summary><strong>源码构建（Go 1.26+ / Node 22+ / pnpm 10）</strong></summary>

```sh
pnpm install && pnpm --dir web install
npm run go:build     # 编译 Go CLI / Server 并生成 dist/man/index.html
npm run web:build    # 构建 WebUI（web/dist）
```

</details>

---

## ⚡ 棱镜终端 CLI HUD

<p align="center">
  <img src="site/assets/cli-showcase.svg" alt="AI Home Truecolor Prism CLI HUD" width="100%" />
</p>

| 命令 | 作用 |
| --- | --- |
| `aih` / `aih --help` | 几何棱镜字符画、4 格 KPI 瓦片、16 个 Provider 胶囊坞 |
| `aih ls` | 自适应账号池面板（状态分桶 · 实时搜索 · 额度热力条） |
| `aih ss` | 交互式会话雷达（注意力分区 · 快速恢复） |
| `aih usage` | 用量仪表盘（2×4 Braille 波形 · 1/8 精度渐变条 · 模型/会话明细） |
| `aih doctor` | 系统体检（健康评分 · PASS/WARN/FAIL · 修复建议） |
| `aih server status` / `ls` | 服务状态、端口、PID、自启与多机配置切换 |
| `aih account show` / `usage` | 账号资料与实时额度窗口 |
| `aih clip status` / `ls` | Lumen 跨设备加密剪贴板历史 |
| `aih limits show` | 并发与排队上限、Provider 覆写分布 |
| `aih client-keys list` | 网关 API Key 列表 |
| `aih plugin list` / `doctor` | 插件包、运行实例与价格源诊断 |
| `aih proxy pool` / `regions` | 出口代理池与国家/城市码表 |
| `aih <provider> models` | 只读目标 Server 模型目录 |
| `aih <cmd> --proxy us,sg` | 自动经指定地区出口执行任意命令 |
| `aih man` | 离线交互式命令手册（`/` 搜索 · `j/k` 漫游 · `Enter` 复制 · `t` 深浅主题） |

> Truecolor TTY 自动探测深浅底色（OSC 11 / `COLORFGBG`）；管道、`NO_COLOR=1` 与 `--json` 自动输出纯文本或 JSON。

---

## ⚡ 三种推理路径

<p align="center">
  <img src="site/assets/gateway-flow.svg" alt="Gateway Pool · Fixed Relay · Native Direct" width="100%" />
</p>

| 模式 | 命令 | 账号来源 | 路径 |
| --- | --- | --- | --- |
| **Gateway 账号池** | `aih codex` | 所选 Server 账号池 | `Client → AIH Server → Upstream` |
| **固定账号 Relay** | `aih codex relay 1` | 目标 Server 账号 `1` | `Client → AIH Server (#1) → Upstream` |
| **Native Direct** | `aih codex 1` | 本地原生账号 `1` | `Native CLI → Upstream` |

---

## ⚡ 系统架构

<p align="center">
  <img src="site/assets/overview.svg" alt="AI Home System Architecture" width="100%" />
</p>
