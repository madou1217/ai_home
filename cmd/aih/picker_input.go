package main

import (
	"bytes"
	"fmt"
	"os"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/madou1217/ai_home/internal/runtime/persistent"
)

var pickerPendingInput struct {
	sync.Mutex
	bytes []byte
}

func stashPickerInput(bytes []byte) {
	pickerPendingInput.Lock()
	defer pickerPendingInput.Unlock()
	pickerPendingInput.bytes = appendPickerPaste(pickerPendingInput.bytes, bytes)
}

const (
	// pickerEscTimeout 是孤立 ESC 与后续 CSI/SS3 字节之间的拆包等待上限。
	// SSH/tmux 跨包到达时不会把首包 \x1b 误判成退出，同时单按 Esc 依然足够跟手。
	pickerEscTimeout = 80 * time.Millisecond
	// pickerUTF8Timeout 是不完整 UTF-8 多字节序列跨包到达的独立等待上限：
	// 不能用 ESC 的 80ms 去截断汉字（慢 SSH 下 3 个字节分多包到达超过 80ms 会被切碎成乱码）。
	pickerUTF8Timeout = 500 * time.Millisecond
	// pickerPasteTimeout 兜底客户端丢失 paste-end 标记的异常，防止选择器永久卡在粘贴态。
	pickerPasteTimeout = 3 * time.Second
	// pickerConfirmTTL 是二次确认的有效窗口；过期后下一次按键只重新武装、绝不执行。
	pickerConfirmTTL = 4 * time.Second
	// pickerConfirmMinGap 过滤按键回弹、长按连发与双击误触：确认间隔过短视为一次动作。
	pickerConfirmMinGap = 150 * time.Millisecond
	// pickerMaxInputBuffer 限制单次异常输入堆积上限，正常按键解析会即时消费。
	pickerMaxInputBuffer = 64 * 1024
)

const (
	pasteStartSeq = "\x1b[200~"
	pasteEndSeq   = "\x1b[201~"
)

// pickerInputEvent 是流式解码后交给主循环的事件。
// 普通按键放 key；括号粘贴整块完成后只发一个 pasted=true，内容绝不作为快捷键派发。
type pickerInputEvent struct {
	mouse  *terminalMouseEvent
	key    string
	pasted bool
	err    error
	// text 仅在解码器开启 includePaste（如 aih ls 筛选输入态）时携带括号粘贴正文；
	// 默认 false 保持 aih ss 的原有「只报 pasted、丢弃正文」防误触行为。
	text string
}

// pickerInputDecoder 是有状态流式按键解码器，只在单一消费循环里调用（无需锁）。
type pickerInputDecoder struct {
	commandKeys  bool
	buf          []byte
	inPaste      bool
	pasteSince   time.Time
	includePaste bool
	pasteText    []byte
	staleSince   time.Time
}

func (d *pickerInputDecoder) feed(data []byte, now time.Time) []pickerInputEvent {
	if len(data) > 0 {
		if len(d.buf)+len(data) > pickerMaxInputBuffer {
			// 防御异常无终止序列输入撑大内存；丢弃旧缓冲并清掉 ESC 计时。
			d.buf = d.buf[:0]
			d.staleSince = time.Time{}
		}
		d.buf = append(d.buf, data...)
	}
	return d.step(now)
}

func (d *pickerInputDecoder) flushTimeouts(now time.Time) []pickerInputEvent {
	return d.step(now)
}

// nextTimeout 返回距离下一个超时事件需要等待的时长。
func (d *pickerInputDecoder) nextTimeout(now time.Time) (time.Duration, bool) {
	if d.inPaste {
		remain := d.pasteSince.Add(pickerPasteTimeout).Sub(now)
		if remain < 0 {
			remain = 0
		}
		return remain, true
	}
	if len(d.buf) > 0 {
		base := d.staleSince
		if base.IsZero() {
			base = now
		}
		remain := base.Add(d.staleDuration()).Sub(now)
		if remain < 0 {
			remain = 0
		}
		return remain, true
	}
	return 0, false
}

func (d *pickerInputDecoder) consume(n int) {
	d.buf = d.buf[n:]
	d.staleSince = time.Time{}
}

func (d *pickerInputDecoder) staleDuration() time.Duration {
	if len(d.buf) > 0 && d.buf[0] != 0x1b {
		return pickerUTF8Timeout
	}
	return pickerEscTimeout
}

func (d *pickerInputDecoder) staleExpired(now time.Time) bool {
	return !d.staleSince.IsZero() && now.Sub(d.staleSince) >= d.staleDuration()
}

