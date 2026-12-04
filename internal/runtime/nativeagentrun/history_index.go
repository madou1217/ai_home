package nativeagentrun

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"errors"
	"io"
	"io/fs"
	"os"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/madou1217/ai_home/core/usageledger"
	"github.com/madou1217/ai_home/internal/adapters/sqlitefile"
	_ "modernc.org/sqlite"
)

// This disposable, private index is not a registration or usage authority.
// Only explicit first-page history requests reconcile the immutable receipts.
// Subsequent pages use the same index generation; never mix generations.
const historyIndexApplicationID = 1095321666
const historyIndexLimit = 65536
const historyOrder = "native_started_desc"

var generationPattern = regexp.MustCompile(`^[0-9a-f]{32}$`)
var ErrHistoryChanged = errors.New("native_history_changed")

type historyCursor struct {
	generation string
	at         int64
	id         string
}

func parseHistoryCursor(raw string) (historyCursor, error) {
	if raw == "" {
		return historyCursor{}, nil
	}
	parts := strings.Split(raw, ".")
	if len(parts) != 4 || parts[0] != "n1" || !generationPattern.MatchString(parts[1]) {
		return historyCursor{}, ErrInvalid
	}
	at, err := strconv.ParseInt(parts[2], 10, 64)
	if err != nil || at < 0 || strconv.FormatInt(at, 10) != parts[2] || at > 253402300799999 {
		return historyCursor{}, ErrInvalid
	}
	if at == 0 && parts[3] == "-" {
		return historyCursor{generation: parts[1]}, nil
	}
	if at == 0 || !usageledger.ValidAgentRunID(parts[3]) {
		return historyCursor{}, ErrInvalid
	}
	return historyCursor{parts[1], at, parts[3]}, nil
}

func ValidHistoryCursor(raw string) bool {
	c, err := parseHistoryCursor(raw)
	return err == nil && c.generation != ""
}
func (c historyCursor) encode() string {
	id := c.id
	if c.at == 0 {
		id = "-"
	}
	return "n1." + c.generation + "." + strconv.FormatInt(c.at, 10) + "." + id
}

const historyIndexSchema = `
CREATE TABLE IF NOT EXISTS native_history_entries(
 run_id TEXT PRIMARY KEY NOT NULL,
 started_at_ms INTEGER NOT NULL,
 provider TEXT NOT NULL,
 account_ref TEXT NOT NULL
) STRICT, WITHOUT ROWID;
CREATE INDEX IF NOT EXISTS native_history_order ON native_history_entries(started_at_ms DESC,run_id DESC);
CREATE TABLE IF NOT EXISTS native_history_state(
 singleton INTEGER PRIMARY KEY CHECK(singleton=1),
 generation TEXT NOT NULL, root_stamp TEXT NOT NULL,
 built_at_ms INTEGER NOT NULL, skipped INTEGER NOT NULL, truncated INTEGER NOT NULL
) STRICT;`

type historyState struct {
	generation, stamp string
	builtAt           int64
	skipped           int
	truncated         bool
}

func openHistoryIndex(ctx context.Context, home string, write bool) (*sql.DB, error) {
	path := base(home) + ".history.sqlite"
	if write {
		f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
		if err == nil {
			if err = f.Close(); err != nil {
				return nil, err
			}
		} else if !errors.Is(err, fs.ErrExist) {
			return nil, err
		}
	}
	st, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if !st.Mode().IsRegular() {
		return nil, ErrInvalid
	}
	u := sqlitefile.URL(path)
	q := u.Query()
	if write {
		q.Set("mode", "rw")
		q.Set("_txlock", "immediate")
	} else {
		q.Set("mode", "ro")
	}
	q.Add("_pragma", "busy_timeout(750)")
	u.RawQuery = q.Encode()
	db, err := sql.Open("sqlite", u.String())
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	db.SetMaxIdleConns(1)
	if err = db.PingContext(ctx); err != nil {
		db.Close()
		return nil, err
	}
	return db, nil
}

