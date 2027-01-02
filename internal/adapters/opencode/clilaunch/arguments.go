package clilaunch

import (
	"encoding/json"
	"fmt"
	"strings"
)

// The interactive OpenCode TUI rejects `--model`; a one-shot `opencode run`
// accepts it. Model preselection for the TUI therefore has to travel through
// OPENCODE_CONFIG_CONTENT. This file owns that vendor fact.

// SplitInteractiveModel 从交互式参数里取出 --model/-m 选择并返回剩余参数。
// 含 run 子命令时保持原样（run 自己支持 --model）。
func SplitInteractiveModel(arguments []string) (remaining []string, model string, ok bool) {
	for _, argument := range arguments {
		if argument == "run" {
			return arguments, "", false
		}
	}
	remaining = make([]string, 0, len(arguments))
	for index := 0; index < len(arguments); index++ {
		argument := arguments[index]
		switch {
		case argument == "--model" || argument == "-m":
			if index+1 < len(arguments) {
				model = strings.TrimSpace(arguments[index+1])
				index++
			}
		case strings.HasPrefix(argument, "--model="):
			model = strings.TrimSpace(strings.TrimPrefix(argument, "--model="))
		case strings.HasPrefix(argument, "-m="):
			model = strings.TrimSpace(strings.TrimPrefix(argument, "-m="))
		default:
			remaining = append(remaining, argument)
		}
	}
	return remaining, model, model != ""
}

// MergeConfigModel 把模型写进已有的 OPENCODE_CONFIG_CONTENT JSON 对象。
// 既有内容不是 JSON 对象时失败关闭，避免静默丢掉用户配置。
func MergeConfigModel(existing, model string) (string, error) {
	model = strings.TrimSpace(model)
	if model == "" {
		return "", fmt.Errorf("opencode 模型为空")
	}
	document := map[string]any{}
	if trimmed := strings.TrimSpace(existing); trimmed != "" {
		if err := json.Unmarshal([]byte(trimmed), &document); err != nil {
			return "", fmt.Errorf("OPENCODE_CONFIG_CONTENT 不是 JSON 对象: %w", err)
		}
	}
	document["model"] = model
	encoded, err := json.Marshal(document)
	if err != nil {
		return "", err
	}
	return string(encoded), nil
}

// standaloneFlag 是 opencode v2 的私有 server 旗标（与 sessionchat.OpenCodeLayoutV2 同一合同）。
const standaloneFlag = "--standalone"

// nonSessionSubcommands 是 opencode 的非会话子命令：选了账号启动它们时不注入
// --standalone（它们不跑模型回合，也不需要私有 server）。
var nonSessionSubcommands = map[string]bool{
	"upgrade": true, "update": true, "uninstall": true, "acp": true, "api": true,
	"debug": true, "auth": true, "mcp": true, "plugin": true, "models": true,
	"stats": true, "session": true, "service": true, "serve": true,
}

// EnsureStandalone 让会话启动绑定本次账号的私有 server，并放在 CLI 接受的落点。
//
// 为什么必须私有：opencode ≥2 的会话默认连接 XDG_STATE_HOME 下 service.json 注册的
// 共享后台 service，而 AIH 的账号投影把 XDG_STATE_HOME 指向宿主，多个账号会复用到
// 同一个 service —— 后启动的账号实际跑在先启动账号的凭据与出口上（表现为切换账号
// 仍报同一个免费额度、出口池配置不生效）。--standalone 让本次会话起一个只属于自己
// 环境的 server：凭据走本次账号投影，网络走本次账号出口。
//
// 旗标落点由 CLI 决定：`run` 子命令下，根级 --auto 会被拒（Unrecognized flag:
// --auto in command opencode run），所以 --standalone 紧跟 run，根级 --auto 也
// 一并挪到 run 之后；TUI 没有子命令，--standalone 放 argv 最前，根级 --auto 合法。
// 非会话子命令（models/auth/service/...）原样返回。
func EnsureStandalone(arguments []string) []string {
	command, commandIndex := sessionCommand(arguments)
	switch command {
	case "run":
		prefix := make([]string, 0, commandIndex)
		leadingAuto := false
		for _, argument := range arguments[:commandIndex] {
			switch argument {
			case standaloneFlag:
				continue
			case "--auto":
				leadingAuto = true
			default:
				prefix = append(prefix, argument)
			}
		}
		result := append(prefix, "run", standaloneFlag)
		if leadingAuto {
			result = append(result, "--auto")
		}
		for _, argument := range arguments[commandIndex+1:] {
			if argument == standaloneFlag || (leadingAuto && argument == "--auto") {
				continue
			}
			result = append(result, argument)
		}
		return result
	case "":
		result := make([]string, 0, len(arguments)+1)
		result = append(result, standaloneFlag)
		for _, argument := range arguments {
			if argument != standaloneFlag {
				result = append(result, argument)
			}
		}
		return result
	default:
		return append([]string(nil), arguments...)
	}
}

// IsSession 报告这次参数是否是会话启动（TUI/run）；只有会话才需要切换凭据、
// 使用私有 server。models/auth/service 这类子命令不改凭据激活态。
func IsSession(arguments []string) bool {
	command, _ := sessionCommand(arguments)
	return command == "" || command == "run"
}

// IsInteractive 报告这次参数是否启动交互式 TUI（无子命令）；只有 TUI 会
// 重放旧会话历史，输出侧限流检测必须先等用户真正提交模型消息。
func IsInteractive(arguments []string) bool {
	command, _ := sessionCommand(arguments)
	return command == ""
}

// sessionCommand 返回首个位置参数（子命令或目录）及其下标；没有位置参数时返回空。
// 跳过带值旗标的值，避免把 --prompt/--session 的值当成子命令。
func sessionCommand(arguments []string) (string, int) {
	for index := 0; index < len(arguments); index++ {
		argument := arguments[index]
		if strings.HasPrefix(argument, "-") {
			if flagTakesValue(argument) {
				index++
			}
			continue
		}
		if nonSessionSubcommands[argument] || argument == "run" {
			return argument, index
		}
		return "", index
	}
	return "", 0
}

// flagTakesValue 判断根级/run 子命令里带独立值的旗标（--session id 等）。
func flagTakesValue(argument string) bool {
	switch argument {
	case "--session", "-s", "--prompt", "-p", "--model", "-m", "--agent", "--format",
		"--dir", "--server", "--log-level", "--session-file":
		return true
	}
	return false
}

// MergeCLIConfigDisableSessionTabs 把 OpenCode TUI 的 session tabs 关闭写入
// OPENCODE_CLI_CONFIG_CONTENT。AIH 的账号、出口和 tmux 面板都按“一个进程一个会话”
// 设计；OpenCode 内部 tabs 共用同一账号/终端且 tabs.json 按 cwd 共享，会破坏边界。
func MergeCLIConfigDisableSessionTabs(existing string) (string, error) {
	document := map[string]any{}
	if trimmed := strings.TrimSpace(existing); trimmed != "" {
		if err := json.Unmarshal([]byte(trimmed), &document); err != nil {
			return "", fmt.Errorf("OPENCODE_CLI_CONFIG_CONTENT 不是 JSON 对象: %w", err)
		}
	}
	tabs, ok := document["tabs"].(map[string]any)
	if !ok {
		tabs = map[string]any{}
	}
	tabs["mode"] = "off"
	document["tabs"] = tabs
	encoded, err := json.Marshal(document)
	if err != nil {
		return "", err
	}
	return string(encoded), nil
}
