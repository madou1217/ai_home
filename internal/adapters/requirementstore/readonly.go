package requirementstore

import (
	"database/sql"
	"net/url"
	"path/filepath"
)

// OpenReadOnly opens an existing installation without schema creation,
// migrations, scheduler startup or changes to its journal mode.
func OpenReadOnly(aiHomeDir string) (*Store, error) {
	path, err := filepath.Abs(filepath.Join(aiHomeDir, "aih.db"))
	if err != nil {
		return nil, err
	}
	dsn := url.URL{Scheme: "file", Path: filepath.ToSlash(path), RawQuery: "mode=ro&_pragma=query_only(1)&_pragma=busy_timeout(5000)"}
	db, err := sql.Open("sqlite", dsn.String())
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	return &Store{db: db}, nil
}