func ensureHistoryIndex(ctx context.Context, tx *sql.Tx, write bool) error {
	var id int
	if err := tx.QueryRowContext(ctx, "PRAGMA application_id").Scan(&id); err != nil {
		return err
	}
	if id == historyIndexApplicationID {
		return nil
	}
	if id != 0 || !write {
		return ErrInvalid
	}
	var n int
	if err := tx.QueryRowContext(ctx, "SELECT count(*) FROM sqlite_schema WHERE name NOT LIKE 'sqlite_%'").Scan(&n); err != nil {
		return err
	}
	if n != 0 {
		return ErrInvalid
	}
	if _, err := tx.ExecContext(ctx, historyIndexSchema); err != nil {
		return err
	}
	_, err := tx.ExecContext(ctx, "PRAGMA application_id = 1095321666")
	return err
}

func loadHistoryState(ctx context.Context, tx *sql.Tx) (historyState, error) {
	var s historyState
	err := tx.QueryRowContext(ctx, `SELECT generation,root_stamp,built_at_ms,skipped,truncated FROM native_history_state WHERE singleton=1`).Scan(&s.generation, &s.stamp, &s.builtAt, &s.skipped, &s.truncated)
	if errors.Is(err, sql.ErrNoRows) {
		return historyState{}, nil
	}
	if err != nil {
		return s, err
	}
	if !generationPattern.MatchString(s.generation) || s.skipped < 0 || s.skipped > historyIndexLimit || s.builtAt <= 0 {
		return historyState{}, ErrInvalid
	}
	return s, nil
}

func registryStamp(root *os.Root) (string, error) {
	st, err := root.Stat(".")
	if err != nil {
		return "", err
	}
	return st.ModTime().UTC().Format(time.RFC3339Nano), nil
}

func rebuildHistoryIndex(ctx context.Context, tx *sql.Tx, root *os.Root, stamp string) (historyState, error) {
	var s historyState
	// Only this derived table is replaced. The receipt registry and all
	// correlation/usage facts remain untouched.
	if _, err := tx.ExecContext(ctx, "DELETE FROM native_history_entries"); err != nil {
		return s, err
	}
	f, err := root.Open(".")
	if err != nil {
		return s, err
	}
	defer f.Close()
	stmt, err := tx.PrepareContext(ctx, `INSERT INTO native_history_entries(run_id,started_at_ms,provider,account_ref) VALUES(?,?,?,?)`)
	if err != nil {
		return s, err
	}
	defer stmt.Close()
	examined := 0
	for {
		entries, e := f.ReadDir(256)
		if e != nil && !errors.Is(e, io.EOF) {
			return s, e
		}
		for _, entry := range entries {
			if err := ctx.Err(); err != nil {
				return s, err
			}
			if examined == historyIndexLimit {
				s.truncated = true
				break
			}
			examined++
			if !entry.IsDir() || !usageledger.ValidAgentRunID(entry.Name()) {
				s.skipped++
				continue
			}
			l, e := read(root, entry.Name())
			if e != nil || l.StartedAtMS > 253402300799999 {
				s.skipped++
				continue
			}
			if _, err := stmt.ExecContext(ctx, l.RunID, l.StartedAtMS, l.Provider, l.AccountRef); err != nil {
				return s, err
			}
		}
		if s.truncated || errors.Is(e, io.EOF) || len(entries) == 0 {
			break
		}
	}
	after, err := registryStamp(root)
	if err != nil {
		return s, err
	}
	// If registration raced this walk, don't certify the generation. An
	// incomplete receipt is also explicit, and next refresh can reconcile it.
	if after != stamp {
		return s, ErrHistoryChanged
	}
	var nonce [16]byte
	if _, err := rand.Read(nonce[:]); err != nil {
		return s, err
	}
	s.generation = hex.EncodeToString(nonce[:])
	s.stamp = stamp
	s.builtAt = time.Now().UnixMilli()
	_, err = tx.ExecContext(ctx, `INSERT INTO native_history_state(singleton,generation,root_stamp,built_at_ms,skipped,truncated) VALUES(1,?,?,?,?,?)
 ON CONFLICT(singleton) DO UPDATE SET generation=excluded.generation,root_stamp=excluded.root_stamp,built_at_ms=excluded.built_at_ms,skipped=excluded.skipped,truncated=excluded.truncated`, s.generation, s.stamp, s.builtAt, s.skipped, s.truncated)
	return s, err
}

