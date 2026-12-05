package networkidentity

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"

	wire "github.com/madou1217/ai_home/core/clipboarde2ee"
)

const segmentFormat = "aih-clipboard-history-segments/1"
const segmentByteLimit = 2 << 20
const segmentLineLimit = 8192
const segmentCountLimit = 2048
const segmentManifestLimit = 512 << 10

var ErrHistorySegments = errors.New("clipboard_history_segments_invalid")

// A deterministic streaming partition of the ORIGINAL bytes, including
// the archive header in segment 1. No rewriting, sorting or normalization.
// The production parser independently validates the whole concatenation.
type historySegmentSplitter struct {
	ctx       context.Context
	buf, line []byte
	lines     int64
	manifest  wire.HistorySegmentManifest
	emit      func(wire.HistorySegmentRecord, []byte) error
}

func newHistorySplitter(ctx context.Context, r wire.MetadataArchiveRecord, emit func(wire.HistorySegmentRecord, []byte) error) *historySegmentSplitter {
	return &historySegmentSplitter{ctx: ctx, manifest: wire.HistorySegmentManifest{Format: segmentFormat, Source: r}, emit: emit}
}
func (s *historySegmentSplitter) flush() error {
	if s.lines == 0 {
		return nil
	}
	if len(s.manifest.Segments) >= segmentCountLimit {
		return ErrHistorySegments
	}
	h := sha256.Sum256(s.buf)
	r := wire.HistorySegmentRecord{Ordinal: len(s.manifest.Segments) + 1, Bytes: int64(len(s.buf)), Lines: s.lines, Digest: hex.EncodeToString(h[:])}
	if s.emit != nil {
		if e := s.emit(r, s.buf); e != nil {
			return e
		}
	}
	s.manifest.Segments = append(s.manifest.Segments, r)
	s.buf = s.buf[:0]
	s.lines = 0
	return nil
}
func (s *historySegmentSplitter) Write(p []byte) (int, error) {
	original := len(p)
	for len(p) > 0 {
		if e := s.ctx.Err(); e != nil {
			return 0, e
		}
		n := bytes.IndexByte(p, '\n')
		if n < 0 {
			if len(p) > metadataLookupLineLimit-len(s.line) {
				return 0, ErrHistorySegments
			}
			s.line = append(s.line, p...)
			break
		}
		if n > metadataLookupLineLimit-len(s.line) {
			return 0, ErrHistorySegments
		}
		s.line = append(s.line, p[:n+1]...)
		if len(s.buf)+len(s.line) > segmentByteLimit || s.lines >= segmentLineLimit {
			if e := s.flush(); e != nil {
				return 0, e
			}
		}
		s.buf = append(s.buf, s.line...)
		s.line = s.line[:0]
		s.lines++
		p = p[n+1:]
	}
	return original, nil
}
func (s *historySegmentSplitter) finish() (wire.HistorySegmentManifest, error) {
	if len(s.line) != 0 {
		return wire.HistorySegmentManifest{}, ErrHistorySegments
	}
	if e := s.flush(); e != nil {
		return wire.HistorySegmentManifest{}, e
	}
	if e := validateSegmentManifest(s.manifest, s.manifest.Source); e != nil {
		return wire.HistorySegmentManifest{}, e
	}
	return s.manifest, nil
}
func validateSegmentManifest(m wire.HistorySegmentManifest, r wire.MetadataArchiveRecord) error {
	if !validArchiveRecord(r) || m.Format != segmentFormat || m.Source != r || len(m.Segments) == 0 || len(m.Segments) > segmentCountLimit {
		return ErrHistorySegments
	}
	var total, lines int64
	for i, x := range m.Segments {
		if x.Ordinal != i+1 || x.Bytes <= 0 || x.Bytes > segmentByteLimit || x.Lines <= 0 || x.Lines > segmentLineLimit || !wire.ValidBackupDigest(x.Digest) {
			return ErrHistorySegments
		}
		total += x.Bytes
		lines += x.Lines
	}
	want := int64(1)
	for _, n := range r.Counts {
		want += n
	}
	if total != r.Bytes || lines != want {
		return ErrHistorySegments
	}
	return nil
}
func segmentFilename(d *archiveDirectory, rev int64, ordinal int) string {
	return filepath.Join(d.path, fmt.Sprintf("metadata-%d-part-%06d.jsonl", rev, ordinal))
}
func segmentManifestFilename(d *archiveDirectory, rev int64) string {
	return filepath.Join(d.path, fmt.Sprintf("metadata-%d-segments.json", rev))
}
func encodeSegmentManifest(m wire.HistorySegmentManifest) ([]byte, error) {
	b, e := json.Marshal(m)
	if e != nil {
		return nil, e
	}
	if len(b)+1 > segmentManifestLimit {
		return nil, ErrHistorySegments
	}
	return append(b, '\n'), nil
}
func scanHistorySegments(ctx context.Context, d *archiveDirectory, r wire.MetadataArchiveRecord, binding string, i os.FileInfo, f *os.File, emit func(wire.HistorySegmentRecord, []byte) error) (wire.HistorySegmentManifest, error) {
	parser := &archiveLookupParser{ctx: ctx, binding: binding, record: r, key: archiveLookupKey{kind: 3}}
	split := newHistorySplitter(ctx, r, emit)
	if e := verifyArchiveHandle(ctx, d, r, i, f, io.MultiWriter(parser, split)); e != nil {
		return wire.HistorySegmentManifest{}, e
	}
	if _, e := parser.finish(); e != nil {
		return wire.HistorySegmentManifest{}, e
	}
	return split.finish()
}

