// Package clipboardmailbox persists opaque envelopes, never device keys or
// plaintext. It depends only on the wire format, not the device codec.
package clipboardmailbox

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"

	wire "github.com/madou1217/ai_home/core/clipboarde2ee"
	"github.com/madou1217/ai_home/core/network"
	"github.com/madou1217/ai_home/internal/adapters/sqlitefile"
)

const (
	maxPerNode    = 128
	maxNodeBytes  = 16 << 20
	maxTotal      = 4096
	maxTotalBytes = 256 << 20
	pageLimit     = 32
	pageBytes     = 4 << 20
	maxWire       = 2 << 20
)
const schema = `
CREATE TABLE IF NOT EXISTS clipboard_e2ee_mailbox_owner (
 id INTEGER PRIMARY KEY CHECK(id=1),
 issuer TEXT NOT NULL
);
CREATE TABLE IF NOT EXISTS clipboard_e2ee_mailbox (
 cursor INTEGER PRIMARY KEY AUTOINCREMENT,
 sender TEXT NOT NULL,
 recipient TEXT NOT NULL,
 message_id TEXT NOT NULL,
 expires_at INTEGER NOT NULL,
 envelope BLOB NOT NULL,
 UNIQUE(sender,recipient,message_id)
);
CREATE INDEX IF NOT EXISTS clipboard_e2ee_recipient_cursor ON clipboard_e2ee_mailbox(recipient,cursor);
CREATE INDEX IF NOT EXISTS clipboard_e2ee_sender ON clipboard_e2ee_mailbox(sender);
CREATE INDEX IF NOT EXISTS clipboard_e2ee_expiry ON clipboard_e2ee_mailbox(expires_at);
`

// Store is an opaque mailbox port. New requires a caller-owned, dedicated
// private SQLite database configured with _txlock=immediate. All mutations
// run as single transactions; caller owns the database lifecycle. No
// production composition or credential handling is included.
type Store struct {
	db     sqlitefile.TransactionDB
	issuer network.NodeID
}

func New(ctx context.Context, db *sql.DB, issuer network.NodeID) (*Store, error) {
	if db == nil {
		return nil, wire.ErrEnvelope
	}
	return NewWithTransactions(ctx, sqlitefile.PoolTransactions{DB: db}, issuer)
}

