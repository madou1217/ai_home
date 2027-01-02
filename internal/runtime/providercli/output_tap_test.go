package providercli

import (
	"io"
	"testing"
)

func TestOutputTapRequiresModelInputIgnoresResumeReplay(t *testing.T) {
	fired := 0
	tap := &outputTap{
		tap:                func(string) { fired++ },
		requiresModelInput: true,
	}
	output := newOutputTapWriter(io.Discard, tap)
	input := tap.inputWriter(io.Discard)
	limitText := []byte("You've used today's free messages.\nUpgrade to OpenCode Go\n")

	// resume 回放旧会话：尚未提交任何模型消息，不能记账。
	_, _ = output.Write(limitText)
	if fired != 0 {
		t.Fatalf("resume 回放不应触发限流记账, fired=%d", fired)
	}
	// 空回车、斜杠命令、方向键都不是模型消息。
	for _, keys := range []string{"\r", "/models\r", "\x1b[A\x1b[B\r", "   \r"} {
		_, _ = input.Write([]byte(keys))
		_, _ = output.Write(limitText)
		if fired != 0 {
			t.Fatalf("输入 %q 后仍不应武装限流检测, fired=%d", keys, fired)
		}
	}
	// 输入真实提示词（带退格）并回车后才武装，之后的限流输出才记录一次。
	_, _ = input.Write([]byte("helx\x7flo\r"))
	_, _ = output.Write(limitText)
	if fired != 1 {
		t.Fatalf("提交模型消息后的限流应恰好触发一次, fired=%d", fired)
	}
	_, _ = output.Write(limitText)
	if fired != 1 {
		t.Fatalf("限流信号只应上报一次, fired=%d", fired)
	}
}

func TestOutputTapLegacyImmediateDetectionWhenInputNotRequired(t *testing.T) {
	fired := 0
	tap := &outputTap{tap: func(string) { fired++ }}
	output := newOutputTapWriter(io.Discard, tap)
	_, _ = output.Write([]byte("Free usage limit reached.\n"))
	if fired != 1 {
		t.Fatalf("非交互/未要求输入时保持立即识别, fired=%d", fired)
	}
}