// Every file is private, read through a validated handle, bounded before
// allocation, and checked again by identity/path. No arbitrary path from JSON.
func readSegmentMember(ctx context.Context, d *archiveDirectory, path string, limit int64) (data []byte, err error) {
	if e := ctx.Err(); e != nil {
		return nil, e
	}
	if filepath.Dir(path) != d.path {
		return nil, ErrHistorySegments
	}
	if e := d.validate(); e != nil {
		return nil, e
	}
	i, e := os.Lstat(path)
	if e != nil {
		return nil, e
	}
	if i.Size() <= 0 || i.Size() > limit {
		return nil, ErrHistorySegments
	}
	f, e := openPrivateMetadataRead(path, i)
	if e != nil {
		return nil, e
	}
	defer func() { err = errors.Join(err, f.Close()) }()
	b, e := io.ReadAll(io.LimitReader(f, limit+1))
	if e != nil {
		return nil, e
	}
	if int64(len(b)) != i.Size() || int64(len(b)) > limit {
		return nil, ErrHistorySegments
	}
	if e = validateBackupHandle(backupFile{path, i}, f); e != nil {
		return nil, e
	}
	if e = validateArchiveFileHandle(f); e != nil {
		return nil, e
	}
	current, e := os.Lstat(path)
	if e != nil || !sameBackupFile(i, current) {
		return nil, ErrHistorySegments
	}
	if e = d.validate(); e != nil {
		return nil, e
	}
	return b, ctx.Err()
}
func verifyHistorySegmentMembers(ctx context.Context, d *archiveDirectory, binding string, r wire.MetadataArchiveRecord, m wire.HistorySegmentManifest) error {
	return verifyHistorySegmentMembersWithParser(ctx, d, binding, r, m, &archiveLookupParser{ctx: ctx, binding: binding, record: r, key: archiveLookupKey{kind: 3}})
}
func verifyHistorySegmentMembersWithParser(ctx context.Context, d *archiveDirectory, binding string, r wire.MetadataArchiveRecord, m wire.HistorySegmentManifest, parser *archiveLookupParser) error {
	return verifyHistorySegmentMembersUsingReader(ctx, d, binding, r, m, parser, readSegmentMember)
}

type segmentMemberReader func(context.Context, *archiveDirectory, string, int64) ([]byte, error)