// step 推进解码状态机：可消费的序列立即产出事件；不完整序列留缓冲并交给超时兜底。
func (d *pickerInputDecoder) step(now time.Time) []pickerInputEvent {
	var out []pickerInputEvent
	for {
		if d.inPaste {
			if idx := bytes.Index(d.buf, []byte(pasteEndSeq)); idx >= 0 {
				ev := pickerInputEvent{pasted: true}
				if d.includePaste {
					d.pasteText = appendPickerPaste(d.pasteText, d.buf[:idx])
					ev.text = string(d.pasteText)
				}
				d.pasteText = nil
				d.buf = d.buf[idx+len(pasteEndSeq):]
				d.inPaste = false
				d.pasteSince = time.Time{}
				d.staleSince = time.Time{}
				out = append(out, ev)
				continue
			}
			if !d.pasteSince.IsZero() && now.Sub(d.pasteSince) >= pickerPasteTimeout {
				// 粘贴结束标记丢失超时：整段残留全部丢弃，只上报一次粘贴事件。
				ev := pickerInputEvent{pasted: true}
				if d.includePaste {
					ev.text = string(d.pasteText)
				}
				d.pasteText = nil
				d.inPaste = false
				d.pasteSince = time.Time{}
				d.buf = d.buf[:0]
				d.staleSince = time.Time{}
				out = append(out, ev)
				continue
			}
			// 默认仍保持 O(1) 内存；仅显式开启 includePaste 时把正文按上限暂存给粘贴事件。
			keep := len(pasteEndSeq) - 1
			if len(d.buf) > keep {
				if d.includePaste {
					d.pasteText = appendPickerPaste(d.pasteText, d.buf[:len(d.buf)-keep])
				}
				copy(d.buf, d.buf[len(d.buf)-keep:])
				d.buf = d.buf[:keep]
			}
			return out
		}

		if len(d.buf) == 0 {
			d.staleSince = time.Time{}
			return out
		}

		// 普通可打印字符 / 控制字符 / UTF-8 字符
		if d.buf[0] != 0x1b {
			b := d.buf[0]
			if b < 0x20 || b == 0x7f {
				d.consume(1)
				switch b {
				case '\r', '\n':
					out = append(out, pickerInputEvent{key: "enter"})
				case '\t':
					out = append(out, pickerInputEvent{key: "tab"})
				case 0x02:
					out = append(out, pickerInputEvent{key: "ctrl-b"})
				case 0x03:
					out = append(out, pickerInputEvent{key: "ctrl-c"})
				case 0x7f, 0x08:
					out = append(out, pickerInputEvent{key: "backspace"})
				case 0x15:
					out = append(out, pickerInputEvent{key: "ctrl-u"})
				case 0x0b:
					out = append(out, pickerInputEvent{key: "ctrl-k"})
				case 0x0f, 0x19:
					key := "other"
					if d.commandKeys {
						key = "ctrl-o"
						if b == 0x19 {
							key = "ctrl-y"
						}
					}
					out = append(out, pickerInputEvent{key: key})
				default:
					// 其它控制字符不触发快捷键，但发 other 让上层取消待确认状态。
					out = append(out, pickerInputEvent{key: "other"})
				}
				continue
			}
			if b >= 0x80 && (b < 0xc2 || b > 0xf4) {
				// 游离续字节/非法首字节：直接丢弃该字节并发 other（取消确认态但不污染搜索词）。
				d.consume(1)
				out = append(out, pickerInputEvent{key: "other"})
				continue
			}
			r, size := utf8.DecodeRune(d.buf)
			if r == utf8.RuneError && size == 1 {
				if !utf8.FullRune(d.buf) {
					// 合法首字节但字节尚未到齐：等待跨包补齐，超时则整段残留丢弃（绝不吐 U+FFFD 进查询）。
					if d.staleExpired(now) {
						d.consume(len(d.buf))
						out = append(out, pickerInputEvent{key: "other"})
						continue
					}
					if d.staleSince.IsZero() {
						d.staleSince = now
					}
					return out
				}
				// 长度凑齐但编码非法（如 overlong）：消费掉声明的多字节长度，不产生替换字符。
				expected := 2
				if b >= 0xf0 {
					expected = 4
				} else if b >= 0xe0 {
					expected = 3
				}
				if expected > len(d.buf) {
					expected = len(d.buf)
				}
				d.consume(expected)
				out = append(out, pickerInputEvent{key: "other"})
				continue
			}
			d.consume(size)
			if unicode.IsPrint(r) {
				// 可打印字符（含中文等 UTF-8 字符）原样派发字符本身：
				// 普通模式下 handleKey 只认已知快捷键会忽略它们；过滤模式下作为搜索文本。
				out = append(out, pickerInputEvent{key: string(r)})
			} else {
				out = append(out, pickerInputEvent{key: "other"})
			}
			continue
		}

		// 以下首字节为 ESC
		if len(d.buf) == 1 {
			if d.staleExpired(now) {
				d.consume(1)
				out = append(out, pickerInputEvent{key: "esc"})
				continue
			}
			if d.staleSince.IsZero() {
				d.staleSince = now
			}
			return out
		}
		if d.buf[1] == 0x1b {
			// 连按两次 Esc：先吐出一个 esc，下一轮处理第二个 ESC。
			d.consume(1)
			out = append(out, pickerInputEvent{key: "esc"})
			continue
		}
		// OSC / DCS terminal replies can arrive after the startup probe. Never
		// leak their body into shortcuts (including q/x) or search input.
		if d.buf[1] == ']' || d.buf[1] == 'P' || d.buf[1] == '_' || d.buf[1] == '^' {
			end := -1
			for i := 2; i < len(d.buf); i++ {
				if d.buf[i] == 7 {
					end = i + 1
					break
				}
				if d.buf[i] == 0x1b && i+1 < len(d.buf) && d.buf[i+1] == '\\' {
					end = i + 2
					break
				}
			}
			if end >= 0 {
				d.consume(end)
				continue
			}
			if len(d.buf) > 2048 || d.staleExpired(now) {
				d.consume(len(d.buf))
				out = append(out, pickerInputEvent{key: "other"})
				continue
			}
			if d.staleSince.IsZero() {
				d.staleSince = now
			}
			return out
		}
		// Older terminals can ignore SGR mouse negotiation and still emit X10.
		// Its three binary bytes must never become printable x/q shortcuts.
		if bytes.HasPrefix(d.buf, []byte("\x1b[M")) {
			if len(d.buf) < 6 {
				if d.staleExpired(now) {
					d.consume(len(d.buf))
					out = append(out, pickerInputEvent{key: "other"})
					continue
				}
				if d.staleSince.IsZero() {
					d.staleSince = now
				}
				return out
			}
			mouse, valid := decodeLegacyTerminalMouse(d.buf[:6])
			d.consume(6)
			if valid {
				out = append(out, pickerInputEvent{mouse: &mouse})
			} else {
				out = append(out, pickerInputEvent{key: "other"})
			}
			continue
		}
		if d.buf[1] == '[' {
			seqEnd := -1
			malformed := false
			for i := 2; i < len(d.buf); i++ {
				c := d.buf[i]
				if c >= 0x40 && c <= 0x7e {
					seqEnd = i + 1
					break
				}
				if c < 0x20 || c > 0x3f {
					malformed = true
					break
				}
			}
			if malformed || seqEnd == -1 && (len(d.buf) >= 64 || d.staleExpired(now)) {
				// 非法/超长 CSI：吐出 ESC，把后续字节留给正常字符解析。
				d.consume(1)
				out = append(out, pickerInputEvent{key: "esc"})
				continue
			}
			if seqEnd == -1 {
				if d.staleSince.IsZero() {
					d.staleSince = now
				}
				return out
			}
			seq := string(d.buf[:seqEnd])
			d.consume(seqEnd)
			if mouse, ok := decodeTerminalMouse(seq); ok {
				out = append(out, pickerInputEvent{mouse: &mouse})
				continue
			}
			switch seq {
			case pasteStartSeq:
				d.inPaste = true
				d.pasteSince = now
				d.pasteText = nil
				continue
			case "\x1b[A":
				out = append(out, pickerInputEvent{key: "up"})
			case "\x1b[B":
				out = append(out, pickerInputEvent{key: "down"})
			case "\x1b[C":
				out = append(out, pickerInputEvent{key: "right"})
			case "\x1b[D":
				out = append(out, pickerInputEvent{key: "left"})
			case "\x1b[H", "\x1b[1~", "\x1b[7~":
				out = append(out, pickerInputEvent{key: "home"})
			case "\x1b[F", "\x1b[4~", "\x1b[8~":
				out = append(out, pickerInputEvent{key: "end"})
			case "\x1b[5~":
				out = append(out, pickerInputEvent{key: "pgup"})
			case "\x1b[6~":
				out = append(out, pickerInputEvent{key: "pgdown"})
			case "\x1b[Z":
				out = append(out, pickerInputEvent{key: "shift-tab"})
			default:
				out = append(out, pickerInputEvent{key: "other"})
			}
			continue
		}
		if d.buf[1] == 'O' {
			if len(d.buf) < 3 {
				if d.staleExpired(now) {
					d.consume(1)
					out = append(out, pickerInputEvent{key: "esc"})
					continue
				}
				if d.staleSince.IsZero() {
					d.staleSince = now
				}
				return out
			}
			seq := string(d.buf[:3])
			d.consume(3)
			switch seq {
			case "\x1bOA":
				out = append(out, pickerInputEvent{key: "up"})
			case "\x1bOB":
				out = append(out, pickerInputEvent{key: "down"})
			case "\x1bOC":
				out = append(out, pickerInputEvent{key: "right"})
			case "\x1bOD":
				out = append(out, pickerInputEvent{key: "left"})
			case "\x1bOH":
				out = append(out, pickerInputEvent{key: "home"})
			case "\x1bOF":
				out = append(out, pickerInputEvent{key: "end"})
			default:
				out = append(out, pickerInputEvent{key: "other"})
			}
			continue
		}

		// ESC + 其它字符（Alt/Meta 组合键）：整体吞掉组合，绝不把 Alt+x 当成 x。
		_, size := utf8.DecodeRune(d.buf[1:])
		if size == 0 {
			size = 1
		}
		if len(d.buf[1:]) < size && !d.staleExpired(now) {
			if d.staleSince.IsZero() {
				d.staleSince = now
			}
			return out
		}
		d.consume(1 + size)
		out = append(out, pickerInputEvent{key: "other"})
	}
}

