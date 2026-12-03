package chatruntime

import (
	"context"
	"path/filepath"
	"time"

	"github.com/madou1217/ai_home/internal/adapters/appstate"
	"github.com/madou1217/ai_home/internal/runtime/attachmentgc"
)

// AttachmentStorageInspection uses a separate read-only SQLite connection,
// so filesystem observation does not hold the runtime's serialized writer.
func (s *Service) AttachmentStorageInspection(ctx context.Context) (attachmentgc.Inspection, error) {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	db, err := appstate.OpenReadOnly(ctx, s.store.db.path)
	if err != nil {
		return attachmentgc.Inspection{}, err
	}
	defer db.Close()
	root := ""
	if filepath.IsAbs(s.opts.AIHomeDir) {
		root = filepath.Join(s.opts.AIHomeDir, "chat", "attachments")
	}
	return attachmentgc.Inspect(ctx, db, root)
}
