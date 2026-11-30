//go:build !darwin && !linux

package workspaceconnector

import (
	"context"
	"errors"
)

func newWritePlane(context.Context, string, string, string) (writePlane, error) {
	return nil, errors.New("experimental write plane requires macOS or Linux")
}
