//go:build !windows

package remotedesktop

func inspectCaptureSession() *CaptureSessionInfo { return nil }
