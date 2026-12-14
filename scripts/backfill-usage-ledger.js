#!/usr/bin/env node
'use strict';

/**
 * 将旧版 Node 记录的历史用量导入 Go 的 usage_ledger。只读源库，按 source_key 幂等。
 * 脚本是一次性客户端，直接请求 aih-server，不依赖 Node 中转服务。
 *
 * 用法：node scripts/backfill-usage-ledger.js [--batch 2000] [--dry-run] [--limit N] [--db PATH] [--source-db OFFLINE_PATH]
 */

const path = require('node:path');
const { DatabaseSync } = require('node:sqlite');
const { getBusinessDatabasePath } = require('../lib/server/business-database');
const { resolveAiHomeDir } = require('../lib/runtime/aih-home');

const DEFAULT_ENDPOINT = 'http://127.0.0.1:9527/v1/management/usage/import';
const MAX_BATCH = 2000; // usagestatsapi.MaxImportEvents

function parseArgs(argv) {
  const options = { batch: MAX_BATCH, dryRun: false, limit: 0, db: '', sourceDb: '' };
  for (let index = 0; index < argv.length; index += 1) {
    if (argv[index] === '--batch' || argv[index] === '--limit') {
      const flag = argv[index];
      const value = Number(argv[++index]);
      if (!Number.isSafeInteger(value) || value < 1) throw new Error(`${flag} 必须是正整数`);
      if (flag === '--batch') options.batch = Math.min(value, MAX_BATCH);
      else options.limit = value;
      continue;
    }
    if (argv[index] === '--help' || argv[index] === '-h') options.help = true;
    else if (argv[index] === '--dry-run') options.dryRun = true;
    else if (argv[index] === '--db' || argv[index] === '--source-db') {
      const flag = argv[index];
      const file = argv[++index];
      if (!file?.trim() || file.startsWith('-')) throw new Error(`${flag} 需要数据库路径`);
      options[flag === '--db' ? 'db' : 'sourceDb'] = file;
    } else throw new Error('未知参数: ' + argv[index]);
  }
  return options;
}

function readManagementKey(db) {
  const row = db.prepare("select json_extract(value,'$.managementKey') as key from app_kv where key='config:server'").get();
  return row && row.key ? String(row.key) : '';
}

// toEvent 把 Node 的计数口径翻译成 Go 账本口径。
//
// Node 的 input_tokens **不含**缓存，total_tokens = input + cache_read + cache_write + output；
// Go 的 input_tokens **含**缓存（CHECK: cached + cache_write <= input），且
// total = input + output。直接照抄会被表约束整批拒掉（实测 2 万行全 skipped）。
function toEvent(row) {
  const input = Number(row.input_tokens) || 0;
  const output = Number(row.output_tokens) || 0;
  const cacheRead = Number(row.cache_read_input_tokens) || 0;
  const cacheWrite = Number(row.cache_creation_input_tokens) || 0;
  return {
    source_key: 'node:' + String(row.event_key || ''),
    account_ref: String(row.account_ref || ''),
    provider: String(row.provider || '').toLowerCase(),
    model: String(row.model || ''),
    session_id: String(row.session_id || ''),
    occurred_at_ms: Number(row.timestamp_ms) || 0,
    input_tokens: input + cacheRead + cacheWrite,
    output_tokens: output,
    cached_input_tokens: cacheRead,
    cache_write_input_tokens: cacheWrite,
    reasoning_tokens: Math.min(Number(row.reasoning_output_tokens) || 0, output),
    // Go 的 total 是「含缓存的 input + output」：表 CHECK 要求 total = input + output，
    // 而这里的 input 已经把缓存并进来了。
    total_tokens: input + cacheRead + cacheWrite + output
  };
}

