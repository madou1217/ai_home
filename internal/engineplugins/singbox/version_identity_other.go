//go:build !linux && !darwin

package singbox

func versionFingerprint(string, []string) string { return "" }
