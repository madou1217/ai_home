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
	"sync"
	"time"

	"github.com/madou1217/ai_home/core/usageledger"
	"github.com/madou1217/ai_home/internal/adapters/sqlitefile"
	_ "github.com/madou1217/ai_home/internal/adapters/sqlitemutex"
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
) STRICT;
CREATE TABLE IF NOT EXISTS native_history_launch_events(
 run_id TEXT PRIMARY KEY NOT NULL
) STRICT, WITHOUT ROWID;
CREATE TABLE IF NOT EXISTS native_history_receipt_stamps(
 run_id TEXT PRIMARY KEY NOT NULL, stamp TEXT NOT NULL
) STRICT, WITHOUT ROWID;`

type historyState struct {
	generation, stamp string
	builtAt           int64
	skipped           int
	truncated         bool
}

func openHistoryIndex(ctx context.Context, home string, write bool) (*sql.DB, error) {
	return openHistoryIndexMode(ctx, home, write, write, 750)
}

func openHistoryIndexMode(ctx context.Context, home string, write, create bool, busyMS int) (*sql.DB, error) {
	path, err := activeHistoryIndexPath(home)
	if err != nil {
		return nil, err
	}
	return openHistoryIndexAt(ctx, path, write, create, busyMS)
}

func openHistoryIndexAt(ctx context.Context, path string, write, create bool, busyMS int) (*sql.DB, error) {
	if err := validateIndexSidecars(path); err != nil {
		return nil, err
	}
	if create {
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
	q.Add("_pragma", "busy_timeout("+strconv.Itoa(busyMS)+")")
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
		if !write {
			return nil
		}
		// Repair missing derived objects only in a positively identified index.
		// Do not replace the database file or touch unknown objects.
		var n int
		if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM sqlite_schema WHERE
 (type='table' AND name IN ('native_history_entries','native_history_state'))
 OR (type='index' AND name='native_history_order')`).Scan(&n); err != nil {
			return err
		}
		if n == 3 {
			_, err := tx.ExecContext(ctx, historyIndexSchema)
			return err
		}
		if _, err := tx.ExecContext(ctx, historyIndexSchema); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx, "DELETE FROM native_history_state")
		return err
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
	var truncated int
	err := tx.QueryRowContext(ctx, `SELECT generation,root_stamp,built_at_ms,skipped,truncated FROM native_history_state WHERE singleton=1`).Scan(&s.generation, &s.stamp, &s.builtAt, &s.skipped, &truncated)
	if errors.Is(err, sql.ErrNoRows) {
		return historyState{}, nil
	}
	if err != nil {
		return s, err
	}
	if !generationPattern.MatchString(s.generation) || s.skipped < 0 || s.skipped > historyIndexLimit || s.builtAt <= 0 || (truncated != 0 && truncated != 1) {
		return historyState{}, ErrInvalid
	}
	s.truncated = truncated == 1
	return s, nil
}

func registryStamp(root *os.Root) (string, error) {
	st, err := root.Stat(".")
	if err != nil {
		return "", err
	}
	return st.ModTime().UTC().Format(time.RFC3339Nano), nil
}

const historyScanWorkers = 8

func inspectHistoryBatch(ctx context.Context, root *os.Root, entries []fs.DirEntry) ([]launchEvent, error) {
	results := make([]launchEvent, len(entries))
	workers := min(historyScanWorkers, len(entries))
	var wg sync.WaitGroup
	for worker := 0; worker < workers; worker++ {
		wg.Add(1)
		go func(worker int) {
			defer wg.Done()
			for i := worker; i < len(entries); i += workers {
				if ctx.Err() != nil {
					return
				}
				entry := entries[i]
				if !entry.IsDir() || !usageledger.ValidAgentRunID(entry.Name()) {
					continue
				}
				l, stamp, err := readStampedReceipt(root, entry.Name())
				if err == nil && l.StartedAtMS <= 253402300799999 {
					results[i] = launchEvent{l, stamp}
				}
			}
		}(worker)
	}
	wg.Wait()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	valid := results[:0]
	for _, r := range results {
		if r.RunID != "" {
			valid = append(valid, r)
		}
	}
	return valid, nil
}

