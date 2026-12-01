//go:build darwin

package remotefs

// Darwin retains the existing pinned APFS authority and volume checks.
type writeMountGuard struct{}

func newWriteMountGuard(root, state string) (writeMountGuard, error) { return writeMountGuard{}, nil }
func (writeMountGuard) valid() bool                                  { return true }
func (writeMountGuard) features() []string                           { return nil }
