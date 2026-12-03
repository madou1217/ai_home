//go:build !darwin && !linux

package leasedtemp

import "os"

// Other platforms retain normal-exit cleanup without crash sweeping.
func create(scope Scope, prefix string) (string, *os.File, error) {
	dir, err := os.MkdirTemp("", scope.namespace()+prefix)
	return dir, nil, err
}
func release(dir string, _ *os.File) error { return os.RemoveAll(dir) }
