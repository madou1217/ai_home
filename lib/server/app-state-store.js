'use strict';

const path = require('node:path');
const { acquireAccountMaintenanceLock, activateRequestedProcessLease } = require('../runtime/account-maintenance-lock');

const { BUSINESS_DB_FILE, getBusinessDatabasePath, rethrowMigrationRequired } = require('./business-database');
const APP_STATE_DB_FILE = BUSINESS_DB_FILE;
const DEFAULT_BUSY_TIMEOUT_MS = 5000;
const WAL_SIZE_LIMIT_BYTES = 64 * 1024 * 1024;
const PRIVATE_FILE_MODE = 0o600;
// 仅缓存真实原生 SQLite 的一次性初始化结果；注入的测试驱动保持每次完整初始化。
const initializedNativeDatabases = new Set();

function listTableInfo(db, tableName) {
  const normalizedName = String(tableName || '').trim();
  if (!/^[A-Za-z_][A-Za-z0-9_]*$/.test(normalizedName)) {
    throw new Error('invalid_app_state_table_name');
  }
  return db.prepare(`PRAGMA table_info(${normalizedName})`).all() || [];
}

function listTableColumns(db, tableName) {
  return listTableInfo(db, tableName)
    .map((row) => String(row && row.name || '').trim())
    .filter(Boolean);
}

function listPrimaryKeyColumns(tableInfo) {
  return (Array.isArray(tableInfo) ? tableInfo : [])
    .filter((row) => Number(row && row.pk) > 0)
    .sort((left, right) => Number(left.pk) - Number(right.pk))
    .map((row) => String(row.name || '').trim())
    .filter(Boolean);
}

function listUniqueKeys(db, tableName) {
  return (db.prepare('SELECT name FROM pragma_index_list(?) WHERE "unique" = 1').all(tableName) || [])
    .map((index) => (db.prepare('SELECT name FROM pragma_index_info(?) ORDER BY seqno').all(index.name) || [])
      .map((column) => String(column && column.name || '').trim())
      .filter(Boolean))
    .filter((columns) => columns.length > 0);
}

function includesColumnList(collection, expected) {
  return collection.some((columns) => columns.length === expected.length
    && expected.every((column, index) => columns[index] === column));
}

function ensureExactTableSchema(db, options = {}) {
  const tableName = String(options.tableName || '').trim();
  const expectedColumns = Array.isArray(options.columns) ? options.columns : [];
  const errorCode = String(options.errorCode || '').trim() || 'app_state_schema_invalid';
  let tableInfo = listTableInfo(db, tableName);
  if (tableInfo.length === 0 && typeof options.create === 'function') {
    options.create();
    tableInfo = listTableInfo(db, tableName);
  }
  const columns = tableInfo.map((row) => String(row && row.name || '').trim()).filter(Boolean);
  const valid = columns.length === expectedColumns.length
    && expectedColumns.every((column, index) => columns[index] === column);
  const expectedPrimaryKey = Array.isArray(options.primaryKey) ? options.primaryKey : null;
  const actualPrimaryKey = listPrimaryKeyColumns(tableInfo);
  const validPrimaryKey = expectedPrimaryKey === null
    || (
      actualPrimaryKey.length === expectedPrimaryKey.length
      && expectedPrimaryKey.every((column, index) => actualPrimaryKey[index] === column)
    );
  const expectedUniqueKeys = Array.isArray(options.uniqueKeys) ? options.uniqueKeys : [];
  const actualUniqueKeys = expectedUniqueKeys.length > 0 ? listUniqueKeys(db, tableName) : [];
  const validUniqueKeys = expectedUniqueKeys.every((keyColumns) => (
    Array.isArray(keyColumns) && includesColumnList(actualUniqueKeys, keyColumns)
  ));
  if (!valid || !validPrimaryKey || !validUniqueKeys) throw new Error(errorCode);
}

function getAppStateDbPath(aiHomeDir) {
  const root = String(aiHomeDir || '').trim();
  return root ? getBusinessDatabasePath(root) : '';
}

function getDatabaseSyncCtor(deps = {}) {
  if (Object.prototype.hasOwnProperty.call(deps, 'DatabaseSync')) {
    const DatabaseSync = deps.DatabaseSync;
    if (deps.strict === true && typeof DatabaseSync !== 'function') {
      throw new Error('app_state_database_unavailable');
    }
    return DatabaseSync;
  }
  try {
    const DatabaseSync = require('node:sqlite').DatabaseSync;
    if (deps.strict === true && typeof DatabaseSync !== 'function') {
      throw new Error('app_state_database_unavailable');
    }
    return DatabaseSync;
  } catch (error) {
    rethrowMigrationRequired(error);
    if (deps.strict === true) throw error;
    return null;
  }
}

