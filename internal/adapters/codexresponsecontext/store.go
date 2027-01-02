// Package codexresponsecontext 把 Codex 响应上下文与账号归属持久化到独立的
// codex-response-contexts.db，避免 MB 级临时续接数据与主业务库 aih.db 争抢写锁。
//
// 写路径在 WS 热路径上：SaveItems/SaveBinding 只入队并立即返回，由单个后台
// 协程压缩并写库；队列满或单条超限时丢弃本次持久化（进程内 journal 仍然可用），
// 绝不阻塞推理流。读路径只在内存 journal/registry 未命中时发生（典型是服务重启后）。
package codexresponsecontext

import (
	"bytes"
	"compress/gzip"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	_ "github.com/madou1217/ai_home/internal/adapters/sqlitemutex"
	_ "modernc.org/sqlite"

	"github.com/madou1217/ai_home/application/codexcontext"
)

// 持久化参数。TTL 比进程内 journal 长：重启后仍可能需要续接；容量上限避免
// 长会话把数据库撑大，超限按最旧优先批量淘汰。
const (
	DatabaseFileName        = "codex-response-contexts.db"
	RecordTTL               = 24 * time.Hour
	MaxRecords              = 4096
	MaxBytes          int64 = 128 * 1024 * 1024
	MaxRecordBytes    int64 = 16 * 1024 * 1024
	maxDecodeBytes    int64 = 128 * 1024 * 1024
	writeQueueSize          = 256
	pruneEveryWrites        = 32
	pruneInterval           = 5 * time.Minute
	pruneBatchSize          = 256
)

const schema = `
CREATE TABLE IF NOT EXISTS codex_response_contexts (
    response_id TEXT PRIMARY KEY,
    account_ref TEXT NOT NULL DEFAULT '',
    model TEXT NOT NULL DEFAULT '',
    items_json BLOB NOT NULL DEFAULT X'',
    bytes INTEGER NOT NULL DEFAULT 0,
    updated_at_ms INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS codex_response_contexts_updated
    ON codex_response_contexts(updated_at_ms);
CREATE INDEX IF NOT EXISTS codex_response_contexts_prune
    ON codex_response_contexts(updated_at_ms ASC, bytes, response_id);
`

type writeKind int

const (
	writeItems writeKind = iota
	writeAccount
)

type writeOp struct {
	kind       writeKind
	responseID string
	accountRef string
	model      string
	items      []json.RawMessage
	updatedAt  time.Time
}

// Store 是 codexcontext.Store 的 SQLite 实现。
type Store struct {
	db     *sql.DB
	ctx    context.Context
	cancel context.CancelFunc
	queue  chan writeOp
	done   chan struct{}
	wg     sync.WaitGroup
	once   sync.Once
	writes int
}

var _ codexcontext.Store = (*Store)(nil)

// Open 打开独立的 codex-response-contexts.db 并确保响应上下文表存在，同时启动后台写协程。
func Open(ctx context.Context, aiHomeDir string) (*Store, error) {
	root := strings.TrimSpace(aiHomeDir)
	if root == "" {
		return nil, errors.New("codex_response_context_home_required")
	}
	if err := os.MkdirAll(root, 0o700); err != nil {
		return nil, fmt.Errorf("创建 AIH 数据目录失败: %w", err)
	}
	path := filepath.Join(root, DatabaseFileName)
	dsn := "file:" + path + "?_txlock=immediate&_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)&_pragma=synchronous(NORMAL)&_pragma=temp_store(MEMORY)&_pragma=cache_size(-8192)&_pragma=foreign_keys(1)"
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, fmt.Errorf("打开响应上下文数据库失败: %w", err)
	}
	db.SetMaxOpenConns(2)
	db.SetMaxIdleConns(1)
	db.SetConnMaxLifetime(30 * time.Minute)
	if _, err := db.ExecContext(ctx, schema); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("初始化响应上下文表失败: %w", err)
	}
	// 旧版本已建表时 CREATE IF NOT EXISTS 不会补列；model 用于 HTTP 续接帧补回。
	if _, err := db.ExecContext(ctx,
		`ALTER TABLE codex_response_contexts ADD COLUMN model TEXT NOT NULL DEFAULT ''`); err != nil &&
		!strings.Contains(strings.ToLower(err.Error()), "duplicate column") {
		_ = db.Close()
		return nil, fmt.Errorf("迁移响应上下文 model 列失败: %w", err)
	}
	bgCtx, cancel := context.WithCancel(context.Background())
	store := &Store{
		db:     db,
		ctx:    bgCtx,
		cancel: cancel,
		queue:  make(chan writeOp, writeQueueSize),
		done:   make(chan struct{}),
	}
	store.wg.Add(1)
	go store.run()
	return store, nil
}

