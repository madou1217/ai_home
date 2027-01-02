package collaboration

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	_ "github.com/madou1217/ai_home/internal/adapters/sqlitemutex"
	_ "modernc.org/sqlite"
)

const dbName = "collaboration.db"

const schema = `
CREATE TABLE members (
 id TEXT PRIMARY KEY, name TEXT NOT NULL UNIQUE,
 harness TEXT NOT NULL, session TEXT NOT NULL, token_hash TEXT NOT NULL
);
CREATE TABLE messages (
 seq INTEGER PRIMARY KEY AUTOINCREMENT,
 id TEXT NOT NULL UNIQUE, sender TEXT NOT NULL REFERENCES members(id),
 recipient TEXT NOT NULL REFERENCES members(id),
 request_id TEXT NOT NULL, body TEXT NOT NULL,
 reply_to TEXT REFERENCES messages(id),
 created_at TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%fZ','now')),
 acknowledged_at TEXT,
 UNIQUE(sender,request_id)
);
CREATE INDEX inbox_idx ON messages(recipient,acknowledged_at,seq);
` + nativeSchema + `
PRAGMA user_version=2;
`

type Store struct {
	db   *sql.DB
	tx   *sql.Tx
	room string
}

// checkPlatform permits macOS, Linux, and Windows runtimes. POSIX private mode
// bits (0700/0600) are enforced on Unix; Windows relies on user-profile NTFS ACLs.
func checkPlatform() error {
	switch runtime.GOOS {
	case "darwin", "linux", "windows":
		return nil
	default:
		return errors.New("local collaboration mailbox requires macOS, Linux, or Windows")
	}
}

func enforcePrivatePerm(mode os.FileMode) bool {
	if runtime.GOOS == "windows" {
		return true
	}
	return mode.Perm()&0077 == 0
}

// Init creates a new private room, never overwrites an existing database.
func Init(ctx context.Context, room string) error {
	if err := checkPlatform(); err != nil {
		return err
	}
	room, err := filepath.Abs(room)
	if err != nil {
		return err
	}
	if err = os.Mkdir(room, 0700); err != nil {
		return err
	}
	f, err := os.OpenFile(filepath.Join(room, dbName), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	if err = f.Close(); err != nil {
		return err
	}
	s, err := open(ctx, room, initStore)
	if err != nil {
		return err
	}
	defer s.Close()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err = tx.ExecContext(ctx, schema); err != nil {
		return err
	}
	return tx.Commit()
}

type storeMode int

const (
	initStore storeMode = iota
	readWriteStore
	readOnlyStore
)

func Open(ctx context.Context, room string) (*Store, error) { return open(ctx, room, readWriteStore) }
func open(ctx context.Context, room string, mode storeMode) (*Store, error) {
	if err := checkPlatform(); err != nil {
		return nil, err
	}
	room, err := filepath.Abs(room)
	if err != nil {
		return nil, err
	}
	info, err := os.Lstat(room)
	if err != nil {
		return nil, err
	}
	if !info.IsDir() || !enforcePrivatePerm(info.Mode()) {
		return nil, errors.New("room must be a private directory (0700)")
	}
	path := filepath.Join(room, dbName)
	info, err = os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() || !enforcePrivatePerm(info.Mode()) {
		return nil, errors.New("room database must be a private regular file")
	}
	uriPath := filepath.ToSlash(path)
	if !strings.HasPrefix(uriPath, "/") {
		uriPath = "/" + uriPath
	}
	u := url.URL{Scheme: "file", Path: uriPath}
	params := u.Query()
	if mode == readOnlyStore {
		params.Set("mode", "ro")
	} else {
		params.Set("mode", "rw")
		params.Set("_txlock", "immediate")
	}
	params.Add("_pragma", "busy_timeout(5000)")
	params.Add("_pragma", "foreign_keys(1)")
	u.RawQuery = params.Encode()
	db, err := sql.Open("sqlite", u.String())
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	fail := func(e error) (*Store, error) { db.Close(); return nil, e }
	if err = db.PingContext(ctx); err != nil {
		return fail(err)
	}
	if mode != initStore {
		var version int
		if err = db.QueryRowContext(ctx, "PRAGMA user_version").Scan(&version); err != nil {
			return fail(err)
		}
		if version == 1 && mode == readWriteStore {
			if err = migrateNativeBindings(ctx, db); err != nil {
				return fail(err)
			}
		} else if version != 2 {
			return fail(fmt.Errorf("unsupported collaboration schema %d", version))
		}
	}
	return &Store{db: db, room: room}, nil
}

func (s *Store) Close() error { return s.db.Close() }

type queryStore interface {
	ExecContext(context.Context, string, ...any) (sql.Result, error)
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
	QueryRowContext(context.Context, string, ...any) *sql.Row
}

func (s *Store) queries() queryStore {
	if s.tx != nil {
		return s.tx
	}
	return s.db
}