function hardenDatabaseFiles(fs, dbPath) {
  if (!fs || typeof fs.chmodSync !== 'function' || !dbPath) return;
  [dbPath, `${dbPath}-wal`, `${dbPath}-shm`].forEach((filePath) => {
    try {
      if (typeof fs.existsSync !== 'function' || fs.existsSync(filePath)) {
        fs.chmodSync(filePath, PRIVATE_FILE_MODE);
      }
    } catch (_error) {}
  });
}

/** An explicitly injected REAL SQLite driver must not bypass maintenance. */
function usesNativeSQLite(DatabaseSync) {
  try {
    const Native = require('node:sqlite').DatabaseSync;
    return DatabaseSync === Native || DatabaseSync.prototype instanceof Native;
  } catch (_) { return false; }
}

function openAppStateDatabase(fs, aiHomeDir, deps = {}) {
  const dbPath = getAppStateDbPath(aiHomeDir);
  const DatabaseSync = getDatabaseSyncCtor(deps);
  if (!dbPath || !fs || typeof fs.mkdirSync !== 'function' || typeof DatabaseSync !== 'function') return null;
  const readOnly = deps.readOnly === true;
  const createIfMissing = !readOnly && deps.createIfMissing !== false;
  const fileExisted = typeof fs.existsSync === 'function' && fs.existsSync(dbPath);
  if (!createIfMissing && !fileExisted) return null;
  if (!readOnly) fs.mkdirSync(path.dirname(dbPath), { recursive: true });
  const realDatabase = !Object.hasOwn(deps, 'DatabaseSync') || usesNativeSQLite(DatabaseSync);
  if (realDatabase) activateRequestedProcessLease(fs, aiHomeDir);
  // Real SQLite connections participate in the OS-backed read lease. Existing
  // injected test drivers keep their own I/O boundary; no production flag bypass.
  const lease = realDatabase ? acquireAccountMaintenanceLock(fs, aiHomeDir) : null;
  let db;
  try {
    db = readOnly ? new DatabaseSync(dbPath, { readOnly: true }) : new DatabaseSync(dbPath);
    const close = db.close.bind(db);
    // A failed close can leave a live connection. Keep exclusion until the
    // native close succeeds; releasing it in finally would allow overlap.
    db.close = () => { close(); lease?.close(); };
    // busy_timeout 与 foreign_keys 是连接级设置，只读连接也可安全设置。
    db.exec(`PRAGMA busy_timeout = ${DEFAULT_BUSY_TIMEOUT_MS}`);
    db.exec('PRAGMA foreign_keys = ON');
    if (readOnly) {
      // 只读路径不做 journal_mode 切换、不建表、不拿写锁，避免每次读取都触发
      // WAL/-shm 创建与 schema 写事务（与 Go modernc 连接并发时容易引发 I/O 抖动）。
      return db;
    }
    if (!realDatabase || !initializedNativeDatabases.has(dbPath)) {
      // 已经是 WAL 时不再重复 PRAGMA journal_mode=WAL（后者会尝试升级独占锁）。
      let currentMode = '';
      try {
        const row = db.prepare('PRAGMA journal_mode').get();
        currentMode = String((row && row.journal_mode) || '').toLowerCase();
      } catch (_) {}
      if (currentMode !== 'wal') {
        db.exec('PRAGMA journal_mode = WAL');
      }
      // SQLite 默认不收缩 WAL：一次大事务（VACUUM、批量导入）撑大后会一直占着那么大的
      // 磁盘。设上限后每次 checkpoint 把 WAL 截回这个大小以内。
      db.exec(`PRAGMA journal_size_limit = ${WAL_SIZE_LIMIT_BYTES}`);
      db.exec('PRAGMA synchronous = NORMAL');
      db.exec(`
        CREATE TABLE IF NOT EXISTS app_kv (
          key TEXT PRIMARY KEY,
          value TEXT NOT NULL,
          updated_at INTEGER NOT NULL
        )
      `);
      hardenDatabaseFiles(fs, dbPath);
      if (realDatabase) initializedNativeDatabases.add(dbPath);
    }
    hardenDatabaseFiles(fs, dbPath);
    return db;
  } catch (error) {
    if (db) {
      try { db.close(); } catch (_closeError) { /* Retain exclusion until process exit. */ }
    } else lease?.close();
    throw error;
  }
}

