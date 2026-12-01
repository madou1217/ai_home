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

// PreparedStream holds a fully validated file package staged outside the shared
// content namespace. Publish moves it into place; Cleanup removes only the
// staging directory, never a published package. Committed settles the
// publication intent only after history commit succeeds, before Cleanup.
type PreparedStream struct {
	Paths     []string
	Hashes    []string
	Total     int64
	Publish   func(context.Context) error
	Cleanup   func()
	Committed func()
}

type streamPreparer interface {
	PrepareStream(context.Context, []StreamMember, io.Reader, int64) (PreparedStream, error)
}

// streamUpserter publishes a prepared package after the history write has
// succeeded, but before its transaction commits.
type streamUpserter interface {
	UpsertStreamItem(context.Context, Item, func(context.Context) error) (Item, bool, error)
}

// IngestFileStream stages a fully verified package without keeping the whole
// payload in memory, then publishes it under the history row write transaction.
// The preparer derives its own content hashes; no sender-supplied identity is
// trusted.
func (s *Service) IngestFileStream(ctx context.Context, members []StreamMember, source io.Reader, sourceDevice string, minFree int64) (IngestResult, error) {
	if source == nil || len(members) == 0 || len(members) > 32 || strings.TrimSpace(sourceDevice) == "" {
		return IngestResult{}, ErrInvalidInput
	}
	preparer, ok := s.blobs.(streamPreparer)
	if !ok {
		return IngestResult{}, ErrInvalidInput
	}
	upserter, ok := s.store.(streamUpserter)
	if !ok {
		return IngestResult{}, ErrInvalidInput
	}
	prepared, e := preparer.PrepareStream(ctx, members, source, minFree)
	if e != nil {
		return IngestResult{}, e
	}
	if prepared.Cleanup != nil {
		defer prepared.Cleanup()
	}
	if len(prepared.Paths) != len(members) || len(prepared.Hashes) != len(prepared.Paths) || prepared.Total <= 0 || prepared.Publish == nil || prepared.Cleanup == nil || prepared.Committed == nil {
		return IngestResult{}, ErrInvalidInput
	}
	if e = ctx.Err(); e != nil {
		return IngestResult{}, e
	}
	now := s.clock().UnixMilli()
	sha := sha256Hex(FilePackageIdentity(prepared.Paths, prepared.Hashes, prepared.Total))
	item := Item{ID: uuid.NewString(), SHA256: sha, Kind: KindFile, MIME: "text/uri-list", ByteSize: prepared.Total, Preview: buildFilePreview(prepared.Paths), Files: prepared.Paths, FileHashes: prepared.Hashes, SourceDevice: limitClipText(sourceDevice, 200), SourceApp: "aih-fabric", SyncedAtMs: now, CreatedAtMs: now, LastSeenAtMs: now, SeenCount: 1, Materialized: true}
	persisted, dedup, e := upserter.UpsertStreamItem(ctx, item, prepared.Publish)
	if e != nil {
		return IngestResult{}, e
	}
	prepared.Committed()
	if e = s.store.ClearContentRequest(ctx, sha); e != nil {
		return IngestResult{}, e
	}
	s.notifyChanged()
	return IngestResult{Item: persisted, Deduplicated: dedup}, nil
}
