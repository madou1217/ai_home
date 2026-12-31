//go:build windows

package clippicker

import (
	"io"
	"os"
)

func probeBackground(_ *os.File, _ io.Writer) ([3]int, bool, []byte) {
	return [3]int{}, false, nil
}