// HistoryPage reconciles on a fresh request and reads a bounded indexed
// page on continuation. The directory stamp is a cache hint, not authority:
// refresh also reconciles after one minute. No launch path depends on it.
func HistoryPage(ctx context.Context, home, rawCursor string) (usageledger.RunHistory, error) {
	out := usageledger.RunHistory{Entries: make([]usageledger.RunHistoryEntry, 0), Order: historyOrder}
	cursor, err := parseHistoryCursor(rawCursor)
	if err != nil {
		return out, err
	}
	fresh := cursor.generation == ""
	root, err := open(home, false)
	if errors.Is(err, fs.ErrNotExist) {
		if fresh {
			return out, nil
		}
		return out, ErrHistoryChanged
	}
	if err != nil {
		return out, err
	}
	defer root.Close()
	db, err := openHistoryIndex(ctx, home, fresh)
	if errors.Is(err, fs.ErrNotExist) && !fresh {
		return out, ErrHistoryChanged
	}
	if err != nil {
		return out, err
	}
	defer db.Close()
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return out, err
	}
	defer tx.Rollback()
	if err = ensureHistoryIndex(ctx, tx, fresh); err != nil {
		return out, err
	}
	state, err := loadHistoryState(ctx, tx)
	if err != nil {
		return out, err
	}
	if fresh {
		stamp, e := registryStamp(root)
		if e != nil {
			return out, e
		}
		age := time.Now().UnixMilli() - state.builtAt
		if state.generation == "" || state.stamp != stamp || age < 0 || age >= 60000 || state.skipped > 0 {
			state, err = rebuildHistoryIndex(ctx, tx, root, stamp)
			if err != nil {
				return out, err
			}
		}
		cursor.generation = state.generation
	} else if cursor.generation != state.generation {
		return out, ErrHistoryChanged
	}
	out.IndexSkipped = state.skipped
	out.IndexTruncated = state.truncated
	out.FirstCursor = historyCursor{generation: state.generation}.encode()
	query := `SELECT run_id,started_at_ms,provider,account_ref FROM native_history_entries`
	args := []any{}
	if cursor.at != 0 {
		query += " WHERE (started_at_ms,run_id)<(?,?)"
		args = append(args, cursor.at, cursor.id)
	}
	query += " ORDER BY started_at_ms DESC,run_id DESC LIMIT ?"
	args = append(args, usageledger.RunHistoryLimit+1)
	rows, err := tx.QueryContext(ctx, query, args...)
	if err != nil {
		return out, err
	}
	var last historyCursor
	for rows.Next() {
		var l Launch
		if err = rows.Scan(&l.RunID, &l.StartedAtMS, &l.Provider, &l.AccountRef); err != nil {
			rows.Close()
			return out, err
		}
		if out.Examined == usageledger.RunHistoryLimit {
			out.ResultTruncated = true
			out.NextCursor = last.encode()
			break
		}
		out.Examined++
		last = historyCursor{state.generation, l.StartedAtMS, l.RunID}
		if !l.valid() || l.StartedAtMS > 253402300799999 {
			rows.Close()
			return out, ErrInvalid
		}
		// Verify the indexed row against the authoritative receipt before
		// exposing it. Manual deletion/edit does not turn a cache into a claim.
		actual, e := read(root, l.RunID)
		if e != nil || actual != l {
			out.Skipped++
			continue
		}
		out.Entries = append(out.Entries, usageledger.RunHistoryEntry{RunID: l.RunID, AtMS: l.StartedAtMS, Provider: l.Provider, AccountRef: l.AccountRef})
	}
	if err = rows.Err(); err != nil {
		rows.Close()
		return out, err
	}
	if err = rows.Close(); err != nil {
		return out, err
	}
	return out, tx.Commit()
}