async function main() {
  const options = parseArgs(process.argv.slice(2));
  if (options.help) {
    console.log('Usage: node scripts/backfill-usage-ledger.js [--batch N] [--dry-run] [--limit N] [--db PATH] [--source-db PATH]');
    console.log(`AIH_IMPORT_ENDPOINT: 完整的 Go 导入地址，指定数据库或数据目录时写入必填（默认 ${DEFAULT_ENDPOINT}）`);
    return;
  }
  // 数据库副本可能沿用原管理密钥。不能从文件位置推断要写入的服务。
  const endpoint = process.env.AIH_IMPORT_ENDPOINT?.trim();
  const explicit = process.env.AIH_HOME_DIR || process.env.AI_HOME_DIR;
  const customDb = options.db || options.sourceDb || explicit || process.env.AI_HOME || process.env.AIH_HOST_HOME;
  if (!options.dryRun && customDb && !endpoint) throw new Error('请用 AIH_IMPORT_ENDPOINT 明确指定写入目标');
  const dbPath = options.db || getBusinessDatabasePath(resolveAiHomeDir({ aiHomeDir: explicit }));
  const sourcePath = options.sourceDb || dbPath;
  const goDb = new DatabaseSync(dbPath, { readOnly: true });
  let db;
  try {
    db = path.resolve(sourcePath) === path.resolve(dbPath)
      ? goDb : new DatabaseSync(sourcePath, { readOnly: true });
    const key = options.dryRun ? '' : process.env.AIH_SERVER_MANAGEMENT_KEY || readManagementKey(goDb);
    if (!key && !options.dryRun) throw new Error('缺少管理密钥');
    // 只导「Go 里还存在的账号」：账本有账号外键，已删除/引用已变更的账号历史无法落库。
    // 额度统计页是按账号看数据，这些历史本来就不会出现在页面上。
    const accounts = new Set(goDb.prepare('select account_ref from accounts').all().map((row) => String(row.account_ref)));
    // Canonical accounts and sync links are authoritative; offline links are compatibility hints.
    const readLinks = (database) => {
      const row = database.prepare("select value from app_kv where key='go-account-sync:state'").get();
      return row && row.value ? JSON.parse(row.value).links || {} : {};
    };
    const links = readLinks(goDb);
    const sourceLinks = db === goDb ? links : readLinks(db);
    // 切流时间点：Go 自己开始记账的第一条（source_key='' 是实时行）。此后的请求
    // Go 已经记过，再从 Node 导入就是重复计数（真机：codex 账号虚高 4.3%，80 条重复）。
    // 每个账号的切流点各自不同：Go 从哪一刻开始为该账号记账，就以那一刻为界。
    // 全局最小时间会把「别的账号早就切了、这个账号还没切」的窗口一起排掉（真机：codex 少 14%）。
    const liveSince = new Map();
    for (const row of goDb.prepare("select account_ref, min(occurred_at_ms) as since from usage_ledger where source_key = '' group by account_ref").all()) {
      liveSince.set(String(row.account_ref), Number(row.since) || 0);
    }
    const goRefFor = (nodeRef) => {
      const original = String(nodeRef);
      if (accounts.has(original)) return original;
      for (const mapping of [links, sourceLinks]) {
        const candidate = String(mapping[original]?.goRef || '');
        if (accounts.has(candidate)) return candidate;
      }
      return original;
    };
    let cursor = 0;
    let total = 0;
    let imported = 0;
    let skipped = 0;
    // 只取可导入的行：早期记录没有账号与模型（account_ref=''），无法落进账本；
    // 它们留在 Node 侧不影响统计，导入时直接跳过。
    const select = db.prepare(`
      SELECT id, event_key, account_ref, provider, model, session_id, timestamp_ms,
             input_tokens, output_tokens, cache_read_input_tokens,
             cache_creation_input_tokens, reasoning_output_tokens, total_tokens
        FROM model_usage_records
       WHERE id > ? AND account_ref <> '' AND model <> ''
       ORDER BY id
       LIMIT ?`);
    for (;;) {
      const rows = select.all(cursor, options.limit ? Math.min(options.batch, options.limit - total) : options.batch);
      if (rows.length === 0) break;
      cursor = Number(rows[rows.length - 1].id);
      total += rows.length;
      const events = rows
        .map(toEvent)
        .map((event) => ({ ...event, account_ref: goRefFor(event.account_ref) }))
        .filter((event) => {
          if (event.source_key === 'node:' || !accounts.has(event.account_ref)) return false;
          // 该账号在 Go 里已有实时记账的起点；此前才需要从 Node 补历史。
          const cutoff = liveSince.get(event.account_ref) || 0;
          return !cutoff || event.occurred_at_ms < cutoff;
        });
      if (!options.dryRun && events.length > 0) {
        const response = await fetch(endpoint || DEFAULT_ENDPOINT, {
          method: 'POST',
          redirect: 'error',
          headers: { 'content-type': 'application/json', authorization: 'Bearer ' + key },
          body: JSON.stringify({ events })
        });
        if (!response.ok) throw new Error('import failed: HTTP ' + response.status);
        const { data } = await response.json();
        if (!Number.isSafeInteger(data?.imported) || data.imported < 0 || !Number.isSafeInteger(data.skipped)
          || data.skipped < 0 || data.imported + data.skipped !== events.length) {
          throw new Error('Go 用量导入回执与提交条数不符');
        }
        imported += data.imported;
        skipped += data.skipped;
      }
      if (total % 50000 === 0) {
        console.log('progress scanned=' + total + ' imported=' + imported + ' skipped=' + skipped);
      }
      if (options.limit && total >= options.limit) break;
    }
    console.log('done scanned=' + total + ' imported=' + imported + ' skipped=' + skipped + (options.dryRun ? ' (dry-run)' : ''));
  } finally {
    if (db && db !== goDb) db.close();
    goDb.close();
  }
}

main().catch((error) => {
  console.error('backfill failed:', error && error.message);
  process.exitCode = 1;
});
