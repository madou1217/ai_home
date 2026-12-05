package codexruntime

import (
	"errors"

	"golang.org/x/sys/windows"
)

func standaloneVolume(path string) (uint64, error) {
	p, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return 0, err
	}
	attrs, err := windows.GetFileAttributes(p)
	if err != nil {
		return 0, err
	}
	if attrs&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0 {
		return 0, errors.New("官方发行目录内存在 NTFS 重解析点")
	}
	return 0, nil
}
