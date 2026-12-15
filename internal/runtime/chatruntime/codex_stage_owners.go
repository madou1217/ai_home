package chatruntime

import (
	"context"
	"database/sql"
	"os/exec"
	"strings"
	"unicode/utf8"
)

// Consecutive tool frames used to read and decode the entire transcript for
// each INSERT, under the database writer lock. Keep only the bidirectional
// ownership index, not permission to append or any command/output content.
// A new delivery, even on the same native thread, must start cold.
const maxStageToolPairs = 4096

type stageToolOwners struct {
	guard                              *ToolHistoryIntegrityGuard
	pipe                               *exec.Cmd
	account, thread, native, turn, run string
	seq                                int64
	stamp                              stageOwnerStamp
	compact                            bool
}

type stageOwnerStamp struct {
	connection           string
	dataVersion, changes int64
}

// data_version covers OTHER connections, including history compaction by
// another process. total_changes covers this connection. Neither counter is
// comparable across pool reconnects. The one-row marker lives only in temp
// and disappears with the physical connection. No permanent schema change.
// Do not swallow an SQL error as a cache miss: SQLite may already have
// rolled the transaction back. No more statements may execute on that Tx.
func readStageOwnerStamp(ctx context.Context, tx *sql.Tx) (s stageOwnerStamp, err error) {
	if err = tx.QueryRowContext(ctx, `PRAGMA main.data_version`).Scan(&s.dataVersion); err != nil {
		return s, err
	}
	err = tx.QueryRowContext(ctx, `SELECT nonce, total_changes() FROM temp.aih_stage_owner_connection`).Scan(&s.connection, &s.changes)
	return s, err
}

// Called only after the original account and both turn generations have
// been authenticated inside BEGIN IMMEDIATE. Take exclusive ownership, never
// mutate a published map. Any miss simply uses the original full guard.
func (w *stageProjection) takeToolOwners(ctx context.Context, tx *sql.Tx, db *Database, current *Session, draft EventDraft) (*stageToolOwners, error) {
	old := w.registration.owners.Swap(nil)
	pipe, _ := ctx.Value(codexRPCConnectionKey{}).(*exec.Cmd)
	item, _ := draft.Payload["item"].(map[string]any)
	if _, tool := toolIntegrityKinds[asString(item["kind"])]; !tool || pipe == nil || current.LastEventSeq < 128 {
		return nil, nil
	}
	switch draft.Type {
	case "timeline.item.started", "timeline.item.updated", "timeline.item.completed":
	default:
		return nil, nil
	}
	if _, err := tx.ExecContext(ctx, `CREATE TEMP TABLE IF NOT EXISTS aih_stage_owner_connection AS SELECT hex(randomblob(16)) AS nonce`); err != nil {
		return nil, err
	}
	stamp, err := readStageOwnerStamp(ctx, tx)
	if err != nil {
		return nil, err
	}
	if len(stamp.connection) != 32 || stamp.changes < 0 {
		return nil, nil
	}
	if old != nil && old.guard.db == db && old.guard.sessionID == current.SessionID && old.pipe == pipe &&
		old.account == current.ExecutionAccountRef && old.thread == w.thread && old.native == w.native &&
		old.turn == draft.TurnID && old.run == draft.RunID && old.seq == current.LastEventSeq && old.stamp == stamp {
		return old, nil
	}
	return &stageToolOwners{
		guard: newToolHistoryIntegrityGuard(db, current.SessionID), pipe: pipe, account: current.ExecutionAccountRef,
		thread: w.thread, native: w.native, turn: draft.TurnID, run: draft.RunID, seq: current.LastEventSeq, stamp: stamp,
	}, nil
}

func boundedOwnerID(id string) bool {
	return id != "" && len(id) <= 256 && utf8.ValidString(id) && strings.TrimSpace(id) == id
}

// A cold read can contain old unpaired rows and arbitrarily long IDs. Do
// not retain those or string slices backed by large legacy fields. The guard
// still validates them on this call, exactly as it did without a cache.
func (c *stageToolOwners) retainPairs() bool {
	g := c.guard
	if !g.loaded || len(g.legacyUnpairedItems) != 0 || len(g.itemsByCallID) > maxStageToolPairs || len(g.itemsByCallID) != len(g.callIDsByItem) {
		return false
	}
	byCall, byItem := make(map[string]string, len(g.itemsByCallID)), make(map[string]string, len(g.callIDsByItem))
	for call, id := range g.itemsByCallID {
		if !boundedOwnerID(id) || !boundedOwnerID(call) || g.callIDsByItem[id] != call {
			return false
		}
		id, call = strings.Clone(id), strings.Clone(call)
		byCall[call], byItem[id] = id, call
	}
	g.itemsByCallID, g.callIDsByItem = byCall, byItem
	c.compact = true
	return true
}

// Only a canonical pair and exactly the event INSERT + session UPDATE can
// extend this prefix. Extra writes (including derived events), noncanonical
// keys, legacy upgrades and ambiguous results force a fresh read next time.
func (c *stageToolOwners) afterAppend(ctx context.Context, tx *sql.Tx, ev EventEnvelope) (*stageToolOwners, error) {
	if c == nil || ev.Seq != c.seq+1 || ev.SessionID != c.guard.sessionID {
		return nil, nil
	}
	item, _ := ev.Payload["item"].(map[string]any)
	detail, _ := item["detail"].(map[string]any)
	id, _ := item["id"].(string)
	call, _ := detail["callId"].(string)
	if _, tool := toolIntegrityKinds[asString(item["kind"])]; !tool || id != ev.ItemID || !boundedOwnerID(call) || !boundedOwnerID(id) || c.guard.itemsByCallID[call] != id || c.guard.callIDsByItem[id] != call {
		return nil, nil
	}
	stamp, err := readStageOwnerStamp(ctx, tx)
	if err != nil {
		return nil, err
	}
	c.stamp.changes += 2
	if stamp != c.stamp || len(c.guard.itemsByCallID) > maxStageToolPairs {
		return nil, nil
	}
	if !c.compact {
		if !c.retainPairs() {
			return nil, nil
		}
	} else {
		// Only this one pair could have changed since we took exclusive ownership.
		// Replace both keys as well as values to detach any backing input buffers.
		delete(c.guard.itemsByCallID, call)
		delete(c.guard.callIDsByItem, id)
		call, id = strings.Clone(call), strings.Clone(id)
		c.guard.itemsByCallID[call], c.guard.callIDsByItem[id] = id, call
	}
	c.seq = ev.Seq
	return c, nil
}
