package main

import (
	"strings"

	"github.com/madou1217/ai_home/internal/runtime/completion"
)

// commandActivityPolicy is the single boundary between human lifecycle feedback
// and existing native/TUI/stream/machine owners. New catalogued root commands
// receive lifecycle feedback by default, without copying dispatch into renderers.
// startupOnly keeps the preparation acknowledgement but leaves the terminal to
// commands that already own prompts, streaming or process supervision.
func commandActivityPolicy(arguments []string) (label string, startupOnly bool) {
	if len(arguments) == 0 || strings.HasPrefix(arguments[0], "__") || commandHasMachineOutput(arguments) {
		return "", false
	}
	for _, argument := range arguments {
		name, _, _ := strings.Cut(argument, "=")
		switch name {
		case "--help", "-h", "--version", "-V":
			return "", false
		}
	}
	root := arguments[0]
	if root == "help" || root == "version" || root == "exec" || root == "collab" || root == "ssh-clipboard" || root == "clip-agent" {
		return "", false
	}
	// Session pickers and direct attaches own the terminal (alternate screen or
	// tmux client); emitting lifecycle lines here corrupts the attached screen.
	if root == "ss" || root == "sessions" {
		return "", false
	}
	known := false
	provider := false
	for _, entry := range completion.RootHelpEntries() {
		if entry.Name == root {
			known, provider = true, entry.Provider
			break
		}
		for _, alias := range entry.Aliases {
			if alias == root {
				known, provider = true, entry.Provider
				break
			}
		}
	}
	if !known {
		// External shorthands and numeric account launches retain native I/O.
		return "", false
	}
	child := ""
	if len(arguments) > 1 {
		child = arguments[1]
	}
	label = "aih " + root
	if provider {
		if root == "agy" && child == "session" {
			return label + " session", hasActivityFlag(arguments, "--follow", "-f")
		}
		switch child {
		case "ls", "list", "sessions", "ss", "usage", "stats", "--usage", "models", "default", "set-default", "unset-default", "mobile", "set-mobile", "unset-mobile", "auto-switch", "detect", "export", "import", "takeover", "policy", "gateway-auth", "history-scope", "home", "effort", "model", "delete", "deleteall", "delete-all", "terminal-icon", "terminal-icons":
			return label + " " + child, false
		case "login", "install", "update":
			return label + " " + child, true
		default:
			// Acknowledge native preparation without logging free text or account IDs.
			return label, true
		}
	}
	switch root {
	case "statusline", "zcode-url":
		return "", false
	case "shell":
		if child != "doctor" && child != "status" && child != "apply" && child != "remove" {
			return "", false // init/env/completion output is executable shell text.
		}
	case "server":
		if child == "env" {
			return "", false
		}
		startupOnly = child == "serve" || child == "start" || child == "run" || child == "logs" || child == "config"
	case "network":
		if child != "identity" && child != "peers" && child != "paths" {
			return "", false // Fabric helpers may emit protocol/JSON without --json.
		}
	case "proxy":
		startupOnly = child == "serve" || child == ""
	case "workspace":
		startupOnly = child == "connect" || child == "watch" || child == "ssh"
	case "ssh", "harness", "resume", "clip", "ssh-clipboard", "clip-agent":
		startupOnly = true
	case "update":
		startupOnly = !hasActivityFlag(arguments, "--check", "--dry-run")
	}
	return label, startupOnly
}

func hasActivityFlag(arguments []string, flags ...string) bool {
	for _, argument := range arguments {
		name, _, _ := strings.Cut(argument, "=")
		for _, flag := range flags {
			if name == flag {
				return true
			}
		}
	}
	return false
}

// Machine output must remain byte-clean even on a TTY: not only lifecycle
// feedback, but terminal-title OSC sequences must stay out of its stdout.
func commandHasMachineOutput(arguments []string) bool {
	return hasActivityFlag(arguments, "--json", "-j", "--quiet", "-q", "--stdio", "--raw", "--stdout")
}
