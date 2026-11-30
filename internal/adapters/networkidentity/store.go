// Package networkidentity persists an installation identity and explicitly
// approved peer trust. Private keys are stored in a restricted local database.
package networkidentity

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"database/sql"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"sync"

	"github.com/madou1217/ai_home/core/network"
	"github.com/madou1217/ai_home/internal/adapters/sqlitefile"
	_ "modernc.org/sqlite"
)

type Store struct {
	db      *sql.DB
	lease   *os.File
	mu      sync.Mutex
	manager bool
	closed  bool
}

const schema = `
CREATE TABLE IF NOT EXISTS device_identity (id INTEGER PRIMARY KEY CHECK(id=1), private_key BLOB NOT NULL);
CREATE TABLE IF NOT EXISTS peer_trust (node_id TEXT PRIMARY KEY, record BLOB NOT NULL, epoch INTEGER NOT NULL CHECK(epoch>0));
CREATE TABLE IF NOT EXISTS path_candidates (id TEXT PRIMARY KEY, record BLOB NOT NULL);
`

// Open requires a private installation directory and exclusive ownership.
func Open(ctx context.Context, root string) (*Store, error) {
	if !filepath.IsAbs(root) {
		return nil, errors.New("network identity storage requires absolute private directory")
	}
	if err := preparePrivateRoot(root); err != nil {
		return nil, err
	}
	info, err := os.Lstat(root)
	if err != nil {
		return nil, err
	}
	if err = validatePrivate(root, info, true); err != nil {
		return nil, err
	}
	lease, err := acquireLease(root, info)
	if err != nil {
		return nil, err
	}
	keep := false
	defer func() {
		if !keep {
			lease.Close()
		}
	}()
	path := filepath.Join(root, "identity.db")
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err == nil {
		if err = f.Close(); err != nil {
			return nil, err
		}
	} else if !errors.Is(err, os.ErrExist) {
		return nil, err
	}
	info, err = os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if err = validatePrivate(path, info, false); err != nil {
		return nil, err
	}
	for _, suffix := range []string{"-journal", "-wal", "-shm"} {
		side := path + suffix
		if info, e := os.Lstat(side); e == nil {
			if e = validatePrivate(side, info, false); e != nil {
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
	db, err := sql.Open("sqlite", u.String())
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	if _, err = db.ExecContext(ctx, schema); err != nil {
		db.Close()
		return nil, err
	}
	keep = true
	return &Store{db: db, lease: lease}, nil
}

// AcquireManager prevents two channel managers from owning one store.
func (s *Store) AcquireManager() (func(), error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || s.manager {
		return nil, errors.New("network identity manager already owned or closed")
	}
	s.manager = true
	var once sync.Once
	return func() { once.Do(func() { s.mu.Lock(); s.manager = false; s.mu.Unlock() }) }, nil
}
func (s *Store) Close() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.manager {
		return errors.New("close network manager before identity store")
	}
	if s.closed {
		return nil
	}
	s.closed = true
	return errors.Join(s.db.Close(), s.lease.Close())
}

// Identity creates one key transactionally, never silently replacing a corrupt key.
func (s *Store) Identity(ctx context.Context) (ed25519.PrivateKey, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	var key []byte
	err = tx.QueryRowContext(ctx, "SELECT private_key FROM device_identity WHERE id=1").Scan(&key)
	if errors.Is(err, sql.ErrNoRows) {
		_, generated, e := ed25519.GenerateKey(rand.Reader)
		if e != nil {
			return nil, e
		}
		sealed, e := protectKey(generated)
		if e != nil {
			return nil, e
		}
		key = sealed
		_, err = tx.ExecContext(ctx, "INSERT INTO device_identity(id,private_key) VALUES(1,?)", key)
	}
	if err != nil {
		return nil, err
	}
	key, err = unprotectKey(key)
	if err != nil {
		return nil, err
	}
	if len(key) != ed25519.PrivateKeySize {
		return nil, network.ErrIdentity
	}
	reconstructed := ed25519.NewKeyFromSeed(key[:ed25519.SeedSize])
	if !reconstructed.Equal(ed25519.PrivateKey(key)) {
		return nil, network.ErrIdentity
	}
	if err = tx.Commit(); err != nil {
		return nil, err
	}
	return append(ed25519.PrivateKey(nil), key...), nil
}
func (s *Store) Get(ctx context.Context, id network.NodeID) (network.TrustRecord, error) {
	var raw []byte
	var epoch uint64
	err := s.db.QueryRowContext(ctx, "SELECT record,epoch FROM peer_trust WHERE node_id=?", id).Scan(&raw, &epoch)
	if errors.Is(err, sql.ErrNoRows) {
		return network.TrustRecord{}, network.ErrTrust
	}
	if err != nil {
		return network.TrustRecord{}, err
	}
	var r network.TrustRecord
	if err = json.Unmarshal(raw, &r); err != nil {
		return r, err
	}
	if r.Node != id || r.Epoch != epoch {
		return r, network.ErrEpoch
	}
	if err = network.ValidateTrustRecord(r); err != nil {
		return r, err
	}
	return r, nil
}

// Put is compare-and-swap. Every change increments the trust epoch.
func (s *Store) Put(ctx context.Context, r network.TrustRecord, expected uint64) error {
	if expected >= 1<<62 || r.Epoch != expected+1 {
		return network.ErrEpoch
	}
	if err := network.ValidateTrustRecord(r); err != nil {
		return err
	}
	raw, err := json.Marshal(r)
	if err != nil {
		return err
	}
	var result sql.Result
	if expected == 0 {
		result, err = s.db.ExecContext(ctx, "INSERT INTO peer_trust(node_id,record,epoch) VALUES(?,?,?) ON CONFLICT(node_id) DO NOTHING", r.Node, raw, r.Epoch)
	} else {
		result, err = s.db.ExecContext(ctx, "UPDATE peer_trust SET record=?,epoch=? WHERE node_id=? AND epoch=?", raw, r.Epoch, r.Node, expected)
	}
	if err != nil {
		return err
	}
	n, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if n != 1 {
		return network.ErrEpoch
	}
	return nil
}
