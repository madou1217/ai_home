//go:build windows

package main

import "github.com/madou1217/ai_home/internal/wintext"

// Configure the Windows console for UTF-8 before any command writes text.
// Windows consoles default to an OEM/ANSI code page (e.g. 936/1252), which
// renders UTF-8 Chinese as mojibake even though Go writes valid UTF-8 bytes.
func init() {
	wintext.ConfigureConsoleUTF8()
}
