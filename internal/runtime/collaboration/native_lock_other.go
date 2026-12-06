//go:build !darwin && !linux && !windows

package collaboration

import (
	"errors"
	"os"
)

func (s *Store) lockNative(m Member) (*os.File, error) {
	return nil, errors.New("native collaboration is unsupported on this platform")
}
