//go:build windows

package clipboardstore

import (
	"fmt"
	"os"

	"golang.org/x/sys/windows"
)

// renameStreamNoReplace renames from to to. MoveFileEx with only WRITE_THROUGH does not overwrite an
// existing destination, so an existing publication target causes a failure.
func renameStreamNoReplace(from, to string) error {
	fromPtr, err := windows.UTF16PtrFromString(from)
	if err != nil {
		return fmt.Errorf("clipboardstore: encode rename source %q: %w", from, err)
	}
	toPtr, err := windows.UTF16PtrFromString(to)
	if err != nil {
		return fmt.Errorf("clipboardstore: encode rename target %q: %w", to, err)
	}
	if err := windows.MoveFileEx(fromPtr, toPtr, windows.MOVEFILE_WRITE_THROUGH); err != nil {
		return fmt.Errorf("clipboardstore: rename %q to %q without replacement: %w", from, to, err)
	}
	return nil
}

// streamDirectoryIdentity returns a stable identity for the directory open at
// file, derived from its volume serial number, file index and creation time.
func streamDirectoryIdentity(file *os.File) (string, error) {
	info, err := file.Stat()
	if err != nil {
		return "", fmt.Errorf("clipboardstore: stat stream directory: %w", err)
	}
	if !info.IsDir() {
		return "", fmt.Errorf("clipboardstore: stream directory identity requires a directory, got %s", info.Mode().Type())
	}
	var handleInfo windows.ByHandleFileInformation
	if err := windows.GetFileInformationByHandle(windows.Handle(file.Fd()), &handleInfo); err != nil {
		return "", fmt.Errorf("clipboardstore: read stream directory file information: %w", err)
	}
	if handleInfo.FileIndexHigh == 0 && handleInfo.FileIndexLow == 0 {
		return "", fmt.Errorf("clipboardstore: stream directory has zero file index")
	}
	index := uint64(handleInfo.FileIndexHigh)<<32 | uint64(handleInfo.FileIndexLow)
	return fmt.Sprintf("windows:%d:%d:%d", handleInfo.VolumeSerialNumber, index, handleInfo.CreationTime.Nanoseconds()), nil
}
