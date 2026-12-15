//go:build !darwin

package remotedesktop

func moonlightRunningForStatus() bool { return isLocalMoonlightRunning() }
