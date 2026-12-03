package chatruntime

import (
	"context"
	"database/sql"
	"time"

	"github.com/madou1217/ai_home/internal/runtime/attachmentgc"
)

// RetryAttachmentCleanup processes one bounded batch of committed tickets.
// Filesystem failures remain recorded for future maintenance.
func (s *Store) RetryAttachmentCleanup(ctx context.Context) (attachmentgc.Stats, error) {
	var stats attachmentgc.Stats
	err := s.db.withTx(ctx, func(tx *sql.Tx) error {
		var err error
		stats, err = attachmentgc.Collect(ctx, tx)
		return err
	})
	return stats, err
}

func (s *Store) scheduleAttachmentCleanup() {
	ctx, cancel := context.WithCancel(context.Background())
	s.attachmentCleanupCancel = cancel
	s.attachmentCleanupWG.Add(1)
	go func() {
		defer s.attachmentCleanupWG.Done()
		timer := time.NewTimer(10 * time.Second)
		defer timer.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-timer.C:
				_, _ = s.RetryAttachmentCleanup(ctx)
				timer.Reset(5 * time.Minute)
			}
		}
	}()
}