function readJsonValue(fs, aiHomeDir, key, deps = {}) {
  const normalizedKey = String(key || '').trim();
  if (!normalizedKey) return null;
  let db = null;
  try {
    db = openAppStateDatabase(fs, aiHomeDir, { ...deps, createIfMissing: false, readOnly: true });
    if (!db) return null;
    const row = db.prepare('SELECT value FROM app_kv WHERE key = ?').get(normalizedKey);
    if (!row || !row.value) return null;
    return JSON.parse(String(row.value));
  } catch (error) {
    rethrowMigrationRequired(error);
    if (deps.strict === true) throw error;
    return null;
  } finally {
    if (db && typeof db.close === 'function') {
      try { db.close(); } catch (_closeError) {}
    }
  }
}

/**
 * 按 key 前缀批量读取 JSON 值（一次开库，避免「每个账号开一次」）。
 *
 * 用字典序范围而不是 LIKE：账号 ref 里的 `_` 在 LIKE 里是通配符，转义漏一处就会把
 * 别的键读进来。SQLite 默认的 BINARY 排序对 aih 的 ASCII key 前缀就是字典序。
 *
 * @returns {Map<string, any>} key → 解析后的 JSON；损坏的记录跳过（读侧一律按未配置处理）
 */
function readJsonValuesByPrefix(fs, aiHomeDir, prefix, deps = {}) {
  const normalizedPrefix = String(prefix || '').trim();
  if (!normalizedPrefix) return new Map();
  let db = null;
  try {
    db = openAppStateDatabase(fs, aiHomeDir, { ...deps, createIfMissing: false, readOnly: true });
    if (!db) return new Map();
    const rows = db.prepare('SELECT key, value FROM app_kv WHERE key >= ? AND key < ?')
      .all(normalizedPrefix, `${normalizedPrefix}\uffff`) || [];
    const result = new Map();
    for (const row of rows) {
      try {
        result.set(String(row.key), JSON.parse(String(row.value)));
      } catch (_error) {
        // 单条损坏不影响其它账号读取。
      }
    }
    return result;
  } catch (error) {
    rethrowMigrationRequired(error);
    if (deps.strict === true) throw error;
    return new Map();
  } finally {
    if (db && typeof db.close === 'function') {
      try { db.close(); } catch (_closeError) {}
    }
  }
}

function writeJsonValue(fs, aiHomeDir, key, value, deps = {}) {
  const normalizedKey = String(key || '').trim();
  if (!normalizedKey) return false;
  let db = null;
  try {
    db = openAppStateDatabase(fs, aiHomeDir, deps);
    if (!db) return false;
    db.prepare(`
      INSERT INTO app_kv (key, value, updated_at)
      VALUES (?, ?, ?)
      ON CONFLICT(key) DO UPDATE SET
        value = excluded.value,
        updated_at = excluded.updated_at
    `).run(normalizedKey, JSON.stringify(value), Date.now());
    return true;
  } catch (error) {
    rethrowMigrationRequired(error);
    if (deps.bestEffort) return false;
    throw error;
  } finally {
    if (db && typeof db.close === 'function') {
      try { db.close(); } catch (_closeError) {}
    }
  }
}

function deleteJsonValue(fs, aiHomeDir, key, deps = {}) {
  const normalizedKey = String(key || '').trim();
  if (!normalizedKey) return false;
  let db = null;
  try {
    db = openAppStateDatabase(fs, aiHomeDir, { ...deps, createIfMissing: false, readOnly: true });
    if (!db) return false;
    const result = db.prepare('DELETE FROM app_kv WHERE key = ?').run(normalizedKey);
    return Number(result && result.changes) > 0;
  } catch (error) {
    rethrowMigrationRequired(error);
    if (deps.bestEffort) return false;
    throw error;
  } finally {
    if (db && typeof db.close === 'function') {
      try { db.close(); } catch (_closeError) {}
    }
  }
}

module.exports = {
  APP_STATE_DB_FILE,
  deleteJsonValue,
  ensureExactTableSchema,
  getAppStateDbPath,
  hardenDatabaseFiles,
  listTableColumns,
  openAppStateDatabase,
  readJsonValue,
  readJsonValuesByPrefix,
  writeJsonValue
};
