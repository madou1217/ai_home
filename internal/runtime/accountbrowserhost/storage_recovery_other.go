//go:build !darwin

package accountbrowserhost

// Non-darwin hosts keep the conservative behavior: a stale marker still
// requires explicit recovery until a platform-specific probe exists.
func profileHasLiveProcess(string) bool { return true }
