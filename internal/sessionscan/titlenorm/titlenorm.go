// Package titlenorm 把 Provider 会话里读到的「标题候选」规范成可展示的标题。
//
// CLI（Claude Code / CodeBuddy 家族）会把斜杠命令和本地命令输出写进用户消息：
//
//	<command-name>/clear</command-name>
//	<command-name>/goal</command-name><command-args>分析原因: …</command-args>
//	<local-command-stdout>change session 01a2…</local-command-stdout>
//
// 这些包裹标签只能作为解析线索，不能原样成为会话标题。本包只做纯文本处理，
// 不依赖任何 Provider 的目录结构，供各扫描器与展示层共用。
package titlenorm

import (
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"
)

// maxRunes 与前端/Node 的标题截断口径一致（120 字符，按 rune）。
const maxRunes = 120

var (
	systemReminderRe = regexp.MustCompile(`(?s)<system-reminder[^>]*>.*?</system-reminder>`)
	commandArgsRe    = regexp.MustCompile(`(?s)<command-args>(.*?)</command-args>`)
	commandNameRe    = regexp.MustCompile(`(?s)<command-name>(.*?)</command-name>`)
	localOutputRe    = regexp.MustCompile(`(?s)<local-command-(?:stdout|stderr)>(.*?)</local-command-(?:stdout|stderr)>`)
	userQueryRe      = regexp.MustCompile(`(?is)^\s*<user_query>\s*(.*?)\s*</user_query>\s*$`)
	userQueryAnyRe   = regexp.MustCompile(`(?is)<user_query>\s*(.*?)\s*</user_query>`)
	// 被截断（缺少闭合标签）时仍能取到内容。
	openCommandNameRe = regexp.MustCompile(`(?s)<command-name>\s*([^<]*)`)
	openCommandArgsRe = regexp.MustCompile(`(?s)<command-args>\s*([^<]*)`)
	// Codex 的交互回包也被写进首条用户消息：<send_user_message_question_reply> [{"answer":"…"}]。
	questionReplyRe  = regexp.MustCompile(`(?s)^\s*<send_user_message_question_reply>\s*(.*)$`)
	// 标题可能被上游截断，answer 的收尾引号不一定存在：允许到文本结尾。
	answerFieldRe    = regexp.MustCompile(`"answer"\s*:\s*"((?:[^"\\]|\\.)*)(?:"|$)`)
	systemContextRe  = regexp.MustCompile(`(?is)^\s*<(session_context|environment_context|user_instructions|goal_context|codex_internal_context|ide_opened_file|user_shell_command|turn_aborted)[^>]*>`)
	// 已知的 CLI 协议包裹标签：去掉标签本身，保留内部文本。
	protocolTagRe = regexp.MustCompile(`(?s)</?(?:system-reminder|user_query|goal_context|environment_context|user_instructions|session_context|codex_internal_context|ide_opened_file|turn_aborted|user_shell_command|command-name|command-args|command-message|local-command-stdout|local-command-stderr|local-command-caveat|send_user_message_question_reply)(?:\s[^>]*)?>`)
)

// Normalize 把任意标题候选规范成展示标题；无法提炼时返回空串。
func Normalize(raw string) string {
	title, _ := FromUserMessage(raw)
	return title
}

// FromUserMessage 返回展示标题，以及这段文本是否携带真实的用户意图。
//
// meaningful=false 表示它只是一条本地命令或命令输出（例如 /clear、change session …），
// 调用方应继续寻找后续真正的用户消息，只在找不到时才把它当兜底标题。
func FromUserMessage(raw string) (title string, meaningful bool) {
	text := systemReminderRe.ReplaceAllString(raw, "")
	if match := questionReplyRe.FindStringSubmatch(text); len(match) == 2 {
		return compact(questionReplyText(match[1])), true
	}
	// 有些扫描器在进入本包之前就已经剥掉了 <send_user_message_question_reply>，
	// 只剩 JSON 载荷；同样只取 answer 字段。
	if trimmed := strings.TrimSpace(protocolTagRe.ReplaceAllString(text, "")); strings.HasPrefix(trimmed, "[") || strings.HasPrefix(trimmed, "{") {
		if answer := answerField(trimmed); answer != "" {
			return compact(answer), true
		}
	}
	if args := firstMatch(commandArgsRe, openCommandArgsRe, text); args != "" {
		return compact(args), true
	}
	if name := firstMatch(commandNameRe, openCommandNameRe, text); name != "" {
		// 命令参数已经被上游判定为空：只保留命令名本身（/clear 之类）。
		return compact("/" + strings.TrimPrefix(strings.TrimSpace(name), "/")), false
	}
	if match := localOutputRe.FindStringSubmatch(text); len(match) == 2 {
		if inner := compact(match[1]); inner != "" {
			return inner, false
		}
		return "本地命令", false
	}
	if match := userQueryRe.FindStringSubmatch(text); len(match) == 2 {
		text = match[1]
	} else if match := userQueryAnyRe.FindStringSubmatch(text); len(match) == 2 {
		// 上下文块 + 真正的用户输入同时出现：只要用户输入。
		text = match[1]
	} else if systemContextRe.MatchString(text) {
		// 整条消息就是 CLI 注入的系统上下文（Gemini 的 <session_context> 等），
		// 不是用户输入：跳过它，让调用方继续找真正的用户消息。
		return "", false
	}
	cleaned := compact(protocolTagRe.ReplaceAllString(text, " "))
	if cleaned == "" {
		return "", false
	}
	return cleaned, true
}

// questionReplyText 从 Codex 交互回包的 JSON 里取 answer；解析失败时退回原文。
func questionReplyText(payload string) string {
	trimmed := strings.TrimSpace(payload)
	if answer := answerField(trimmed); answer != "" {
		return answer
	}
	return protocolTagRe.ReplaceAllString(trimmed, " ")
}

// answerField 从形如 [{"answer":"…"}] 的载荷里取出 answer 文本。
func answerField(payload string) string {
	match := answerFieldRe.FindStringSubmatch(payload)
	if len(match) != 2 {
		return ""
	}
	decoded := match[1]
	if unquoted, err := strconv.Unquote(`"` + decoded + `"`); err == nil {
		decoded = unquoted
	}
	return compact(protocolTagRe.ReplaceAllString(decoded, " "))
}

func firstMatch(closed, open *regexp.Regexp, text string) string {
	if match := closed.FindStringSubmatch(text); len(match) == 2 {
		return strings.TrimSpace(match[1])
	}
	if match := open.FindStringSubmatch(text); len(match) == 2 {
		return strings.TrimSpace(match[1])
	}
	return ""
}

func compact(text string) string {
	normalized := strings.Join(strings.Fields(text), " ")
	if utf8.RuneCountInString(normalized) <= maxRunes {
		return normalized
	}
	return string([]rune(normalized)[:maxRunes-1]) + "…"
}
