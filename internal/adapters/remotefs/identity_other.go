//go:build !unix

package remotefs

import "os"

func MountSupported() bool                 { return false }
func fileIdentity(info os.FileInfo) string { return "" }