// Close 停止后台写协程并关闭数据库连接。
func (store *Store) Close() error {
	if store == nil || store.db == nil {
		return nil
	}
	store.once.Do(func() {
		store.cancel()
		close(store.done)
	})
	store.wg.Wait()
	return store.db.Close()
}

// SaveItems 入队保存完整上下文；队列满时丢弃本次持久化。
func (store *Store) SaveItems(responseID string, items []json.RawMessage, updatedAt time.Time) {
	if store == nil || strings.TrimSpace(responseID) == "" || len(items) == 0 {
		return
	}
	// 只入队原始 item，JSON 编码与压缩放到后台协程，避免在 WS 读路径上做 MB 级拷贝。
	store.enqueue(writeOp{kind: writeItems, responseID: responseID, items: items, updatedAt: updatedAt})
}

// SaveBinding 入队保存账号归属与模型；队列满时丢弃。
func (store *Store) SaveBinding(responseID, accountRef, model string, updatedAt time.Time) {
	if store == nil || strings.TrimSpace(responseID) == "" || strings.TrimSpace(accountRef) == "" {
		return
	}
	store.enqueue(writeOp{kind: writeAccount, responseID: responseID, accountRef: accountRef, model: model, updatedAt: updatedAt})
}

// Load 读取一条未过期的持久化记录。
func (store *Store) Load(ctx context.Context, responseID string) (codexcontext.Record, bool, error) {
	if store == nil || store.db == nil || strings.TrimSpace(responseID) == "" {
		return codexcontext.Record{}, false, nil
	}
	var accountRef string
	var model string
	var items []byte
	var updatedAtMS int64
	err := store.db.QueryRowContext(ctx,
		`SELECT account_ref, model, items_json, updated_at_ms FROM codex_response_contexts WHERE response_id = ?`,
		responseID,
	).Scan(&accountRef, &model, &items, &updatedAtMS)
	if errors.Is(err, sql.ErrNoRows) {
		return codexcontext.Record{}, false, nil
	}
	if err != nil {
		return codexcontext.Record{}, false, err
	}
	updatedAt := time.UnixMilli(updatedAtMS)
	if time.Since(updatedAt) > RecordTTL {
		return codexcontext.Record{}, false, nil
	}
	record := codexcontext.Record{AccountRef: accountRef, Model: model, UpdatedAt: updatedAt}
	if len(items) > 0 {
		decoded, err := decodeItems(items)
		if err != nil {
			return codexcontext.Record{}, false, nil
		}
		record.Items = decoded
	}
	return record, true, nil
}

func (store *Store) enqueue(op writeOp) {
	select {
	case <-store.done:
	case store.queue <- op:
	default:
		// 持久化是尽力而为：热路径优先，队列满时不阻塞。
	}
}

func (store *Store) run() {
	defer store.wg.Done()
	select {
	case <-store.done:
		return
	default:
		store.prune()
	}
	ticker := time.NewTicker(pruneInterval)
	defer ticker.Stop()
	for {
		select {
		case <-store.done:
			return
		case <-ticker.C:
			store.prune()
		case op := <-store.queue:
			store.apply(op)
			store.writes++
			if store.writes%pruneEveryWrites == 0 {
				store.prune()
			}
		}
	}
}

