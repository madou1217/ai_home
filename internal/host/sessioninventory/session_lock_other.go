//go:build !darwin

package sessioninventory

// Linux flock locks are independent of fcntl record locks.
func sessionLockUnused(string) bool { return false }
