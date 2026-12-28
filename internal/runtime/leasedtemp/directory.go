// Package leasedtemp owns private temporary directories and their process
// lifetime. Scopes are fixed so recovery cannot traverse arbitrary namespaces.
package leasedtemp

import (
	"errors"
	"os"
	"strings"
)

type Scope uint8

const (
	Attachments Scope = iota + 1
	GeminiGateway
	ZCodeGateway
)

func (s Scope) namespace() string {
	switch s {
	case Attachments:
		return "aih-attachment-live-"
	case GeminiGateway:
		return "aih-gemini-gateway-live-"
	case ZCodeGateway:
		return "aih-zcode-gateway-live-"
	default:
		return ""
	}
}

// Create returns a private directory and an optional Unix advisory lease.
// A consumer that can outlive its creator must inherit the returned handle.
// Close only after that consumer has exited; otherwise leave the lease held.
func Create(scope Scope, prefix string) (string, *os.File, error) {
	if scope.namespace() == "" || strings.ContainsAny(prefix, "/\\\x00") || len(prefix) > 128 {
		return "", nil, errors.New("leased temporary directory scope or prefix invalid")
	}
	return create(scope, prefix)
}

// Release removes the private directory before closing the lease. Callers own
// the path/handle pair returned by Create and may retry after a removal error.
func Release(dir string, lease *os.File) error { return release(dir, lease) }
