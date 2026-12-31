package networkidentity

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"errors"
	"os"
	"sort"
	"strings"

	wire "github.com/madou1217/ai_home/core/clipboarde2ee"
)

var ErrClipboardHierarchicalImportWitnessBefore = errors.New("clipboard_hierarchical_import_witness_before_refused: retain legacy witness and all import material")

// Q6 WB is the entire recognized D0/R0/L0, not merely a clean main row.
// This in-process value owns nothing new, has no public constructor or codec,
// and cannot authorize I_PREP or be persisted/replayed as an authority token.
// D1/Plan/reservation/recovery admission is deliberately a separate boundary.
type hierarchicalImportWitnessBefore struct {
	owner                  *fenceWitness
	image, lease           *os.File
	file, directory        os.FileInfo
	binding, path          string
	record                 wire.BackupWitnessStatus
	physical, schema, rows [32]byte
}

func captureHierarchicalImportWitnessBefore(ctx context.Context, w *fenceWitness, expected string) (result hierarchicalImportWitnessBefore, err error) {
	if w == nil || w.witnessOwner == nil || w.db == nil || w.image == nil || w.lease == nil || w.fileInfo == nil || w.dirInfo == nil || w.record.State != "clean" || w.record.Digest != expected || !wire.ValidBackupDigest(expected) {
		return result, ErrClipboardHierarchicalImportWitnessBefore
	}
	if e := w.validate(); e != nil {
		return result, e
	}
	physical, e := w.fingerprint(ctx)
	if e != nil || physical != w.original {
		return result, errors.Join(ErrClipboardHierarchicalImportWitnessBefore, e)
	}
	if e = verifyFenceWitnessSchema(ctx, w.witnessOwner); e != nil {
		return result, e
	}
	record, e := readFenceWitnessRecord(ctx, w.witnessOwner)
	if e != nil || record != w.record {
		return result, errors.Join(ErrClipboardHierarchicalImportWitnessBefore, e)
	}
	schema, tables, e := hierarchicalImportWitnessD0(ctx, w.db)
	if e != nil {
		return result, e
	}
	rows, e := hierarchicalImportWitnessL0(ctx, w.db, tables, w.fileInfo.Size())
	if e != nil {
		return result, e
	}
	after, e := w.fingerprint(ctx)
	if e != nil || after != physical {
		return result, errors.Join(ErrClipboardHierarchicalImportWitnessBefore, e)
	}
	if e = w.validate(); e != nil {
		return result, e
	}
	if e = ctx.Err(); e != nil {
		return result, e
	}
	return hierarchicalImportWitnessBefore{owner: w, image: w.image, lease: w.lease, file: w.fileInfo, directory: w.dirInfo, binding: w.binding, path: w.path, record: record, physical: physical, schema: schema, rows: rows}, nil
}

// Run even when the private completion fails. The original source/witness and
// selected archive/Root owners still outlive this check; no second flock,
// writable connection, checkpoint helper, cleanup or generic recovery is used.
func (before hierarchicalImportWitnessBefore) verify(ctx context.Context, w *fenceWitness) error {
	if before.owner == nil || w != before.owner || w.witnessOwner == nil || w.image != before.image || w.lease != before.lease || w.binding != before.binding || w.path != before.path || w.record != before.record || w.fileInfo == nil || w.dirInfo == nil || !os.SameFile(before.file, w.fileInfo) || !os.SameFile(before.directory, w.dirInfo) {
		return ErrClipboardHierarchicalImportWitnessBefore
	}
	actual, e := captureHierarchicalImportWitnessBefore(ctx, w, before.record.Digest)
	if e != nil {
		return e
	}
	if actual.physical != before.physical || actual.schema != before.schema || actual.rows != before.rows || actual.record != before.record {
		return ErrClipboardHierarchicalImportWitnessBefore
	}
	return nil
}

type hierarchicalImportWitnessSchemaRow struct {
	kind, name, table string
	ddl               sql.NullString
}

