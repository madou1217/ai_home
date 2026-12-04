package networkidentity

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"strings"

	wire "github.com/madou1217/ai_home/core/clipboarde2ee"
	"github.com/madou1217/ai_home/core/network"
	"modernc.org/sqlite/vfs"
)

// Fixed allowlist, no SELECT *, no active payloads, no trust records,
// sealed keys, private identity, tokens or arbitrary SQL. BLOBs encode as
// base64 in JSON, integers retain their original signed int64 value.
var metadataQueries = [...]struct{ name, query, types string }{
	{"disposition", "SELECT issuer,cursor,digest,approval,retired_at,archived_at FROM clipboard_inbox_disposition_archive ORDER BY issuer,cursor", "nidaii"},
	{"exchange", "SELECT node_id,exchange_id,aborted_epoch FROM clipboard_exchange_history WHERE archived=1 ORDER BY node_id,exchange_id", "nxi"},
	{"confirmed", "SELECT c.node_id,c.exchange_id,c.local_epoch,c.peer_epoch,c.local_generation,c.peer_generation,c.expires_at FROM clipboard_confirmed_history c JOIN clipboard_exchange_history h ON h.node_id=c.node_id AND h.exchange_id=c.exchange_id WHERE h.archived=1 ORDER BY c.node_id,c.exchange_id", "nmiiiii"},
	{"receipt", "SELECT sender,message_id,digest,expires_at FROM clipboard_inbox_receipts WHERE archived=1 AND envelope IS NULL ORDER BY sender,message_id", "nmdi"},
	{"outbox", "SELECT issuer,message_id,seq,issuer_epoch,expires_at,digest,state,attempts,revision,cursor,reason FROM clipboard_outbox WHERE archived=1 AND " + outboxArchiveTerminal + " ORDER BY seq", "nmiiidsiiir"},
}

// All inputs are compile-time allowlisted column names and SQL suffixes.
// Bound original SQLite storage classes and byte lengths before the driver
// can materialize the value. Invalid rows are rejected, never filtered.
func boundedArchiveQuery(query, types string) string {
	columns, tail, ok := strings.Cut(strings.TrimPrefix(query, "SELECT "), " FROM ")
	fields := strings.Split(columns, ",")
	if !ok || len(fields) != len(types) {
		panic("invalid metadata archive query")
	}
	for i, f := range fields {
		guard := "typeof(" + f + ")='integer'"
		switch types[i] {
		case 'i':
		case 'd', 'a':
			limit := "=32"
			if types[i] == 'a' {
				limit = " BETWEEN 1 AND 4096"
			}
			guard = "typeof(" + f + ")='blob' AND octet_length(" + f + ")" + limit
		default:
			limit := "=32"
			switch types[i] {
			case 'n':
				limit = "=71"
			case 's':
				limit = "<=8"
			case 'r':
				limit = "<=32"
			}
			guard = "typeof(" + f + ")='text' AND octet_length(" + f + ")" + limit
		}
		fields[i] = fmt.Sprintf("CASE WHEN %s THEN %s ELSE NULL END", guard, f)
	}
	return "SELECT " + strings.Join(fields, ",") + " FROM " + tail
}

type archiveBoundWriter struct {
	w io.Writer
	n int64
}

func (b *archiveBoundWriter) Write(p []byte) (int, error) {
	if int64(len(p)) > metadataArchiveMaxBytes-b.n {
		return 0, errMetadataArchive
	}
	n, e := b.w.Write(p)
	b.n += int64(n)
	return n, e
}
func archiveField(value any, t byte) bool {
	switch t {
	case 'i':
		_, ok := value.(int64)
		return ok
	case 'd':
		b, ok := value.([]byte)
		return ok && len(b) == 32
	case 'a':
		b, ok := value.([]byte)
		if !ok || len(b) == 0 || len(b) > 4096 {
			return false
		}
		var a wire.StaleInboxApproval
		if json.Unmarshal(b, &a) != nil {
			return false
		}
		canon, e := json.Marshal(a)
		return e == nil && bytes.Equal(b, canon) && a.Header.ValidateStructure() == nil
	default:
		s, ok := value.(string)
		if !ok {
			return false
		}
		switch t {
		case 'n':
			return network.ValidNodeID(network.NodeID(s))
		case 'm':
			return wire.ValidMessageID(s)
		case 'x':
			return validHistoricalExchangeID(s)
		case 's':
			return s == "accepted" || s == "expired" || s == "retired"
		case 'r':
			return s == "" || s == "expired_unconfirmed" || s == "retired_unconfirmed"
		}
	}
	return false
}

