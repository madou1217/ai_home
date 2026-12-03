package networkidentity

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/madou1217/ai_home/core/network"
)

// The AUTOINCREMENT sequence is not reclaimed on delete. Migration and
// triggers share the path_candidates transaction, including legacy writers.
// It protects ordinary deletion/re-registration, NOT whole-DB rollback.
func migratePathVersions(ctx context.Context, db *sql.DB) error {
	tx, e := db.BeginTx(ctx, nil)
	if e != nil {
		return e
	}
	defer tx.Rollback()
	_, e = tx.ExecContext(ctx, `
 CREATE TABLE IF NOT EXISTS path_versions(revision INTEGER PRIMARY KEY AUTOINCREMENT CHECK(revision>0), id TEXT NOT NULL UNIQUE);
 CREATE TABLE IF NOT EXISTS path_versions_migration(id INTEGER PRIMARY KEY CHECK(id=1));
 CREATE TRIGGER IF NOT EXISTS path_version_insert AFTER INSERT ON path_candidates BEGIN
 INSERT INTO path_versions(id) VALUES(new.id);
 END;
 CREATE TRIGGER IF NOT EXISTS path_version_delete AFTER DELETE ON path_candidates BEGIN
 DELETE FROM path_versions WHERE id=old.id;
 END;
 CREATE TRIGGER IF NOT EXISTS path_version_immutable BEFORE UPDATE ON path_candidates
 WHEN new.id<>old.id OR new.record<>old.record BEGIN
 SELECT RAISE(ABORT,'network path candidate immutable');
 END;
 `)
	if e != nil {
		return e
	}
	var seeded int
	if e = tx.QueryRowContext(ctx, "SELECT count(*) FROM path_versions_migration").Scan(&seeded); e != nil {
		return e
	}
	if seeded == 0 {
		var n int
		if e = tx.QueryRowContext(ctx, "SELECT count(*) FROM path_versions").Scan(&n); e != nil {
			return e
		}
		if n != 0 {
			return network.ErrPath
		}
		if _, e = tx.ExecContext(ctx, "INSERT INTO path_versions(id) SELECT id FROM path_candidates ORDER BY id; INSERT INTO path_versions_migration(id) VALUES(1)"); e != nil {
			return e
		}
	}
	var broken int
	if e = tx.QueryRowContext(ctx, `SELECT (SELECT count(*) FROM path_candidates c LEFT JOIN path_versions v ON c.id=v.id WHERE v.id IS NULL)+(SELECT count(*) FROM path_versions v LEFT JOIN path_candidates c ON c.id=v.id WHERE c.id IS NULL)`).Scan(&broken); e != nil {
		return e
	}
	if broken != 0 {
		return network.ErrPath
	}
	return tx.Commit()
}

type pathQuery interface {
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
}

func readPathVersions(ctx context.Context, q pathQuery, ids []network.PathID) ([]network.PathVersion, error) {
	query := "SELECT c.id,c.record,v.revision FROM path_candidates c LEFT JOIN path_versions v ON c.id=v.id"
	args := make([]any, len(ids))
	if len(ids) > 0 {
		if len(ids) > 8 {
			return nil, network.ErrPath
		}
		query += " WHERE c.id IN (" + strings.TrimSuffix(strings.Repeat("?,", len(ids)), ",") + ")"
		for i, id := range ids {
			args[i] = id
		}
	}
	rows, e := q.QueryContext(ctx, query+" ORDER BY c.id", args...)
	if e != nil {
		return nil, e
	}
	defer rows.Close()
	out := make([]network.PathVersion, 0)
	for rows.Next() {
		var id network.PathID
		var raw []byte
		var v network.PathVersion
		if e = rows.Scan(&id, &raw, &v.Revision); e != nil {
			return nil, e
		}
		if e = decodePathVersion(id, raw, &v); e != nil {
			return nil, e
		}
		out = append(out, v)
	}
	if e = rows.Err(); e != nil {
		return nil, e
	}
	if len(ids) > 0 && len(out) != len(ids) {
		return nil, network.ErrPathMissing
	}
	return out, nil
}

