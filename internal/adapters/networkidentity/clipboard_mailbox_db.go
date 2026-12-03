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
func (s *Store) ClipboardMailboxDB(ctx context.Context) (result sqlitefile.TransactionDB, retErr error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || !s.manager {
		return nil, errors.New("clipboard mailbox requires the live installation owner")
	}
	if s.mailbox != nil {
		return s.mailbox, nil
	}
	w := s.db.runtime
	if w != nil {
		if err := w.acquire(ctx); err != nil {
			return nil, err
		}
		defer w.release()
		// Only the dormant composition may create/open a second database.
		if w.active {
			return nil, wire.ErrBackupRuntimeMailbox
		}
	}

	var count int
	if err := s.readers.QueryRowContext(ctx, "SELECT (SELECT count(*) FROM clipboard_peer_keys)+(SELECT count(*) FROM clipboard_key_stages)+(SELECT count(*) FROM clipboard_key_commits)").Scan(&count); err != nil {
		return nil, err
	}
	if count != 0 {
		return nil, errors.New("clipboard relay must not own device pair keys")
	}
	path := filepath.Join(s.root, "clipboard-mailbox.db")
	if w != nil {
		defer func() {
			if retErr != nil {
				w.poisoned = true
			}
		}()
	}
	f, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE|os.O_EXCL, 0600)
	created := err == nil
	if err != nil && !errors.Is(err, os.ErrExist) {
		return nil, err
	}
	var image *os.File
	if created {
		if w == nil {
			if err = f.Close(); err != nil {
				return nil, err
			}
		} else {
			image = f
		}
	} else if w != nil {
		image, err = openRuntimeIdentityImage(path)
		if err != nil {
			return nil, err
		}
	}
	keep := false
	// This descriptor is opened before SQLite; never close it before the
	// pool/connection cleanup below has completed.
	defer func() {
		if !keep && image != nil {
			retErr = errors.Join(retErr, image.Close())
		}
	}()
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
	if w != nil {
		q.Add("_pragma", "synchronous(FULL)")
	}
	u.RawQuery = q.Encode()
	d, err := sql.Open("sqlite", u.String())
	if err != nil {
		return nil, err
	}
	d.SetMaxOpenConns(1)
	defer func() {
		if !keep {
			retErr = errors.Join(retErr, d.Close())
		}
	}()
	writer := &identityWriter{pool: d, runtime: w}
	if w != nil {
		conn, e := d.Conn(ctx)
		if e != nil {
			return nil, e
		}
		if e = verifyDurableSQLite(ctx, conn); e != nil {
			if closeErr := conn.Close(); closeErr != nil {
				w.poisoned = true
			}
			return nil, e
		}
		// Use a distinct pinned mode=ro connection for List. The Query
		// interface cannot silently turn into a writable SQL entry point.
		defer func() {
			if !keep {
				retErr = errors.Join(retErr, conn.Close())
			}
		}()
		q.Set("mode", "ro")
		q.Del("_txlock")
		q.Del("_pragma")
		q.Add("_pragma", "busy_timeout(5000)")
		q.Add("_pragma", "query_only(ON)")
		u.RawQuery = q.Encode()
		readPool, e := sql.Open("sqlite", u.String())
		if e != nil {
			return nil, e
		}
		readPool.SetMaxOpenConns(1)
		defer func() {
			if !keep {
				retErr = errors.Join(retErr, readPool.Close())
			}
		}()
		readConn, e := readPool.Conn(ctx)
		if e != nil {
			return nil, e
		}
		defer func() {
			if !keep {
				retErr = errors.Join(retErr, readConn.Close())
			}
		}()
		var queryOnly int
		if e = readConn.QueryRowContext(ctx, "PRAGMA query_only").Scan(&queryOnly); e != nil || queryOnly != 1 {
			return nil, wire.ErrBackupWitnessRunning
		}
		writer.conn = conn
		writer.readPool = readPool
		writer.readConn = readConn
		w.mailboxConn = conn
		w.mailboxImage = image
	} else if err = d.PingContext(ctx); err != nil {
		return nil, err
	}
	s.mailbox = writer
	keep = true
	return writer, nil
}
