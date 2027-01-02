// Translation cache owns no raw source or provider credential. Cache keys bind
// the effective prompt, ordered executable routes and authenticated caller.
package translation

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/madou1217/ai_home/internal/adapters/sqlitefile"
	_ "github.com/madou1217/ai_home/internal/adapters/sqlitemutex"
	_ "modernc.org/sqlite"
)

const (
	CacheVersion       = 1
	DefaultCacheDays   = 7
	MaxCacheDays       = 365
	maxCacheEntryBytes = 256 * 1024
	maxCacheBytes      = 64 * 1024 * 1024
	maxCacheEntries    = 10000
)

type CachePolicy struct {
	Enabled bool
	Days    int
	Scope   string
	// Variant binds permission policy/catalog changes without retaining secrets.
	Variant string
}

type CacheInfo struct {
	Entries    int64 `json:"entries"`
	Bytes      int64 `json:"bytes"`
	Generation int64 `json:"generation"`
}

func CacheDays(days int) int {
	if days <= 0 {
		return DefaultCacheDays
	}
	if days > MaxCacheDays {
		return MaxCacheDays
	}
	return days
}
func cacheDigest(value any) string {
	b, err := json.Marshal(value)
	if err != nil {
		return ""
	}
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:])
}
func CacheScope(key, identity string) string {
	if strings.TrimSpace(key) == "" || identity == "" {
		return ""
	}
	return cacheDigest([]string{"aih.translation.cache.scope.v1", key, identity})
}
func GatewayCacheScope(cfg GatewayConfig) string {
	if cfg.ClientKey == nil {
		return ""
	}
	return CacheScope(strings.TrimSpace(cfg.ClientKey()), "master")
}

func openTranslationCache(ctx context.Context, databasePath string) (*sql.DB, error) {
	if strings.TrimSpace(databasePath) == "" {
		return nil, errors.New("translation cache directory unavailable")
	}
	dir := filepath.Join(filepath.Dir(databasePath), "translation-cache-v1")
	if err := os.MkdirAll(dir, 0700); err != nil {
		return nil, err
	}
	if err := os.Chmod(dir, 0700); err != nil {
		return nil, err
	}
	file := filepath.Join(dir, "cache.sqlite3")
	f, err := os.OpenFile(file, os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return nil, err
	}
	err = f.Chmod(0600)
	_ = f.Close()
	if err != nil {
		return nil, err
	}
	uri := sqlitefile.URL(file)
	q := uri.Query()
	q.Set("mode", "rwc")
	q.Set("_txlock", "immediate")
	q.Add("_pragma", "busy_timeout(350)")
	q.Add("_pragma", "secure_delete(ON)")
	q.Add("_pragma", "max_page_count(32768)")
	uri.RawQuery = q.Encode()
	db, err := sql.Open("sqlite", uri.String())
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	db.SetMaxIdleConns(1)
	_, err = db.ExecContext(ctx, `
 CREATE TABLE IF NOT EXISTS cache_control (id INTEGER PRIMARY KEY CHECK(id=1), generation INTEGER NOT NULL);
 INSERT OR IGNORE INTO cache_control(id,generation) VALUES(1,0);
 CREATE TABLE IF NOT EXISTS translations (
   key TEXT PRIMARY KEY, scope TEXT NOT NULL, text TEXT NOT NULL,
   route_index INTEGER NOT NULL, created INTEGER NOT NULL, expires INTEGER NOT NULL,
   size INTEGER NOT NULL
 );
 CREATE INDEX IF NOT EXISTS translation_cache_scope ON translations(scope);
 CREATE INDEX IF NOT EXISTS translation_cache_expiry ON translations(expires);
 `)
	if err != nil {
		_ = db.Close()
		return nil, err
	}
	return db, nil
}

func TranslationCacheInfo(ctx context.Context, databasePath, scope string, all bool) (CacheInfo, error) {
	if !all && scope == "" {
		return CacheInfo{}, errors.New("cache scope unavailable")
	}
	db, err := openTranslationCache(ctx, databasePath)
	if err != nil {
		return CacheInfo{}, err
	}
	defer db.Close()
	var info CacheInfo
	query := "SELECT COUNT(*), COALESCE(SUM(size),0), (SELECT generation FROM cache_control WHERE id=1) FROM translations WHERE expires>?"
	args := []any{time.Now().UnixMilli()}
	if !all {
		query += " AND scope=?"
		args = append(args, scope)
	}
	err = db.QueryRowContext(ctx, query, args...).Scan(&info.Entries, &info.Bytes, &info.Generation)
	return info, err
}

