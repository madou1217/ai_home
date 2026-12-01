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
	"time"
	"unicode/utf8"

	"github.com/zeebo/blake3"
)

const streamManifestSweepBytes int64 = 64 << 20
const streamManifestSweepFiles = 1024
const streamManifestSliceBytes int64 = 8 << 20
const streamManifestMaxProgress = 4
const streamManifestProgressTTL = 30 * time.Minute

// Only used while holding the exclusive recovery lease. Progress is never
// persisted, never a deletion permit and never a cached successful verdict.
type streamManifestProgress struct {
	items map[string]*streamManifestPartial
}

type streamManifestStamp struct {
	info   os.FileInfo
	change string
}
type streamManifestPartial struct {
	record  streamOwnerRecord
	dir     streamManifestStamp
	files   []streamManifestStamp
	members []streamOwnerMember
	index   int
	offset  int64
	hash    *blake3.Hasher
	touched time.Time
}

func makeStreamStamp(info os.FileInfo) (streamManifestStamp, bool) {
	change, ok := streamManifestChange(info)
	return streamManifestStamp{info, change}, ok
}
func (s streamManifestStamp) matches(info os.FileInfo) bool {
	change, ok := streamManifestChange(info)
	return ok && s.change == change && sameManifestFile(s.info, info)
}

func (p *streamManifestProgress) prune(pending map[string]bool) {
	for digest, item := range p.items {
		if !pending[digest] || time.Since(item.touched) > streamManifestProgressTTL {
			delete(p.items, digest)
		}
	}
}
func (p *streamManifestProgress) forget(digest string) { delete(p.items, digest) }

