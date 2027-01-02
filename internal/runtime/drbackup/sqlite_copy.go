package drbackup

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"

	_ "github.com/madou1217/ai_home/internal/adapters/sqlitemutex"
	_ "modernc.org/sqlite"
)

// dbPath is a filesystem name. Encode it separately from SQLite's URI parameters.
func sqliteReadOnlyURI(dbPath, options string) string {
	path := url.URL{Path: filepath.ToSlash(dbPath)}
	return "file:" + path.EscapedPath() + "?mode=ro&" + options
}

// copySQLiteConsistent produces a self-contained, crash-consistent snapshot of
// a live SQLite database using SQLite's online VACUUM INTO command, then
// verifies the resulting copy with PRAGMA quick_check.
func copySQLiteConsistent(ctx context.Context, srcPath, dstPath string) (int64, string, error) {
	if err := os.MkdirAll(filepath.Dir(dstPath), 0o700); err != nil {
		return 0, "", err
	}
	_ = os.Remove(dstPath)

	dsn := sqliteReadOnlyURI(srcPath, "_busy_timeout=5000")
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return 0, "", fmt.Errorf("open sqlite source %s: %w", srcPath, err)
	}
	defer func() { _ = db.Close() }()

	if _, err := db.ExecContext(ctx, "VACUUM INTO ?", dstPath); err != nil {
		return 0, "", fmt.Errorf("sqlite VACUUM INTO %s: %w", filepath.Base(srcPath), err)
	}
	if err := os.Chmod(dstPath, 0o600); err != nil {
		return 0, "", err
	}
	// VACUUM INTO produced a new standalone file. Flush it explicitly before
	// the snapshot publishes its directory, including on Windows.
	file, err := os.OpenFile(dstPath, os.O_RDWR, 0)
	if err != nil {
		return 0, "", err
	}
	if err := errors.Join(file.Sync(), file.Close()); err != nil {
		return 0, "", err
	}
	schemaVer, check, err := inspectSQLiteReadOnly(ctx, dstPath, true)
	if err != nil {
		return 0, "", err
	}
	if !strings.EqualFold(strings.TrimSpace(check), "ok") {
		return schemaVer, check, fmt.Errorf("sqlite snapshot quick_check failed for %s: %s", filepath.Base(srcPath), check)
	}
	return schemaVer, check, nil
}

func inspectSQLiteReadOnly(ctx context.Context, dbPath string, snapshot bool) (int64, string, error) {
	dsn := sqliteReadOnlyURI(dbPath, "_busy_timeout=3000")
	if snapshot {
		// VACUUM INTO produces one standalone database. Verify only its manifest bytes.
		dsn += "&immutable=1"
	}
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return 0, "", fmt.Errorf("open sqlite %s: %w", dbPath, err)
	}
	defer func() { _ = db.Close() }()

	var check string
	if err := db.QueryRowContext(ctx, "PRAGMA quick_check").Scan(&check); err != nil {
		return 0, "", fmt.Errorf("sqlite quick_check %s: %w", filepath.Base(dbPath), err)
	}
	var userVer int64
	if err := db.QueryRowContext(ctx, "PRAGMA user_version").Scan(&userVer); err != nil {
		return 0, check, nil
	}
	if userVer == 0 {
		var schemaVer int64
		if err := db.QueryRowContext(ctx, "PRAGMA schema_version").Scan(&schemaVer); err == nil {
			userVer = schemaVer
		}
	}
	return userVer, strings.TrimSpace(check), nil
}

// QuickCheckSQLite opens dbPath read-only and returns PRAGMA quick_check result.
func QuickCheckSQLite(ctx context.Context, dbPath string) (string, error) {
	if strings.TrimSpace(dbPath) == "" {
		return "", errors.New("sqlite path required")
	}
	_, check, err := inspectSQLiteReadOnly(ctx, dbPath, false)
	return check, err
}

// ProbeSQLiteSchema opens dbPath read-only and returns PRAGMA schema_version.
func ProbeSQLiteSchema(ctx context.Context, dbPath string) (int64, error) {
	if strings.TrimSpace(dbPath) == "" {
		return 0, errors.New("sqlite path required")
	}
	dsn := sqliteReadOnlyURI(dbPath, "_busy_timeout=2000")
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return 0, fmt.Errorf("open sqlite %s: %w", dbPath, err)
	}
	defer func() { _ = db.Close() }()
	var schemaVer int64
	if err := db.QueryRowContext(ctx, "PRAGMA schema_version").Scan(&schemaVer); err != nil {
		return 0, fmt.Errorf("sqlite schema_version %s: %w", filepath.Base(dbPath), err)
	}
	return schemaVer, nil
}
