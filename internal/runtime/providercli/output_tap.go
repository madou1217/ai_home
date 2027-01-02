package providercli

import (
	"io"
	"regexp"
	"strings"
	"sync"

	"github.com/madou1217/ai_home/internal/runtime/freelimit"
)

// ansiEscape 只用于把 TUI 重绘流还原成可搜索的文本。
var ansiEscape = regexp.MustCompile(`\x1b\[[0-9;?]*[a-zA-Z]|\x1b\][^\x07]*\x07`)

// outputTap 把子进程输出转发给原写入端，同时在识别到免费额度用尽信号时回调一次。
//
// 只做旁路观察：不改变字节流，不影响 TUI 渲染；信号只上报一次（同一会话内
// 上游限流是账号级事实，重复上报没有意义）。
type outputTap struct {
	mu                 sync.Mutex
	tap                func(string)
	buffer             strings.Builder
	fired              bool
	requiresModelInput bool
	armed              bool
	escape             bool
	escapeBytes        []byte
	paste              bool
	line               []byte
}

func newOutputTapWriter(inner io.Writer, tap *outputTap) io.Writer {
	if tap == nil {
		return inner
	}
	return &tapWriter{inner: inner, tap: tap}
}

type tapWriter struct {
	inner io.Writer
	tap   *outputTap
}

func (writer *tapWriter) Write(chunk []byte) (int, error) {
	written, err := writer.inner.Write(chunk)
	if writer.tap != nil && written > 0 {
		writer.tap.observe(chunk[:written])
	}
	return written, err
}

// inputWriter 观察发往子进程 PTY 的按键，用于确认本次进程确实提交过模型消息。
func (tap *outputTap) inputWriter(inner io.Writer) io.Writer {
	if tap == nil {
		return inner
	}
	return &tapInputWriter{inner: inner, tap: tap}
}

type tapInputWriter struct {
	inner io.Writer
	tap   *outputTap
}

func (writer *tapInputWriter) Write(chunk []byte) (int, error) {
	written, err := writer.inner.Write(chunk)
	if writer.tap != nil && written > 0 {
		writer.tap.observeInput(chunk[:written])
	}
	return written, err
}

// observe 累积去 ANSI 后的文本并检查限流信号。
func (tap *outputTap) observe(chunk []byte) {
	if tap == nil {
		return
	}
	tap.mu.Lock()
	defer tap.mu.Unlock()
	if tap.fired {
		return
	}
	// 交互式 TUI 的 resume 回放会把旧会话里的「额度用尽」文案重新画出来；
	// 在本次进程真的提交过一条模型消息之前，输出只可能是回放/欢迎界面。
	if tap.requiresModelInput && !tap.armed {
		return
	}
	tap.buffer.WriteString(ansiEscape.ReplaceAllString(string(chunk), ""))
	if tap.buffer.Len() > 16*1024 {
		text := tap.buffer.String()
		tap.buffer.Reset()
		tap.buffer.WriteString(text[len(text)-8*1024:])
	}
	if !freelimit.Detects(tap.buffer.String()) {
		return
	}
	tap.fired = true
	if tap.tap != nil {
		tap.tap(tap.buffer.String())
	}
}

// observeInput 约束 TUI 输出检测的武装条件：只有用户提交了非斜杠命令的
// 非空输入才认为接下来会有真实模型请求。转义序列（方向键、bracketed paste
// 标记）和空回车都不算；斜杠命令不触发模型回合，也不算。
func (tap *outputTap) observeInput(chunk []byte) {
	if tap == nil {
		return
	}
	tap.mu.Lock()
	defer tap.mu.Unlock()
	if tap.armed {
		return
	}
	for _, b := range chunk {
		if tap.escape {
			tap.escapeBytes = append(tap.escapeBytes, b)
			if len(tap.escapeBytes) == 1 && b != '[' && b != 'O' && b != ']' {
				tap.escape = false
				tap.escapeBytes = tap.escapeBytes[:0]
				continue
			}
			if b == 0x07 || (b >= 0x40 && b <= 0x7e && b != '[' && b != ']') {
				seq := string(tap.escapeBytes)
				if seq == "[200~" {
					tap.paste = true
				} else if seq == "[201~" {
					tap.paste = false
				}
				tap.escape = false
				tap.escapeBytes = tap.escapeBytes[:0]
			}
			continue
		}
		if b == 0x1b {
			tap.escape = true
			tap.escapeBytes = tap.escapeBytes[:0]
			continue
		}
		if tap.paste {
			if b >= 0x20 || b == '\r' || b == '\n' || b == '\t' {
				tap.appendLine(b)
			}
			continue
		}
		switch b {
		case 0x03:
			tap.line = tap.line[:0]
		case 0x7f, 0x08:
			if len(tap.line) > 0 {
				tap.line = tap.line[:len(tap.line)-1]
			}
		case '\r', '\n':
			text := strings.TrimSpace(string(tap.line))
			tap.line = tap.line[:0]
			if text != "" && !strings.HasPrefix(text, "/") {
				tap.armed = true
				tap.buffer.Reset()
				return
			}
		default:
			if b >= 0x20 {
				tap.appendLine(b)
			}
		}
	}
}

func (tap *outputTap) appendLine(b byte) {
	if len(tap.line) < 4096 {
		tap.line = append(tap.line, b)
	}
}
