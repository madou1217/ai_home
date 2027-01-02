//go:build windows

package main

import "io"

func ofTerminalCellPixelAspect(_ io.Writer) (cellW, cellH float64) {
	return 9.0, 18.0
}
