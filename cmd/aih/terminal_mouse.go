package main

import (
	"strconv"
	"strings"
)

type terminalMouseEvent struct {
	x, y, button, wheel int
	release             bool
}

func decodeTerminalMouse(seq string) (terminalMouseEvent, bool) {
	var ev terminalMouseEvent
	if !strings.HasPrefix(seq, "\x1b[<") || len(seq) < 9 {
		return ev, false
	}
	final := seq[len(seq)-1]
	if final != 'm' && final != 'M' {
		return ev, false
	}
	parts := strings.Split(seq[3:len(seq)-1], ";")
	if len(parts) != 3 {
		return ev, false
	}
	values := [3]int{}
	for i, part := range parts {
		value, err := strconv.Atoi(part)
		if err != nil || value < 0 || value > 65535 {
			return ev, false
		}
		values[i] = value
	}
	if values[1] == 0 || values[2] == 0 {
		return ev, false
	}
	ev = terminalMouseEvent{x: values[1], y: values[2], button: values[0] & 3, release: final == 'm'}
	if values[0]&64 != 0 {
		ev.wheel = 1
		if values[0]&1 == 0 {
			ev.wheel = -1
		}
	}
	// Ignore drag/motion and modifiers, never reinterpret as a keyboard shortcut.
	if values[0]&32 != 0 {
		ev.release = true
	}
	return ev, true
}

func decodeLegacyTerminalMouse(data []byte) (terminalMouseEvent, bool) {
	var ev terminalMouseEvent
	if len(data) != 6 || data[3] < 32 || data[4] < 33 || data[5] < 33 {
		return ev, false
	}
	button := int(data[3]) - 32
	ev = terminalMouseEvent{x: int(data[4]) - 32, y: int(data[5]) - 32, button: button & 3, release: button&3 == 3 || button&32 != 0}
	if button&64 != 0 {
		ev.wheel = 1
		if button&1 == 0 {
			ev.wheel = -1
		}
	}
	return ev, true
}