// pumpPickerInputBlocking 是阻塞 stdin 的通用读取泵（Windows 及不支持非阻塞读的兜底）。
// 原始字节只在内层 goroutine 读取，解码只在当前循环进行；stop 关闭后本函数立即退出。
func pumpPickerInputBlocking(
	file *os.File,
	stop <-chan struct{},
	dec *pickerInputDecoder,
	emit func(pickerInputEvent) bool,
) {
	rawCh := make(chan []byte, 32)
	errCh := make(chan error, 1)
	go func() {
		buf := make([]byte, 512)
		for {
			n, err := file.Read(buf)
			if n > 0 {
				chunk := append([]byte(nil), buf[:n]...)
				select {
				case rawCh <- chunk:
				case <-stop:
					return
				}
			}
			if err != nil {
				select {
				case errCh <- err:
				case <-stop:
				}
				return
			}
		}
	}()

	timer := time.NewTimer(time.Hour)
	defer timer.Stop()
	stopAndDrain := func() {
		if !timer.Stop() {
			select {
			case <-timer.C:
			default:
			}
		}
	}

	for {
		now := time.Now()
		for _, ev := range dec.flushTimeouts(now) {
			if !emit(ev) {
				return
			}
		}
		wait := time.Hour
		if d, ok := dec.nextTimeout(now); ok {
			if d < 0 {
				d = 0
			}
			wait = d
		}
		timer.Reset(wait)
		select {
		case <-stop:
			stopAndDrain()
			return
		case err := <-errCh:
			stopAndDrain()
			emit(pickerInputEvent{err: err})
			return
		case chunk := <-rawCh:
			stopAndDrain()
			for _, ev := range dec.feed(chunk, time.Now()) {
				if !emit(ev) {
					return
				}
			}
		case <-timer.C:
		}
	}
}