func encodeItems(items []json.RawMessage) ([]byte, error) {
	raw, err := json.Marshal(items)
	if err != nil {
		return nil, err
	}
	var buf bytes.Buffer
	gz, err := gzip.NewWriterLevel(&buf, gzip.BestSpeed)
	if err != nil {
		return nil, err
	}
	if _, err := gz.Write(raw); err != nil {
		_ = gz.Close()
		return nil, err
	}
	if err := gz.Close(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

func decodeItems(raw []byte) ([]json.RawMessage, error) {
	payload := raw
	if len(raw) >= 2 && raw[0] == 0x1f && raw[1] == 0x8b {
		gz, err := gzip.NewReader(bytes.NewReader(raw))
		if err != nil {
			return nil, err
		}
		defer gz.Close()
		decompressed, err := io.ReadAll(io.LimitReader(gz, maxDecodeBytes+1))
		if err != nil {
			return nil, err
		}
		if int64(len(decompressed)) > maxDecodeBytes {
			return nil, errors.New("codex_response_context_payload_too_large")
		}
		payload = decompressed
	}
	var items []json.RawMessage
	if err := json.Unmarshal(payload, &items); err != nil {
		return nil, err
	}
	return items, nil
}

func (store *Store) apply(op writeOp) {
	ctx, cancel := context.WithTimeout(store.ctx, 10*time.Second)
	defer cancel()
	nowMS := op.updatedAt.UnixMilli()
	switch op.kind {
	case writeItems:
		encoded, err := encodeItems(op.items)
		if err != nil {
			return
		}
		if int64(len(encoded)) > MaxRecordBytes {
			log.Printf("codex response context: 单条上下文超限跳过持久化 response_id=%s bytes=%d limit=%d", op.responseID, len(encoded), MaxRecordBytes)
			return
		}
		if _, err := store.db.ExecContext(ctx, `
INSERT INTO codex_response_contexts (response_id, account_ref, items_json, bytes, updated_at_ms)
VALUES (?, '', ?, ?, ?)
ON CONFLICT(response_id) DO UPDATE SET
    items_json = excluded.items_json,
    bytes = excluded.bytes,
    updated_at_ms = excluded.updated_at_ms`,
			op.responseID, encoded, int64(len(encoded)), nowMS); err != nil {
			if store.ctx.Err() == nil {
				log.Printf("codex response context: 保存上下文失败 response_id=%s err=%v", op.responseID, err)
			}
		}
	case writeAccount:
		if _, err := store.db.ExecContext(ctx, `
INSERT INTO codex_response_contexts (response_id, account_ref, model, items_json, bytes, updated_at_ms)
VALUES (?, ?, ?, X'', 0, ?)
ON CONFLICT(response_id) DO UPDATE SET
    account_ref = excluded.account_ref,
    model = CASE WHEN excluded.model <> '' THEN excluded.model ELSE model END,
    updated_at_ms = excluded.updated_at_ms`,
			op.responseID, op.accountRef, op.model, nowMS); err != nil {
			if store.ctx.Err() == nil {
				log.Printf("codex response context: 保存账号归属失败 response_id=%s err=%v", op.responseID, err)
			}
		}
	}
}

// prune 分批删除过期记录，并依托覆盖索引按字节/条数上限批量淘汰最旧记录。
func (store *Store) prune() {
	ctx, cancel := context.WithTimeout(store.ctx, 30*time.Second)
	defer cancel()
	cutoff := time.Now().Add(-RecordTTL).UnixMilli()
	deletedAny := false
	for {
		res, err := store.db.ExecContext(ctx, `
DELETE FROM codex_response_contexts
WHERE response_id IN (
    SELECT response_id
    FROM codex_response_contexts
    WHERE updated_at_ms < ?
    ORDER BY updated_at_ms ASC
    LIMIT ?
)`, cutoff, pruneBatchSize)
		if err != nil {
			return
		}
		affected, err := res.RowsAffected()
		if err != nil || affected == 0 {
			break
		}
		deletedAny = true
	}
	var count int64
	var totalBytes int64
	if err := store.db.QueryRowContext(ctx,
		`SELECT COUNT(*), COALESCE(SUM(bytes), 0) FROM codex_response_contexts`).Scan(&count, &totalBytes); err != nil {
		return
	}
	for count > MaxRecords || totalBytes > MaxBytes {
		rows, err := store.db.QueryContext(ctx,
			`SELECT response_id, bytes FROM codex_response_contexts ORDER BY updated_at_ms ASC LIMIT ?`, pruneBatchSize)
		if err != nil {
			return
		}
		type victim struct {
			id    string
			bytes int64
		}
		var batch []victim
		for rows.Next() {
			var v victim
			if scanErr := rows.Scan(&v.id, &v.bytes); scanErr != nil {
				_ = rows.Close()
				return
			}
			batch = append(batch, v)
		}
		rowsErr := rows.Err()
		_ = rows.Close()
		if rowsErr != nil || len(batch) == 0 {
			break
		}
		ids := make([]any, 0, len(batch))
		placeholders := make([]string, 0, len(batch))
		var deletedCount int64
		var deletedBytes int64
		for _, v := range batch {
			ids = append(ids, v.id)
			placeholders = append(placeholders, "?")
			deletedCount++
			deletedBytes += v.bytes
			if count-deletedCount <= MaxRecords && totalBytes-deletedBytes <= MaxBytes {
				break
			}
		}
		query := "DELETE FROM codex_response_contexts WHERE response_id IN (" + strings.Join(placeholders, ",") + ")"
		if _, err := store.db.ExecContext(ctx, query, ids...); err != nil {
			return
		}
		deletedAny = true
		count -= deletedCount
		totalBytes -= deletedBytes
	}
	if deletedAny {
		_, _ = store.db.ExecContext(ctx, "PRAGMA wal_checkpoint(PASSIVE)")
	}
}