// Clear increments an epoch in the same transaction as deletion. A translation
// started before clear cannot repopulate the cache afterwards.
func ClearTranslationCache(ctx context.Context, databasePath, scope string, all bool) (CacheInfo, error) {
	if !all && scope == "" {
		return CacheInfo{}, errors.New("cache scope unavailable")
	}
	db, err := openTranslationCache(ctx, databasePath)
	if err != nil {
		return CacheInfo{}, err
	}
	defer db.Close()
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return CacheInfo{}, err
	}
	defer tx.Rollback()
	if all {
		_, err = tx.ExecContext(ctx, "DELETE FROM translations")
	} else {
		_, err = tx.ExecContext(ctx, "DELETE FROM translations WHERE scope=?", scope)
	}
	if err != nil {
		return CacheInfo{}, err
	}
	if _, err = tx.ExecContext(ctx, "UPDATE cache_control SET generation=generation+1 WHERE id=1"); err != nil {
		return CacheInfo{}, err
	}
	var info CacheInfo
	if err = tx.QueryRowContext(ctx, "SELECT generation FROM cache_control WHERE id=1").Scan(&info.Generation); err != nil {
		return CacheInfo{}, err
	}
	if err = tx.Commit(); err != nil {
		return CacheInfo{}, err
	}
	return info, nil
}

type cacheRoute struct{ Provider, Model, ModelProvider, Config string }

func translationCacheKey(ctx context.Context, input ExecuteRouteInput, opts RunOptions, policy CachePolicy, plan []PlanEntry) string {
	routes := make([]cacheRoute, 0, len(plan))
	for _, entry := range plan {
		r := entry.Route
		if entry.Descriptor == nil {
			return ""
		}
		cfg := ""
		if r.Provider != "aih-gateway" {
			values, err := opts.readProviderConfig(ctx, *entry.Descriptor)
			if err != nil || !ProjectPublicProviderConfig(*entry.Descriptor, values).Configured {
				return ""
			}
			cfg = cacheDigest(values)
			if plugin, ok := opts.Plugins.Providers[r.Provider]; ok {
				if plugin.Revision == "" {
					return ""
				}
				cfg = cacheDigest([]string{cfg, plugin.Revision})
				// Independently installed plugins may implement each operation differently.
				// Only release-owned providers have the common cross-operation contract.
				if entry.Descriptor.ConfigOwner != "" {
					cfg = cacheDigest([]string{cfg, entry.Operation})
				}
			} else {
				return ""
			}
		}
		routes = append(routes, cacheRoute{r.Provider, r.Model, r.ModelProvider, cfg})
	}
	// selection/page/replace are the same streaming contract; batch may use a
	// different adapter/response contract. Equal effective prompts can share.
	return cacheDigest(struct {
		Version                         int
		Scope, Variant                  string
		Batch                           bool
		Text, Source, Target, Formality string
		Glossary                        []GlossaryItem
		Messages                        []ChatMessage
		MaxTokens                       int
		Routes                          []cacheRoute
	}{CacheVersion, policy.Scope, policy.Variant, normalizeOperation(opts.Operation) == "batch", input.Text, input.Source, input.Target, input.Formality, NormalizeGlossary(input.Glossary), input.Messages, input.MaxTokens, routes})
}

type cachedTranslation struct {
	Text       string
	RouteIndex int
	ExpiresAt  int64
}

