//go:build windows

package main

import (
	"encoding/binary"
	"fmt"
	"os"
	"strings"
	"sync"
	"time"
	"unicode/utf16"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	peekConsoleInput = windows.NewLazySystemDLL("kernel32.dll").NewProc("PeekConsoleInputW")
	readConsoleInput = windows.NewLazySystemDLL("kernel32.dll").NewProc("ReadConsoleInputW")
)

// INPUT_RECORD is 20 bytes on both Windows architectures: a WORD event type,
// alignment padding, and the 16-byte console-event union.
type pickerConsoleRecord struct {
	kind    uint16
	padding uint16
	data    [16]byte
}

type pickerConsoleDecoder struct {
	surrogate uint16
	buttons   uint32
}

func (d *pickerConsoleDecoder) text(record pickerConsoleRecord) string {
	b := record.data[:]
	switch record.kind {
	case 1: // KEY_EVENT
		if binary.LittleEndian.Uint32(b[:4]) == 0 {
			return ""
		}
		repeats := minInt(64, maxInt(1, int(binary.LittleEndian.Uint16(b[4:6]))))
		key := binary.LittleEndian.Uint16(b[6:8])
		char := binary.LittleEndian.Uint16(b[10:12])
		mods := binary.LittleEndian.Uint32(b[12:16])
		value := ""
		if key == 9 && mods&0x10 != 0 {
			value = "\x1b[Z"
		} else if char != 0 {
			if char >= 0xd800 && char <= 0xdbff {
				d.surrogate = char
				return ""
			}
			if char >= 0xdc00 && char <= 0xdfff {
				if d.surrogate == 0 {
					return ""
				}
				value = string(utf16.DecodeRune(rune(d.surrogate), rune(char)))
			} else {
				value = string(rune(char))
			}
			d.surrogate = 0
			// AltGr (Ctrl+Alt) is text input, not an Alt shortcut.
			if mods&3 != 0 && mods&12 == 0 && char >= 32 {
				value = "\x1b" + value
			}
		} else {
			value = map[uint16]string{0x26: "\x1b[A", 0x28: "\x1b[B", 0x27: "\x1b[C", 0x25: "\x1b[D", 0x24: "\x1b[H", 0x23: "\x1b[F", 0x21: "\x1b[5~", 0x22: "\x1b[6~"}[key]
		}
		return strings.Repeat(value, repeats)
	case 2: // MOUSE_EVENT; VT-capable hosts may instead send SGR key bytes.
		flags := binary.LittleEndian.Uint32(b[12:16])
		buttons := binary.LittleEndian.Uint32(b[4:8])
		x, y := int(int16(binary.LittleEndian.Uint16(b[:2])))+1, int(int16(binary.LittleEndian.Uint16(b[2:4])))+1
		if x <= 0 || y <= 0 {
			return ""
		}
		code, final := -1, "M"
		switch {
		case flags&4 != 0:
			code = 64
			if int16(buttons>>16) < 0 {
				code = 65
			}
		case flags == 0 || flags == 2:
			changed := (buttons ^ d.buttons) & 7
			if changed&1 != 0 {
				code = 0
			} else if changed&4 != 0 {
				code = 1
			} else if changed&2 != 0 {
				code = 2
			}
			if buttons&changed == 0 {
				final = "m"
			}
		}
		d.buttons = buttons & 7
		if code >= 0 {
			return fmt.Sprintf("\x1b[<%d;%d;%d%s", code, x, y, final)
		}
	}
	return "" // Resize/focus/menu records are not keystrokes.
}

// Read console records, not a blocking ReadFile. A console may be signalled by
// resize/focus alone; ReadFile then waits for a key, and even synchronous cancel
// can require another key on some ConPTY hosts. Peek + ReadConsoleInput consumes
// actual queued records with a single owner and guarantees bounded stop/join.
func consoleInputChunks(file *os.File) (<-chan []byte, <-chan error, func()) {
	chunks := make(chan []byte, 32)
	errors := make(chan error, 1)
	stop, done := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(done)
		handle := windows.Handle(file.Fd())
		records := make([]pickerConsoleRecord, 64)
		decoder := pickerConsoleDecoder{}
		fail := func(err error) {
			select {
			case errors <- err:
			case <-stop:
			}
		}
		for {
			select {
			case <-stop:
				return
			default:
			}
			if _, err := windows.WaitForSingleObject(handle, 15); err != nil {
				fail(err)
				return
			}
			var count uint32
			result, _, err := peekConsoleInput.Call(uintptr(handle), uintptr(unsafe.Pointer(&records[0])), uintptr(len(records)), uintptr(unsafe.Pointer(&count)))
			if result == 0 {
				fail(err)
				return
			}
			if count == 0 {
				continue
			}
			result, _, err = readConsoleInput.Call(uintptr(handle), uintptr(unsafe.Pointer(&records[0])), uintptr(count), uintptr(unsafe.Pointer(&count)))
			if result == 0 {
				fail(err)
				return
			}
			var text strings.Builder
			for i := uint32(0); i < count; i++ {
				text.WriteString(decoder.text(records[i]))
			}
			if text.Len() > 0 {
				select {
				case chunks <- []byte(text.String()):
				case <-stop:
					return
				}
			}
		}
	}()
	var once sync.Once
	closeInput := func() { once.Do(func() { close(stop); <-done }) }
	return chunks, errors, closeInput
}

func pumpPickerInput(file *os.File, stop <-chan struct{}, dec *pickerInputDecoder, emit func(pickerInputEvent) bool) {
	chunks, errors, closeInput := consoleInputChunks(file)
	defer closeInput()
	ticker := time.NewTicker(15 * time.Millisecond)
	defer ticker.Stop()
	for {
		for _, ev := range dec.flushTimeouts(time.Now()) {
			if !emit(ev) {
				return
			}
		}
		select {
		case <-stop:
			return
		case chunk := <-chunks:
			for _, ev := range dec.feed(chunk, time.Now()) {
				if !emit(ev) {
					return
				}
			}
		case err := <-errors:
			emit(pickerInputEvent{err: err})
			return
		case <-ticker.C:
		}
	}
}
