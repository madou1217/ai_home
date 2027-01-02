// Package networkidentity persists an installation identity and explicitly
// approved peer trust. Private keys are stored in a restricted local database.
package networkidentity

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"database/sql"
	"database/sql/driver"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"time"

	wire "github.com/madou1217/ai_home/core/clipboarde2ee"
	"github.com/madou1217/ai_home/core/network"
	"github.com/madou1217/ai_home/internal/adapters/sqlitefile"
	_ "github.com/madou1217/ai_home/internal/adapters/sqlitemutex"
	_ "modernc.org/sqlite"
)

type Store struct {
	identityFenced    bool
	receiptIndex      *receiptIndex
	root              string
	witness           *witnessOwner
	mailbox           *identityWriter
	db                *identityWriter
	readers           *sql.DB
	lease             *os.File
	mu                sync.Mutex
	manager           bool
	managerEverOwned  bool
	maintenanceUnsafe bool
	residentMu        sync.Mutex
	residentActive    int64
	closed            bool
	closeErr          error
}

const schema = legacyIdentityDDL + commonSchema

const commonSchema = `
CREATE TABLE IF NOT EXISTS peer_trust (node_id TEXT PRIMARY KEY, record BLOB NOT NULL, epoch INTEGER NOT NULL CHECK(epoch>0));
CREATE TABLE IF NOT EXISTS path_candidates (id TEXT PRIMARY KEY, record BLOB NOT NULL);
CREATE TABLE IF NOT EXISTS clipboard_peer_keys (
 node_id TEXT PRIMARY KEY,
 generation INTEGER NOT NULL CHECK(generation>0),
 trust_epoch INTEGER NOT NULL CHECK(trust_epoch>0),
 exchange_id TEXT NOT NULL,
 expires_at INTEGER NOT NULL,
 sealed_key BLOB NOT NULL
);
CREATE TABLE IF NOT EXISTS clipboard_key_stages (
 node_id TEXT PRIMARY KEY,
 local_epoch INTEGER NOT NULL CHECK(local_epoch>0),
 peer_epoch INTEGER NOT NULL CHECK(peer_epoch>0),
 local_generation INTEGER NOT NULL CHECK(local_generation>0),
 peer_generation INTEGER NOT NULL CHECK(peer_generation>0),
 exchange_id TEXT NOT NULL,
 expires_at INTEGER NOT NULL,
 peer_confirmed INTEGER NOT NULL CHECK(peer_confirmed IN (0,1)),
 sealed_key BLOB NOT NULL
);
CREATE TABLE IF NOT EXISTS clipboard_key_commits (
 node_id TEXT PRIMARY KEY,
 local_epoch INTEGER NOT NULL CHECK(local_epoch>0),
 peer_epoch INTEGER NOT NULL CHECK(peer_epoch>0),
 local_generation INTEGER NOT NULL CHECK(local_generation>0),
 peer_generation INTEGER NOT NULL CHECK(peer_generation>0),
 exchange_id TEXT NOT NULL,
 expires_at INTEGER NOT NULL,
 state INTEGER NOT NULL CHECK(state IN (1,2,3)),
 sealed_key BLOB NOT NULL
);
CREATE TABLE IF NOT EXISTS clipboard_exchange_history (
 node_id TEXT NOT NULL,
 exchange_id TEXT NOT NULL,
 aborted_epoch INTEGER NOT NULL DEFAULT 0 CHECK(aborted_epoch>=0),
 PRIMARY KEY(node_id,exchange_id)
) WITHOUT ROWID;
CREATE TABLE IF NOT EXISTS clipboard_exchange_history_migration (id INTEGER PRIMARY KEY CHECK(id=1));
CREATE TABLE IF NOT EXISTS clipboard_key_recoveries (
 node_id TEXT PRIMARY KEY,
 prior_epoch INTEGER NOT NULL CHECK(prior_epoch>0),
 exchange_id TEXT NOT NULL
);
CREATE TABLE IF NOT EXISTS clipboard_service_tokens (
 digest BLOB PRIMARY KEY CHECK(length(digest)=32),
 issuer TEXT NOT NULL,
 subject TEXT NOT NULL,
 epoch INTEGER NOT NULL CHECK(epoch>0),
 operation INTEGER NOT NULL CHECK(operation IN (1,2)),
 expires_at INTEGER NOT NULL
) WITHOUT ROWID;
CREATE INDEX IF NOT EXISTS clipboard_service_tokens_subject ON clipboard_service_tokens(subject);
CREATE INDEX IF NOT EXISTS clipboard_service_tokens_expiry ON clipboard_service_tokens(expires_at);
CREATE TABLE IF NOT EXISTS clipboard_confirmed_history (
 node_id TEXT NOT NULL,
 exchange_id TEXT NOT NULL,
 local_epoch INTEGER NOT NULL,
 peer_epoch INTEGER NOT NULL,
 local_generation INTEGER NOT NULL,
 peer_generation INTEGER NOT NULL,
 expires_at INTEGER NOT NULL,
 PRIMARY KEY(node_id,exchange_id)
) WITHOUT ROWID;
CREATE TABLE IF NOT EXISTS clipboard_inbox_dispositions (
 issuer TEXT NOT NULL,
 cursor INTEGER NOT NULL CHECK(cursor>0),
 digest BLOB NOT NULL CHECK(length(digest)=32),
 approval BLOB NOT NULL,
 retired_at INTEGER NOT NULL,
 PRIMARY KEY(issuer,cursor)
) WITHOUT ROWID;
CREATE TABLE IF NOT EXISTS clipboard_inbox_disposition_archive (
 issuer TEXT NOT NULL,
 cursor INTEGER NOT NULL CHECK(cursor>0),
 digest BLOB NOT NULL CHECK(length(digest)=32),
 approval BLOB NOT NULL,
 retired_at INTEGER NOT NULL,
 archived_at INTEGER NOT NULL CHECK(archived_at>=retired_at),
 PRIMARY KEY(issuer,cursor)
) WITHOUT ROWID;
CREATE TABLE IF NOT EXISTS clipboard_inbox_receipts (
 sender TEXT NOT NULL,
 message_id TEXT NOT NULL,
 digest BLOB NOT NULL CHECK(length(digest)=32),
 expires_at INTEGER NOT NULL,
 envelope BLOB,
 PRIMARY KEY(sender,message_id)
) WITHOUT ROWID;
CREATE INDEX IF NOT EXISTS clipboard_inbox_expiry ON clipboard_inbox_receipts(expires_at);
CREATE TABLE IF NOT EXISTS clipboard_outbox (
 seq INTEGER PRIMARY KEY AUTOINCREMENT,
 issuer TEXT NOT NULL,
 message_id TEXT NOT NULL,
 issuer_epoch INTEGER NOT NULL CHECK(issuer_epoch>0),
 expires_at INTEGER NOT NULL,
 digest BLOB NOT NULL CHECK(length(digest)=32),
 envelope BLOB,
 state TEXT NOT NULL CHECK(state IN ('pending','accepted','blocked','expired','retired')),
 attempts INTEGER NOT NULL DEFAULT 0 CHECK(attempts>=0 AND attempts<=8),
 revision INTEGER NOT NULL DEFAULT 1 CHECK(typeof(revision)='integer' AND revision>=1),
 next_attempt INTEGER NOT NULL DEFAULT 0,
 cursor INTEGER NOT NULL DEFAULT 0,
 reason TEXT NOT NULL DEFAULT '',
 lease TEXT NOT NULL DEFAULT '',
 lease_until INTEGER NOT NULL DEFAULT 0,
 UNIQUE(issuer,message_id)
);
CREATE INDEX IF NOT EXISTS clipboard_outbox_head ON clipboard_outbox(issuer,state,seq);
CREATE TABLE IF NOT EXISTS clipboard_resident_approval (
 id INTEGER PRIMARY KEY CHECK(id=1),
 fingerprint BLOB NOT NULL CHECK(length(fingerprint)=32),
 revision INTEGER NOT NULL CHECK(typeof(revision)='integer' AND revision>0),
 state TEXT NOT NULL CHECK(state IN ('armed','running','blocked','disarmed')),
 starts INTEGER NOT NULL CHECK(starts>=0 AND starts<=3)
);
CREATE TABLE IF NOT EXISTS clipboard_inbox_cursors (
 issuer TEXT PRIMARY KEY,
 cursor INTEGER NOT NULL CHECK(cursor>0),
 digest BLOB NOT NULL CHECK(length(digest)=32)
);

`

