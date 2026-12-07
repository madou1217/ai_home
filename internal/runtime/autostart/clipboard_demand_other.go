//go:build !darwin

package autostart

func setClipboardLaunchdDemand(string, bool) error { return ErrUnsupportedPlatform }
