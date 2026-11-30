package clipboardstore

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"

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
	if !info.IsDir() || info.Mode().Perm()&0077 != 0 {
		return clipboard.ErrInvalidInput
	}
	return nil
}

// MaterializeStream stages all validated files in a private sibling directory.
// Publication is a directory rename; an existing content identity is verified
// and reused, never truncated or overwritten. Legacy callers are unchanged.
func (b *BlobStore) MaterializeStream(ctx context.Context, members []clipboard.StreamMember, source io.Reader, minFree int64) ([]string, []string, int64, error) {
	fail := func(e error) ([]string, []string, int64, error) { return nil, nil, 0, e }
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
	if e := os.MkdirAll(root, 0700); e != nil {
		return fail(e)
	}
	if e := privateStreamDir(root); e != nil {
		return fail(e)
	}
	if e := diskspace.Require(root, total, minFree); e != nil {
		return fail(e)
	}
	stage, e := os.MkdirTemp(root, ".fabric-stage-")
	if e != nil {
		return fail(e)
	}
	defer os.RemoveAll(stage)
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
	if _, e = os.Lstat(target); errors.Is(e, os.ErrNotExist) {
		e = os.Rename(stage, target)
		if e != nil {
			if _, statErr := os.Lstat(target); statErr != nil {
				return fail(e)
			}
		}
	} else if e != nil {
		return fail(e)
	}
	// Existing identity might have been materialized by the old service.
	// Never replace another package, follow a symlink, or accept stale bytes.
	if e = privateStreamDir(target); e != nil {
		return fail(e)
	}
	entries, e := os.ReadDir(target)
	if e != nil {
		return fail(e)
	}
	if len(entries) != len(members) {
		return fail(clipboard.ErrInvalidInput)
	}
	paths := make([]string, 0, len(members))
	for i, v := range members {
		path := filepath.Join(target, v.Name)
		info, e := os.Lstat(path)
		if e != nil {
			return fail(e)
		}
		if !info.Mode().IsRegular() || info.Size() != v.Size || info.Mode().Perm()&0077 != 0 {
			return fail(clipboard.ErrInvalidInput)
		}
		f, e := os.Open(path)
		if e != nil {
			return fail(e)
		}
		actual, e := f.Stat()
		if e != nil || !os.SameFile(info, actual) {
			f.Close()
			return fail(clipboard.ErrInvalidInput)
		}
		h := blake3.New()
		n, e := io.CopyBuffer(h, io.LimitReader(streamReader{ctx, f}, v.Size+1), buf)
		e = errors.Join(e, f.Close())
		if e != nil {
			return fail(e)
		}
		if n != v.Size || hex.EncodeToString(h.Sum(nil)) != hashes[i] {
			return fail(clipboard.ErrInvalidInput)
		}
		paths = append(paths, path)
	}
	return paths, hashes, total, nil
}