func NewWithTransactions(ctx context.Context, db sqlitefile.TransactionDB, issuer network.NodeID) (*Store, error) {
	if db == nil || !network.ValidNodeID(issuer) {
		return nil, wire.ErrEnvelope
	}
	err := db.Initialize(ctx, func(tx sqlitefile.Initialization) error {
		if _, e := tx.ExecContext(ctx, schema); e != nil {
			return e
		}
		if _, e := tx.ExecContext(ctx, "INSERT INTO clipboard_e2ee_mailbox_owner(id,issuer) VALUES(1,?) ON CONFLICT(id) DO NOTHING", issuer); e != nil {
			return e
		}
		var actual network.NodeID
		if e := tx.QueryRowContext(ctx, "SELECT issuer FROM clipboard_e2ee_mailbox_owner WHERE id=1").Scan(&actual); e != nil {
			return e
		}
		if actual != issuer {
			return network.ErrIdentity
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return &Store{db: db, issuer: issuer}, nil
}
func (s *Store) mailboxGrant(g network.ClipboardServiceGrant, op network.ClipboardSyncOperation) error {
	if g.Issuer != s.issuer || !network.ValidNodeID(g.Issuer) || !network.ValidNodeID(g.Subject) || g.Issuer == g.Subject || g.Epoch == 0 || g.Epoch > 1<<62 || g.Operation != op || g.ExpiresAt <= time.Now().Unix() {
		return network.ErrClipboardServiceToken
	}
	return nil
}
func checkQuota(ctx context.Context, tx sqlitefile.Transaction, query string, arg []any, size int, limit, byteLimit int64) error {
	var count, total int64
	if err := tx.QueryRowContext(ctx, query, arg...).Scan(&count, &total); err != nil {
		return err
	}
	if count >= limit || total > byteLimit-int64(size) {
		return wire.ErrMailboxCapacity
	}
	return nil
}

// Put receives a grant from the authenticated service boundary, never from
// a request body. The future composition must recheck current trust and
// recipient admission before calling this port. Same exact live envelope is
// idempotent, changed bytes under the same sender/recipient/ID are rejected.
// Expired rows are pruned; authenticated device import must independently
// deduplicate message IDs (mailbox replay protection alone is insufficient).
func (s *Store) Put(ctx context.Context, g network.ClipboardServiceGrant, e wire.Envelope) (cursor int64, err error) {
	defer func() {
		if x := ctx.Err(); x != nil {
			err = x
		}
		if err != nil {
			cursor = 0
		}
	}()
	if err = s.mailboxGrant(g, network.ClipboardSyncPush); err != nil {
		return 0, err
	}
	if err = e.Validate(time.Now()); err != nil {
		return 0, err
	}
	h := e.Header
	if h.Sender != g.Subject || h.Recipient == g.Issuer {
		return 0, wire.ErrEnvelope
	}
	raw, err := json.Marshal(e)
	if err != nil {
		return 0, err
	}
	if len(raw) > maxWire {
		return 0, wire.ErrEnvelope
	}
	tx, err := s.db.BeginTx(ctx)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	if _, err = tx.ExecContext(ctx, "DELETE FROM clipboard_e2ee_mailbox WHERE expires_at<=?", time.Now().Unix()); err != nil {
		return 0, err
	}
	var old []byte
	err = tx.QueryRowContext(ctx, "SELECT cursor,envelope FROM clipboard_e2ee_mailbox WHERE sender=? AND recipient=? AND message_id=?", h.Sender, h.Recipient, h.ID).Scan(&cursor, &old)
	if err == nil {
		if !bytes.Equal(old, raw) {
			return 0, wire.ErrMailboxConflict
		}
		if err = s.mailboxGrant(g, network.ClipboardSyncPush); err != nil {
			return 0, err
		}
		if err = e.Validate(time.Now()); err != nil {
			return 0, err
		}
		return cursor, tx.Commit()
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return 0, err
	}
	const count = "SELECT count(*),coalesce(sum(length(envelope)),0) FROM clipboard_e2ee_mailbox"
	if err = checkQuota(ctx, tx, count+" WHERE sender=?", []any{h.Sender}, len(raw), maxPerNode, maxNodeBytes); err != nil {
		return 0, err
	}
	if err = checkQuota(ctx, tx, count+" WHERE recipient=?", []any{h.Recipient}, len(raw), maxPerNode, maxNodeBytes); err != nil {
		return 0, err
	}
	if err = checkQuota(ctx, tx, count, nil, len(raw), maxTotal, maxTotalBytes); err != nil {
		return 0, err
	}
	if err = s.mailboxGrant(g, network.ClipboardSyncPush); err != nil {
		return 0, err
	}
	if err = e.Validate(time.Now()); err != nil {
		return 0, err
	}
	r, err := tx.ExecContext(ctx, "INSERT INTO clipboard_e2ee_mailbox(sender,recipient,message_id,expires_at,envelope) VALUES(?,?,?,?,?)", h.Sender, h.Recipient, h.ID, h.ExpiresAt, raw)
	if err != nil {
		return 0, err
	}
	cursor, err = r.LastInsertId()
	if err != nil {
		return 0, err
	}
	if err = tx.Commit(); err != nil {
		return 0, err
	}
	return cursor, nil
}

// List is a non-destructive, recipient-scoped cursor page. It never accepts
// a user-selected recipient. Caller must persist its own cursor only after
// successful authenticated application import, not on receipt of ciphertext.
func (s *Store) List(ctx context.Context, g network.ClipboardServiceGrant, after int64) (items []wire.Item, err error) {
	defer func() {
		if e := ctx.Err(); e != nil {
			err = e
		}
		if err != nil {
			items = nil
		}
	}()
	if err = s.mailboxGrant(g, network.ClipboardSyncPull); err != nil {
		return nil, err
	}
	if after < 0 {
		return nil, wire.ErrEnvelope
	}
	err = s.db.Query(ctx, "SELECT cursor,sender,message_id,expires_at,envelope FROM clipboard_e2ee_mailbox WHERE recipient=? AND cursor>? AND expires_at>? ORDER BY cursor LIMIT ?", []any{g.Subject, after, time.Now().Unix(), pageLimit}, func(rows *sql.Rows) error {
		total := 0
		for rows.Next() {
			var item wire.Item
			var raw []byte
			var sender network.NodeID
			var id string
			var expiry int64
			if err = rows.Scan(&item.Cursor, &sender, &id, &expiry, &raw); err != nil {
				return err
			}
			if len(raw) > maxWire || len(raw) == 0 {
				return wire.ErrEnvelope
			}
			if total+len(raw) > pageBytes {
				break
			}
			if err = json.Unmarshal(raw, &item.Envelope); err != nil {
				return wire.ErrEnvelope
			}
			h := item.Envelope.Header
			if h.Sender != sender || h.Recipient != g.Subject || h.ID != id || h.ExpiresAt != expiry {
				return wire.ErrEnvelope
			}
			if expiry <= time.Now().Unix() {
				continue
			}
			if err = item.Envelope.Validate(time.Now()); err != nil {
				return err
			}
			total += len(raw)
			items = append(items, item)
		}
		if err = rows.Err(); err != nil {
			return err
		}
		if err = s.mailboxGrant(g, network.ClipboardSyncPull); err != nil {
			return err
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return items, nil
}

// PruneExpired is an explicit maintenance operation for the owning server.
// It logically removes expired rows even when there is no write traffic.
// SQLite free pages/backups may retain ciphertext; this is not secure erase.
func (s *Store) PruneExpired(ctx context.Context) (int64, error) {
	tx, err := s.db.BeginTx(ctx)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	result, err := tx.ExecContext(ctx, "DELETE FROM clipboard_e2ee_mailbox WHERE expires_at<=?", time.Now().Unix())
	if err != nil {
		return 0, err
	}
	n, err := result.RowsAffected()
	if err != nil {
		return 0, err
	}
	if err = tx.Commit(); err != nil {
		return 0, err
	}
	return n, nil
}
