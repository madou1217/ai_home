package main

import "github.com/madou1217/ai_home/core/harnesses"

type navigatorAction struct {
	args  []string
	label string
}

// Visibility is registry-driven; execution is a separate explicit policy. A
// newly documented command cannot become executable merely by appearing there.
// No query text, example, flag or arbitrary argument is ever executed.
func navigatorEntryAction(entry *navigatorEntry) navigatorAction {
	if entry == nil {
		return navigatorAction{}
	}
	switch entry.key {
	case "help":
		return navigatorAction{args: []string{"--help"}, label: "命令总览"}
	case "models", "ls", "doctor", "usage", "usage stats", "usage models", "usage sessions", "summary", "server status", "server config show", "provider ls", "clip ls":
		return navigatorAction{args: append([]string(nil), entry.tokens...), label: "只读视图"}
	case "server ls", "ss", "app":
		return navigatorAction{args: append([]string(nil), entry.tokens...), label: "交互视图"}
	}
	if entry.provider && len(entry.tokens) == 2 && (entry.tokens[1] == "ls" || entry.tokens[1] == "models") {
		return navigatorAction{args: append([]string(nil), entry.tokens...), label: "只读视图"}
	}
	if len(entry.tokens) == 3 && entry.tokens[0] == "harness" && entry.tokens[2] == "models" {
		if _, known := harnesses.Get(entry.tokens[1]); known {
			return navigatorAction{args: append([]string(nil), entry.tokens...), label: "只读目录"}
		}
	}
	return navigatorAction{}
}

var navigatorCommonPaths = []string{
	"ls", "models", "server ls", "doctor", "ss", "app", "usage stats", "usage models",
	"codex ls", "agy ls", "clip ls", "server status", "harness pi models",
}