const (
	// busyTimeoutDefault mirrors the busy_timeout applied to every pooled
	// connection by the connection string.
	busyTimeoutDefault = 5000 * time.Millisecond
	// busyTimeoutCleanupTimeout bounds restoring the connection-local busy
	// timeout independently of the caller's cancellation.
	busyTimeoutCleanupTimeout = time.Second
)

const trustQuery = "SELECT record,epoch FROM peer_trust WHERE node_id=?"

// trustQuerier is satisfied by both the pool and a dedicated connection.
type trustQuerier interface {
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

// Open requires a private installation directory and exclusive ownership.
func Open(ctx context.Context, root string) (*Store, error) {
	return openStore(ctx, root, nil, false)
}

// OpenWithRequiredWitness refuses missing or mismatched enrollment.
func OpenWithRequiredWitness(ctx context.Context, root, path string) (*Store, error) {
	return openStore(ctx, root, &path, false)
}

// OpenWithRuntimeWitness requires enrolled, independently witnessed storage.
// Startup and offline maintenance remain dormant until explicit activation.
func OpenWithRuntimeWitness(ctx context.Context, root, path string) (*Store, error) {
	if !filepath.IsAbs(path) {
		return nil, wire.ErrBackupWitness
	}
	return openStore(ctx, root, &path, true)
}

// OpenWithRuntimeReceiptIndex requires explicit opt-in, the existing
// schema fence and an independent runtime witness. No legacy fallback.
func OpenWithRuntimeReceiptIndex(ctx context.Context, root, path string, cfg ReceiptIndexConfig) (*Store, error) {
	if !cfg.Valid() || !filepath.IsAbs(path) {
		return nil, ErrReceiptIndex
	}
	return openStoreIndexed(ctx, root, &path, true, &cfg)
}
func openStore(ctx context.Context, root string, required *string, runtime bool) (*Store, error) {
	return openStoreIndexed(ctx, root, required, runtime, nil)
}
func openStoreIndexed(ctx context.Context, root string, required *string, runtime bool, cfg *ReceiptIndexConfig) (result *Store, retErr error) {

	if !filepath.IsAbs(root) {
		return nil, errors.New("network identity storage requires absolute private directory")
	}
	intent, err := prepareIdentityRootIntent(ctx, root, required == nil && !runtime && cfg == nil)
	if err != nil {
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
			retErr = errors.Join(retErr, lease.Close())
		}
	}()
	admission, err := inspectIdentityRootAdmission(ctx, root, info, intent, required)
	if err != nil {
		return nil, err
	}
	var witness *witnessOwner
	var idx *receiptIndex
	if cfg != nil {
		if required == nil || !runtime {
			return nil, ErrReceiptIndex
		}
		witness, idx, err = beginReceiptIndexedOpen(ctx, root, info, lease, *required, *cfg)
	} else {
		witness, err = beginGuardedOpen(ctx, root, info, lease, required)
	}

	if err != nil {
		return nil, err
	}
	cleanupOK := true
	defer func() {
		if !keep && idx != nil {
			retErr = errors.Join(retErr, idx.closeRuntimeDisk())
		}
	}()
	defer func() {
		if !keep && witness != nil {
			if cleanupOK {
				retErr = errors.Join(retErr, witness.abortOpen(root, lease))
			}
			retErr = errors.Join(retErr, witness.close())
		}
	}()
	if err = admission.validateExisting(ctx, root); err != nil {
		return nil, err
	}
	path := filepath.Join(root, "identity.db")
	var image *os.File
	if runtime {
		image, err = openRuntimeIdentityImage(path)
		if err != nil {
			return nil, err
		}
		defer func() {
			if !keep {
				if e := image.Close(); e != nil {
					cleanupOK = false
					retErr = errors.Join(retErr, e)
				}
			}
		}()
	} else if admission.create {
		f, e := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
		if e != nil {
			return nil, e
		}
		if e = f.Close(); e != nil {
			return nil, e
		}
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
	q.Add("_pragma", fmt.Sprintf("busy_timeout(%d)", busyTimeoutDefault.Milliseconds()))
	if runtime {
		q.Add("_pragma", "synchronous(FULL)")
	}
	u.RawQuery = q.Encode()
	db, err := sql.Open("sqlite", u.String())
	if err != nil {
		return nil, err
	}
	defer func() {
		if !keep {
			if e := db.Close(); e != nil {
				cleanupOK = false
				retErr = errors.Join(retErr, e)
			}
		}
	}()
	db.SetMaxOpenConns(1)
	if runtime {
		if err = verifyDurableSQLite(ctx, db); err != nil {
			return nil, err
		}
	}
	fenced, _, err := identitySchemaLayout(ctx, db)
	if err != nil {
		return nil, err
	}
	binding, e := readReceiptBinding(ctx, db)
	if e != nil {
		return nil, e
	}
	if !matchesReceiptBinding(binding, cfg, idx) {
		return nil, ErrReceiptIndexRequired
	}
	if fenced && witness == nil {
		return nil, ErrIdentitySchemaFence
	}
	ddl := schema
	if fenced {
		if _, err = validatedFenceIdentity(ctx, db, true); err != nil {
			return nil, err
		}
		ddl = commonSchema
	}
	if _, err = db.ExecContext(ctx, ddl); err != nil {
		return nil, err
	}
	if err = migratePathVersions(ctx, db); err != nil {
		return nil, err
	}
	if err = migrateClipboardReceiptArchive(ctx, db); err != nil {
		return nil, err
	}
	if err = migrateClipboardExchangeArchive(ctx, db); err != nil {
		return nil, err
	}
	if binding != nil && binding.MigratedExchanges {
		if err = verifyExchangeSeed(ctx, db); err != nil {
			return nil, err
		}
	} else if err = seedClipboardExchangeHistory(ctx, db); err != nil {
		return nil, err
	}
	if err = migrateClipboardOutboxRevision(ctx, db); err != nil {
		return nil, err
	}
	if err = migrateClipboardOutboxArchive(ctx, db); err != nil {
		return nil, err
	}
	// A bounded read-only pool avoids head-of-line blocking behind a
	// writer waiting for SQLite's reserved lock. Keep the existing journal
	// and durability policy; exclusive SQLite locks may still block readers.
	q.Set("mode", "ro")
	q.Del("_txlock")
	u.RawQuery = q.Encode()
	readers, err := sql.Open("sqlite", u.String())
	if err != nil {
		return nil, err
	}
	defer func() {
		if !keep {
			if e := readers.Close(); e != nil {
				cleanupOK = false
				retErr = errors.Join(retErr, e)
			}
		}
	}()
	readers.SetMaxOpenConns(4)
	readers.SetMaxIdleConns(4)
	if err = readers.PingContext(ctx); err != nil {
		return nil, err
	}
	writer := &identityWriter{pool: db}
	if idx != nil {
		writer.history = &idx.history
	}
	if runtime {
		conn, e := db.Conn(ctx)
		if e != nil {
			return nil, e
		}
		if e = verifyDurableSQLite(ctx, conn); e != nil {
			closeErr := conn.Close()
			cleanupOK = closeErr == nil
			return nil, errors.Join(e, closeErr)
		}
		writer.conn = conn
		writer.runtime = &runtimeWriter{conn: conn, image: image, witness: witness, lease: lease, root: root, gate: make(chan struct{}, 1)}
	}
	keep = true
	return &Store{root: root, db: writer, readers: readers, lease: lease, witness: witness, identityFenced: fenced, receiptIndex: idx}, nil
}

// AcquireManager prevents two channel managers from owning one store.
func (s *Store) AcquireManager() (func(), error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || s.manager || s.maintenanceUnsafe {
		return nil, errors.New("network identity manager already owned, closed or maintenance outcome uncertain")
	}
	s.manager = true
	s.managerEverOwned = true
	var once sync.Once
	return func() { once.Do(func() { s.mu.Lock(); s.manager = false; s.mu.Unlock() }) }, nil
}

// ActivateRuntimeWitness must be called by the owner after Manager startup
// succeeds. Legacy stores have no runtime gate to activate.
func (s *Store) ActivateRuntimeWitness(ctx context.Context) error {
	w := s.db.runtime
	if w == nil {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || !s.manager {
		return wire.ErrBackupWitnessRunning
	}
	return w.activate(ctx)
}

// Retain a read lease around complete SQLite operations so Close can join
// pinned readers as well as the writer before approving the offline image.
func (s *Store) acquireRead() (func(), error) {
	w := s.db.runtime
	if w == nil {
		return func() {}, nil
	}
	w.readers.RLock()
	if w.closing.Load() {
		w.readers.RUnlock()
		return nil, sql.ErrConnDone
	}
	return w.readers.RUnlock, nil
}

func (s *Store) Close() error {
	return s.close(false)
}

// AbortOpen closes a store whose enclosing startup failed. It may only
// publish clean if the exact protected bytes still match the admitted image.
func (s *Store) AbortOpen() error {
	return s.close(true)
}

func (s *Store) close(aborted bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.manager {
		return errors.New("close network manager before identity store")
	}
	if s.closed {
		return s.closeErr
	}
	s.closed = true
	if w := s.db.runtime; w != nil {
		w.closing.Store(true)
		w.readers.Lock()
		defer w.readers.Unlock()
	}
	e := s.readers.Close()
	latest, writeCloseErr := s.db.close(s.mailbox)
	e = errors.Join(e, writeCloseErr)
	if s.maintenanceUnsafe {
		e = errors.Join(e, wire.ErrBackupWitnessRunning)
	}
	if s.witness != nil {
		if e == nil {
			if aborted {
				e = s.witness.abortOpen(s.root, s.lease)
			} else if latest != "" {
				e = s.witness.finishRuntime(s.root, s.lease, latest)
			} else {
				e = s.witness.finish(s.root, s.lease)
			}
		}
		e = errors.Join(e, s.witness.close())
	}
	s.closeErr = errors.Join(e, s.receiptIndex.closeRuntimeDisk(), s.lease.Close())
	return s.closeErr
}

// Identity creates one key transactionally, never silently replacing a corrupt key.
func (s *Store) Identity(ctx context.Context) (ed25519.PrivateKey, error) {
	tx, err := s.db.BeginTx(ctx)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	var key []byte
	err = tx.QueryRowContext(ctx, "SELECT private_key FROM main."+identityTable(s.identityFenced)+" WHERE id=1").Scan(&key)
	if errors.Is(err, sql.ErrNoRows) {
		if s.identityFenced {
			return nil, ErrIdentitySchemaFence
		}
		_, generated, e := ed25519.GenerateKey(rand.Reader)
		if e != nil {
			return nil, e
		}
		sealed, e := protectKey(generated)
		if e != nil {
			return nil, e
		}
		key = sealed
		_, err = tx.ExecContext(ctx, "INSERT INTO main."+identityTable(s.identityFenced)+"(id,private_key) VALUES(1,?)", key)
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

// Get returns the approved trust record for id. A read carrying a deadline runs
// on a dedicated connection whose lock wait is bounded by the remaining
// deadline, so SQLite lock waiting follows the remaining budget rather than the default.
func (s *Store) Get(ctx context.Context, id network.NodeID) (record network.TrustRecord, err error) {
	// Run after connection restoration and release as well as the query itself.
	defer func() {
		if e := ctx.Err(); e != nil {
			err = e
		}
		if err != nil {
			record = network.TrustRecord{}
		}
	}()
	if err = ctx.Err(); err != nil {
		return network.TrustRecord{}, err
	}
	release, err := s.acquireRead()
	if err != nil {
		return network.TrustRecord{}, err
	}
	defer release()
	if _, ok := ctx.Deadline(); !ok {
		return queryTrust(ctx, s.readers, id)
	}
	conn, err := s.readers.Conn(ctx)
	if err != nil {
		return network.TrustRecord{}, fmt.Errorf("network identity: acquire connection: %w", err)
	}
	defer conn.Close()
	// Compute the remaining budget only after the connection was acquired.
	if wait, bound := deadlineBusyTimeout(ctx); bound {
		defer func() {
			if e := restoreBusyTimeout(conn); e != nil && err == nil {
				err = e
			}
		}()
		if err = setBusyTimeout(ctx, conn, wait); err != nil {
			return network.TrustRecord{}, fmt.Errorf("network identity: bound lock wait: %w", err)
		}
	}
	return queryTrust(ctx, conn, id)
}

// queryTrust reads and validates one record, refusing to report success once
// ctx is done.
func queryTrust(ctx context.Context, q trustQuerier, id network.NodeID) (network.TrustRecord, error) {
	if err := ctx.Err(); err != nil {
		return network.TrustRecord{}, err
	}
	record, err := scanTrust(q.QueryRowContext(ctx, trustQuery, id), id)
	if err != nil {
		return record, err
	}
	if err := ctx.Err(); err != nil {
		return network.TrustRecord{}, err
	}
	return record, nil
}

func scanTrust(row *sql.Row, id network.NodeID) (network.TrustRecord, error) {
	var raw []byte
	var epoch uint64
	err := row.Scan(&raw, &epoch)
	if errors.Is(err, sql.ErrNoRows) {
		return network.TrustRecord{}, network.ErrTrust
	}
	if err != nil {
		return network.TrustRecord{}, err
	}
	var record network.TrustRecord
	if err = json.Unmarshal(raw, &record); err != nil {
		return record, err
	}
	if record.Node != id || record.Epoch != epoch {
		return record, network.ErrEpoch
	}
	if err = network.ValidateTrustRecord(record); err != nil {
		return record, err
	}
	return record, nil
}

// deadlineBusyTimeout reports the connection-local lock wait that fits inside
// ctx's deadline. It reports false when the deadline still accommodates the
// default busy timeout, where the pooled setting is already safe.
func deadlineBusyTimeout(ctx context.Context) (time.Duration, bool) {
	deadline, ok := ctx.Deadline()
	if !ok {
		return 0, false
	}
	remaining := time.Until(deadline)
	if remaining >= busyTimeoutDefault {
		return 0, false
	}
	if remaining < 0 {
		remaining = 0
	}
	return remaining, true
}

// setBusyTimeout applies max(0, floor(wait)) milliseconds capped at the default.
func setBusyTimeout(ctx context.Context, conn *sql.Conn, wait time.Duration) error {
	ms := wait.Milliseconds()
	if ms < 0 {
		ms = 0
	}
	if ms > busyTimeoutDefault.Milliseconds() {
		ms = busyTimeoutDefault.Milliseconds()
	}
	_, err := conn.ExecContext(ctx, fmt.Sprintf("PRAGMA busy_timeout = %d", ms))
	return err
}

// restoreBusyTimeout resets the connection-local busy timeout using a cleanup
// context independent of the caller's cancellation. If the reset fails the
// physical connection is discarded so an altered timeout can never leak back
// into the shared pool.
func restoreBusyTimeout(conn *sql.Conn) error {
	ctx, cancel := context.WithTimeout(context.Background(), busyTimeoutCleanupTimeout)
	defer cancel()
	if err := setBusyTimeout(ctx, conn, busyTimeoutDefault); err != nil {
		_ = conn.Raw(func(any) error { return driver.ErrBadConn })
		return fmt.Errorf("network identity: restore lock wait: %w", err)
	}
	return nil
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
