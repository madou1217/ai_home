package clipboardstore

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"github.com/madou1217/ai_home/application/clipboard"
	"github.com/madou1217/ai_home/internal/adapters/diskspace"
	"github.com/zeebo/blake3"
)

const streamFileLimit int64 = 1024 << 20

type streamReader struct {
	ctx    context.Context
	reader io.Reader
}

func (r streamReader) Read(p []byte) (int, error) {
	if e := r.ctx.Err(); e != nil {
		return 0, e
	}
	return r.reader.Read(p)
}
func streamName(name string) bool {
	if name == "" || name == "." || name == ".." || len(name) > 200 || strings.TrimSpace(name) != name || strings.HasSuffix(name, ".") || strings.ContainsAny(name, `/\:<>"|?*`) || clipboard.IsIgnoredClipboardFile(name) {
		return false
	}
	for _, r := range name {
		if r < 32 || r == 127 {
			return false
		}
	}
	base := strings.ToUpper(strings.Split(name, ".")[0])
	return base != "CON" && base != "PRN" && base != "AUX" && base != "NUL" && base != "CONIN$" && base != "CONOUT$" && !strings.HasPrefix(base, "COM") && !strings.HasPrefix(base, "LPT")
}
func privateStreamDir(path string) error {
	info, e := os.Lstat(path)
	if e != nil {
		return e
	}
	if !streamPrivateObject(path, info, true) {
		return clipboard.ErrInvalidInput
	}
	return nil
}

