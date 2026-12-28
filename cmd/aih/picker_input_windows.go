//go:build windows

package main

import (
	"os"
)

// pumpPickerInput Windows 控制台句柄不支持 unix 非阻塞语义，走通用阻塞读取泵。
func pumpPickerInput(file *os.File, stop <-chan struct{}, dec *pickerInputDecoder, emit func(pickerInputEvent) bool) {
	pumpPickerInputBlocking(file, stop, dec, emit)
}
