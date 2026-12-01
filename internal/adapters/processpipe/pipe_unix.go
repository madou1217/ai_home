//go:build !windows

package processpipe

import "os"

// New returns the parent end, which supports deadlines, and the child end
// of a unidirectional standard-I/O pipe.
func New(parentReads bool) (parent Parent, child *os.File, err error) {
	r, w, err := os.Pipe()
	if err != nil {
		return nil, nil, err
	}
	if parentReads {
		return r, w, nil
	}
	return w, r, nil
}