// PrepareStream stages all validated files in a private sibling directory
// without touching the shared materialized namespace. Publication is a later
// directory rename; an existing content identity is verified and reused, never
// truncated or overwritten. Cleanup only removes this stage.
func (b *BlobStore) PrepareStream(ctx context.Context, members []clipboard.StreamMember, source io.Reader, minFree int64) (clipboard.PreparedStream, error) {
	fail := func(e error) (clipboard.PreparedStream, error) { return clipboard.PreparedStream{}, e }
	if source == nil || len(members) == 0 || len(members) > 32 {
		return fail(clipboard.ErrInvalidInput)
	}
	used := map[string]bool{}
	var total int64
	for _, v := range members {
		key := strings.ToLower(v.Name)
		if !streamName(v.Name) || used[key] || v.Size < 0 || v.Size > streamFileLimit-total {
			return fail(clipboard.ErrInvalidInput)
		}
		used[key] = true
		total += v.Size
	}
	if total == 0 {
		return fail(clipboard.ErrEmptyContent)
	}
	root := filepath.Join(b.aiHomeDir, "clipboard", "materialized")
	if e := makePrivateStreamRoot(root); e != nil {
		return fail(e)
	}
	if e := privateStreamDir(root); e != nil {
		return fail(e)
	}
	if e := diskspace.Require(root, total, minFree); e != nil {
		return fail(e)
	}
	// The shared lease blocks recovery from removing this stage while it is
	// being written. It is held through Cleanup, including after the rename,
	// so a concurrent sweep cannot remove a live private stage.
	lease, e := acquireStageLease(ctx, root, false)
	if e != nil {
		return fail(e)
	}
	stage, e := os.MkdirTemp(root, streamStageV2Prefix)
	if e != nil {
		lease.release()
		return fail(e)
	}
	staged := false
	defer func() {
		if !staged {
			if e := os.RemoveAll(stage); e != nil {
				slog.Warn("clipboard_stream_stage_cleanup_failed", "error", e)
			}
			lease.release()
		}
	}()
	names, hashes := make([]string, 0, len(members)), make([]string, 0, len(members))
	buf := make([]byte, 128<<10)
	reader := streamReader{ctx, source}
	for _, v := range members {
		f, e := os.OpenFile(filepath.Join(stage, v.Name), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
		if e != nil {
			return fail(e)
		}
		h := blake3.New()
		written, e := io.CopyBuffer(io.MultiWriter(f, h), io.LimitReader(reader, v.Size), buf)
		if e == nil && written != v.Size {
			e = io.ErrUnexpectedEOF
		}
		if e == nil {
			e = f.Sync()
		}
		e = errors.Join(e, f.Close())
		if e != nil {
			return fail(e)
		}
		names = append(names, v.Name)
		hashes = append(hashes, hex.EncodeToString(h.Sum(nil)))
	}
	var extra [1]byte
	if n, e := reader.Read(extra[:]); n != 0 || e != io.EOF {
		return fail(clipboard.ErrInvalidInput)
	}
	if e = ctx.Err(); e != nil {
		return fail(e)
	}
	digest := sha256.Sum256(clipboard.FilePackageIdentity(names, hashes, total))
	target := filepath.Join(root, hex.EncodeToString(digest[:]))
	paths := make([]string, 0, len(members))
	for _, v := range members {
		paths = append(paths, filepath.Join(target, v.Name))
	}
	staged = true
	var cleanupOnce sync.Once
	moved := false
	cleanup := func() {
		cleanupOnce.Do(func() {
			// A successful rename releases the old name. Never remove a
			// directory that another preparer could subsequently create there.
			if !moved {
				if e := os.RemoveAll(stage); e != nil && !errors.Is(e, os.ErrNotExist) {
					slog.Warn("clipboard_stream_stage_cleanup_failed", "error", e)
				}
			}
			lease.release()
		})
	}
	return clipboard.PreparedStream{
		Paths: paths, Hashes: hashes, Total: total,
		Publish: func(ctx context.Context) error {
			renamed, err := publishStream(ctx, root, stage, target, members, hashes, buf)
			moved = moved || renamed
			return err
		},
		Cleanup: cleanup,
		Committed: func() {
			if e := settleStreamIntent(root, filepath.Base(target)); e != nil {
				slog.Warn("clipboard_stream_intent_settle_failed", "error", e)
			}
		},
	}, nil
}

// publishStream renames the stage onto its content identity, or verifies the
// already materialized package. It never truncates, replaces, or removes an
// existing shared directory.
func publishStream(ctx context.Context, root, stage, target string, members []clipboard.StreamMember, hashes []string, buf []byte) (bool, error) {
	if e := privateStreamDir(root); e != nil {
		return false, e
	}
	if e := ctx.Err(); e != nil {
		return false, e
	}
	restored, err := restoreStreamQuarantine(ctx, root, target, members, hashes, buf)
	if err != nil {
		return false, err
	}
	if restored {
		return false, nil
	}
	_, e := os.Lstat(target)
	switch {
	case errors.Is(e, os.ErrNotExist):
		if e = ctx.Err(); e != nil {
			return false, e
		}
		if e = markStreamIntent(root, target); e != nil {
			return false, e
		}
		ownerPath, stageID, err := recordStreamOwner(ctx, root, stage, target, members, hashes)
		if err != nil {
			return false, err
		}
		// Member files were synced during preparation. Persist their directory
		// entries and the root's intent/owner entries before publication.
		if e = syncStreamDirectory(stage); e != nil {
			return false, e
		}
		if e = syncStreamDirectory(root); e != nil {
			return false, e
		}
		if e = ctx.Err(); e != nil {
			discardStreamOwnerAttempt(ownerPath)
			return false, e
		}
		if e = renameStreamNoReplace(stage, target); e == nil {
			// Keep the creation record even if the subsequent history write
			// fails. Never attribute an existing target to this attempt.
			id, err := readStreamDirectoryID(target)
			if err != nil {
				return true, err
			}
			if id != stageID {
				return true, errStageRootUnsafe
			}
			return true, syncStreamDirectory(root)
		}
		discardStreamOwnerAttempt(ownerPath)
		if _, statErr := os.Lstat(target); statErr != nil {
			return false, e
		}
	case e != nil:
		return false, e
	}
	if err := verifyExistingStream(ctx, target, members, hashes, buf); err != nil {
		return false, err
	}
	// Also repair a prior rename whose post-rename sync failed.
	if err := syncStreamDirectory(target); err != nil {
		return false, err
	}
	return false, syncStreamDirectory(root)
}

func verifyExistingStream(ctx context.Context, target string, members []clipboard.StreamMember, hashes []string, buf []byte) error {
	// Existing identity might have been materialized by the old service.
	// Never replace another package, follow a symlink, or accept stale bytes.
	if e := privateStreamDir(target); e != nil {
		return e
	}
	count := 0
	if err := walkStreamDirectory(ctx, target, func(os.DirEntry) error {
		count++
		if count > len(members) {
			return clipboard.ErrInvalidInput
		}
		return nil
	}); err != nil {
		return err
	}
	if count != len(members) {
		return clipboard.ErrInvalidInput
	}
	for i, v := range members {
		path := filepath.Join(target, v.Name)
		info, e := os.Lstat(path)
		if e != nil {
			return e
		}
		if !streamPrivateObject(path, info, false) || info.Size() != v.Size {
			return clipboard.ErrInvalidInput
		}
		f, e := os.Open(path)
		if e != nil {
			return e
		}
		actual, e := f.Stat()
		if e != nil || !os.SameFile(info, actual) || !streamPrivateObject(path, actual, false) {
			f.Close()
			return clipboard.ErrInvalidInput
		}
		h := blake3.New()
		n, e := io.CopyBuffer(h, io.LimitReader(streamReader{ctx, f}, v.Size+1), buf)
		e = errors.Join(e, f.Close())
		if e != nil {
			return e
		}
		if n != v.Size || hex.EncodeToString(h.Sum(nil)) != hashes[i] {
			return clipboard.ErrInvalidInput
		}
	}
	return nil
}
