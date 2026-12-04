package nativeagentrun

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"time"

	"github.com/madou1217/ai_home/core/usageledger"
)

const historyEventLimit = 1024

func receiptFileStamp(root *os.Root, id string) (string, error) {
	st, err := root.Lstat(filepath.Join(id, "launch.json"))
	if err != nil {
		return "", err
	}
	if !st.Mode().IsRegular() || st.Size() > 4096 {
		return "", ErrInvalid
	}
	return strconv.FormatInt(st.Size(), 10) + ":" + st.ModTime().UTC().Format(time.RFC3339Nano), nil
}

func readStampedReceipt(root *os.Root, id string) (Launch, string, error) {
	before, err := receiptFileStamp(root, id)
	if err != nil {
		return Launch{}, "", err
	}
	l, err := read(root, id)
	if err != nil {
		return Launch{}, "", err
	}
	after, err := receiptFileStamp(root, id)
	if err != nil {
		return Launch{}, "", err
	}
	if before != after {
		return Launch{}, "", ErrHistoryChanged
	}
	return l, after, nil
}

type launchEvent struct {
	Launch
	stamp string
}

// A launch receipt is authoritative. An event is only a bounded, best-effort
// hint written after the receipt closes; the launcher never creates or repairs
// the history database and does not depend on it for success.
func noteHistoryLaunch(home, id string) {
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	path, guard, err := pinHistoryIndex(home)
	if err != nil {
		return
	}
	if guard != nil {
		defer guard.Close()
	}
	db, err := openHistoryIndexAt(ctx, path, true, false, 10)
	if err != nil {
		return
	}
	defer db.Close()
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return
	}
	defer tx.Rollback()
	var appID int
	if err = tx.QueryRowContext(ctx, "PRAGMA application_id").Scan(&appID); err != nil || appID != historyIndexApplicationID {
		return
	}
	var n int
	if err = tx.QueryRowContext(ctx, "SELECT count(*) FROM native_history_launch_events").Scan(&n); err != nil || n >= historyEventLimit {
		return
	}
	if _, err = tx.ExecContext(ctx, "INSERT OR IGNORE INTO native_history_launch_events(run_id) VALUES(?)", id); err != nil {
		return
	}
	_ = tx.Commit()
}

// applyLaunchEvents validates exact directory membership against the previous
// complete index plus pending launch IDs before changing persistent rows.
// Missing events, removals, malformed entries, budget exhaustion and unexpected
// membership all fall back to the authoritative scan. Existing receipts still
// receive periodic full validation and are rechecked before each page is shown.
func applyLaunchEvents(ctx context.Context, tx *sql.Tx, root *os.Root, stamp string, previous historyState) (historyState, bool, error) {
	rows, err := tx.QueryContext(ctx, "SELECT e.run_id,COALESCE(s.stamp,'') FROM native_history_entries e LEFT JOIN native_history_receipt_stamps s ON s.run_id=e.run_id LIMIT ?", historyIndexLimit+1)
	if err != nil {
		return previous, false, err
	}
	known := make(map[string]string)
	for rows.Next() {
		var id, receiptStamp string
		if err = rows.Scan(&id, &receiptStamp); err != nil {
			rows.Close()
			return previous, false, err
		}
		if !usageledger.ValidAgentRunID(id) || receiptStamp == "" || len(known) >= historyIndexLimit {
			rows.Close()
			return previous, false, nil
		}
		known[id] = receiptStamp
	}
	if err = rows.Err(); err != nil {
		rows.Close()
		return previous, false, err
	}
	if err = rows.Close(); err != nil {
		return previous, false, err
	}
	rows, err = tx.QueryContext(ctx, "SELECT run_id FROM native_history_launch_events LIMIT ?", historyEventLimit+1)
	if err != nil {
		return previous, false, err
	}
	pending := make(map[string]launchEvent)
	for rows.Next() {
		var id string
		if err = rows.Scan(&id); err != nil {
			rows.Close()
			return previous, false, err
		}
		if !usageledger.ValidAgentRunID(id) || len(pending) >= historyEventLimit {
			rows.Close()
			return previous, false, nil
		}
		// An event already included by a full scan is harmless.
		if known[id] != "" {
			continue
		}
		l, receiptStamp, e := readStampedReceipt(root, id)
		if e != nil || l.StartedAtMS > 253402300799999 {
			rows.Close()
			return previous, false, nil
		}
		pending[id] = launchEvent{l, receiptStamp}
	}
	if err = rows.Err(); err != nil {
		rows.Close()
		return previous, false, err
	}
	if err = rows.Close(); err != nil {
		return previous, false, err
	}
	if len(pending) == 0 || len(known)+len(pending) > historyIndexLimit {
		return previous, false, nil
	}
	f, err := root.Open(".")
	if err != nil {
		return previous, false, err
	}
	defer f.Close()
	seen := 0
	for {
		entries, e := f.ReadDir(256)
		if e != nil && !errors.Is(e, io.EOF) {
			return previous, false, e
		}
		for _, entry := range entries {
			if err = ctx.Err(); err != nil {
				return previous, false, err
			}
			if !entry.IsDir() || (known[entry.Name()] == "" && pending[entry.Name()].RunID == "") {
				return previous, false, nil
			}
			expected := known[entry.Name()]
			if expected == "" {
				expected = pending[entry.Name()].stamp
			}
			actual, e := receiptFileStamp(root, entry.Name())
			if e != nil || actual != expected {
				return previous, false, nil
			}
			seen++
			if seen > len(known)+len(pending) {
				return previous, false, nil
			}
		}
		if errors.Is(e, io.EOF) || len(entries) == 0 {
			break
		}
	}
	if seen != len(known)+len(pending) {
		return previous, false, nil
	}
	after, err := registryStamp(root)
	if err != nil {
		return previous, false, err
	}
	if after != stamp {
		return previous, false, ErrHistoryChanged
	}
	for _, l := range pending {
		if _, err = tx.ExecContext(ctx, "INSERT INTO native_history_entries(run_id,started_at_ms,provider,account_ref) VALUES(?,?,?,?)", l.RunID, l.StartedAtMS, l.Provider, l.AccountRef); err != nil {
			return previous, false, err
		}
		if _, err = tx.ExecContext(ctx, "INSERT INTO native_history_receipt_stamps(run_id,stamp) VALUES(?,?) ON CONFLICT(run_id) DO UPDATE SET stamp=excluded.stamp", l.RunID, l.stamp); err != nil {
			return previous, false, err
		}
	}
	var nonce [16]byte
	if _, err = rand.Read(nonce[:]); err != nil {
		return previous, false, err
	}
	next := previous
	next.generation = hex.EncodeToString(nonce[:])
	next.stamp = stamp
	// Keep builtAt unchanged so event traffic cannot postpone full validation.
	if _, err = tx.ExecContext(ctx, "UPDATE native_history_state SET generation=?,root_stamp=? WHERE singleton=1", next.generation, next.stamp); err != nil {
		return previous, false, err
	}
	if _, err = tx.ExecContext(ctx, "DELETE FROM native_history_launch_events"); err != nil {
		return previous, false, err
	}
	return next, true, nil
}
