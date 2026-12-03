package attachmentgc

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/madou1217/ai_home/contracts/chatattachments"
)

const uploadPrefix = "aih-upload-"
const uploadLease = ".upload-lease"
const uploadGrace = 24 * time.Hour

var uploadIDPattern = regexp.MustCompile(`^[0-9a-f]{32}$`)

type uploadRecord struct {
	ID, Host, Session, Path, DirID, LeaseID string
	Names                                   []string
}

// UploadBatch holds the private directory lease until commit or abort.
// Never write payloads before Reserve has committed.
type UploadBatch struct {
	record   uploadRecord
	root     *os.Root
	lease    *os.File
	reserved bool
}

func ensureUploadSchema(ctx context.Context, tx *sql.Tx) error {
	_, err := tx.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS chat_runtime_attachment_uploads (
 upload_id TEXT PRIMARY KEY, host TEXT NOT NULL, session_id TEXT NOT NULL,
 record_json TEXT NOT NULL, state TEXT NOT NULL, next_attempt_at INTEGER NOT NULL,
 last_error TEXT NOT NULL DEFAULT '', attempts INTEGER NOT NULL DEFAULT 0
 );
 CREATE INDEX IF NOT EXISTS idx_chat_runtime_attachment_uploads_due
 ON chat_runtime_attachment_uploads(host,state,next_attempt_at);`)
	return err
}

// NewUploadBatch creates only an empty private directory and locked marker.
// The caller reserves it in SQLite before writing any attachment bytes.
func NewUploadBatch(rootDir, session string) (*UploadBatch, error) {
	real, err := filepath.EvalSymlinks(rootDir)
	if err != nil {
		return nil, err
	}
	if !filepath.IsAbs(real) {
		return nil, errChanged
	}
	var nonce [16]byte
	if _, err := rand.Read(nonce[:]); err != nil {
		return nil, err
	}
	id := hex.EncodeToString(nonce[:])
	host, err := os.Hostname()
	if err != nil || host == "" {
		return nil, errors.New("attachment upload host unavailable")
	}
	path := filepath.Join(real, uploadPrefix+id)
	if err := os.Mkdir(path, 0700); err != nil {
		return nil, err
	}
	b := &UploadBatch{record: uploadRecord{ID: id, Host: host, Session: session, Path: path}}
	ok := false
	defer func() {
		if !ok {
			b.Close()
		}
	}()
	b.root, err = os.OpenRoot(path)
	if err != nil {
		return nil, err
	}
	info, err := b.root.Stat(".")
	if err != nil {
		return nil, err
	}
	b.record.DirID, err = identity(b.root, ".", info)
	if err != nil {
		return nil, err
	}
	b.lease, err = b.root.OpenFile(uploadLease, os.O_CREATE|os.O_EXCL|os.O_RDWR, 0600)
	if err != nil {
		return nil, err
	}
	if err = lockUpload(b.lease); err != nil {
		return nil, err
	}
	info, err = b.lease.Stat()
	if err != nil {
		return nil, err
	}
	b.record.LeaseID, err = identity(b.root, uploadLease, info)
	if err != nil {
		return nil, err
	}
	ok = true
	return b, nil
}
func (b *UploadBatch) Path() string { return b.record.Path }
func (b *UploadBatch) ID() string   { return b.record.ID }

// Close never removes payloads: once a reservation may be durable, only the
// collector may remove files. Before reservation there can only be an empty
// directory and our marker; ambiguous commit errors are treated as reserved.
func (b *UploadBatch) Close() {
	if b == nil {
		return
	}
	if b.lease != nil {
		_ = b.lease.Close()
		b.lease = nil
	}
	if b.root != nil {
		if !b.reserved {
			_ = b.root.Remove(uploadLease)
		}
		_ = b.root.Close()
		b.root = nil
	}
	if !b.reserved {
		_ = os.Remove(b.record.Path)
	}
}

func (r uploadRecord) valid() bool {
	if !uploadIDPattern.MatchString(r.ID) || r.Host == "" || r.Session == "" || !cleanAbsolute(r.Path) || filepath.Base(r.Path) != uploadPrefix+r.ID || r.DirID == "" || r.LeaseID == "" || len(r.Names) == 0 || len(r.Names) > chatattachments.MaxFiles {
		return false
	}
	seen := map[string]bool{}
	for _, name := range r.Names {
		if !leaf(name) || name == uploadLease || name[0] == '.' || seen[strings.ToLower(name)] {
			return false
		}
		seen[strings.ToLower(name)] = true
	}
	return true
}
func (b *UploadBatch) Reserve(ctx context.Context, tx *sql.Tx, paths []string) error {
	if b == nil || b.reserved || b.lease == nil {
		return errChanged
	}
	b.record.Names = nil
	for _, path := range paths {
		if filepath.Dir(path) != b.record.Path {
			return errChanged
		}
		b.record.Names = append(b.record.Names, filepath.Base(path))
	}
	if !b.record.valid() {
		return errChanged
	}
	raw, err := json.Marshal(b.record)
	if err != nil {
		return err
	}
	// Never remove the directory directly after attempting the INSERT: a
	// transaction commit error might be ambiguous.
	b.reserved = true
	_, err = tx.ExecContext(ctx, `INSERT INTO chat_runtime_attachment_uploads
 (upload_id,host,session_id,record_json,state,next_attempt_at) VALUES(?,?,?,?,'pending',?)`,
		b.record.ID, b.record.Host, b.record.Session, string(raw), time.Now().Add(uploadGrace).UnixMilli())
	return err
}

// CompleteUpload is called inside the very same transaction that creates all
// attachment rows. Validate exact batch membership before dropping the intent.
func CompleteUpload(ctx context.Context, tx *sql.Tx, b *UploadBatch, session string, paths []string) error {
	if b == nil || !b.reserved || b.lease == nil || session != b.record.Session || len(paths) != len(b.record.Names) {
		return errChanged
	}
	// A rooted handle may still refer to a renamed directory; the published
	// pathname must also refer to that same directory and lease.
	dir, err := os.Lstat(b.record.Path)
	opened, openErr := b.root.Stat(".")
	if err != nil || openErr != nil || !dir.IsDir() || !os.SameFile(dir, opened) {
		return errChanged
	}
	leaseInfo, err := b.lease.Stat()
	currentLease, leaseErr := b.root.Lstat(uploadLease)
	if err != nil || leaseErr != nil || !currentLease.Mode().IsRegular() || !os.SameFile(leaseInfo, currentLease) {
		return errChanged
	}
	for i, p := range paths {
		if p != filepath.Join(b.record.Path, b.record.Names[i]) {
			return errChanged
		}
		info, err := b.root.Lstat(b.record.Names[i])
		if err != nil || !info.Mode().IsRegular() {
			return errChanged
		}
	}
	var raw string
	if err := tx.QueryRowContext(ctx, `SELECT record_json FROM chat_runtime_attachment_uploads WHERE upload_id=? AND host=? AND session_id=? AND state='pending'`, b.record.ID, b.record.Host, session).Scan(&raw); err != nil {
		return err
	}
	expected, err := json.Marshal(b.record)
	if err != nil {
		return err
	}
	if raw != string(expected) {
		return errChanged
	}
	result, err := tx.ExecContext(ctx, `DELETE FROM chat_runtime_attachment_uploads WHERE upload_id=? AND host=? AND state='pending'`, b.record.ID, b.record.Host)
	if err != nil {
		return err
	}
	n, err := result.RowsAffected()
	if err != nil || n != 1 {
		return fmt.Errorf("attachment upload completion not recorded")
	}
	return nil
}

// Committed is called only after the metadata transaction returns success.
// Removing the now-unneeded marker cannot affect committed payloads.
func (b *UploadBatch) Committed() {
	if b.lease != nil {
		_ = b.lease.Close()
		b.lease = nil
	}
	if b.root != nil {
		_ = b.root.Remove(uploadLease)
	}
}

func MarkUploadAborted(ctx context.Context, tx *sql.Tx, id string) error {
	host, err := os.Hostname()
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `UPDATE chat_runtime_attachment_uploads SET next_attempt_at=? WHERE upload_id=? AND host=? AND state='pending'`, time.Now().UnixMilli(), id, host)
	return err
}
