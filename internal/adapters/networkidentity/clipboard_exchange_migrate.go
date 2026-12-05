package networkidentity

import (
	"context"
	"database/sql"
	"errors"

	"github.com/madou1217/ai_home/core/network"
)

const migratedExchangeColumn = "exchange_authority INTEGER NOT NULL DEFAULT 1 CHECK(typeof(exchange_authority)='integer' AND exchange_authority=1)"
const migratedConfirmedColumn = "confirmed_authority INTEGER NOT NULL DEFAULT 1 CHECK(typeof(confirmed_authority)='integer' AND confirmed_authority=1)"

func deleteMigratedExchanges(ctx context.Context, tx *sql.Tx) error {
	for _, step := range []struct {
		table, column, predicate string
	}{
		{"clipboard_confirmed_history", migratedConfirmedColumn, "EXISTS(SELECT 1 FROM main.clipboard_exchange_history h WHERE h.node_id=clipboard_confirmed_history.node_id AND h.exchange_id=clipboard_confirmed_history.exchange_id AND h.archived=1)"},
		{"clipboard_exchange_history", migratedExchangeColumn, "archived=1"},
	} {
		var n int64
		if e := tx.QueryRowContext(ctx, "SELECT count(*) FROM main."+step.table+" WHERE "+step.predicate).Scan(&n); e != nil || n > exchangeArchiveTotal {
			return ErrHistoryIndex
		}
		if _, e := tx.ExecContext(ctx, "ALTER TABLE main."+step.table+" ADD COLUMN "+step.column); e != nil {
			return e
		}
		r, e := tx.ExecContext(ctx, "DELETE FROM main."+step.table+" WHERE "+step.predicate)
		if e != nil {
			return e
		}
		removed, e := r.RowsAffected()
		if e != nil || removed != n {
			return ErrHistoryIndex
		}
	}
	return nil
}
func absentHistoryTuple(ctx context.Context, tx identityTx, q string, args ...any) error {
	var n int
	if e := tx.QueryRowContext(ctx, q, args...).Scan(&n); e != nil {
		return e
	}
	if n != 0 {
		return ErrHistoryIndex
	}
	return nil
}

// Only the stale-head metadata path consumes this positive confirmation.
// It cannot provide a secret, authorize a fresh key or authenticate old ciphertext.
func readConfirmedHistory(ctx context.Context, tx identityTx, peer network.NodeID, id string) (le, pe, lg, pg uint64, expiry int64, err error) {
	if h := historyForTx(tx); h != nil && h.migratedExchanges {
		if _, hit, e := indexedExchange(ctx, tx, peer, id); e != nil {
			err = e
			return
		} else if hit {
			v, ok, e := h.confirmedValue(ctx, string(peer), id)
			if e != nil {
				err = e
				return
			}
			if !ok {
				return 0, 0, 0, 0, 0, ErrHistoryIndex
			}
			if err = verifyIndexedConfirmed(ctx, tx, peer, id); err != nil {
				return
			}
			return uint64(v.le), uint64(v.pe), uint64(v.lg), uint64(v.pg), v.expiry, nil
		}
	}
	err = tx.QueryRowContext(ctx, "SELECT local_epoch,peer_epoch,local_generation,peer_generation,expires_at FROM main.clipboard_confirmed_history WHERE node_id=? AND exchange_id=?", peer, id).Scan(&le, &pe, &lg, &pg, &expiry)
	return
}

