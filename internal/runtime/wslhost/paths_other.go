//go:build !windows

package wslhost

import "context"

func VerifyDrvFSPaths(context.Context, string, string, string) (WorkspacePaths, error) {
	return WorkspacePaths{}, ErrUnsupported
}
