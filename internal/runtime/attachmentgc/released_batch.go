package attachmentgc

import (
	"context"
	"database/sql"
	"io"
	"os"
	"path/filepath"
	"strings"
)

// Only consider the captured parent of an explicitly released attachment.
// Never enumerate historical roots or remove a nonempty directory. The
// snapshot, not the directory's age or name alone, supplies identity evidence.
func removeEmptyReleasedBatch(ctx context.Context, refs []string, s snapshot) error {
	base := filepath.Base(s.Root)
	if (s.File == nil && s.Frames == nil) || !isUploadDirectory(base) || uploadReferenced(refs, s.Root) {
		return nil
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	before, err := os.Lstat(s.Root)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	if !before.IsDir() {
		return errChanged
	}
	root, err := os.OpenRoot(s.Root)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	defer root.Close()
	current, err := root.Stat(".")
	if err != nil {
		return err
	}
	if !os.SameFile(before, current) {
		return errChanged
	}
	id, err := identity(root, ".", current)
	if err != nil || id != s.RootID {
		return errChanged
	}
	f, err := root.Open(".")
	if err != nil {
		return err
	}
	entries, readErr := f.ReadDir(1)
	closeErr := f.Close()
	if len(entries) != 0 {
		return nil
	}
	if readErr != io.EOF {
		return readErr
	}
	if closeErr != nil {
		return closeErr
	}
	if err := root.Close(); err != nil {
		return err
	}
	final, err := os.Lstat(s.Root)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	if !final.IsDir() || !os.SameFile(current, final) {
		return errChanged
	}
	// Non-recursive remove refuses any newly populated directory.
	if err := removeEmptyDirectory(s.Root); err != nil && !os.IsNotExist(err) {
		return err
	}
	return nil
}

// Treat any reservation, even a blocked or foreign-host record, as a
// competing ownership claim. The upload collector alone decides its fate.
func hasUploadReservation(ctx context.Context, tx *sql.Tx, root string) (bool, error) {
	base := filepath.Base(root)
	if !isUploadDirectory(base) {
		return false, nil
	}
	var pending int
	err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM chat_runtime_attachment_uploads WHERE upload_id=?`, strings.TrimPrefix(base, uploadPrefix)).Scan(&pending)
	return pending != 0, err
}