func verifyHistorySegmentMembersUsingReader(ctx context.Context, d *archiveDirectory, binding string, r wire.MetadataArchiveRecord, m wire.HistorySegmentManifest, parser *archiveLookupParser, read segmentMemberReader) error {

	if e := validateSegmentManifest(m, r); e != nil {
		return e
	}
	h := sha256.New()
	split := newHistorySplitter(ctx, r, nil)
	for _, part := range m.Segments {
		b, e := read(ctx, d, segmentFilename(d, r.Revision, part.Ordinal), part.Bytes)
		if e != nil {
			return e
		}
		sum := sha256.Sum256(b)
		if int64(len(b)) != part.Bytes || int64(bytes.Count(b, []byte{'\n'})) != part.Lines || b[len(b)-1] != '\n' || hex.EncodeToString(sum[:]) != part.Digest {
			return ErrHistorySegments
		}
		if _, e = io.MultiWriter(h, parser, split).Write(b); e != nil {
			return e
		}
	}
	if hex.EncodeToString(h.Sum(nil)) != r.Digest {
		return ErrHistorySegments
	}
	if _, e := parser.finish(); e != nil {
		return e
	}
	actual, e := split.finish()
	if e != nil {
		return e
	}
	a, e := encodeSegmentManifest(actual)
	if e != nil {
		return e
	}
	b, e := encodeSegmentManifest(m)
	if e != nil {
		return e
	}
	if !bytes.Equal(a, b) {
		return ErrHistorySegments
	}
	return d.validate()
}
func verifyHistorySegments(ctx context.Context, d *archiveDirectory, binding string, r wire.MetadataArchiveRecord) (wire.HistorySegmentManifest, error) {
	return verifyHistorySegmentsWithParser(ctx, d, binding, r, &archiveLookupParser{ctx: ctx, binding: binding, record: r, key: archiveLookupKey{kind: 3}})
}
func verifyHistorySegmentsWithParser(ctx context.Context, d *archiveDirectory, binding string, r wire.MetadataArchiveRecord, parser *archiveLookupParser) (wire.HistorySegmentManifest, error) {
	return verifyHistorySegmentsUsingReader(ctx, d, binding, r, parser, readSegmentMember)
}
func verifyHistorySegmentsUsingReader(ctx context.Context, d *archiveDirectory, binding string, r wire.MetadataArchiveRecord, parser *archiveLookupParser, read segmentMemberReader) (wire.HistorySegmentManifest, error) {

	path := segmentManifestFilename(d, r.Revision)
	raw, e := read(ctx, d, path, segmentManifestLimit)
	if e != nil {
		return wire.HistorySegmentManifest{}, e
	}
	var m wire.HistorySegmentManifest
	if json.Unmarshal(raw, &m) != nil {
		return wire.HistorySegmentManifest{}, ErrHistorySegments
	}
	canon, e := encodeSegmentManifest(m)
	if e != nil || !bytes.Equal(raw, canon) {
		return wire.HistorySegmentManifest{}, ErrHistorySegments
	}
	if e = verifyHistorySegmentMembersUsingReader(ctx, d, binding, r, m, parser, read); e != nil {
		return wire.HistorySegmentManifest{}, e
	}
	again, e := read(ctx, d, path, segmentManifestLimit)
	if e != nil || !bytes.Equal(raw, again) {
		return wire.HistorySegmentManifest{}, ErrHistorySegments
	}
	return m, nil
}
func independentSegmentDirs(a, b *archiveDirectory) error {
	for _, pair := range [][2]*archiveDirectory{{a, b}, {b, a}} {
		for path := pair[1].path; ; path = filepath.Dir(path) {
			i, e := os.Stat(path)
			if e != nil {
				return e
			}
			if os.SameFile(pair[0].info, i) {
				return ErrHistorySegments
			}
			if filepath.Dir(path) == path {
				break
			}
		}
	}
	return nil
}
func writeSegmentBytes(ctx context.Context, d *archiveDirectory, path string, b []byte) error {
	return writeArchiveFileAt(d, path, func(f *os.File) error {
		if e := ctx.Err(); e != nil {
			return e
		}
		n, e := f.Write(b)
		if e == nil && n != len(b) {
			return io.ErrShortWrite
		}
		return e
	})
}

