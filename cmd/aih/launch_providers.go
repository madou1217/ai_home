package main

// launchProviders 是 aih 直接拉起的 provider 家族。
//
// 这是「裸启动 aih <provider>」的判定表：裸启动统一走账号模式（自动选号/
// 默认账号），不再静默进网关池；显式命令（pool / relay / ls / login / delete …）
// 由 run() 的分派表逐个承接，不在这里开名单。
var launchProviders = map[string]bool{
	"codex":       true,
	"claude":      true,
	"codebuddy":   true,
	"codebuddycn": true,
	"workbuddy":   true,
	"workbuddycn": true,
	"gemini":      true,
	"qoder":       true,
	"qodercn":     true,
	"zcode":       true,
	"cline":       true,
	"kiro":        true,
	"agy":         true,
	"opencode":    true,
	"grok":        true,
	"kimi":        true,
	"doubao":      true,
}