// Large packages use bounded incremental reads. A filesystem without a
// usable change timestamp must defer rather than splice versions. This is
// protection against observable mutations, not an atomic snapshot of files
// writable by unrelated processes.
func (p *streamManifestProgress) verify(ctx context.Context, target string, r streamOwnerRecord, budget *streamManifestBudget) (status string) {
	if r.Files <= 0 || r.Bytes < 0 || r.Bytes > maxLegacyStreamBytes {
		p.forget(r.Digest)
		return "conflict"
	}
	if r.Files <= streamManifestSweepFiles && r.Bytes+int64(r.Files) <= streamManifestSweepBytes {
		p.forget(r.Digest)
		return verifyStreamManifest(ctx, target, r, budget)
	}
	if r.Files > streamManifestSweepFiles || r.Files > budget.Files || budget.Bytes <= 0 || ctx.Err() != nil {
		return "deferred"
	}
	defer func() {
		if status != "deferred" {
			p.forget(r.Digest)
		}
	}()
	fail := func(err error) string {
		if ctx.Err() != nil || errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			return "deferred"
		}
		return "conflict"
	}
	old := p.items[r.Digest]
	if old != nil && old.record != r {
		p.forget(r.Digest)
		return "conflict"
	}
	if old == nil && len(p.items) >= streamManifestMaxProgress {
		return "deferred"
	}
	budget.Files -= r.Files
	if err := privateStreamDir(target); err != nil {
		return fail(err)
	}
	before, err := os.Lstat(target)
	if err != nil {
		return fail(err)
	}
	stamp, ok := makeStreamStamp(before)
	if !ok {
		return "deferred"
	}
	root, err := os.OpenRoot(target)
	if err != nil {
		return fail(err)
	}
	defer root.Close()
	dir, err := root.Open(".")
	if err != nil {
		return fail(err)
	}
	defer dir.Close()
	opened, err := dir.Stat()
	if err != nil {
		return fail(err)
	}
	if !stamp.matches(opened) || !streamPrivateObject(target, opened, true) {
		return "conflict"
	}
	id, err := streamDirectoryIdentity(dir)
	if err != nil {
		return fail(err)
	}
	if id != r.DirectoryID {
		return "conflict"
	}
	entries, err := dir.ReadDir(r.Files + 1)
	if err != nil && !errors.Is(err, io.EOF) {
		return fail(err)
	}
	if len(entries) != r.Files {
		return "conflict"
	}
	sort.Slice(entries, func(i, j int) bool { return entries[i].Name() < entries[j].Name() })
	current := &streamManifestPartial{record: r, dir: stamp, files: make([]streamManifestStamp, 0, r.Files), members: make([]streamOwnerMember, 0, r.Files), touched: time.Now()}
	seen := make(map[string]bool, r.Files)
	var total int64
	for _, entry := range entries {
		if ctx.Err() != nil {
			return "deferred"
		}
		name := entry.Name()
		fold := strings.ToLower(name)
		if !utf8.ValidString(name) || !streamName(name) || seen[fold] {
			return "conflict"
		}
		seen[fold] = true
		info, err := root.Lstat(name)
		if err != nil {
			return fail(err)
		}
		if !streamPrivateObject(filepath.Join(target, name), info, false) || info.Size() < 0 || info.Size() > r.Bytes-total {
			return "conflict"
		}
		s, ok := makeStreamStamp(info)
		if !ok {
			return "deferred"
		}
		total += info.Size()
		current.files = append(current.files, s)
		current.members = append(current.members, streamOwnerMember{Name: name, Size: info.Size()})
	}
	if total != r.Bytes {
		return "conflict"
	}
	if old != nil {
		if !old.dir.matches(before) {
			return "conflict"
		}
		for i, m := range current.members {
			if old.members[i].Name != m.Name || !old.files[i].matches(current.files[i].info) {
				return "conflict"
			}
		}
		current = old
	} else {
		if p.items == nil {
			p.items = make(map[string]*streamManifestPartial)
		}
		p.items[r.Digest] = current
	}
	buf := make([]byte, 128<<10)
	for current.index < len(current.members) && budget.Bytes > 0 {
		if ctx.Err() != nil {
			return "deferred"
		}
		index := current.index
		member := &current.members[index]
		fileStamp := current.files[index]
		f, err := root.Open(member.Name)
		if err != nil {
			return fail(err)
		}
		status := func() string {
			defer f.Close()
			info, err := f.Stat()
			if err != nil {
				return fail(err)
			}
			if !fileStamp.matches(info) {
				return "conflict"
			}
			if _, err = f.Seek(current.offset, io.SeekStart); err != nil {
				return fail(err)
			}
			if current.hash == nil {
				current.hash = blake3.New()
			}
			// Each completed small read advances state only after metadata checks.
			// An interrupted slice cannot contaminate a previously verified prefix.
			for budget.Bytes > 0 {
				if ctx.Err() != nil {
					return "deferred"
				}
				remaining := member.Size - current.offset
				take := min(remaining+1, streamManifestSliceBytes, budget.Bytes)
				finish := take > remaining
				h := current.hash.Clone()
				budget.Bytes -= take
				n, err := io.CopyBuffer(h, io.LimitReader(streamReader{ctx: ctx, reader: f}, take), buf)
				if err != nil {
					return fail(err)
				}
				expected := take
				if finish {
					expected = remaining
				}
				if n != expected {
					return "conflict"
				}
				after, err := f.Stat()
				if err != nil {
					return fail(err)
				}
				pathInfo, err := root.Lstat(member.Name)
				if err != nil {
					return fail(err)
				}
				if !fileStamp.matches(after) || !fileStamp.matches(pathInfo) {
					return "conflict"
				}
				if ctx.Err() != nil {
					return "deferred"
				}
				current.hash = h
				current.offset += n
				current.touched = time.Now()
				if finish {
					member.Hash = hex.EncodeToString(h.Sum(nil))
					current.index++
					current.offset = 0
					current.hash = nil
					return "next"
				}
			}
			return "deferred"
		}()
		if status != "next" {
			return status
		}
	}
	if current.index != len(current.members) {
		return "deferred"
	}
	// Recheck ALL members, including previously hashed files, before a match.
	// No result survives a cancellation, changed record, or observed mutation.
	for i, m := range current.members {
		if ctx.Err() != nil {
			return "deferred"
		}
		info, err := root.Lstat(m.Name)
		if err != nil {
			return fail(err)
		}
		if !current.files[i].matches(info) {
			return "conflict"
		}
	}
	after, err := dir.Stat()
	if err != nil {
		return fail(err)
	}
	pathInfo, err := os.Lstat(target)
	if err != nil {
		return fail(err)
	}
	if !current.dir.matches(after) || !current.dir.matches(pathInfo) {
		return "conflict"
	}
	data, err := json.Marshal(current.members)
	if err != nil {
		return "conflict"
	}
	sum := sha256.Sum256(data)
	if ctx.Err() != nil {
		return "deferred"
	}
	if hex.EncodeToString(sum[:]) != r.ManifestSHA256 {
		return "conflict"
	}
	return "matching"
}