func decodePathVersion(id network.PathID, raw []byte, v *network.PathVersion) error {
	if err := json.Unmarshal(raw, &v.Candidate); err != nil {
		return err
	}
	if v.Candidate.ID != id || v.Revision == 0 {
		return network.ErrPath
	}
	return v.Candidate.Validate()
}

func readPathVersion(ctx context.Context, tx trustQuerier, id network.PathID) (v network.PathVersion, err error) {
	var raw []byte
	err = tx.QueryRowContext(ctx, "SELECT c.record,v.revision FROM path_candidates c LEFT JOIN path_versions v ON c.id=v.id WHERE c.id=?", id).Scan(&raw, &v.Revision)
	if err == sql.ErrNoRows {
		return v, network.ErrPathMissing
	}
	if err != nil {
		return v, err
	}
	err = decodePathVersion(id, raw, &v)
	return v, err
}
func (s *Store) LoadPathVersions(ctx context.Context) ([]network.PathVersion, error) {
	release, err := s.acquireRead()
	if err != nil {
		return nil, err
	}
	defer release()
	return readPathVersions(ctx, s.readers, nil)
}

// ReadPathVersions reads the entire selected set in a single SQLite snapshot.
func (s *Store) ReadPathVersions(ctx context.Context, ids []network.PathID) ([]network.PathVersion, error) {
	if len(ids) == 0 {
		return nil, network.ErrPath
	}
	release, err := s.acquireRead()
	if err != nil {
		return nil, err
	}
	defer release()
	return readPathVersions(ctx, s.readers, ids)
}
func (s *Store) SavePathVersion(ctx context.Context, c network.Candidate) (network.PathVersion, error) {
	var zero network.PathVersion
	if e := c.Validate(); e != nil {
		return zero, e
	}
	raw, e := json.Marshal(c)
	if e != nil {
		return zero, e
	}
	tx, e := s.db.BeginTx(ctx)
	if e != nil {
		return zero, e
	}
	defer tx.Rollback()
	result, e := tx.ExecContext(ctx, "INSERT INTO path_candidates(id,record) VALUES(?,?) ON CONFLICT(id) DO UPDATE SET record=excluded.record WHERE path_candidates.record=excluded.record", c.ID, raw)
	if e != nil {
		return zero, e
	}
	n, e := result.RowsAffected()
	if e != nil {
		return zero, e
	}
	if n != 1 {
		return zero, network.ErrPath
	}
	version, e := readPathVersion(ctx, tx, c.ID)
	if e != nil {
		return zero, e
	}
	if version.Candidate != c {
		return zero, network.ErrPath
	}
	if e = tx.Commit(); e != nil {
		return zero, e
	}
	return version, nil
}
func (s *Store) DeletePathVersion(ctx context.Context, v network.PathVersion) error {
	if v.Revision == 0 {
		return network.ErrPath
	}
	tx, e := s.db.BeginTx(ctx)
	if e != nil {
		return e
	}
	defer tx.Rollback()
	current, e := readPathVersion(ctx, tx, v.Candidate.ID)
	if e != nil {
		return e
	}
	if current != v {
		return network.ErrPath
	}
	result, e := tx.ExecContext(ctx, "DELETE FROM path_candidates WHERE id=?", v.Candidate.ID)
	if e != nil {
		return e
	}
	n, e := result.RowsAffected()
	if e != nil {
		return e
	}
	if n != 1 {
		return fmt.Errorf("%w: deletion", network.ErrPath)
	}
	return tx.Commit()
}

// Legacy path APIs retain their signatures, but all writes use the same
// versioned transaction. No alternate unversioned mutation path.
func (s *Store) LoadPaths(ctx context.Context) ([]network.Candidate, error) {
	vs, e := s.LoadPathVersions(ctx)
	if e != nil {
		return nil, e
	}
	out := make([]network.Candidate, 0, len(vs))
	for _, v := range vs {
		out = append(out, v.Candidate)
	}
	return out, nil
}
func (s *Store) SavePath(ctx context.Context, c network.Candidate) error {
	_, e := s.SavePathVersion(ctx, c)
	return e
}
func (s *Store) DeletePath(ctx context.Context, id network.PathID) error {
	_, e := s.db.ExecContext(ctx, "DELETE FROM path_candidates WHERE id=?", id)
	return e
}