// startPickerInput 启动唯一的读键流；返回的 stop 会等待读循环完全退出后才返回（幂等）。
func startPickerInput(file *os.File) (<-chan pickerInputEvent, func()) {
	return startPickerInputInitial(file, nil)
}

// startPickerInputInitial 允许把启动期（如 OSC 11 背景探测）期间用户提前按下的非协议字节
// 预置进同一个流式解码器，避免抢读后丢键。
func startPickerInputInitial(file *os.File, initial []byte) (<-chan pickerInputEvent, func()) {
	return startPickerInputMode(file, initial, false)
}

// appendPickerPaste 限制粘贴暂存正文不超过 32KB，避免异常输入撑大内存。
func appendPickerPaste(dst, chunk []byte) []byte {
	const maxPaste = 32 * 1024
	if len(dst) >= maxPaste {
		return dst
	}
	room := maxPaste - len(dst)
	if len(chunk) > room {
		chunk = chunk[:room]
	}
	return append(dst, chunk...)
}

type pickerInputOptions struct {
	includePaste bool
	commandKeys  bool
}

// startPickerInputMode 与 startPickerInputInitial 共用同一输入泵；includePaste=true 时
// 括号粘贴正文随 pasted 事件返回，供 aih ls 筛选输入使用（绝不作为快捷键逐个触发）。
func startPickerInputMode(file *os.File, initial []byte, includePaste bool) (<-chan pickerInputEvent, func()) {
	return startPickerInputOptions(file, initial, pickerInputOptions{includePaste: includePaste})
}

