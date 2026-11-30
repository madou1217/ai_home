//go:build darwin || linux

package remotefs

import (
	"os"
	"syscall"

	"github.com/madou1217/ai_home/internal/adapters/remotefs/journal"
	p "github.com/madou1217/ai_home/internal/remoteconnector"
)

func (m *Mutator) chmod(r p.MutationRequest, parent *os.Root, name string, parentCurrent func() bool) p.MutationResult {
	reject := func(code string) p.MutationResult { return result(r, journal.Rejected, code) }
	unknown := func() p.MutationResult { return result(r, journal.Ambiguous, p.CodeMutationUnresolved) }
	before, err := parent.Lstat(name)
	if err != nil {
		return reject(rejectionCode(err))
	}
	if mountMetadata(before) != *r.Expected || (!before.IsDir() && !before.Mode().IsRegular()) {
		return reject(p.CodeVersionConflict)
	}
	flags := os.O_RDONLY | syscall.O_NOFOLLOW | syscall.O_NONBLOCK
	if before.IsDir() {
		flags |= syscall.O_DIRECTORY
	}
	f, err := parent.OpenFile(name, flags, 0)
	if err != nil {
		return reject(rejectionCode(err))
	}
	defer f.Close()
	actual, err := f.Stat()
	if err != nil || !os.SameFile(before, actual) || mountMetadata(actual) != *r.Expected || !parentCurrent() {
		return reject(p.CodeVersionConflict)
	}
	stat, ok := actual.Sys().(*syscall.Stat_t)
	if !ok || (actual.Mode().IsRegular() && stat.Nlink != 1) {
		return reject(p.CodePermissionDenied)
	}
	if err = f.Chmod(os.FileMode(r.Mode)); err != nil {
		return unknown()
	}
	if err = f.Sync(); err != nil {
		return unknown()
	}
	after, err := f.Stat()
	if err != nil || uint32(after.Mode().Perm()) != r.Mode || after.Size() != actual.Size() || !after.ModTime().Equal(actual.ModTime()) {
		return unknown()
	}
	current, err := parent.Lstat(name)
	if err != nil || !os.SameFile(after, current) || mountMetadata(after) != mountMetadata(current) || !parentCurrent() {
		return unknown()
	}
	stat, ok = after.Sys().(*syscall.Stat_t)
	if !ok || (after.Mode().IsRegular() && stat.Nlink != 1) {
		return unknown()
	}
	if err = f.Close(); err != nil {
		return unknown()
	}
	out := result(r, journal.Committed, "")
	md := mountAttributes(after)
	out.Metadata = &md
	return out
}