// Exact archive coverage was proved before migration. Afterwards, all
// archived IDs must be absent from local exchange/confirmation tables.
// Current key/stage/commit references may never point into this set.
func (h *historyIndex) reconcileExternalExchanges(ctx context.Context, db *sql.DB) (err error) {
	if len(h.exchange) > exchangeArchiveTotal {
		return ErrHistoryIndex
	}
	if e := verifyExchangeSeed(ctx, db); e != nil {
		return e
	}
	if h.disk == nil {
		counts := map[string]int{}
		for k, v := range h.exchange {
			if e := ctx.Err(); e != nil {
				return e
			}
			if !network.ValidNodeID(network.NodeID(k[0])) || !validHistoricalExchangeID(k[1]) || v < 0 || v > 1<<62 {
				return ErrHistoryIndex
			}
			counts[k[0]]++
			if counts[k[0]] > h.archivePrincipalLimit(exchangeArchivePerPeer) {
				return ErrHistoryIndex
			}
		}
		for k := range h.confirmed {
			if v, ok := h.exchange[k]; !ok || v != 0 {
				return ErrHistoryIndex
			}
		}
	} else if h.disk.counts[1] > exchangeArchiveTotal {
		return ErrHistoryIndex
	}
	local := map[[2]string]int64{}
	active := map[string]int{}
	rows, e := db.QueryContext(ctx, `SELECT CASE WHEN typeof(node_id)='text' AND octet_length(node_id)=71 THEN node_id ELSE '' END,
 CASE WHEN typeof(exchange_id)='text' AND octet_length(exchange_id)=32 THEN exchange_id ELSE '' END,
 CASE WHEN typeof(aborted_epoch)='integer' THEN aborted_epoch ELSE -1 END,
 CASE WHEN typeof(archived)='integer' THEN archived ELSE -1 END FROM main.clipboard_exchange_history LIMIT ?`, clipboardExchangeHistoryTotal+1)
	if e != nil {
		return e
	}
	for rows.Next() {
		var k [2]string
		var epoch, archived int64
		if e = rows.Scan(&k[0], &k[1], &epoch, &archived); e != nil {
			rows.Close()
			return e
		}
		if !network.ValidNodeID(network.NodeID(k[0])) || !validHistoricalExchangeID(k[1]) || epoch < 0 || epoch > 1<<62 || archived != 0 {
			rows.Close()
			return ErrHistoryIndex
		}
		if _, hit, e := h.exchangeValue(ctx, k[0], k[1]); e != nil {
			rows.Close()
			return e
		} else if hit {
			rows.Close()
			return ErrHistoryIndex
		}
		local[k] = epoch
		active[k[0]]++
		if len(local) > clipboardExchangeHistoryTotal || active[k[0]] > clipboardExchangeHistoryPerPeer {
			rows.Close()
			return ErrHistoryIndex
		}
	}
	if e = errors.Join(rows.Err(), rows.Close()); e != nil {
		return e
	}
	q := "SELECT c.node_id,c.exchange_id,c.local_epoch,c.peer_epoch,c.local_generation,c.peer_generation,c.expires_at FROM main.clipboard_confirmed_history c"
	rows, e = db.QueryContext(ctx, boundedArchiveQuery(q, "nmiiiii")+" LIMIT 65537")
	if e != nil {
		return e
	}
	n := 0
	for rows.Next() {
		v := make([]any, 7)
		args := make([]any, 7)
		for i := range v {
			args[i] = &v[i]
		}
		if e = rows.Scan(args...); e != nil {
			rows.Close()
			return e
		}
		for i, t := range "nmiiiii" {
			if !archiveField(v[i], byte(t)) {
				rows.Close()
				return ErrHistoryIndex
			}
		}
		if !validMetadataArchiveRow("confirmed", v) {
			rows.Close()
			return ErrHistoryIndex
		}
		k := [2]string{v[0].(string), v[1].(string)}
		epoch, ok := local[k]
		n++
		if !ok || epoch != 0 || n > clipboardExchangeHistoryTotal {
			rows.Close()
			return ErrHistoryIndex
		}
	}
	if e = errors.Join(rows.Err(), rows.Close()); e != nil {
		return e
	}
	for _, table := range []string{"clipboard_peer_keys", "clipboard_key_stages", "clipboard_key_commits", "clipboard_key_recoveries"} {
		// Legacy exchange columns may contain BLOBs which readers scan as strings.
		// Recovery receipts may refer to an external aborted exchange after a
		// legitimate explicit recovery. Such a receipt must match its abort epoch.
		prior := "0"
		if table == "clipboard_key_recoveries" {
			prior = "CASE WHEN typeof(prior_epoch)='integer' THEN prior_epoch ELSE -1 END"
		}
		rows, e = db.QueryContext(ctx, "SELECT CASE WHEN typeof(node_id)='text' AND octet_length(node_id)=71 THEN node_id ELSE '' END,CASE WHEN typeof(exchange_id) IN ('text','blob') AND octet_length(exchange_id)=32 THEN CAST(exchange_id AS TEXT) ELSE '' END,"+prior+" FROM main."+table+" LIMIT 65537")
		if e != nil {
			return e
		}
		n = 0
		for rows.Next() {
			var k [2]string
			var epoch int64
			if e = rows.Scan(&k[0], &k[1], &epoch); e != nil {
				rows.Close()
				return e
			}
			n++
			if n > clipboardExchangeHistoryTotal || !network.ValidNodeID(network.NodeID(k[0])) || !validHistoricalExchangeID(k[1]) {
				rows.Close()
				return ErrHistoryIndex
			}
			if table == "clipboard_key_recoveries" && (epoch <= 0 || epoch >= 1<<62) {
				rows.Close()
				return ErrHistoryIndex
			}
			if v, hit, e := h.exchangeValue(ctx, k[0], k[1]); e != nil {
				rows.Close()
				return e
			} else if hit {
				if table != "clipboard_key_recoveries" || epoch <= 0 || v != epoch {
					rows.Close()
					return ErrHistoryIndex
				}
			} else if v, ok := local[k]; !ok || (table != "clipboard_key_recoveries" && v != 0) {
				rows.Close()
				return ErrHistoryIndex
			}
		}
		if e = errors.Join(rows.Err(), rows.Close()); e != nil {
			return e
		}
	}
	return ctx.Err()
}

// A migrated image must never enter the legacy seed path, even if an
// externally re-enrolled image loses the one-time migration marker.
func verifyExchangeSeed(ctx context.Context, q schemaFenceQueryer) error {
	var ddl string
	if e := q.QueryRowContext(ctx, "SELECT sql FROM main.sqlite_schema WHERE name='clipboard_exchange_history_migration' AND type='table'").Scan(&ddl); e != nil || ddl != "CREATE TABLE clipboard_exchange_history_migration (id INTEGER PRIMARY KEY CHECK(id=1))" {
		return ErrHistoryIndex
	}
	var n int
	if e := q.QueryRowContext(ctx, "SELECT count(*) FROM main.sqlite_schema WHERE lower(tbl_name)='clipboard_exchange_history_migration'").Scan(&n); e != nil || n != 1 {
		return ErrHistoryIndex
	}
	if e := q.QueryRowContext(ctx, "SELECT count(*) FROM main.clipboard_exchange_history_migration WHERE typeof(id)='integer' AND id=1").Scan(&n); e != nil || n != 1 {
		return ErrHistoryIndex
	}
	return nil
}
