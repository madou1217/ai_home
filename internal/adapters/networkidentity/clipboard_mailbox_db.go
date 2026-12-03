package networkidentity

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"

	wire "github.com/madou1217/ai_home/core/clipboarde2ee"
	"github.com/madou1217/ai_home/internal/adapters/sqlitefile"
)

// ClipboardMailboxDB opens an opaque, separate SQLite database under this
// store's already-exclusive installation lease. Only the Store owns Close.
// The foreground relay composition must not also own device pair keys.
func (s *Store) ClipboardMailboxDB(ctx context.Context) (*sql.DB, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.db.runtime != nil {
		return nil, wire.ErrBackupRuntimeMailbox
	}
	if s.closed || !s.manager {
		return nil, errors.New("clipboard mailbox requires the live installation owner")
	}
	if s.mailbox != nil {
		return s.mailbox, nil
	}
	var count int
	if err := s.readers.QueryRowContext(ctx, "SELECT (SELECT count(*) FROM clipboard_peer_keys)+(SELECT count(*) FROM clipboard_key_stages)+(SELECT count(*) FROM clipboard_key_commits)").Scan(&count); err != nil {
		return nil, err
	}
	if count != 0 {
		return nil, errors.New("clipboard relay must not own device pair keys")
	}
	path := filepath.Join(s.root, "clipboard-mailbox.db")
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err == nil {
		if err = f.Close(); err != nil {
			return nil, err
		}
	} else if !errors.Is(err, os.ErrExist) {
		return nil, err
	}
	if err = ValidatePrivateStorageObject(path, false); err != nil {
		return nil, err
	}
	for _, suffix := range []string{"-journal", "-wal", "-shm"} {
		if _, e := os.Lstat(path + suffix); e == nil {
			if e = ValidatePrivateStorageObject(path+suffix, false); e != nil {
				return nil, e
			}
		} else if !errors.Is(e, os.ErrNotExist) {
			return nil, e
		}
	}
	u := sqlitefile.URL(path)
	q := u.Query()
	q.Set("mode", "rw")
	q.Set("_txlock", "immediate")
	q.Add("_pragma", "busy_timeout(5000)")
	u.RawQuery = q.Encode()
	d, err := sql.Open("sqlite", u.String())
	if err != nil {
		return nil, err
	}
	d.SetMaxOpenConns(1)
	if err = d.PingContext(ctx); err != nil {
		d.Close()
		return nil, err
	}
	s.mailbox = d
	return d, nil
}
