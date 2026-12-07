//go:build !windows

package autostart

import "context"

// IsWindowsService always returns false on non-Windows platforms.
func IsWindowsService() (bool, error) {
	return false, nil
}

// InstallWindowsSCMService is only supported on Windows.
func InstallWindowsSCMService(_ context.Context, options Options) (Status, error) {
	return Status{Label: options.Label}, ErrUnsupportedPlatform
}

// UninstallWindowsSCMService is only supported on Windows.
func UninstallWindowsSCMService(_ context.Context, _ Options) error {
	return ErrUnsupportedPlatform
}

// QueryWindowsSCMService is only supported on Windows.
func QueryWindowsSCMService(_ Options) (Status, bool, error) {
	return Status{}, false, ErrUnsupportedPlatform
}

// RunAsWindowsService is only supported on Windows.
func RunAsWindowsService(_ string, _ func(ctx context.Context) error) error {
	return ErrUnsupportedPlatform
}

func tryInstallWindowsSCM(_ context.Context, _ Options) (Status, bool, error) {
	return Status{}, false, ErrUnsupportedPlatform
}

func tryUninstallWindowsSCM(_ context.Context, _ Options) (bool, error) {
	return false, ErrUnsupportedPlatform
}

func tryQueryWindowsSCM(_ Options) (Status, bool, error) {
	return Status{}, false, ErrUnsupportedPlatform
}

func tryStartWindowsSCM(_ context.Context, _ Options) (bool, error) {
	return false, ErrUnsupportedPlatform
}

func tryStopWindowsSCM(_ context.Context, _ Options) (bool, error) {
	return false, ErrUnsupportedPlatform
}

func tryRestartWindowsSCM(_ context.Context, _ Options) (Status, bool, error) {
	return Status{}, false, ErrUnsupportedPlatform
}