// Validate cross-field invariants of the original archive operations,
// after the bounded projection has established every Go type. Historical
// time is the stored archive timestamp; never consult the current clock.
func validMetadataArchiveRow(name string, v []any) bool {
	switch name {
	case "disposition":
		var approval wire.StaleInboxApproval
		raw := v[3].([]byte)
		if json.Unmarshal(raw, &approval) != nil {
			return false
		}
		archived := v[5].(int64)
		expiry, ok := validArchivedDisposition(approval.Header.Recipient, network.NodeID(v[0].(string)), v[1].(int64), v[4].(int64), archived, v[2].([]byte), raw)
		// Preserve the original minimum retirement age without overflowing
		// signed Unix seconds and without using the current clock.
		age := int64(wire.MaxLifetime.Seconds())
		return ok && expiry <= archived && archived >= (-1<<63)+age && v[4].(int64) <= archived-age
	case "exchange":
		epoch := v[2].(int64)
		return epoch >= 0 && epoch <= 1<<62
	case "confirmed":
		for i := 2; i <= 5; i++ {
			n := v[i].(int64)
			if n <= 0 || n > 1<<62 {
				return false
			}
		}
		return v[6].(int64) > 0
	case "receipt":
		// Historical expiry can be negative; already-pruned receipt is durable.
		return true
	case "outbox":
		seq, epoch, expiry := v[2].(int64), v[3].(int64), v[4].(int64)
		attempts, rev, cursor, reason := v[7].(int64), v[8].(int64), v[9].(int64), v[10].(string)
		if seq <= 0 || epoch <= 0 || epoch > 1<<62 || expiry <= 0 || attempts < 0 || attempts > wire.OutboxMaxAttempts || rev < 2 {
			return false
		}
		switch wire.OutboxState(v[6].(string)) {
		case wire.OutboxAccepted:
			return cursor > 0 && attempts > 0 && reason == ""
		case wire.OutboxExpired:
			return cursor == 0 && reason == "expired_unconfirmed"
		case wire.OutboxRetired:
			return cursor == 0 && reason == "retired_unconfirmed"
		}
	}
	return false
}

// The VFS accepts a single virtual filename and reads exclusively through
// a SectionReader on the same already fingerprinted handle. No SQLite
// pathname reopen, no sidecars, and no extra copy of the private identity.
type archivePinnedFS struct {
	file *os.File
	size int64
}
type archivePinnedFile struct {
	*io.SectionReader
	file *os.File
}

func (f archivePinnedFile) Stat() (os.FileInfo, error) { return f.file.Stat() }
func (f archivePinnedFile) Close() error               { return nil }
func (f archivePinnedFS) Open(name string) (fs.File, error) {
	if name != "identity.db" {
		return nil, fs.ErrNotExist
	}
	return archivePinnedFile{io.NewSectionReader(f.file, 0, f.size), f.file}, nil
}

