package remotefs

import "errors"

// NativeStorageProfile reports the storage backend selected before enrollment.
// It is a local diagnostic, not proof of successful mutation or runtime tests.
type NativeStorageProfile struct {
	Runtime    string `json:"runtime"`
	Backend    string `json:"backend"`
	Filesystem string `json:"filesystem"`
	MountID    uint64 `json:"mountId,omitempty"`
}

var ErrUnsupportedWritableStorage = errors.New("unsupported native writable storage")
