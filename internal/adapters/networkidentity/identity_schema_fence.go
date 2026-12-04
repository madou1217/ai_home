package networkidentity

import (
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"database/sql"
	"errors"
	"fmt"

	"github.com/madou1217/ai_home/core/network"
)

// The oldest Fabric schema starts with CREATE TABLE IF NOT EXISTS
// device_identity. A real index with that name forces SQLite to reject
// that statement. Keep all records in the same protected database and
// move only the identity table's name, atomically with the index.
const legacyIdentityTable = "device_identity"
const fencedIdentityTable = "device_identity_v2"
const legacyIdentitySQL = "CREATE TABLE device_identity (id INTEGER PRIMARY KEY CHECK(id=1), private_key BLOB NOT NULL)"
const fencedIdentitySQL = "CREATE TABLE \"device_identity_v2\" (id INTEGER PRIMARY KEY CHECK(id=1), private_key BLOB NOT NULL)"
const fenceIndexSQL = "CREATE UNIQUE INDEX device_identity ON device_identity_v2(id)"
const legacyIdentityDDL = "CREATE TABLE IF NOT EXISTS device_identity (id INTEGER PRIMARY KEY CHECK(id=1), private_key BLOB NOT NULL);"

var ErrIdentitySchemaFence = errors.New("network_identity_schema_fence_invalid")

// Reserve room for the single-row index and schema B-tree growth before
// admitting the migration. The pager cap is an independent hard bound.
const schemaFenceGrowthReserve int64 = 4 << 20
const schemaFenceWitnessLimit int64 = 1 << 20

// Enforce the existing checkpoint size bound without integer overflow.
// Supported SQLite pages are powers of two in the native page-size range.
func fencePageBudget(ctx context.Context, q schemaFenceQueryer, limit, reserve int64) (pages int64, err error) {
	var size, count int64
	if err = q.QueryRowContext(ctx, "PRAGMA main.page_size").Scan(&size); err != nil {
		return 0, err
	}
	if err = q.QueryRowContext(ctx, "PRAGMA main.page_count").Scan(&count); err != nil {
		return 0, err
	}
	if size < 512 || size > 65536 || size&(size-1) != 0 || count <= 0 || count > (limit-reserve)/size {
		return 0, ErrIdentitySchemaFence
	}
	return limit / size, nil
}

// The table-scoped identity check alone cannot certify page allocation:
// inspect all database B-trees and the freelist before an admitted write.
// Limit integrity diagnostics to a single row; never return database text.
func requireFenceIntegrity(ctx context.Context, q schemaFenceQueryer) error {
	var integrity string
	if e := q.QueryRowContext(ctx, "PRAGMA main.integrity_check(1)").Scan(&integrity); e != nil {
		return e
	}
	if integrity != "ok" {
		return ErrIdentitySchemaFence
	}
	return nil
}

func setFencePageCap(ctx context.Context, q schemaFenceQueryer, maxPages int64) error {
	var actual int64
	if e := q.QueryRowContext(ctx, fmt.Sprintf("PRAGMA main.max_page_count=%d", maxPages)).Scan(&actual); e != nil {
		return e
	}
	if actual != maxPages {
		return ErrIdentitySchemaFence
	}
	return nil
}

type schemaFenceQueryer interface {
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
	QueryRowContext(context.Context, string, ...any) *sql.Row
}

func identityTable(fenced bool) string {
	if fenced {
		return fencedIdentityTable
	}
	return legacyIdentityTable
}