// Command-only control keys are opt-in; existing pickers still receive other
// for these bytes, preserving their cancellation/confirmation contract.
func startPickerInputOptions(file *os.File, initial []byte, options pickerInputOptions) (<-chan pickerInputEvent, func()) {
	pickerPendingInput.Lock()
	initial = append(append([]byte(nil), pickerPendingInput.bytes...), initial...)
	pickerPendingInput.bytes = nil
	pickerPendingInput.Unlock()
	out := make(chan pickerInputEvent, 64)
	stopCh := make(chan struct{})
	doneCh := make(chan struct{})
	var once sync.Once
	stop := func() {
		once.Do(func() {
			close(stopCh)
			<-doneCh
		})
	}
	go func() {
		defer close(doneCh)
		defer close(out)
		dec := &pickerInputDecoder{includePaste: options.includePaste, commandKeys: options.commandKeys}
		if len(initial) > 0 {
			dec.buf = append(dec.buf, initial...)
		}
		pumpPickerInput(file, stopCh, dec, func(ev pickerInputEvent) bool {
			// 过渡动画遮罩仍在屏幕上时，静默丢弃鼠标点击/滚轮，防止未渲染新视图被提前误触。
			if ev.mouse != nil && ofIsTransitionActive() {
				return true
			}
			select {
			case out <- ev:
				return true
			case <-stopCh:
				return false
			}
		})
	}()
	return out, stop
}

// parsePickerKey 保留给既有调用方与测试：仅当整段字节恰好解析出一个非粘贴按键时返回该键。
func parsePickerKey(buffer []byte) string {
	now := time.Now()
	dec := &pickerInputDecoder{}
	events := append(dec.feed(buffer, now), dec.flushTimeouts(now.Add(pickerEscTimeout+time.Millisecond))...)
	keys := make([]string, 0, 1)
	for _, ev := range events {
		if ev.pasted {
			return ""
		}
		if ev.key != "" && ev.key != "other" {
			keys = append(keys, ev.key)
		}
	}
	if len(keys) != 1 {
		return ""
	}
	return keys[0]
}

// pickerConfirm 描述一次已武装、等待二次按键确认的破坏性动作。
type pickerConfirm struct {
	action  pickerAction // pickerClose 或 pickerCloseIdle
	key     string       // 必须精确匹配的确认键（"x" 或 "X"）
	rowKey  string       // pickerClose 时锁定目标会话身份，防止列表变化误伤其它行
	label   string       // 顶部固定提示栏文案
	armedAt time.Time
}

func (state *pickerState) clearConfirm() {
	state.confirm = nil
}

// activeConfirm 返回尚未过期的确认状态；过期状态顺手清除。
func (state *pickerState) activeConfirm(now time.Time) *pickerConfirm {
	if state.confirm == nil {
		return nil
	}
	if now.Sub(state.confirm.armedAt) > pickerConfirmTTL {
		state.confirm = nil
		return nil
	}
	return state.confirm
}

// expireConfirm 在心跳 tick 里清理过期确认，返回是否发生了变化。
func (state *pickerState) expireConfirm(now time.Time) bool {
	before := state.confirm != nil
	_ = state.activeConfirm(now)
	return before && state.confirm == nil
}

// idleCleanupTargets 与 pickerCloseIdle 的实际执行共用同一筛选口径，保证提示数量与实际清理目标一致。
func idleCleanupTargets(rows []persistent.SessionRow) (toClose []persistent.SessionRow, toDismiss []persistent.SessionRow) {
	for _, row := range rows {
		if row.Live {
			continue
		}
		if row.NativeOnly {
			toDismiss = append(toDismiss, row)
		} else {
			toClose = append(toClose, row)
		}
	}
	return toClose, toDismiss
}

