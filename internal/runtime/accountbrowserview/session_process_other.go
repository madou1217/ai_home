//go:build !darwin

package accountbrowserview

// The live browser only runs on macOS today. Other hosts have no owned
// process to inspect, so deletion proceeds once the stream has stopped.
func sessionProfileInUse([]string) bool { return false }
