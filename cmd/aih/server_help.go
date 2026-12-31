package main

import (
	"fmt"
	"strings"
)

const serverUsageText = `
\x1b[36mAI Home Server Helpers\x1b[0m

\x1b[33mUsage:\x1b[0m
  aih serve
  aih server
  aih server start
  aih server restart [--graceful|--force]   # 默认强制：立即换进程；--graceful 等进程收尾后再起
  aih server stop [--graceful|--force]      # 默认强制；--graceful 先请求进程优雅退出
  aih server status
  aih server add [name] --url <server-url> (--management-key <key> | --management-key-stdin) [--json]
  aih server ls [--json]                  # 交互选择 → 查看账号；q / Esc 返回
  aih ls --server [name|id|active]         # 与本机 ls 共用账号视图
  aih remote target ls|resolve|doctor [selectors]  # 远端执行目标与预检
  aih workspace connect|ls|enroll|revoke          # 本地工作区 Connector（只暴露显式目录，无模型）
  aih server use <id|name|url>
  aih server remove <id|name|url>
  aih server config [show|get|set|unset|list] [--show-secrets] [--qr [--qr-url <server-url>]] [--json] [--one-line] [--verbose] [<filter>] [--host <ip>] [--port <n>] [--api-key <key>|--generate-api-key] [--management-key <key>|--generate-management-key] [--proxy-url <a,b,c>] [--open-network|--local-only]
  aih server autostart <install|uninstall|status>
  aih daemon <start|restart|stop|status|autostart>
  aih server serve
  aih server serve [--port <n>]

\x1b[33mNotes:\x1b[0m
  - Default listen: {{default-base-url}}
  - The Go binary aih-server handles HTTP. JavaScript plugins and some external tools may run separate Node.js processes.
  - OpenAI-compatible endpoint: {{default-base-url}}/v1
  - Server runs provider-specific adapters (codex/gemini/claude/agy/opencode) with dedicated base URLs.
  - Default provider mode is auto (routes by model hint: gpt/o* -> codex, gemini* -> gemini, claude* -> claude, agy*/antigravity* -> agy, opencode-go/* -> opencode).
  - Default strategy is random, weighted by remaining quota when available.
  - Session affinity is a preference: quota, model cooldown and request pressure can select another account.
  - No extra key setup is required in default mode.
  - aih serve is equivalent to aih server start (daemon mode).
  - aih daemon is an alias for aih server.
  - Saved Server connections use only Server URL + Management Key.
  - server add --management-key-stdin reads a non-TTY pipe/file to EOF (4096 input bytes, 15s deadline); it never echoes the key or falls back to environment input.
  - autostart uses launchd on macOS, systemd user services on Linux, and the Windows Startup folder.

\x1b[33mAdvanced (optional):\x1b[0m
  aih server config
  aih server config list [--json] [--one-line] [<filter>]
  aih server config set --open-network --api-key <key> --management-key <key>
  aih server config unset proxy-url
  aih server serve [--host <ip>] [--port <n>] [--web-dir <dir>]   # 密钥等配置用 aih server config set
  aih server env [--base-url <url>] [--api-key <key>]
  aih server sync-codex [--management-url <url>] [--key <management-key>] [--parallel <1-32>] [--limit <n>] [--dry-run]
  Go management APIs (Management Key):
    GET /v1/management/status    # backend: go-core
    GET /v1/management/metrics   # response_budget_ms, route_latency (non-streaming responses)
  Compatibility routes served by the same Go process:
    GET /v0/management/status, /v0/management/metrics, /v0/management/accounts, /v0/management/models
    POST /v0/management/reload
    GET /v0/node-rpc/device-status    # device node, not a Node.js server
`

// defaultBaseURLToken 在帮助文本里占位默认服务地址；实际值由共享监听契约派生，
// 避免默认端口改动后帮助文本撒谎。
const defaultBaseURLToken = "{{default-base-url}}"

func showServerUsage(runtime commandRuntime) {
	text := strings.ReplaceAll(serverUsageText, `\x1b`, "\x1b")
	text = strings.ReplaceAll(text, defaultBaseURLToken, defaultGatewayBaseURL)
	helpOut, helpDone := ofHelpOutput(runtime.stdout)
	defer helpDone()
	if staticCommandPalette(runtime.stdin, runtime.stdout).depth == depthNone {
		text = stripANSI(text)
	}
	_, _ = fmt.Fprint(helpOut, text+"\n")
}

func runServerFallback(arguments []string, runtime commandRuntime) (bool, error) {
	if len(arguments) == 0 || (arguments[0] != "server" && arguments[0] != "daemon") {
		return false, nil
	}
	action := ""
	if len(arguments) > 1 {
		action = strings.TrimSpace(arguments[1])
	}
	_, _ = fmt.Fprintln(runtime.stderr, paletteFor(runtime.stderr).paint(ansiRed, fmt.Sprintf("[aih] Unknown server action '%s'.", action)))
	showServerUsage(runtime)
	return true, cliExitCode{code: 1}
}
