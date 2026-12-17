package codexhooks

import (
	"os"
	"syscall"

	"golang.org/x/sys/windows"
)

func privateHookFile(path string, info os.FileInfo) bool {
	f, err := os.Open(path)
	if err != nil {
		return false
	}
	defer f.Close()
	var data windows.ByHandleFileInformation
	if windows.GetFileInformationByHandle(windows.Handle(f.Fd()), &data) != nil || data.NumberOfLinks != 1 {
		return false
	}
	sd, err := windows.GetSecurityInfo(windows.Handle(f.Fd()), windows.SE_FILE_OBJECT, windows.OWNER_SECURITY_INFORMATION)
	if err != nil {
		return false
	}
	owner, _, err := sd.Owner()
	if err != nil || owner == nil {
		return false
	}
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil || !owner.Equals(user.User.Sid) {
		return false
	}
	current, err := f.Stat()
	return err == nil && os.SameFile(info, current)
}

func backupPredatesHook(_ string, original, wrapper os.FileInfo) bool {
	stat, ok := original.Sys().(*syscall.Win32FileAttributeData)
	return ok && !original.ModTime().After(wrapper.ModTime()) && stat.CreationTime.Nanoseconds() <= wrapper.ModTime().UnixNano()
}