// Read the real main schema, not a view or a caller-controlled table.
// Exact fenced DDL is a versioned format, not a heuristic. An incomplete
// layout never falls back to creating a fresh legacy identity.
func identitySchemaLayout(ctx context.Context, q schemaFenceQueryer) (fenced, legacy bool, err error) {
	rows, e := q.QueryContext(ctx, `SELECT type,name,tbl_name,CASE WHEN typeof(sql)='text' AND octet_length(sql)<=1024 THEN sql ELSE '' END
 FROM main.sqlite_schema WHERE lower(name) IN ('device_identity','device_identity_v2') LIMIT 3`)
	if e != nil {
		return false, false, e
	}
	defer func() { err = errors.Join(err, rows.Close()) }()
	var idx, table, bound bool
	for rows.Next() {
		var kind, name, target, ddl string
		if e = rows.Scan(&kind, &name, &target, &ddl); e != nil {
			return false, false, e
		}
		switch {
		case kind == "table" && name == legacyIdentityTable && target == legacyIdentityTable && !legacy:
			// Preserve pre-fence installations' ordinary startup behavior.
			legacy = true
		case kind == "table" && name == fencedIdentityTable && target == fencedIdentityTable && ddl == fencedIdentitySQL && !table:
			table = true
		case kind == "index" && name == legacyIdentityTable && target == fencedIdentityTable && (ddl == fenceIndexSQL || ddl == boundFenceIndexSQL || ddl == fullHistoryFenceIndexSQL || ddl == migratedReceiptFenceIndexSQL || ddl == migratedDispositionFenceIndexSQL || ddl == migratedExchangeFenceIndexSQL || ddl == migratedOutboxFenceIndexSQL || ddl == rolledHistoryFenceIndexSQL || ddl == segmentedHistoryFenceIndexSQL) && !idx:
			idx = true
			bound = ddl != fenceIndexSQL
		default:
			return false, false, ErrIdentitySchemaFence
		}
	}
	if e = rows.Err(); e != nil {
		return false, false, e
	}
	if idx != table || (idx && legacy) {
		return false, false, ErrIdentitySchemaFence
	}
	if e = rows.Close(); e != nil {
		return false, false, e
	}
	binding, e := readReceiptBinding(ctx, q)
	if e != nil {
		return false, false, e
	}
	if bound != (binding != nil) {
		return false, false, ErrReceiptIndexRequired
	}
	return idx, legacy, nil
}

type fenceIdentityProof struct {
	node         network.NodeID
	sealedDigest [32]byte
}

func validatedFenceIdentity(ctx context.Context, q schemaFenceQueryer, fenced bool) (proof fenceIdentityProof, err error) {
	name := identityTable(fenced)
	// Exact table shape is checked before use. Count the actual rows and
	// validate the persisted key, never create a replacement.
	rows, e := q.QueryContext(ctx, "SELECT CASE WHEN typeof(id)='integer' THEN id ELSE 0 END,CASE WHEN typeof(private_key)='blob' AND length(private_key) BETWEEN 1 AND 4096 THEN private_key ELSE NULL END FROM main."+name+" LIMIT 2")
	if e != nil {
		return fenceIdentityProof{}, e
	}
	defer func() { err = errors.Join(err, rows.Close()) }()
	if !rows.Next() {
		if e = rows.Err(); e != nil {
			return fenceIdentityProof{}, e
		}
		return fenceIdentityProof{}, ErrIdentitySchemaFence
	}
	var id int
	var sealed []byte
	if e = rows.Scan(&id, &sealed); e != nil {
		return fenceIdentityProof{}, e
	}
	defer clear(sealed)
	if id != 1 || len(sealed) == 0 || rows.Next() {
		return fenceIdentityProof{}, ErrIdentitySchemaFence
	}
	if e = rows.Err(); e != nil {
		return fenceIdentityProof{}, e
	}
	sealedDigest := sha256.Sum256(sealed)
	key, e := unprotectKey(sealed)
	if e != nil {
		return fenceIdentityProof{}, ErrIdentitySchemaFence
	}
	defer clear(key)
	if len(key) != ed25519.PrivateKeySize {
		return fenceIdentityProof{}, ErrIdentitySchemaFence
	}
	reconstructed := ed25519.NewKeyFromSeed(key[:ed25519.SeedSize])
	defer clear(reconstructed)
	if !reconstructed.Equal(ed25519.PrivateKey(key)) {
		return fenceIdentityProof{}, ErrIdentitySchemaFence
	}
	node, e := network.DeriveNodeID(ed25519.PrivateKey(key).Public().(ed25519.PublicKey))
	if e != nil {
		return fenceIdentityProof{}, e
	}
	if e = rows.Close(); e != nil {
		return fenceIdentityProof{}, e
	}
	// Verify the actual table and index integrity, not merely SQL text.
	var integrity string
	if e = q.QueryRowContext(ctx, "PRAGMA main.integrity_check('"+name+"')").Scan(&integrity); e != nil {
		return fenceIdentityProof{}, e
	}
	if integrity != "ok" {
		return fenceIdentityProof{}, ErrIdentitySchemaFence
	}
	return fenceIdentityProof{node: node, sealedDigest: sealedDigest}, nil
}