func exportMetadataRows(ctx context.Context, source *os.File, binding string, r *wire.MetadataArchiveRecord, dst io.Writer) (err error) {
	info, e := source.Stat()
	if e != nil {
		return e
	}
	if info.Size() < 100 || info.Size() > backupMaxFileBytes {
		return errMetadataArchive
	}
	vfsName, owner, e := vfs.New(archivePinnedFS{file: source, size: info.Size()})
	if e != nil {
		return e
	}
	defer func() { err = errors.Join(err, owner.Close()) }()
	db, e := sql.Open("sqlite", "file:identity.db?mode=ro&immutable=1&_pragma=query_only(1)&vfs="+vfsName)
	if e != nil {
		return e
	}
	db.SetMaxOpenConns(1)
	defer func() { err = errors.Join(err, db.Close()) }()
	return exportMetadataRowsFromQuery(ctx, db, binding, r, dst)
}
func exportMetadataRowsFromQuery(ctx context.Context, db schemaFenceQueryer, binding string, r *wire.MetadataArchiveRecord, dst io.Writer) error {
	var e error
	h := sha256.New()
	out := &archiveBoundWriter{w: io.MultiWriter(dst, h)}
	enc := json.NewEncoder(out)
	if e = enc.Encode(struct {
		Format     string `json:"format"`
		Binding    string `json:"binding"`
		Revision   int64  `json:"revision,string"`
		Checkpoint string `json:"checkpoint"`
	}{"aih-clipboard-metadata-archive/1", binding, r.Revision, r.CheckpointDigest}); e != nil {
		return e
	}
	// Archived dispositions must still be superseded by durable progress.
	// Never accept a current or missing issuer cursor or a cross-table
	// duplicate. Cursor semantics do not depend on current trust or clock.
	var badDispositions int64
	if e = db.QueryRowContext(ctx, `SELECT count(*) FROM clipboard_inbox_disposition_archive a
 WHERE NOT EXISTS (SELECT 1 FROM clipboard_inbox_cursors c WHERE c.issuer=a.issuer
 AND typeof(c.cursor)='integer' AND c.cursor>a.cursor AND typeof(c.digest)='blob' AND length(c.digest)=32)
 OR EXISTS (SELECT 1 FROM clipboard_inbox_dispositions d WHERE d.issuer=a.issuer AND d.cursor=a.cursor)`).Scan(&badDispositions); e != nil {
		return e
	}
	if badDispositions != 0 {
		return errMetadataArchive
	}
	// Check the same finite per-principal archive budgets; the global row
	// and byte limits are enforced during streaming below.
	for _, query := range []string{
		"SELECT coalesce(max(n),0) FROM (SELECT count(*) n FROM clipboard_inbox_disposition_archive GROUP BY issuer)",
		"SELECT coalesce(max(n),0) FROM (SELECT count(*) n FROM clipboard_exchange_history WHERE archived=1 GROUP BY node_id)",
		"SELECT coalesce(max(n),0) FROM (SELECT count(*) n FROM clipboard_inbox_receipts WHERE archived=1 GROUP BY sender)",
		"SELECT coalesce(max(n),0) FROM (SELECT count(*) n FROM clipboard_outbox WHERE archived=1 GROUP BY issuer)",
	} {
		var peak int64
		if e = db.QueryRowContext(ctx, query).Scan(&peak); e != nil {
			return e
		}
		if peak > 16384 {
			return errMetadataArchive
		}
	}
	// Confirmed archive is a subset of the permanent non-aborted ledger.
	// Detect malformed joined tuples before projecting them; do not silently
	// filter inconsistent historical rows out of a registered copy.
	var invalid int64
	if e = db.QueryRowContext(ctx, `SELECT count(*) FROM clipboard_confirmed_history c
 JOIN clipboard_exchange_history h ON h.node_id=c.node_id AND h.exchange_id=c.exchange_id
 WHERE h.archived=1 AND NOT coalesce((`+confirmedArchiveValid+`),0)`).Scan(&invalid); e != nil {
		return e
	}
	if invalid != 0 {
		return errMetadataArchive
	}
	for index, spec := range metadataQueries {
		if e = func() (err error) {
			rows, e := db.QueryContext(ctx, boundedArchiveQuery(spec.query, spec.types))
			if e != nil {
				return e
			}
			defer func() { err = errors.Join(err, rows.Close()) }()
			for rows.Next() {
				if e = ctx.Err(); e != nil {
					return e
				}
				values := make([]any, len(spec.types))
				args := make([]any, len(values))
				for i := range values {
					args[i] = &values[i]
				}
				if e = rows.Scan(args...); e != nil {
					return e
				}
				for i, v := range values {
					if !archiveField(v, spec.types[i]) {
						return errMetadataArchive
					}
				}
				if !validMetadataArchiveRow(spec.name, values) {
					return errMetadataArchive
				}
				if r.Counts[index] >= 262144 {
					return errMetadataArchive
				}
				if e = enc.Encode(struct {
					Table  string `json:"table"`
					Values []any  `json:"values"`
				}{spec.name, values}); e != nil {
					return e
				}
				r.Counts[index]++
			}
			return rows.Err()
		}(); e != nil {
			return e
		}
	}
	// Detect archived records that would be skipped by terminal predicates.
	for i, table := range []string{"clipboard_inbox_receipts", "clipboard_outbox"} {
		var n int64
		if e = db.QueryRowContext(ctx, "SELECT count(*) FROM "+table+" WHERE archived=1").Scan(&n); e != nil {
			return e
		}
		if n != r.Counts[i+3] {
			return errMetadataArchive
		}
	}
	r.Bytes = out.n
	r.Digest = hex.EncodeToString(h.Sum(nil))
	if !validArchiveRecord(*r) {
		return errMetadataArchive
	}
	return ctx.Err()
}
