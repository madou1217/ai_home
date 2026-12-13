package appsessions

import (
	"errors"
	"time"

	"golang.org/x/sys/windows"
)

func inspectProcess(pid int) (processIdentity, error) {
	h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, uint32(pid))
	if errors.Is(err, windows.ERROR_INVALID_PARAMETER) {
		return processIdentity{}, nil
	}
	if err != nil {
		return processIdentity{}, err
	}
	defer windows.CloseHandle(h)
	var created, exited, kernel, user windows.Filetime
	if err := windows.GetProcessTimes(h, &created, &exited, &kernel, &user); err != nil {
		return processIdentity{}, err
	}
	if exited != (windows.Filetime{}) {
		return processIdentity{}, nil
	}
	var path [windows.MAX_PATH]uint16
	n := uint32(len(path))
	var name string
	if windows.QueryFullProcessImageName(h, 0, &path[0], &n) == nil {
		name = windows.UTF16ToString(path[:n])
	}
	return processIdentity{start: time.Unix(0, created.Nanoseconds()), name: name}, nil
}