// The full D0 allowlist is built from shipped fixed schemas, never from a
// caller-provided DDL manifest. Unknown tables, views, triggers, controls,
// shadow objects, stats or explicit indexes cannot be silently retained.
func hierarchicalImportWitnessD0(ctx context.Context, q schemaFenceQueryer) (sum [32]byte, tables []string, err error) {
	expected := map[string]string{
		"witness":                        witnessSchema,
		"witness_admission":              admissionSchema,
		"witness_runtime":                runtimeCheckpointSchema,
		"witness_receipt_binding":        bindingTransitionSchema,
		compactionTransitionTable:        compactionTransitionSchema,
		dispositionTransitionTable:       dispositionTransitionSchema,
		exchangeTransitionTable:          exchangeTransitionSchema,
		outboxTransitionTable:            outboxTransitionSchema,
		rolloverTransitionTable:          rolloverTransitionSchema,
		segmentAuthorityTransitionTable:  segmentAuthorityTransitionSchema,
		segmentCompactionTransitionTable: segmentCompactionTransitionSchema,
		segmentRepackPriorTable:          segmentRepackPriorSchema,
		segmentAuthorityHeadTable:        segmentAuthorityHeadSchema,
		"metadata_archive_catalog":       metadataArchiveSchema,
	}
	// At most one derived PK autoindex per fixed table and the publication
	// trigger. The extra row is an overflow detector, not a silently cut scan.
	maxSchema := 2*len(expected) + 1
	r, e := q.QueryContext(ctx, `SELECT type,name,tbl_name,CASE WHEN sql IS NULL THEN NULL WHEN octet_length(sql)<=2048 THEN sql ELSE '' END FROM main.sqlite_schema LIMIT ?`, maxSchema+1)
	if e != nil {
		return sum, nil, e
	}
	defer func() {
		err = errors.Join(err, r.Close())
		if err != nil {
			sum = [32]byte{}
			tables = nil
		}
	}()
	entries := make([]hierarchicalImportWitnessSchemaRow, 0, maxSchema)
	for r.Next() {
		if e = ctx.Err(); e != nil {
			return sum, nil, e
		}
		var s hierarchicalImportWitnessSchemaRow
		if e = r.Scan(&s.kind, &s.name, &s.table, &s.ddl); e != nil {
			return sum, nil, e
		}
		if len(entries) == maxSchema || len(s.name) > 128 || len(s.table) > 128 {
			return sum, nil, ErrClipboardHierarchicalImportWitnessBefore
		}
		entries = append(entries, s)
	}
	if e = errors.Join(r.Err(), r.Close()); e != nil {
		return sum, nil, e
	}
	// Sort only this fixed small schema inventory in Go; the readonly
	// SQLite connection never needs a schema sorter or external temp file.
	sort.Slice(entries, func(i, j int) bool { return entries[i].name < entries[j].name })
	h := sha256.New()
	if e = compactHashValue(h, "w7-import-WB-D0/1"); e != nil {
		return sum, nil, e
	}
	seen := make(map[string]bool, len(expected))
	trigger := false
	for _, s := range entries {
		if seen[s.name] {
			return sum, nil, ErrClipboardHierarchicalImportWitnessBefore
		}
		switch s.kind {
		case "table":
			spec, ok := expected[s.name]
			if !ok || !s.ddl.Valid || s.name != s.table || s.ddl.String != strings.TrimSuffix(strings.TrimSpace(strings.Replace(spec, "CREATE TABLE IF NOT EXISTS ", "CREATE TABLE ", 1)), ";") {
				return sum, nil, ErrClipboardHierarchicalImportWitnessBefore
			}
			seen[s.name] = true
			tables = append(tables, s.name)
		case "trigger":
			if trigger || s.name != "receipt_migration_catalog_fence" || s.table != "metadata_archive_catalog" || !s.ddl.Valid || s.ddl.String != receiptPublicationFenceDDL {
				return sum, nil, ErrClipboardHierarchicalImportWitnessBefore
			}
			trigger = true
		case "index":
			// Only SQLite-derived primary-key indexes of an exact fixed table may
			// have NULL SQL. No arbitrary explicit index/UNIQUE or schema alias.
			if s.ddl.Valid || s.name != "sqlite_autoindex_"+s.table+"_1" {
				return sum, nil, ErrClipboardHierarchicalImportWitnessBefore
			}
			if _, ok := expected[s.table]; !ok {
				return sum, nil, ErrClipboardHierarchicalImportWitnessBefore
			}
			var unique, partial int
			var origin string
			if e = q.QueryRowContext(ctx, `SELECT "unique",origin,partial FROM pragma_index_list(?) WHERE name=?`, s.table, s.name).Scan(&unique, &origin, &partial); e != nil {
				return sum, nil, e
			}
			if unique != 1 || partial != 0 || origin != "pk" {
				return sum, nil, ErrClipboardHierarchicalImportWitnessBefore
			}
		default:
			return sum, nil, ErrClipboardHierarchicalImportWitnessBefore
		}
		var ddl any
		if s.ddl.Valid {
			ddl = s.ddl.String
		}
		for _, v := range []any{s.kind, s.name, s.table, ddl} {
			if e = compactHashValue(h, v); e != nil {
				return sum, nil, e
			}
		}
	}
	// The only initial-import profile currently has selected v10 history;
	// a genuine legacy C0 needs its exact catalog, head and publication fence.
	if !seen["witness"] || !seen["metadata_archive_catalog"] || !seen[segmentAuthorityHeadTable] || !trigger {
		return sum, nil, ErrClipboardHierarchicalImportWitnessBefore
	}
	for _, s := range entries {
		if s.kind == "index" && !seen[s.table] {
			return sum, nil, ErrClipboardHierarchicalImportWitnessBefore
		}
	}
	copy(sum[:], h.Sum(nil))
	return sum, tables, nil
}
