//go:build darwin || linux

package remotefs

import (
	"context"
	"os"
	"syscall"

	"github.com/madou1217/ai_home/internal/adapters/remotefs/journal"
	p "github.com/madou1217/ai_home/internal/remoteconnector"
)

func setUnixTimes(f *os.File, t *p.FileTimes, before p.MountMetadata) (p.MountMetadata, bool, error) {
	var empty p.MountMetadata
	info, err := f.Stat()
	if err != nil {
		return empty, false, err
	}
	if mountMetadata(info) != before.Version() {
		return empty, false, stale()
	}
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !ok || (info.Mode().IsRegular() && stat.Nlink != 1) {
		return empty, false, p.NewProtocolError(p.CodePermissionDenied, "timestamp target is not exclusively linked")
	}
	a, m := resolveTimes(t, nativeTimePrecision)
	attempted, err := setDescriptorTimes(f, a, m)
	if err != nil {
		return empty, attempted, err
	}
	if err = f.Sync(); err != nil {
		return empty, true, err
	}
	info, err = f.Stat()
	if err != nil {
		return empty, true, err
	}
	stat, ok = info.Sys().(*syscall.Stat_t)
	md := mountAttributes(info)
	if !ok || (info.Mode().IsRegular() && stat.Nlink != 1) || !timesMatch(md, before, a, m) {
		return empty, true, errTimestampMismatch
	}
	return md, true, nil
}
func (m *Mutator) changeTimes(ctx context.Context, r p.MutationRequest, parent *os.Root, name string, parentCurrent func() bool) p.MutationResult {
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
	if ctx.Err() != nil {
		return reject(p.CodeRequestTimeout)
	}
	md, attempted, err := setUnixTimes(f, r.Times, *r.Expected)
	if err != nil {
		if attempted {
			return unknown()
		}
		return reject(rejectionCode(err))
	}
	current, err := parent.Lstat(name)
	if err != nil || mountMetadata(current) != md.Version() || !parentCurrent() {
		return unknown()
	}
	if r.Times.Access != nil && accessTimeNS(current) != md.AccessedNS {
		return unknown()
	}
	if err = f.Close(); err != nil {
		return unknown()
	}
	out := result(r, journal.Committed, "")
	out.Metadata = &md
	return out
}
