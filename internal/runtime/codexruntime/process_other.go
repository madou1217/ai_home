//go:build !darwin && !linux && !windows

package codexruntime

import "errors"

func generationInUse(string) (bool, error) {
	return false, errors.New("process enumeration unsupported")
}
