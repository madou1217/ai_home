//go:build !windows

package main

import (
	"io"
	"os"

	"golang.org/x/sys/unix"
)

// ofTerminalCellPixelAspect 查询终端单字符单元格的真实像素宽高（通过 TIOCGWINSZ）；
// 若终端未上报像素尺寸，则回退至行业标准 1:2 比例（9×18 px）。
func ofTerminalCellPixelAspect(output io.Writer) (cellW, cellH float64) {
	if f, ok := output.(*os.File); ok && f != nil {
		if ws, err := unix.IoctlGetWinsize(int(f.Fd()), unix.TIOCGWINSZ); err == nil {
			if ws.Col > 0 && ws.Row > 0 && ws.Xpixel > 0 && ws.Ypixel > 0 {
				cw := float64(ws.Xpixel) / float64(ws.Col)
				ch := float64(ws.Ypixel) / float64(ws.Row)
				if cw >= 4 && cw <= 64 && ch >= 6 && ch <= 128 {
					return cw, ch
				}
			}
		}
	}
	return 9.0, 18.0
}
