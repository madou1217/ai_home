//go:build !unix && !windows

package remotefs

import "os"

func MountSupported() bool                 { return false }
func fileIdentity(info os.FileInfo) string { return "" }
