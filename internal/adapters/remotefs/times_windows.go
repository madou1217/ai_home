//go:build windows

package remotefs

import (
	"context"
	"os"

	"github.com/madou1217/ai_home/internal/adapters/remotefs/journal"
	p "github.com/madou1217/ai_home/internal/remoteconnector"
	"golang.org/x/sys/windows"
)

func setWinTimes(f *os.File, t *p.FileTimes, before p.MountMetadata) (p.MountMetadata, bool, error) {
	var empty p.MountMetadata
	current, links, err := winMeta(f)
	if err != nil {
		return empty, false, err
	}
	if links != 1 || current != before.Version() {
		return empty, false, stale()
	}
	a, m := resolveTimes(t, 100)
	toFiletime := func(ns *int64) *windows.Filetime {
		if ns == nil {
			return nil
		}
		ticks := uint64(*ns)/100 + 116444736000000000
		return &windows.Filetime{LowDateTime: uint32(ticks), HighDateTime: uint32(ticks >> 32)}
	}
	if err = windows.SetFileTime(windows.Handle(f.Fd()), nil, toFiletime(a), toFiletime(m)); err != nil {
		return empty, true, err
	}
	if err = f.Sync(); err != nil {
		return empty, true, err
	}
	md, links, err := winMeta(f)
	if err != nil || links != 1 {
		return empty, true, errTimestampMismatch
	}
	md, err = winMountAttributes(f, md)
	if err != nil || !winSameACL(md, before) || !timesMatch(md, before, a, m) {
		return empty, true, errTimestampMismatch
	}
	return md, true, nil
}
func (m *Mutator) changeWinTimes(ctx context.Context, r p.MutationRequest, parent *winParents, name string) p.MutationResult {
	reject := func(code string) p.MutationResult { return result(r, journal.Rejected, code) }
	unknown := func() p.MutationResult { return result(r, journal.Ambiguous, p.CodeMutationUnresolved) }
	options := uint32(windows.FILE_NON_DIRECTORY_FILE | windows.FILE_WRITE_THROUGH)
	if r.Expected.Kind == "directory" {
		options = windows.FILE_DIRECTORY_FILE | windows.FILE_WRITE_THROUGH
	}
	f, err := winOpenAt(parent.parent, name, windows.FILE_GENERIC_READ|windows.FILE_GENERIC_WRITE, windows.FILE_SHARE_READ, windows.FILE_OPEN, options)
	if err != nil {
		return reject(rejectionCode(err))
	}
	defer f.Close()
	md, links, err := winMeta(f)
	if err != nil || links != 1 || md != *r.Expected {
		return reject(p.CodeVersionConflict)
	}
	// Refuse unsupported durability before changing anything.
	if err = f.Sync(); err != nil {
		return reject(p.CodePermissionDenied)
	}
	if ctx.Err() != nil || !m.rootValid() {
		return reject(p.CodeRequestTimeout)
	}
	md, attempted, err := setWinTimes(f, r.Times, md)
	if err != nil {
		if attempted {
			return unknown()
		}
		return reject(rejectionCode(err))
	}
	if err = f.Close(); err != nil {
		return unknown()
	}
	f2, err := winOpenAt(parent.parent, name, winAttrAccess, winShareAll, windows.FILE_OPEN, options)
	if err != nil {
		return unknown()
	}
	defer f2.Close()
	fresh, links, err := winMeta(f2)
	if err != nil || links != 1 || !winSameContent(fresh, md) || !m.rootValid() {
		return unknown()
	}
	fresh, err = winMountAttributes(f2, fresh)
	if err != nil || (r.Times.Access != nil && (!fresh.AccessTimeKnown || fresh.AccessedNS != md.AccessedNS)) {
		return unknown()
	}
	out := result(r, journal.Committed, "")
	out.Metadata = &fresh
	return out
}
