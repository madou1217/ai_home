//go:build !darwin && !linux

package networkidentity

import (
	"errors"
	"os"
)

func acquireLease(string, os.FileInfo) (*os.File, error) {
	return nil, errors.New("network identity lease unsupported on this platform")
}
