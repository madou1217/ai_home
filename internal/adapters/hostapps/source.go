package hostapps

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/madou1217/ai_home/internal/adapters/sqlitefile"
	_ "github.com/madou1217/ai_home/internal/adapters/sqlitemutex"
	_ "modernc.org/sqlite"
)

const (
	goAccountDatabaseFileName = "aih.db"
	busyTimeoutMS             = 5000
)

// Source 提供运行态匹配所需的账号身份（只读）。
type Source struct {
	AIHomeDir string
	// DatabasePath 为空时按 AIHomeDir/aih.db 推导。
	DatabasePath string
}

// NewSource 创建账号身份来源。
func NewSource(aiHomeDir string) *Source {
	return &Source{AIHomeDir: strings.TrimSpace(aiHomeDir)}
}

func (source *Source) goAccountPath() string {
	if source == nil {
		return ""
	}
	if path := strings.TrimSpace(source.DatabasePath); path != "" {
		return path
	}
	root := strings.TrimSpace(source.AIHomeDir)
	if root == "" {
		return ""
	}
	return filepath.Join(root, goAccountDatabaseFileName)
}

// AccountSnapshot reads both identity projections in one SQLite snapshot. A
// failed scan is not evidence that the host has no active accounts.
func (source *Source) AccountSnapshot(ctx context.Context) ([]Account, map[string]string, error) {
	db, err := openReadOnly(ctx, source.goAccountPath())
	if err != nil {
		return nil, nil, err
	}
	defer db.Close()
	rows, err := db.QueryContext(ctx, "SELECT provider_id, cli_account_id, account_ref FROM accounts")
	if err != nil {
		return nil, nil, err
	}
	defer rows.Close()
	accounts := make([]Account, 0, 32)
	aliases := make(map[string]string)
	for rows.Next() {
		var provider, ref string
		var cli sql.NullString
		if err := rows.Scan(&provider, &cli, &ref); err != nil {
			return nil, nil, err
		}
		provider = strings.ToLower(strings.TrimSpace(provider))
		ref = NormalizeAccountRef(ref)
		if provider == "" || ref == "" {
			continue
		}
		accounts = append(accounts, Account{Provider: provider, AccountRef: ref})
		if strings.TrimSpace(cli.String) != "" {
			aliases[cliAliasKey(provider, cli.String)] = ref
		}
	}
	return accounts, aliases, rows.Err()
}

func (source *Source) ListAccounts(ctx context.Context) ([]Account, error) {
	accounts, _, err := source.AccountSnapshot(ctx)
	return accounts, err
}

func (source *Source) ListCLIAliases(ctx context.Context) (map[string]string, error) {
	_, aliases, err := source.AccountSnapshot(ctx)
	return aliases, err
}

func openReadOnly(ctx context.Context, databasePath string) (*sql.DB, error) {
	info, err := os.Stat(databasePath)
	if err != nil || !info.Mode().IsRegular() {
		return nil, fmt.Errorf("hostapps: 数据库不可用")
	}
	dsn := sqlitefile.URL(databasePath).String() + "?_pragma=busy_timeout(" + strconv.Itoa(busyTimeoutMS) + ")&mode=ro"
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, err
	}
	if err := db.PingContext(ctx); err != nil {
		_ = db.Close()
		return nil, err
	}
	return db, nil
}
