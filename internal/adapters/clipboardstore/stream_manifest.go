package clipboardstore

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"unicode/utf8"

	"github.com/zeebo/blake3"
)

// streamManifestBudget bounds the total verification work a caller is willing
// to spend. The caller initialises it (for example 64 MiB and 1024 files) and
// reuses it across manifest checks so repeated calls share one allowance.
type streamManifestBudget struct {
	Bytes int64
	Files int
}

// verifyStreamManifest checks that the immutable stream directory at target
// still contains exactly the members described by r and that their content and
// metadata still hash to r.ManifestSHA256.
//
// It returns "matching" when every invariant holds, "conflict" when the
// directory disagrees with the recorded owner record, and "deferred" when the
// check cannot be completed within budget or because the context was
// cancelled. The directory is treated as read-only: no entry is created,
// renamed, truncated or removed, and no path outside target is followed.
func verifyStreamManifest(ctx context.Context, target string, r streamOwnerRecord, budget *streamManifestBudget) string {
	const (
		matching = "matching"
		conflict = "conflict"
		deferred = "deferred"
	)

	if budget == nil {
		return deferred
	}

	// Validate the declared shape before reserving anything. A record with no
	// members (or a negative byte count) cannot describe a published stream.
	if r.Files <= 0 || r.Bytes < 0 || r.Bytes > maxLegacyStreamBytes {
		return conflict
	}
	if r.Files > budget.Files {
		return deferred
	}
	if r.Bytes+int64(r.Files) > budget.Bytes {
		return deferred
	}
	if ctx.Err() != nil {
		return deferred
	}

	// Reserve the declared footprint, including one sentinel byte per member
	// for growth detection, exactly once before any file is read.
	budget.Bytes -= r.Bytes + int64(r.Files)
	budget.Files -= r.Files

	statusFor := func(err error) string {
		if errors.Is(err, context.Canceled) ||
			errors.Is(err, context.DeadlineExceeded) ||
			ctx.Err() != nil {
			return deferred
		}
		return conflict
	}

	if err := privateStreamDir(target); err != nil {
		return statusFor(err)
	}
	dirLstat, err := os.Lstat(target)
	if err != nil {
		return statusFor(err)
	}
	if !streamPrivateObject(target, dirLstat, true) {
		return conflict
	}
	// Use a confined directory handle for member operations rather than
	// resolving arbitrary historical paths or a replaced parent.
	root, err := os.OpenRoot(target)
	if err != nil {
		return statusFor(err)
	}
	defer root.Close()
	dirFile, err := root.Open(".")
	if err != nil {
		return statusFor(err)
	}
	defer dirFile.Close()

	dirStat, err := dirFile.Stat()
	if err != nil {
		return statusFor(err)
	}
	if !sameManifestFile(dirLstat, dirStat) || !streamPrivateObject(target, dirStat, true) {
		return conflict
	}

	dirIdentity, err := streamDirectoryIdentity(dirFile)
	if err != nil {
		return statusFor(err)
	}
	if dirIdentity != r.DirectoryID {
		return conflict
	}

	// Read at most one entry beyond the declared count so an overfull
	// directory is detected without enumerating it.
	if err := ctx.Err(); err != nil {
		return deferred
	}
	entries, err := dirFile.ReadDir(r.Files + 1)
	if err != nil {
		if errors.Is(err, io.EOF) {
			// EOF here simply means fewer entries than the declared count;
			// the length check below turns that into a conflict.
		} else {
			return statusFor(err)
		}
	}
	if len(entries) != r.Files {
		return conflict
	}

	members := make([]streamOwnerMember, 0, r.Files)
	initial := make(map[string]os.FileInfo, r.Files)
	seen := make(map[string]struct{}, r.Files)
	remaining := r.Bytes
	var total int64
	buf := make([]byte, 128<<10)

	for _, entry := range entries {
		if ctx.Err() != nil {
			return deferred
		}

		name := entry.Name()
		if !utf8.ValidString(name) || !streamName(name) {
			return conflict
		}
		folded := strings.ToLower(name)
		if _, ok := seen[folded]; ok {
			return conflict
		}
		seen[folded] = struct{}{}

		before, err := root.Lstat(name)
		if err != nil {
			return statusFor(err)
		}
		if !streamPrivateObject(filepath.Join(target, name), before, false) {
			return conflict
		}

		size := before.Size()
		if size < 0 || size > remaining {
			return conflict
		}
		remaining -= size

		member, status := func() (streamOwnerMember, string) {
			f, err := root.Open(name)
			if err != nil {
				return streamOwnerMember{}, statusFor(err)
			}
			defer f.Close()

			opened, err := f.Stat()
			if err != nil {
				return streamOwnerMember{}, statusFor(err)
			}
			if !sameManifestFile(before, opened) || !streamPrivateObject(filepath.Join(target, name), opened, false) {
				return streamOwnerMember{}, conflict
			}

			// size+1 lets a file that grew during the read exceed the limit
			// and be rejected by the byte-count check below.
			hasher := blake3.New()
			src := io.LimitReader(streamReader{ctx: ctx, reader: f}, size+1)
			n, err := io.CopyBuffer(hasher, src, buf)
			if err != nil {
				return streamOwnerMember{}, statusFor(err)
			}
			if n != size {
				return streamOwnerMember{}, conflict
			}

			afterRead, err := f.Stat()
			if err != nil {
				return streamOwnerMember{}, statusFor(err)
			}
			if !sameManifestFile(opened, afterRead) {
				return streamOwnerMember{}, conflict
			}
			afterPath, err := root.Lstat(name)
			if err != nil {
				return streamOwnerMember{}, statusFor(err)
			}
			if !sameManifestFile(before, afterPath) {
				return streamOwnerMember{}, conflict
			}

			return streamOwnerMember{
				Name: name,
				Size: size,
				Hash: hex.EncodeToString(hasher.Sum(nil)),
			}, matching
		}()
		if status != matching {
			return status
		}

		initial[name] = before
		members = append(members, member)
		total += size
	}

	if total != r.Bytes {
		return conflict
	}
	if ctx.Err() != nil {
		return deferred
	}

	// Earlier members can change while later ones are read. Recheck the
	// observed metadata across the whole package before declaring a match.
	for _, member := range members {
		if ctx.Err() != nil {
			return deferred
		}
		info, err := root.Lstat(member.Name)
		if err != nil {
			return statusFor(err)
		}
		if !sameManifestFile(initial[member.Name], info) {
			return conflict
		}
	}

	// The directory must be observably unchanged after the walk, both through
	// the open descriptor and through the path used to reach it.
	dirStatAfter, err := dirFile.Stat()
	if err != nil {
		return statusFor(err)
	}
	if !os.SameFile(dirStat, dirStatAfter) ||
		!dirStatAfter.ModTime().Equal(dirStat.ModTime()) ||
		dirStatAfter.Mode() != dirStat.Mode() {
		return conflict
	}

	dirLstatAfter, err := os.Lstat(target)
	if err != nil {
		return statusFor(err)
	}
	if !os.SameFile(dirLstat, dirLstatAfter) ||
		!dirLstatAfter.ModTime().Equal(dirLstat.ModTime()) ||
		dirLstatAfter.Mode() != dirLstat.Mode() {
		return conflict
	}

	dirIdentityAfter, err := streamDirectoryIdentity(dirFile)
	if err != nil {
		return statusFor(err)
	}
	if dirIdentityAfter != dirIdentity {
		return conflict
	}

	sort.Slice(members, func(i, j int) bool { return members[i].Name < members[j].Name })

	manifest, err := json.Marshal(members)
	if err != nil {
		return conflict
	}
	sum := sha256.Sum256(manifest)
	if hex.EncodeToString(sum[:]) != r.ManifestSHA256 {
		return conflict
	}

	if ctx.Err() != nil {
		return deferred
	}
	return matching
}

// This is an observable metadata check, not an exclusion guarantee against
// a concurrent external writer that can restore timestamps.
func sameManifestFile(a, b os.FileInfo) bool {
	return os.SameFile(a, b) && a.Size() == b.Size() && a.Mode() == b.Mode() && a.ModTime().Equal(b.ModTime())
}
