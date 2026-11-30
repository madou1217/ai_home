package clipboard

import (
	"context"
	"io"
	"strings"

	"github.com/google/uuid"
)

// StreamMember describes an exact-length file in an already authenticated
// package. Its bytes follow in the same order as the members.
type StreamMember struct {
	Name string
	Size int64
}

type streamMaterializer interface {
	MaterializeStream(context.Context, []StreamMember, io.Reader, int64) (paths, hashes []string, total int64, err error)
}

// IngestFileStream materializes a fully verified package without keeping the
// whole payload in memory. The materializer derives its own content hashes;
// no sender-supplied history identity is trusted.
func (s *Service) IngestFileStream(ctx context.Context, members []StreamMember, source io.Reader, sourceDevice string, minFree int64) (IngestResult, error) {
	if source == nil || len(members) == 0 || len(members) > 32 || strings.TrimSpace(sourceDevice) == "" {
		return IngestResult{}, ErrInvalidInput
	}
	m, ok := s.blobs.(streamMaterializer)
	if !ok {
		return IngestResult{}, ErrInvalidInput
	}
	paths, hashes, total, e := m.MaterializeStream(ctx, members, source, minFree)
	if e != nil {
		return IngestResult{}, e
	}
	if len(paths) != len(members) || len(hashes) != len(paths) || total <= 0 {
		return IngestResult{}, ErrInvalidInput
	}
	if e = ctx.Err(); e != nil {
		return IngestResult{}, e
	}
	now := s.clock().UnixMilli()
	sha := sha256Hex(FilePackageIdentity(paths, hashes, total))
	item := Item{ID: uuid.NewString(), SHA256: sha, Kind: KindFile, MIME: "text/uri-list", ByteSize: total, Preview: buildFilePreview(paths), Files: paths, FileHashes: hashes, SourceDevice: limitClipText(sourceDevice, 200), SourceApp: "aih-fabric", SyncedAtMs: now, CreatedAtMs: now, LastSeenAtMs: now, SeenCount: 1, Materialized: true}
	persisted, dedup, e := s.store.UpsertItem(ctx, item)
	if e != nil {
		return IngestResult{}, e
	}
	if e = s.store.ClearContentRequest(ctx, sha); e != nil {
		return IngestResult{}, e
	}
	s.notifyChanged()
	return IngestResult{Item: persisted, Deduplicated: dedup}, nil
}
