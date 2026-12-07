//go:build darwin || linux

package remotefs

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path"
	"syscall"

	"github.com/madou1217/ai_home/internal/adapters/remotefs/journal"
	p "github.com/madou1217/ai_home/internal/remoteconnector"
)

// replace is an experimental two-step atomic save. The kernel exchange
// preserves both objects until post-swap verification. On uncertain identity
// or durability, retain both names if still present and block admission.
// It is not a compare-and-swap primitive against independent local processes.
func (m *Mutator) replace(ctx context.Context, r p.MutationRequest, srcRoot *os.Root, srcName string, srcDir, source *os.File, sourceCurrent func() bool, dstRoot *os.Root, dstName string, destCurrent func() bool) p.MutationResult {
	reject := func(code string) p.MutationResult { return result(r, journal.Rejected, code) }
	ambiguous := func() p.MutationResult { return result(r, journal.Ambiguous, p.CodeMutationUnresolved) }
	old, err := dstRoot.Lstat(dstName)
	if err != nil {
		return reject(rejectionCode(err))
	}
	if !old.Mode().IsRegular() || mountMetadata(old) != *r.DestinationExpected {
		return reject(p.CodeVersionConflict)
	}
	oldFD, err := dstRoot.OpenFile(dstName, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return reject(rejectionCode(err))
	}
	defer oldFD.Close()
	oldInfo, err := oldFD.Stat()
	if err != nil || !os.SameFile(old, oldInfo) || mountMetadata(oldInfo) != *r.DestinationExpected {
		return reject(p.CodeVersionConflict)
	}
	srcInfo, err := source.Stat()
	if err != nil {
		return reject(rejectionCode(err))
	}
	single := func(i os.FileInfo) bool { s, ok := i.Sys().(*syscall.Stat_t); return ok && s.Nlink == 1 }
	if os.SameFile(old, srcInfo) || !single(oldInfo) || !single(srcInfo) {
		return reject(p.CodePermissionDenied)
	}
	dstDir, err := dstRoot.Open(".")
	if err != nil {
		return reject(rejectionCode(err))
	}
	defer dstDir.Close()
	qDir, err := m.reserveQuarantine(ctx, r.ID, oldInfo)
	if err != nil {
		return reject(rejectionCode(err))
	}
	defer qDir.Close()
	if err = source.Sync(); err != nil {
		return reject(p.CodeInternal)
	}
	current, err := dstRoot.Lstat(dstName)
	if err != nil || mountMetadata(current) != *r.DestinationExpected || !sourceCurrent() || !destCurrent() {
		return reject(p.CodeVersionConflict)
	}
	if err = renameExchange(int(srcDir.Fd()), srcName, int(dstDir.Fd()), dstName); err != nil {
		return ambiguous()
	}
	if err = errors.Join(srcDir.Sync(), dstDir.Sync()); err != nil {
		return ambiguous()
	}
	// ctime may change during rename. Identity, kind, mode, size and mtime
	// must match the pre-swap objects; displaced content is retained on mismatch.
	matches := func(root *os.Root, name string, original os.FileInfo) bool {
		got, err := root.Lstat(name)
		return err == nil && os.SameFile(got, original) && metadata(got) == metadata(original) && single(got)
	}
	if !matches(srcRoot, srcName, oldInfo) || !matches(dstRoot, dstName, srcInfo) || !m.rootValid() || !destCurrent() {
		return ambiguous()
	}
	if now, err := m.root.Stat(path.Dir(r.Path)); err != nil || fileIdentity(now) != r.ParentIdentity {
		return ambiguous()
	}
	// Do not unlink a pathname in the shared namespace: a local process
	// could substitute it after verification. Quarantine the actual object
	// under the operation UUID, then compare its identity. Even a racing
	// replacement is retained for manual inspection rather than destroyed.
	if err = m.holdQuarantine(r.ID, srcDir, srcName, qDir, oldInfo); err != nil {
		return ambiguous()
	}
	if _, err = srcRoot.Lstat(srcName); !errors.Is(err, fs.ErrNotExist) {
		return ambiguous()
	}
	if !matches(dstRoot, dstName, srcInfo) || !destCurrent() {
		return ambiguous()
	}
	newInfo, err := dstRoot.Lstat(dstName)
	if err != nil {
		return ambiguous()
	}
	md := mountMetadata(newInfo)
	out := result(r, journal.Committed, "")
	out.Metadata = &md
	return out
}