func cacheLookup(ctx context.Context, path, key, scope string, days int) (cachedTranslation, int64, bool, error) {
	db, err := openTranslationCache(ctx, path)
	if err != nil {
		return cachedTranslation{}, 0, false, err
	}
	defer db.Close()
	var generation int64
	if err = db.QueryRowContext(ctx, "SELECT generation FROM cache_control WHERE id=1").Scan(&generation); err != nil {
		return cachedTranslation{}, 0, false, err
	}
	now := time.Now()
	var value cachedTranslation
	err = db.QueryRowContext(ctx, "SELECT text,route_index,MIN(expires,created+?) FROM translations WHERE key=? AND scope=? AND expires>? AND created>=?", int64(days)*86400000, key, scope, now.UnixMilli(), now.Add(-time.Duration(days)*24*time.Hour).UnixMilli()).Scan(&value.Text, &value.RouteIndex, &value.ExpiresAt)
	if errors.Is(err, sql.ErrNoRows) {
		return value, generation, false, nil
	}
	return value, generation, err == nil, err
}

func cacheStore(ctx context.Context, path, key, scope string, generation int64, days int, value cachedTranslation) (int64, error) {
	if strings.TrimSpace(value.Text) == "" || len(value.Text) > maxCacheEntryBytes || ctx.Err() != nil {
		return 0, nil
	}
	db, err := openTranslationCache(ctx, path)
	if err != nil {
		return 0, err
	}
	defer db.Close()
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	var current int64
	if err = tx.QueryRowContext(ctx, "SELECT generation FROM cache_control WHERE id=1").Scan(&current); err != nil {
		return 0, err
	}
	if current != generation {
		return 0, nil
	}
	config, err := ReadSettings(ctx, path)
	if err != nil {
		return 0, err
	}
	if config != nil {
		if !config.CacheEnabled {
			return 0, nil
		}
		if days > CacheDays(config.CacheDays) {
			days = CacheDays(config.CacheDays)
		}
	}
	now := time.Now()
	expires := now.Add(time.Duration(days) * 24 * time.Hour).UnixMilli()
	if _, err = tx.ExecContext(ctx, "DELETE FROM translations WHERE expires<=?", now.UnixMilli()); err != nil {
		return 0, err
	}
	if _, err = tx.ExecContext(ctx, "INSERT INTO translations(key,scope,text,route_index,created,expires,size) VALUES(?,?,?,?,?,?,?) ON CONFLICT(key) DO UPDATE SET text=excluded.text,route_index=excluded.route_index,created=excluded.created,expires=excluded.expires,size=excluded.size", key, scope, value.Text, value.RouteIndex, now.UnixMilli(), expires, len(value.Text)); err != nil {
		return 0, err
	}
	// Bound total payload and row count, including all authenticated scopes.
	if _, err = tx.ExecContext(ctx, `DELETE FROM translations WHERE key IN (
 SELECT key FROM (SELECT key, row_number() OVER (ORDER BY created DESC,key) AS n,
 SUM(size) OVER (ORDER BY created DESC,key ROWS UNBOUNDED PRECEDING) AS bytes FROM translations)
 WHERE n>? OR bytes>?)`, maxCacheEntries, maxCacheBytes); err != nil {
		return 0, err
	}
	if err := tx.Commit(); err != nil {
		return 0, err
	}
	return expires, nil
}

var cacheFlights sync.Map

