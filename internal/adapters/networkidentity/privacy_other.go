//go:build !darwin && !linux && !windows

package networkidentity

import (
	"errors"
	"os"
)

func unsupported() error                              { return errors.New("network identity storage unsupported on this platform") }
func preparePrivateRoot(string) error                 { return unsupported() }
func validatePrivate(string, os.FileInfo, bool) error { return unsupported() }
func protectKey([]byte) ([]byte, error)               { return nil, unsupported() }
func unprotectKey([]byte) ([]byte, error)             { return nil, unsupported() }
