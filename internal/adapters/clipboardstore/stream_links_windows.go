//go:build windows

package clipboardstore

import "os"

func streamSingleLink(path string, info os.FileInfo) bool {
	return streamPrivateObject(path, info, false)
}
