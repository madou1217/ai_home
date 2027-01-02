//go:build !darwin

package mackeychain

func acquireKeychainLock(string) func() {
	return func() {}
}