// Reject unsupported legacy shape and any schema references that ALTER
// TABLE could rewrite. Fenced recognition requires the exact versioned
// index and table. Both require one existing valid persisted identity.
func verifyFenceTarget(ctx context.Context, q schemaFenceQueryer) (fenced bool, proof fenceIdentityProof, err error) {
	fenced, legacy, e := identitySchemaLayout(ctx, q)
	if e != nil {
		return false, proof, e
	}
	if !fenced {
		if !legacy {
			return false, proof, ErrIdentitySchemaFence
		}
		var ddl string
		if e = q.QueryRowContext(ctx, "SELECT CASE WHEN length(sql)<=1024 THEN sql ELSE '' END FROM main.sqlite_schema WHERE name='device_identity' AND type='table'").Scan(&ddl); e != nil {
			return false, proof, e
		}
		if ddl != legacyIdentitySQL {
			return false, proof, ErrIdentitySchemaFence
		}
		var refs int
		if e = q.QueryRowContext(ctx, `SELECT count(*) FROM main.sqlite_schema WHERE name!='device_identity' AND
  (tbl_name='device_identity' OR instr(lower(coalesce(sql,'')),'device_identity')>0)`).Scan(&refs); e != nil {
			return false, proof, e
		}
		if refs != 0 {
			return false, proof, ErrIdentitySchemaFence
		}
		if e = verifyFenceLegacySchema(ctx, q); e != nil {
			return false, proof, e
		}

	}
	proof, e = validatedFenceIdentity(ctx, q, fenced)
	return fenced, proof, e
}

// Only the two fence DDL statements may change the protected image.
// Verify the exact admitted persisted identity both before and after.
func enableSchemaFenceTx(ctx context.Context, conn *sql.Conn, expected fenceIdentityProof) (err error) {
	// The caller's cancellation is observed by each statement and before
	// commit, but it must not launch database/sql's asynchronous rollback.
	// Keep transaction lifetime independent, and synchronously roll back
	// while the dedicated connection, pinned file and installation lease
	// are all still owned. BEGIN IMMEDIATE has a bounded busy timeout.
	if e := ctx.Err(); e != nil {
		return e
	}
	tx, e := conn.BeginTx(context.WithoutCancel(ctx), nil)
	if e != nil {
		return e
	}
	defer func() {
		if err != nil {
			err = errors.Join(err, tx.Rollback())
		}
	}()
	if _, e = tx.ExecContext(ctx, "PRAGMA legacy_alter_table=ON"); e != nil {
		return e
	}
	var legacyAlter int
	if e = tx.QueryRowContext(ctx, "PRAGMA legacy_alter_table").Scan(&legacyAlter); e != nil {
		return e
	}
	if legacyAlter != 1 {
		return ErrIdentitySchemaFence
	}
	var journal string
	var synchronous int
	if e = tx.QueryRowContext(ctx, "PRAGMA journal_mode").Scan(&journal); e != nil {
		return e
	}
	if e = tx.QueryRowContext(ctx, "PRAGMA synchronous").Scan(&synchronous); e != nil {
		return e
	}
	if journal != "delete" || synchronous != 3 {
		return ErrIdentitySchemaFence
	}
	maxPages, e := fencePageBudget(ctx, tx, backupMaxFileBytes, schemaFenceGrowthReserve)
	if e != nil {
		return e
	}
	if e = setFencePageCap(ctx, tx, maxPages); e != nil {
		return e
	}
	fenced, proof, e := verifyFenceTarget(ctx, tx)
	if e != nil {
		return e
	}
	if fenced || proof != expected {
		return ErrIdentitySchemaFence
	}
	if _, e = tx.ExecContext(ctx, "ALTER TABLE main.device_identity RENAME TO device_identity_v2"); e != nil {
		return e
	}
	if _, e = tx.ExecContext(ctx, fenceIndexSQL); e != nil {
		return e
	}
	f, p, e := verifyFenceTarget(ctx, tx)
	if e != nil {
		return e
	}
	if !f || p != expected {
		return ErrIdentitySchemaFence
	}
	if _, e = fencePageBudget(ctx, tx, backupMaxFileBytes, 0); e != nil {
		return e
	}
	if e = ctx.Err(); e != nil {
		return e
	}
	return tx.Commit()
}