func pickerCloseTargetName(row persistent.SessionRow) string {
	for _, candidate := range []string{strings.TrimSpace(row.Label), globalSessionTitle(row), strings.TrimSpace(row.Name)} {
		if candidate != "" {
			return candidate
		}
	}
	return "(未命名)"
}

// onPasteIgnored 处理一次括号粘贴：取消任何待确认动作并给出提示，绝不执行快捷键。
func (state *pickerState) onPasteIgnored() {
	state.clearConfirm()
	state.toast = "已忽略一次粘贴输入（防止误触快捷键）"
}

// dispatchKey 是交互循环唯一的按键入口：包住 handleKey 加上 x/X 二次确认、TTL 与目标锁定。
func (state *pickerState) dispatchKey(key string, now time.Time) pickerAction {
	if key == "ctrl-c" {
		state.clearConfirm()
		return pickerQuit
	}
	if state.filtering {
		// 模态输入保护：过滤态下所有可打印字符（包括 x/X/q/d/j/k）只进入搜索框，绝不触发会话操作。
		return state.dispatchFilterKey(key)
	}
	if key == "q" {
		state.clearConfirm()
		return pickerQuit
	}
	if state.help {
		if key == "esc" || key == "?" {
			state.help = false
		}
		return pickerNone
	}
	if key == "?" {
		state.clearConfirm()
		state.toast = ""
		state.help = true
		return pickerNone
	}
	if key == "/" || key == "ctrl-k" {
		state.clearConfirm()
		state.toast = ""
		state.filtering = true
		state.filterQuery = ""
		return pickerNone
	}

	if c := state.activeConfirm(now); c != nil {
		switch {
		case key == "esc":
			state.clearConfirm()
			state.toast = "已取消关闭（未做任何修改）"
			return pickerNone
		case key != c.key:
			// 确认态下其它任意键只取消确认并吞掉，避免连带触发 Enter 进入或移动后误操作。
			state.clearConfirm()
			state.toast = "已取消关闭（未做任何修改）"
			return pickerNone
		}

		// key == c.key：过滤间隔过短的连发/长按/回弹，保持武装不变。
		if now.Sub(c.armedAt) < pickerConfirmMinGap {
			return pickerNone
		}
		if c.action == pickerClose {
			current := state.current()
			if current == nil || sessionRowKey(*current) != c.rowKey {
				state.clearConfirm()
				state.toast = "目标会话已变化或已退出，已取消本次关闭"
				return pickerNone
			}
		} else if c.action == pickerCloseIdle {
			toClose, toDismiss := idleCleanupTargets(state.rows)
			if len(toClose)+len(toDismiss) == 0 {
				state.clearConfirm()
				state.toast = "没有可清理的空闲/已结束会话"
				return pickerNone
			}
		}
		action := c.action
		state.clearConfirm()
		state.toast = ""
		return action
	}

	state.clearConfirm()
	if key == "esc" {
		return pickerQuit
	}
	if len(key) == 1 && key[0] >= '1' && key[0] <= '9' {
		state.jumpToProject(int(key[0] - '0'))
		return pickerNone
	}
	action := state.handleKey(key)
	switch action {
	case pickerClose:
		row := state.current()
		if row == nil {
			return pickerNone
		}
		if row.NativeOnly && row.Live {
			state.toast = "原生会话不能从 aih ss 关闭；退出该 Provider 进程后再刷新"
			return pickerNone
		}
		label := fmt.Sprintf("再按 x 确认关闭会话「%s」（Esc/其他键取消）", pickerCloseTargetName(*row))
		if row.NativeOnly {
			label = fmt.Sprintf("再按 x 确认从列表移除「%s」（历史仍可找回；Esc/其他键取消）", pickerCloseTargetName(*row))
		}
		state.confirm = &pickerConfirm{
			action:  pickerClose,
			key:     "x",
			rowKey:  sessionRowKey(*row),
			label:   label,
			armedAt: now,
		}
		state.toast = ""
		return pickerNone
	case pickerCloseIdle:
		toClose, toDismiss := idleCleanupTargets(state.rows)
		if len(toClose)+len(toDismiss) == 0 {
			state.toast = "没有可清理的空闲/已结束会话"
			return pickerNone
		}
		state.confirm = &pickerConfirm{
			action:  pickerCloseIdle,
			key:     "X",
			label:   fmt.Sprintf("再按 X 确认关闭 %d 个空闲、移除 %d 个已结束（Esc/其他键取消）", len(toClose), len(toDismiss)),
			armedAt: now,
		}
		state.toast = ""
		return pickerNone
	}
	return action
}