// RunCachedRoutes is shared by the HTTP data plane, management plane and native
// direct execution. A miss streams normally. Identical concurrent requests
// join the first complete result; failed/cancelled results never enter storage.
func RunCachedRoutes(ctx context.Context, input ExecuteRouteInput, opts RunOptions, policy CachePolicy, emit func(StreamEvent)) RunResult {
	if !policy.Enabled || policy.Scope == "" || opts.DatabasePath == "" || opts.ExecuteRoute != nil {
		return RunRoutes(ctx, input, opts, emit)
	}
	plan := PlanRoutes(opts.Routes, opts.Operation, opts.Plugins)
	if len(plan) == 0 {
		return RunRoutes(ctx, input, opts, emit)
	}
	opts = opts.pinProviderConfigs(ctx, plan)
	days := CacheDays(policy.Days)
	key := translationCacheKey(ctx, input, opts, policy, plan)
	if key == "" {
		return RunRoutes(ctx, input, opts, emit)
	}
	for {
		if ctx.Err() != nil {
			return abortedRunResult()
		}
		cacheCtx, cancel := context.WithTimeout(ctx, time.Second)
		value, generation, hit, err := cacheLookup(cacheCtx, opts.DatabasePath, key, policy.Scope, days)
		cancel()
		if ctx.Err() != nil {
			return abortedRunResult()
		}
		if err != nil {
			return RunRoutes(ctx, input, opts, emit)
		}
		if hit && value.RouteIndex >= 0 && value.RouteIndex < len(plan) && strings.TrimSpace(value.Text) != "" && len(value.Text) <= maxCacheEntryBytes {
			route := plan[value.RouteIndex].Route
			if emit != nil {
				emit(StreamEvent{Type: "delta", Content: value.Text, Cached: true, CacheExpiresAt: value.ExpiresAt})
			}
			return RunResult{OK: true, Text: value.Text, Route: &route, Cached: true, CacheExpiresAt: value.ExpiresAt}
		}
		flightKey := fmt.Sprintf("%s:%s:%d", opts.DatabasePath, key, generation)
		done := make(chan struct{})
		existing, loaded := cacheFlights.LoadOrStore(flightKey, done)
		if loaded {
			select {
			case <-existing.(chan struct{}):
				continue
			case <-ctx.Done():
				return abortedRunResult()
			}
		}
		return func() RunResult {
			defer func() { cacheFlights.Delete(flightKey); close(done) }()
			// A previous owner may have finished between lookup and claiming the flight.
			checkCtx, cancel := context.WithTimeout(ctx, time.Second)
			cached, latest, found, e := cacheLookup(checkCtx, opts.DatabasePath, key, policy.Scope, days)
			cancel()
			if ctx.Err() != nil {
				return abortedRunResult()
			}
			if e == nil && found && latest == generation && cached.RouteIndex >= 0 && cached.RouteIndex < len(plan) && strings.TrimSpace(cached.Text) != "" && len(cached.Text) <= maxCacheEntryBytes {
				route := plan[cached.RouteIndex].Route
				if emit != nil {
					emit(StreamEvent{Type: "delta", Content: cached.Text, Cached: true, CacheExpiresAt: cached.ExpiresAt})
				}
				return RunResult{OK: true, Text: cached.Text, Route: &route, Cached: true, CacheExpiresAt: cached.ExpiresAt}
			}
			result := RunRoutes(ctx, input, opts, emit)
			if result.OK && ctx.Err() == nil && result.Route != nil {
				for i, entry := range plan {
					if entry.Route.ID == result.Route.ID && entry.Route.Provider == result.Route.Provider && entry.Route.Model == result.Route.Model && entry.Route.ModelProvider == result.Route.ModelProvider {
						storeCtx, cancel := context.WithTimeout(ctx, time.Second)
						result.CacheExpiresAt, _ = cacheStore(storeCtx, opts.DatabasePath, key, policy.Scope, generation, days, cachedTranslation{Text: result.Text, RouteIndex: i})
						cancel()
						break
					}
				}
			}
			return result
		}()
	}
}

// BumpTranslationCacheGeneration leaves stored results intact and invalidates
// pending writes after a policy change. Missing databases need no migration.
func BumpTranslationCacheGeneration(ctx context.Context, path string) error {
	if path == "" {
		return nil
	}
	if _, err := os.Stat(filepath.Join(filepath.Dir(path), "translation-cache-v1", "cache.sqlite3")); os.IsNotExist(err) {
		return nil
	} else if err != nil {
		return err
	}
	db, err := openTranslationCache(ctx, path)
	if err != nil {
		return err
	}
	defer db.Close()
	_, err = db.ExecContext(ctx, "UPDATE cache_control SET generation=generation+1 WHERE id=1")
	return err
}
func PruneTranslationCache(ctx context.Context, path string, days int) error {
	if path == "" {
		return nil
	}
	if _, err := os.Stat(filepath.Join(filepath.Dir(path), "translation-cache-v1", "cache.sqlite3")); os.IsNotExist(err) {
		return nil
	} else if err != nil {
		return err
	}
	db, err := openTranslationCache(ctx, path)
	if err != nil {
		return err
	}
	defer db.Close()
	now := time.Now()
	_, err = db.ExecContext(ctx, "DELETE FROM translations WHERE expires<=? OR created<?", now.UnixMilli(), now.Add(-time.Duration(CacheDays(days))*24*time.Hour).UnixMilli())
	return err
}
