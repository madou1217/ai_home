//go:build !windows

package clipboardstore

import "os"

func makePrivateStreamRoot(path string) error { return os.MkdirAll(path, 0700) }
func streamPrivateObject(_ string, info os.FileInfo, dir bool) bool {
	if info == nil {
		return false
	}
	if dir {
		if !info.IsDir() {
			return false
		}
	} else if !info.Mode().IsRegular() {
		return false
	}
	return info.Mode().Perm()&0077 == 0
}
func streamPrivateRoot(path string, info os.FileInfo) bool {
	return streamPrivateObject(path, info, true)
}
