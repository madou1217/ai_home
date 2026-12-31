//go:build windows

package main

import (
	"io"
	"os"
	"time"
)

// Use the same cancellable console reader as the picker. A Windows console can
// be signalled by a resize event without a readable key; WaitForSingleObject
// followed by an unbounded Read used to hang this supposedly 80ms probe.
func queryTerminalBackground(file *os.File, out io.Writer) ([3]int, bool, []byte) {
	if bg, ok := colorFGBGBackground(os.Getenv("COLORFGBG")); ok {
		return bg, true, nil
	}
	if err := cancelPickerRead.Find(); err != nil {
		return [3]int{}, false, nil
	}
	chunks, errors, closeInput := consoleInputChunks(file)
	defer closeInput()
	_, _ = io.WriteString(out, "\x1b]11;?\x1b\\")
	timer := time.NewTimer(80 * time.Millisecond)
	defer timer.Stop()
	buffer := []byte{}
	for {
		select {
		case chunk := <-chunks:
			buffer = append(buffer, chunk...)
			if rgb, ok, rest := extractOSC11(buffer); ok {
				return rgb, true, stripPartialOSC(rest)
			}
			if len(buffer) > 4096 {
				return [3]int{}, false, stripPartialOSC(buffer)
			}
		case <-errors:
			return [3]int{}, false, stripPartialOSC(buffer)
		case <-timer.C:
			return [3]int{}, false, stripPartialOSC(buffer)
		}
	}
}
