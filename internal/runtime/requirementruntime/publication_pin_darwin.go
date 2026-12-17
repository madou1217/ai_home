package requirementruntime

import "golang.org/x/sys/unix"

func publishPinFile(from, to string) error {
	return unix.RenamexNp(from, to, unix.RENAME_EXCL)
}