func rebuildHistoryIndex(ctx context.Context, tx *sql.Tx, root *os.Root, stamp string, previous historyState) (historyState, error) {
	var s historyState
	// Stage a bounded, verified snapshot. Reconcile only changed persistent
	// rows after the walk succeeds; all receipts and usage facts stay untouched.
	if _, err := tx.ExecContext(ctx, `CREATE TEMP TABLE native_history_scan(
 run_id TEXT PRIMARY KEY NOT NULL, started_at_ms INTEGER NOT NULL,
 provider TEXT NOT NULL, account_ref TEXT NOT NULL, stamp TEXT NOT NULL
 ) STRICT, WITHOUT ROWID`); err != nil {
		return s, err
	}
	f, err := root.Open(".")
	if err != nil {
		return s, err
	}
	defer f.Close()
	examined := 0
	for {
		entries, e := f.ReadDir(256)
		if e != nil && !errors.Is(e, io.EOF) {
			return s, e
		}
		if remaining := historyIndexLimit - examined; len(entries) > remaining {
			entries = entries[:remaining]
			s.truncated = true
		}
		examined += len(entries)
		// Read independently verified receipts with bounded parallelism,
		// then stage one SQLite batch in the existing transaction.
		// No worker writes to the index or retains data across batches.
		receipts, err := inspectHistoryBatch(ctx, root, entries)
		if err != nil {
			return s, err
		}
		s.skipped += len(entries) - len(receipts)
		if len(receipts) != 0 {
			args := make([]any, 0, 5*len(receipts))
			for _, r := range receipts {
				args = append(args, r.RunID, r.StartedAtMS, r.Provider, r.AccountRef, r.stamp)
			}
			values := strings.TrimSuffix(strings.Repeat("(?,?,?,?,?),", len(receipts)), ",")
			if _, err := tx.ExecContext(ctx, "INSERT INTO native_history_scan(run_id,started_at_ms,provider,account_ref,stamp) VALUES"+values, args...); err != nil {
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
	// Replace the inspected subset, including stale/missing receipts, but
	// avoid rewriting unchanged rows and their secondary index entries.
	removed, err := tx.ExecContext(ctx, `DELETE FROM native_history_entries
 WHERE NOT EXISTS (SELECT 1 FROM native_history_scan s WHERE s.run_id=native_history_entries.run_id)`)
	if err != nil {
		return s, err
	}
	updated, err := tx.ExecContext(ctx, `INSERT INTO native_history_entries(run_id,started_at_ms,provider,account_ref)
 SELECT run_id,started_at_ms,provider,account_ref FROM native_history_scan WHERE true
 ON CONFLICT(run_id) DO UPDATE SET started_at_ms=excluded.started_at_ms,provider=excluded.provider,account_ref=excluded.account_ref
 WHERE native_history_entries.started_at_ms<>excluded.started_at_ms
 OR native_history_entries.provider<>excluded.provider OR native_history_entries.account_ref<>excluded.account_ref`)
	if err != nil {
		return s, err
	}
	deleted, err := removed.RowsAffected()
	if err != nil {
		return s, err
	}
	changed, err := updated.RowsAffected()
	if err != nil {
		return s, err
	}
	// Unchanged snapshots retain their generation, so a periodic refresh
	// does not invalidate another reader's pagination.
	s.generation = previous.generation
	if s.generation == "" || deleted != 0 || changed != 0 || previous.skipped != s.skipped || previous.truncated != s.truncated {
		var nonce [16]byte
		if _, err := rand.Read(nonce[:]); err != nil {
			return s, err
		}
		s.generation = hex.EncodeToString(nonce[:])
	}
	s.stamp = stamp
	s.builtAt = time.Now().UnixMilli()
	if _, err = tx.ExecContext(ctx, `DELETE FROM native_history_receipt_stamps WHERE NOT EXISTS
 (SELECT 1 FROM native_history_scan s WHERE s.run_id=native_history_receipt_stamps.run_id);
 INSERT INTO native_history_receipt_stamps(run_id,stamp)
 SELECT run_id,stamp FROM native_history_scan WHERE true
 ON CONFLICT(run_id) DO UPDATE SET stamp=excluded.stamp WHERE native_history_receipt_stamps.stamp<>excluded.stamp`); err != nil {
		return s, err
	}
	if _, err = tx.ExecContext(ctx, "DELETE FROM native_history_launch_events"); err != nil {
		return s, err
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO native_history_state(singleton,generation,root_stamp,built_at_ms,skipped,truncated) VALUES(1,?,?,?,?,?)
 ON CONFLICT(singleton) DO UPDATE SET generation=excluded.generation,root_stamp=excluded.root_stamp,built_at_ms=excluded.built_at_ms,skipped=excluded.skipped,truncated=excluded.truncated`, s.generation, s.stamp, s.builtAt, s.skipped, s.truncated)
	return s, err
}

// HistoryPage reconciles on a fresh request and reads a bounded indexed
// page on continuation. The directory stamp is a cache hint, not authority:
// refresh also reconciles after one minute. No launch path depends on it.
func HistoryPage(ctx context.Context, home, rawCursor string) (usageledger.RunHistory, error) {
	if _, err := parseHistoryCursor(rawCursor); err != nil {
		return usageledger.RunHistory{}, err
	}
	path, guard, err := pinHistoryIndex(home)
	if err != nil {
		return usageledger.RunHistory{}, err
	}
	if guard != nil {
		defer guard.Close()
	}
	return historyPageAt(ctx, home, rawCursor, path)
}

func historyPageAt(ctx context.Context, home, rawCursor, indexPath string) (usageledger.RunHistory, error) {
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
	var db *sql.DB
	if indexPath == "" {
		db, err = openHistoryIndex(ctx, home, fresh)
	} else {
		db, err = openHistoryIndexAt(ctx, indexPath, fresh, fresh, 750)
	}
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
	if errors.Is(err, ErrInvalid) {
		if !fresh {
			return out, ErrHistoryChanged
		}
		// A malformed cache state is recoverable from launch receipts.
		state = historyState{}
	} else if err != nil {
		return out, err
	}
	if fresh {
		stamp, e := registryStamp(root)
		if e != nil {
			return out, e
		}
		age := time.Now().UnixMilli() - state.builtAt
		var hasEvents bool
		if err := tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM native_history_launch_events)").Scan(&hasEvents); err != nil {
			return out, err
		}
		// Events also invalidate the freshness hint on filesystems where two
		// directory updates can have the same modification timestamp.
		if state.generation == "" || state.stamp != stamp || hasEvents || age < 0 || age >= 60000 || state.skipped > 0 {
			applied := false
			if state.generation != "" && hasEvents && age >= 0 && age < 60000 && state.skipped == 0 && !state.truncated {
				state, applied, err = applyLaunchEvents(ctx, tx, root, stamp, state)
				if err != nil {
					return out, err
				}
			}
			if !applied {
				state, err = rebuildHistoryIndex(ctx, tx, root, stamp, state)
				if err != nil {
					return out, err
				}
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
