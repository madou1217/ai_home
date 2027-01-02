package businessdb

import (
	"context"
	"database/sql"
	"path/filepath"
	"sync"

	"github.com/madou1217/ai_home/internal/adapters/sqlitefile"
	_ "github.com/madou1217/ai_home/internal/adapters/sqlitemutex"
	_ "modernc.org/sqlite"
)

// BusyTimeoutMS 是 aih.db 所有连接的默认写锁等待窗口。
const BusyTimeoutMS = 5000

// OpenWritable 以统一的事务与持久化参数打开业务库 aih.db。
//
// aih.db 会被 server 主连接池、若干 KV 辅助连接与维护模块同时打开；如果各连接
// 池使用不一致的 _txlock（deferred 先读后写升级会在并发提交后返回 SQLITE_BUSY_SNAPSHOT）
// 或不同步的 synchronous/外键设置，会在高并发下放大写冲突与检查点竞争。
// 统一在这里定义临时写连接池的参数（单连接、BEGIN IMMEDIATE、NORMAL WAL 同步）。
func OpenWritable(ctx context.Context, databasePath string) (*sql.DB, error) {
	if err := CheckReady(ctx, databasePath); err != nil {
		return nil, err
	}
	fileURL := sqlitefile.URL(databasePath)
	query := fileURL.Query()
	query.Set("mode", "rwc")
	query.Set("_txlock", "immediate")
	query.Add("_pragma", "busy_timeout(5000)")
	query.Add("_pragma", "foreign_keys(ON)")
	query.Add("_pragma", "synchronous(NORMAL)")
	query.Add("_pragma", "cache_size(-8192)")
	fileURL.RawQuery = query.Encode()

	db, err := sql.Open("sqlite", fileURL.String())
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	db.SetMaxIdleConns(1)
	if err := db.PingContext(ctx); err != nil {
		_ = db.Close()
		return nil, err
	}
	return db, nil
}

var (
	appKVInitMu   sync.Mutex
	appKVReadySet sync.Map
)

// EnsureAppKVTable 保证 app_kv 表存在，每个进程对每个数据库文件至多执行一次 DDL。
// 表已确认存在后的 KV 读写路径不再重复 CREATE TABLE IF NOT EXISTS，避免无谓的 schema 锁。
func EnsureAppKVTable(ctx context.Context, db *sql.DB, databasePath string) error {
	abs := filepath.Clean(databasePath)
	if _, ok := appKVReadySet.Load(abs); ok {
		return nil
	}
	appKVInitMu.Lock()
	defer appKVInitMu.Unlock()
	if _, ok := appKVReadySet.Load(abs); ok {
		return nil
	}
	if _, err := db.ExecContext(ctx, "CREATE TABLE IF NOT EXISTS app_kv (key TEXT PRIMARY KEY, value TEXT NOT NULL, updated_at INTEGER NOT NULL)"); err != nil {
		return err
	}
	appKVReadySet.Store(abs, true)
	return nil
}
