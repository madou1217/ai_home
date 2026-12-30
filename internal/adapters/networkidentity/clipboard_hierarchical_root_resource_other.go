//go:build !darwin && !linux

package networkidentity

// Until the platform resource/dirfd contract exists, a candidate cannot obtain
// an apparent resource certificate by running through an unchecked fallback.
func checkHierarchicalRootResident(int64) error { return ErrClipboardHierarchicalLimit }
