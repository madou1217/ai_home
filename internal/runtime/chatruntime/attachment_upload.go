package chatruntime

import (
	"context"
	"database/sql"
	"time"

	"github.com/madou1217/ai_home/internal/runtime/attachmentgc"
)

func (s *Store) reserveAttachmentUpload(ctx context.Context, b *attachmentgc.UploadBatch, sessionID string, paths []string) error {
	return s.db.withTx(ctx, func(tx *sql.Tx) error {
		if _, err := s.Sessions.requireTx(ctx, tx, sessionID); err != nil {
			return err
		}
		return b.Reserve(ctx, tx, paths)
	})
}

func (s *Store) abortAttachmentUpload(b *attachmentgc.UploadBatch) {
	// The durable reservation, not an in-memory list of files, owns rollback.
	b.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := s.db.withTx(ctx, func(tx *sql.Tx) error { return attachmentgc.MarkUploadAborted(ctx, tx, b.ID()) }); err == nil {
		_, _ = s.RetryAttachmentCleanup(ctx)
	}
}
