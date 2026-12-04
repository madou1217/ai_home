package networkidentity

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"sync"
	"sync/atomic"
	"time"

	wire "github.com/madou1217/ai_home/core/clipboarde2ee"
	"github.com/madou1217/ai_home/internal/adapters/sqlitefile"
)

type identityTx = sqlitefile.Transaction

// Store exposes only these write entry points. Startup migrations still use
// the raw pool before Store is constructed. Runtime SQL is internal and must
// keep transaction control and connection pragmas in this file.
type identityWriter struct {
	pool     *sql.DB
	conn     *sql.Conn
	readPool *sql.DB
	readConn *sql.Conn
	runtime  *runtimeWriter
	history  *historyIndex
}

type runtimeWriter struct {
	conn         *sql.Conn
	image        *os.File
	mailboxImage *os.File
	mailboxConn  *sql.Conn
	mailboxReady bool
	witness      *witnessOwner
	lease        *os.File
	root         string

	closing atomic.Bool
	readers sync.RWMutex
	// A held token covers SQLite, both sides of the witness protocol, and
	// the state below. Waiting for an unrelated writer is cancellable.
	gate     chan struct{}
	active   bool
	poisoned bool
	latest   string
}

func (w *runtimeWriter) acquire(ctx context.Context) error {
	select {
	case w.gate <- struct{}{}:
	case <-ctx.Done():
		return ctx.Err()
	}
	if w.closing.Load() {
		w.release()
		return sql.ErrConnDone
	}
	if w.poisoned {
		w.release()
		return wire.ErrBackupWitnessRunning
	}
	if err := ctx.Err(); err != nil {
		w.release()
		return err
	}
	return nil
}

func (w *runtimeWriter) release() { <-w.gate }

func (w *runtimeWriter) checkpoint(ctx context.Context) (string, error) {
	snap, err := checkpointWithImages(ctx, w.root, w.witness.rootInfo, w.lease, w.image, w.mailboxImage)
	if err != nil {
		return "", err
	}
	if err = w.witness.validatePolicy(w.root); err != nil {
		return "", err
	}
	return snap.Digest, nil
}

func (w *runtimeWriter) invalidate(ctx context.Context) error {
	digest, err := w.checkpoint(ctx)
	if err == nil && (w.latest == "" || digest == w.latest) {
		err = w.witness.clearRuntimeCheckpoint(ctx, w.latest)
		if err == nil {
			err = w.witness.validate()
		}
		if err == nil {
			return nil
		}
	}
	w.poisoned = true
	return wire.ErrBackupWitnessRunning
}

// publish is only reached with a known completed transaction, while still
// holding the writer gate. Caller cancellation cannot undo SQLite's commit.
func (w *runtimeWriter) publish(committed bool) error {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	return w.publishWithContext(ctx, committed)
}

// The initial admission has no business write to acknowledge. Its proof
// publication shares the activation context instead of starting a new
// timeout window. Ordinary completed write transactions retain publish's
// detached bounded context.
func (w *runtimeWriter) publishWithContext(ctx context.Context, committed bool) error {
	digest, err := w.checkpoint(ctx)
	if err == nil {
		err = w.witness.publishRuntimeCheckpoint(ctx, digest)
	}
	if err != nil {
		w.poisoned = true
		if committed {
			return wire.ErrBackupRuntimeCheckpoint
		}
		return wire.ErrBackupWitnessRunning
	}
	w.latest = digest
	return nil
}

func (w *runtimeWriter) activate(ctx context.Context) error {
	if err := w.acquire(ctx); err != nil {
		return err
	}
	defer w.release()
	if w.active {
		return nil
	}
	// A pinned connection alone is not an initialized mailbox. The
	// constructor must have committed its schema and issuer check first.
	if w.mailboxConn != nil && !w.mailboxReady {
		return wire.ErrBackupWitnessRunning
	}
	if err := w.invalidate(ctx); err != nil {
		return err
	}
	// Establish the first checkpoint across an explicit SQLite transaction
	// after Manager initialization has returned successfully to the caller.
	tx, err := w.conn.BeginTx(ctx, nil)
	if err == nil {
		err = verifyDurableSQLite(ctx, tx)
		if err == nil {
			err = tx.Commit()
		}
		if err != nil {
			_ = tx.Rollback()
		}
	}
	if err != nil {
		w.poisoned = true
		return wire.ErrBackupWitnessRunning
	}
	if w.mailboxConn != nil {
		if err = verifyDurableSQLite(ctx, w.mailboxConn); err != nil {
			w.poisoned = true
			return wire.ErrBackupWitnessRunning
		}
	}
	if err = w.publishWithContext(ctx, true); err != nil {
		return err
	}
	w.active = true
	return nil
}

// Initialize is only the mailbox constructor's schema/owner transaction.
// The shared gate covers both its commit and the readiness transition.
func (db *identityWriter) Initialize(ctx context.Context, initialize func(sqlitefile.Initialization) error) error {
	w := db.runtime
	if w == nil {
		return (sqlitefile.PoolTransactions{DB: db.pool}).Initialize(ctx, initialize)
	}
	if err := w.acquire(ctx); err != nil {
		return err
	}
	defer w.release()
	if db.conn != w.mailboxConn || w.active {
		return wire.ErrBackupWitnessRunning
	}
	w.mailboxReady = false
	tx, err := db.conn.BeginTx(ctx, nil)
	if err != nil {
		w.poisoned = true
		return err
	}
	defer tx.Rollback()
	if err = initialize(tx); err != nil {
		w.poisoned = true
		return err
	}
	if err = tx.Commit(); err != nil {
		w.poisoned = true
		return err
	}
	w.mailboxReady = true
	return nil
}

