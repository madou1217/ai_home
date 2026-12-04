package networkidentity

import (
	"context"
	"errors"
)

// Supported legacy installations have ordinary tables, indexes, and
// these four shipped triggers. Reject other executable schema objects
// before consuming admission; SQLite accepts unresolved views/triggers
// which could otherwise fail the subsequent rename.
var schemaFenceTriggers = map[string]struct{ target, sql, probe string }{
	"clipboard_outbox_revision_guard": {"clipboard_outbox", `CREATE TRIGGER clipboard_outbox_revision_guard BEFORE UPDATE ON clipboard_outbox
 WHEN typeof(NEW.revision)!='integer' OR OLD.revision>=9223372036854775807 OR NEW.revision!=OLD.revision+1
 BEGIN SELECT RAISE(ABORT,'clipboard_outbox_revision_required'); END`, "EXPLAIN UPDATE main.clipboard_outbox SET revision=revision WHERE 0"},
	"path_version_delete": {"path_candidates", `CREATE TRIGGER path_version_delete AFTER DELETE ON path_candidates BEGIN
 DELETE FROM path_versions WHERE id=old.id;
 END`, "EXPLAIN DELETE FROM main.path_candidates WHERE 0"},
	"path_version_immutable": {"path_candidates", `CREATE TRIGGER path_version_immutable BEFORE UPDATE ON path_candidates
 WHEN new.id<>old.id OR new.record<>old.record BEGIN
 SELECT RAISE(ABORT,'network path candidate immutable');
 END`, "EXPLAIN UPDATE main.path_candidates SET id=id,record=record WHERE 0"},
	"path_version_insert": {"path_candidates", `CREATE TRIGGER path_version_insert AFTER INSERT ON path_candidates BEGIN
 INSERT INTO path_versions(id) VALUES(new.id);
 END`, "EXPLAIN INSERT INTO main.path_candidates(id,record) VALUES(NULL,NULL)"},
}

func verifyFenceLegacySchema(ctx context.Context, q schemaFenceQueryer) (err error) {
	var unsupported int
	if e := q.QueryRowContext(ctx, `SELECT count(*) FROM pragma_table_list WHERE schema='main' AND type!='table'`).Scan(&unsupported); e != nil {
		return e
	}
	if unsupported != 0 {
		return ErrIdentitySchemaFence
	}
	rows, e := q.QueryContext(ctx, `SELECT name,tbl_name,CASE WHEN length(sql)<=1024 THEN sql ELSE '' END FROM main.sqlite_schema WHERE type='trigger' ORDER BY name LIMIT 5`)
	if e != nil {
		return e
	}
	defer func() { err = errors.Join(err, rows.Close()) }()
	probes := make([]string, 0, 4)
	for rows.Next() {
		var name, target, ddl string
		if e = rows.Scan(&name, &target, &ddl); e != nil {
			return e
		}
		spec, ok := schemaFenceTriggers[name]
		if !ok || target != spec.target || ddl != spec.sql || len(probes) >= 4 {
			return ErrIdentitySchemaFence
		}
		probes = append(probes, spec.probe)
	}
	if e = rows.Err(); e != nil {
		return e
	}
	if e = rows.Close(); e != nil {
		return e
	}
	// EXPLAIN compiles (but never executes) the original DML and trigger
	// subprograms. This also rejects missing referenced tables/columns.
	for _, probe := range probes {
		if e = func() (err error) {
			r, e := q.QueryContext(ctx, probe)
			if e != nil {
				return e
			}
			defer func() { err = errors.Join(err, r.Close()) }()
			if !r.Next() {
				if e = r.Err(); e != nil {
					return e
				}
				return ErrIdentitySchemaFence
			}
			return r.Err()
		}(); e != nil {
			return e
		}
	}
	return nil
}