// StageHistorySegments produces only an unregistered historical copy.
// Both source and destination are leased; all names preflighted before any
// creation. A failed or interrupted stage may leave untrusted partial files;
// never overwrite or delete them automatically. Manifest written last.
func StageHistorySegments(ctx context.Context, root, required, source, destination string, rev int64) (result wire.HistorySegmentManifest, err error) {
	err = withMetadataArchiveWitness(ctx, root, required, func(_ os.FileInfo, _ *os.File, w *witnessOwner) (e error) {
		r, e := findArchive(ctx, w, rev)
		if e != nil {
			return e
		}
		src, e := openArchiveDirectory(root, w.path, source)
		if e != nil {
			return e
		}
		defer func() { e = errors.Join(e, src.lease.Close()) }()
		dst, e := openArchiveDirectory(root, w.path, destination)
		if e != nil {
			return e
		}
		defer func() { e = errors.Join(e, dst.lease.Close()) }()
		if e = independentSegmentDirs(src, dst); e != nil {
			return e
		}
		path := src.filename(rev)
		i, e := os.Lstat(path)
		if e != nil {
			return e
		}
		f, e := openPrivateMetadataRead(path, i)
		if e != nil {
			return e
		}
		defer func() { e = errors.Join(e, f.Close()) }()
		plan, e := scanHistorySegments(ctx, src, r, w.binding, i, f, nil)
		if e != nil {
			return e
		}
		manifest, e := encodeSegmentManifest(plan)
		if e != nil {
			return e
		}
		paths := []string{segmentManifestFilename(dst, rev)}
		for _, part := range plan.Segments {
			paths = append(paths, segmentFilename(dst, rev, part.Ordinal))
		}
		if e = checkFenceDirectoryWritable(dst.path); e != nil {
			return e
		}
		for _, p := range paths {
			if _, e = os.Lstat(p); !errors.Is(e, os.ErrNotExist) {
				return ErrHistorySegments
			}
		}
		actual, e := scanHistorySegments(ctx, src, r, w.binding, i, f, func(part wire.HistorySegmentRecord, b []byte) error {
			if part.Ordinal > len(plan.Segments) || part != plan.Segments[part.Ordinal-1] {
				return ErrHistorySegments
			}
			return writeSegmentBytes(ctx, dst, segmentFilename(dst, rev, part.Ordinal), b)
		})
		if e != nil {
			return e
		}
		encoded, e := encodeSegmentManifest(actual)
		if e != nil || !bytes.Equal(manifest, encoded) {
			return ErrHistorySegments
		}
		if e = verifyHistorySegmentMembers(ctx, dst, w.binding, r, plan); e != nil {
			return e
		}
		if e = writeSegmentBytes(ctx, dst, segmentManifestFilename(dst, rev), manifest); e != nil {
			return e
		}
		result, e = verifyHistorySegments(ctx, dst, w.binding, r)
		return e
	})
	if err != nil {
		return wire.HistorySegmentManifest{}, err
	}
	return result, nil
}

// VerifyHistorySegments requires the independent original catalog, not the
// original archive file. A self-consistent forged manifest never suffices.
func VerifyHistorySegments(ctx context.Context, root, required, dir string, rev int64) (result wire.HistorySegmentManifest, err error) {
	err = withMetadataArchiveWitness(ctx, root, required, func(_ os.FileInfo, _ *os.File, w *witnessOwner) (e error) {
		r, e := findArchive(ctx, w, rev)
		if e != nil {
			return e
		}
		d, e := openArchiveDirectory(root, w.path, dir)
		if e != nil {
			return e
		}
		defer func() { e = errors.Join(e, d.lease.Close()) }()
		result, e = verifyHistorySegments(ctx, d, w.binding, r)
		return e
	})
	if err != nil {
		return wire.HistorySegmentManifest{}, err
	}
	return result, nil
}
