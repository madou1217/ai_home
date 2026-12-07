package serveridentity

import (
	"context"
	"errors"
	"os"
	"strconv"

	"golang.org/x/sys/windows"
)

func processStartID(_ context.Context, pid int) (string, error) {
	handle := windows.CurrentProcess()
	if pid != os.Getpid() {
		h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, uint32(pid))
		if err != nil {
			return "", err
		}
		defer windows.CloseHandle(h)
		handle = h
	}
	var created, exited, kernel, user windows.Filetime
	if err := windows.GetProcessTimes(handle, &created, &exited, &kernel, &user); err != nil {
		return "", err
	}
	if exited.LowDateTime != 0 || exited.HighDateTime != 0 {
		return "", errors.New("daemon process has exited")
	}
	return "windows:" + strconv.FormatInt(created.Nanoseconds()/1_000_000, 10), nil
}
