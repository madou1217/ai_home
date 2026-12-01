package clipboardstore

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"unicode/utf8"

	"github.com/madou1217/ai_home/application/clipboard"
	"github.com/zeebo/blake3"
)

const maxLegacyStreamBytes int64 = 4 << 30

type legacySource struct {
	name string
	size int64
	open func() (io.ReadCloser, error)
}

// PrepareLegacyFiles preserves the remote package identity for compatibility,
// but derives file hashes from the actual payload, not peer metadata.
func (b *BlobStore) PrepareLegacyFiles(ctx context.Context, sha string, files []clipboard.MaterializedFile) (clipboard.PreparedStream, error) {
	sources := make([]legacySource, 0, len(files))
	for _, file := range files {
		data := file.Data
		name := filepath.Base(strings.TrimSpace(strings.ReplaceAll(file.Name, "\\", "/")))
		if name == "" || name == "." || name == string(filepath.Separator) {
			name = "clipboard-file"
		}
		sources = append(sources, legacySource{name: name, size: int64(len(data)), open: func() (io.ReadCloser, error) { return io.NopCloser(bytes.NewReader(data)), nil }})
	}
	return b.prepareLegacyStream(ctx, sha, sources)
}

// PrepareLegacyArchive streams regular ZIP entries into a private stage.
// No entry can write directly into a previously published package.
func (b *BlobStore) PrepareLegacyArchive(ctx context.Context, sha, archivePath string) (clipboard.PreparedStream, error) {
	reader, err := zip.OpenReader(archivePath)
	if err != nil {
		return clipboard.PreparedStream{}, err
	}
	defer reader.Close()
	sources := make([]legacySource, 0, len(reader.File))
	for _, entry := range reader.File {
		if entry.FileInfo().IsDir() {
			continue
		}
		if !entry.Mode().IsRegular() {
			return clipboard.PreparedStream{}, clipboard.ErrInvalidInput
		}
		if entry.UncompressedSize64 > uint64(maxLegacyStreamBytes) {
			return clipboard.PreparedStream{}, clipboard.ErrItemTooLarge
		}
		name := filepath.Base(strings.TrimSpace(strings.ReplaceAll(entry.Name, "\\", "/")))
		if name == "" || name == "." || name == string(filepath.Separator) {
			continue
		}
		sources = append(sources, legacySource{name: name, size: int64(entry.UncompressedSize64), open: entry.Open})
	}
	return b.prepareLegacyStream(ctx, sha, sources)
}

func (b *BlobStore) prepareLegacyStream(ctx context.Context, sha string, sources []legacySource) (clipboard.PreparedStream, error) {
	var out clipboard.PreparedStream
	sha = strings.ToLower(strings.TrimSpace(sha))
	if !isValidSHA256Hex(sha) {
		return out, errInvalidBlobPath
	}
	if len(sources) == 0 {
		return out, clipboard.ErrEmptyContent
	}
	var total int64
	for _, src := range sources {
		if src.size < 0 || src.size > maxLegacyStreamBytes-total {
			return out, clipboard.ErrItemTooLarge
		}
		total += src.size
	}
	release, err := b.AcquireLegacyPublication(ctx)
	if err != nil {
		return out, err
	}
	root := filepath.Join(b.aiHomeDir, "clipboard", "materialized")
	stage, err := os.MkdirTemp(root, streamStageV2Prefix)
	if err != nil {
		release()
		return out, err
	}
	var once sync.Once
	moved := false
	cleanup := func() {
		once.Do(func() {
			if !moved {
				if e := os.RemoveAll(stage); e != nil {
					slog.Warn("clipboard_legacy_stage_cleanup_failed", "error", e)
				}
			}
			release()
		})
	}
	prepared := false
	defer func() {
		if !prepared {
			cleanup()
		}
	}()
	target := filepath.Join(root, sha)
	buf := make([]byte, 128<<10)
	used := make(map[string]bool, len(sources))
	members := make([]clipboard.StreamMember, 0, len(sources))
	hashes := make([]string, 0, len(sources))
	paths := make([]string, 0, len(sources))
	for _, src := range sources {
		if err := ctx.Err(); err != nil {
			return out, err
		}
		name, err := legacyUniqueName(src.name, used)
		if err != nil {
			return out, err
		}
		r, err := src.open()
		if err != nil {
			return out, err
		}
		hash, err := writeLegacyStage(ctx, filepath.Join(stage, name), r, src.size, buf)
		err = errors.Join(err, r.Close())
		if err != nil {
			return out, err
		}
		members = append(members, clipboard.StreamMember{Name: name, Size: src.size})
		hashes = append(hashes, hash)
		paths = append(paths, filepath.Join(target, name))
	}
	if err := ctx.Err(); err != nil {
		return out, err
	}
	prepared = true
	return clipboard.PreparedStream{Paths: paths, Hashes: hashes, Total: total,
		Publish: func(ctx context.Context) error {
			renamed, err := publishStream(ctx, root, stage, target, members, hashes, buf)
			moved = moved || renamed
			return err
		},
		Cleanup: cleanup,
		Committed: func() {
			if err := settleStreamIntent(root, sha); err != nil {
				slog.Warn("clipboard_legacy_intent_settle_failed", "error", err)
			}
		},
	}, nil
}

func writeLegacyStage(ctx context.Context, path string, src io.Reader, size int64, buf []byte) (string, error) {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return "", err
	}
	h := blake3.New()
	n, err := io.CopyBuffer(io.MultiWriter(f, h), io.LimitReader(streamReader{ctx, src}, size+1), buf)
	if err == nil && n != size {
		err = clipboard.ErrInvalidInput
	}
	if err == nil {
		err = f.Sync()
	}
	err = errors.Join(err, f.Close())
	if err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// Preserve the previous "-2" suffix convention, and also detect case
// collisions before publication on case-insensitive filesystems.
func legacyUniqueName(name string, used map[string]bool) (string, error) {
	if !utf8.ValidString(name) || !streamName(name) {
		return "", clipboard.ErrInvalidInput
	}
	base := name
	for n := 2; used[strings.ToLower(name)]; n++ {
		ext := filepath.Ext(base)
		name = fmt.Sprintf("%s-%d%s", strings.TrimSuffix(base, ext), n, ext)
		if !streamName(name) {
			return "", clipboard.ErrInvalidInput
		}
	}
	used[strings.ToLower(name)] = true
	return name, nil
}