func (db *identityWriter) BeginTx(ctx context.Context) (identityTx, error) {
	w := db.runtime
	if w == nil {
		return db.pool.BeginTx(ctx, nil)
	}
	if err := w.acquire(ctx); err != nil {
		return nil, err
	}
	if db.conn == w.mailboxConn && !w.mailboxReady {
		w.release()
		return nil, wire.ErrBackupWitnessRunning
	}
	if w.active {
		if err := w.invalidate(ctx); err != nil {
			w.release()
			return nil, err
		}
	}
	tx, err := db.conn.BeginTx(ctx, nil)
	if err != nil {
		w.poisoned = true
		w.release()
		return nil, err
	}
	return &runtimeIdentityTx{tx: tx, writer: w, history: db.history}, nil
}

func (db *identityWriter) ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error) {
	w := db.runtime
	if w == nil {
		return db.pool.ExecContext(ctx, query, args...)
	}
	if err := w.acquire(ctx); err != nil {
		return nil, err
	}
	defer w.release()
	if db.conn == w.mailboxConn && !w.mailboxReady {
		return nil, wire.ErrBackupWitnessRunning
	}
	if w.active {
		if err := w.invalidate(ctx); err != nil {
			return nil, err
		}
	}
	result, err := db.conn.ExecContext(ctx, query, args...)
	if err != nil {
		w.poisoned = true
		return nil, err
	}
	if w.active {
		if err = w.publish(true); err != nil {
			return nil, err
		}
	}
	return result, nil
}

// Query is the mailbox read boundary. Hold the shared gate until all rows
// close; read-only SQL never changes the checkpoint. No connection escapes.
func (db *identityWriter) Query(ctx context.Context, query string, args []any, consume func(*sql.Rows) error) (err error) {
	w := db.runtime
	if w == nil {
		return (sqlitefile.PoolTransactions{DB: db.pool}).Query(ctx, query, args, consume)
	}
	if err = w.acquire(ctx); err != nil {
		return err
	}
	defer w.release()
	if db.readConn == nil || !w.mailboxReady {
		return wire.ErrBackupWitnessRunning
	}
	rows, e := db.readConn.QueryContext(ctx, query, args...)
	if e != nil {
		return e
	}
	defer func() { err = errors.Join(err, rows.Close()) }()
	return consume(rows)
}

type runtimeIdentityTx struct {
	tx      *sql.Tx
	writer  *runtimeWriter
	history *historyIndex
	mu      sync.Mutex
	done    bool
}

func (t *runtimeIdentityTx) QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row {
	return t.tx.QueryRowContext(ctx, query, args...)
}

func (t *runtimeIdentityTx) ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.done {
		return nil, sql.ErrTxDone
	}
	if t.writer.poisoned {
		return nil, wire.ErrBackupWitnessRunning
	}
	result, err := t.tx.ExecContext(ctx, query, args...)
	if err != nil {
		t.writer.poisoned = true
	}
	return result, err
}

func (t *runtimeIdentityTx) Commit() error   { return t.finish(true) }
func (t *runtimeIdentityTx) Rollback() error { return t.finish(false) }

func (t *runtimeIdentityTx) finish(commit bool) error {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.done {
		return sql.ErrTxDone
	}
	t.done = true
	w := t.writer
	defer w.release()
	if commit && !w.poisoned {
		if err := t.tx.Commit(); err != nil {
			w.poisoned = true
			// A canceled Commit may return before sql.Tx's automatic
			// rollback. Close will join any remaining connection activity.
			_ = t.tx.Rollback()
			return err
		}
	} else {
		if err := t.tx.Rollback(); err != nil {
			// ErrTxDone on this first call includes automatic cancellation
			// rollback, whose outcome database/sql does not expose.
			w.poisoned = true
			return wire.ErrBackupWitnessRunning
		}
		if w.poisoned {
			return wire.ErrBackupWitnessRunning
		}
	}
	if w.active {
		return w.publish(commit)
	}
	return nil
}

// Store stops and drains readers before closing the writer and then the
// image descriptor. Returning an error suppresses the normal clean finish.
func (db *identityWriter) close(mailbox *identityWriter) (string, error) {
	w := db.runtime
	if w == nil {
		var err error
		if mailbox != nil {
			err = mailbox.pool.Close()
		}
		return "", errors.Join(err, db.pool.Close())
	}
	w.gate <- struct{}{}
	defer w.release()
	err := w.conn.Close()
	if errors.Is(err, sql.ErrConnDone) {
		err = wire.ErrBackupWitnessRunning
	}
	if mailbox != nil {
		e := mailbox.conn.Close()
		if errors.Is(e, sql.ErrConnDone) {
			e = wire.ErrBackupWitnessRunning
		}
		err = errors.Join(err, e, mailbox.pool.Close(), mailbox.readConn.Close(), mailbox.readPool.Close())
	}
	err = errors.Join(err, db.pool.Close())
	// All SQLite handles close before either raw descriptor.
	err = errors.Join(err, w.image.Close())
	if w.mailboxImage != nil {
		err = errors.Join(err, w.mailboxImage.Close())
	}
	if w.poisoned || (w.mailboxConn != nil && !w.mailboxReady) {
		err = errors.Join(err, wire.ErrBackupWitnessRunning)
	}
	return w.latest, err
}
