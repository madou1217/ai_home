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
	mu     sync.Mutex
	tap    func(string)
	buffer strings.Builder
	fired  bool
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
