#!/usr/bin/env node
'use strict';

/**
 * 把旧版 Node 存储的「上游错误映射组」导入 Go，并逐字段核对。
 * 脚本是一次性客户端，导入和核对均直连 aih-server 的管理接口。
 *
 * 用法：
 *   node scripts/import-upstream-mappings.js --dry-run   只看 Node 存量，不发请求
 *   node scripts/import-upstream-mappings.js            导入（可重复跑，同内容幂等）
 *   node scripts/import-upstream-mappings.js --verify    对拍 Node 与 Go，不一致时退出码 1
 *
 * 环境变量：
 *   AIH_HOME_DIR                  app-state 所在目录（默认 ~/.ai_home）
 *   AIH_SERVER_MANAGEMENT_KEY     Go 管理密钥（默认从本地 config:server 读）
 *   AIH_UPSTREAM_MAPPING_ENDPOINT Go 服务基址，指定数据目录时写入必填（默认 http://127.0.0.1:9527）
 */

const fs = require('node:fs');
const { resolveAiHomeDir } = require('../lib/runtime/aih-home');

const { readUpstreamErrorMappingGroups } = require('../lib/server/upstream-error-mapping-store');
const { readJsonValue } = require('../lib/server/app-state-store');

const COLLECTION_PATH = '/v1/management/upstream-error-mapping-groups';
const IMPORT_PATH = COLLECTION_PATH + '/import';
const CONTENT_FIELDS = Object.freeze(['name', 'description', 'provider', 'enabled', 'rules']);
const configuredEndpoint = process.env.AIH_UPSTREAM_MAPPING_ENDPOINT?.trim();
const ENDPOINT = (configuredEndpoint || 'http://127.0.0.1:9527').replace(/\/+$/, '');

function parseArgs(argv) {
  const options = { dryRun: false, verify: false, help: false };
  for (const arg of argv) {
    if (arg === '--dry-run') options.dryRun = true;
    else if (arg === '--verify') options.verify = true;
    else if (arg === '--help' || arg === '-h') options.help = true;
    else throw new Error('未知参数: ' + arg);
  }
  if (options.dryRun && options.verify) throw new Error('--dry-run 和 --verify 不能同时使用');
  return options;
}

function printUsage() {
  console.log('用法: node scripts/import-upstream-mappings.js [--dry-run | --verify]');
  console.log('AIH_UPSTREAM_MAPPING_ENDPOINT: Go 服务基址，指定数据目录时写入必填（默认 http://127.0.0.1:9527）');
}

function resolveManagementKey(aiHomeDir) {
  const fromEnv = String(process.env.AIH_SERVER_MANAGEMENT_KEY || '').trim();
  if (fromEnv) return fromEnv;
  // 与用量导入脚本一致，使用本地配置的 Go 管理密钥。
  const config = readJsonValue(fs, aiHomeDir, 'config:server');
  return String(config && config.managementKey || '').trim();
}

async function request(pathname, options = {}) {
  const headers = { authorization: 'Bearer ' + options.key };
  if (options.body !== undefined) headers['content-type'] = 'application/json';
  const response = await fetch(ENDPOINT + pathname, {
    method: options.method || 'GET',
    redirect: 'error',
    headers,
    body: options.body === undefined ? undefined : JSON.stringify(options.body)
  });
  const text = await response.text();
  let payload = null;
  try { payload = text ? JSON.parse(text) : null; } catch (_error) {}
  if (!response.ok) {
    const code = typeof payload?.error === 'string' ? payload.error : payload?.error?.code;
    const error = typeof code === 'string' && /^[a-z0-9_]{1,64}$/.test(code) ? code : 'http_' + response.status;
    const failure = new Error((options.method || 'GET') + ' ' + pathname + ' -> ' + response.status + ' ' + error);
    failure.status = response.status;
    failure.payload = payload;
    throw failure;
  }
  if (payload?.source !== 'go' || !Array.isArray(payload.groups)) {
    throw new Error('未收到 Go 映射组回执，请核对管理接口地址');
  }
  return payload;
}

function isPlainObject(value) {
  return Boolean(value) && typeof value === 'object' && !Array.isArray(value);
}

function formatValue(value) {
  if (value === undefined) return 'undefined';
  const text = JSON.stringify(value);
  return text === undefined ? String(value) : text;
}

// 逐层比较，数组按下标比——规则顺序是匹配语义的一部分，不能排序后再比。
function diffValues(pathname, nodeValue, goValue, diffs) {
  if (Array.isArray(nodeValue) || Array.isArray(goValue)) {
    if (!Array.isArray(nodeValue) || !Array.isArray(goValue)) {
      diffs.push(pathname + ': 类型不一致 node=' + formatValue(nodeValue) + ' go=' + formatValue(goValue));
      return;
    }
    if (nodeValue.length !== goValue.length) {
      diffs.push(pathname + ': 长度不一致 node=' + nodeValue.length + ' go=' + goValue.length);
    }
    const length = Math.max(nodeValue.length, goValue.length);
    for (let index = 0; index < length; index += 1) {
      if (index >= nodeValue.length) diffs.push(pathname + '[' + index + ']: Node 缺失，Go=' + formatValue(goValue[index]));
      else if (index >= goValue.length) diffs.push(pathname + '[' + index + ']: Go 缺失，Node=' + formatValue(nodeValue[index]));
      else diffValues(pathname + '[' + index + ']', nodeValue[index], goValue[index], diffs);
    }
    return;
  }
  if (isPlainObject(nodeValue) || isPlainObject(goValue)) {
    if (!isPlainObject(nodeValue) || !isPlainObject(goValue)) {
      diffs.push(pathname + ': 类型不一致 node=' + formatValue(nodeValue) + ' go=' + formatValue(goValue));
      return;
    }
    const keys = new Set([...Object.keys(nodeValue), ...Object.keys(goValue)]);
    for (const key of [...keys].sort()) {
      const childPath = pathname + '.' + key;
      if (!Object.prototype.hasOwnProperty.call(nodeValue, key)) {
        diffs.push(childPath + ': Node 缺失，Go=' + formatValue(goValue[key]));
      } else if (!Object.prototype.hasOwnProperty.call(goValue, key)) {
        diffs.push(childPath + ': Go 缺失，Node=' + formatValue(nodeValue[key]));
      } else {
        diffValues(childPath, nodeValue[key], goValue[key], diffs);
      }
    }
    return;
  }
  if (!Object.is(nodeValue, goValue)) {
    diffs.push(pathname + ': node=' + formatValue(nodeValue) + ' go=' + formatValue(goValue));
  }
}

function contentOf(group) {
  const source = group && typeof group === 'object' ? group : {};
  const content = {};
  for (const field of CONTENT_FIELDS) content[field] = source[field];
  return content;
}

function compareGroups(nodeGroups, goGroups) {
  const diffs = [];
  const nodeById = new Map(nodeGroups.map((group) => [String(group && group.id || ''), group]));
  const goById = new Map(goGroups.map((group) => [String(group && group.id || ''), group]));
  if (nodeGroups.length !== goGroups.length) {
    diffs.push('组数量不一致: Node=' + nodeGroups.length + ' Go=' + goGroups.length);
  }
  for (const [id, group] of nodeById) {
    if (!goById.has(id)) {
      diffs.push('组 ' + id + ': Node 有，Go 缺失');
      continue;
    }
    diffValues('组 ' + id, contentOf(group), contentOf(goById.get(id)), diffs);
  }
  for (const id of goById.keys()) {
    if (!nodeById.has(id)) diffs.push('组 ' + id + ': Go 有，Node 缺失');
  }
  return diffs;
}

function printGroups(groups) {
  for (const group of groups) {
    const rules = Array.isArray(group.rules) ? group.rules.length : 0;
    console.log('  ' + String(group.id || '(no id)')
      + '  provider=' + String(group.provider || 'all')
      + '  enabled=' + (group.enabled !== false)
      + '  rules=' + rules
      + '  ' + String(group.name || ''));
  }
}

async function runImport(groups, key) {
  const payload = await request(IMPORT_PATH, { method: 'POST', key, body: { groups } });
  const { imported, skipped, conflicts, failed = 0 } = payload;
  if (![imported, skipped, conflicts, failed].every(n => Number.isSafeInteger(n) && n >= 0)
    || imported + skipped + conflicts + failed !== groups.length) {
    throw new Error('Go 映射组导入回执与提交条数不符');
  }
  console.log(`imported=${imported} skipped=${skipped} conflicts=${conflicts}`);
  if (Array.isArray(payload.errors) && payload.errors.length) {
    for (const failure of payload.errors) {
      console.log('  failed: ' + String(failure.id || '(no id)') + ' ' + String(failure.error || ''));
    }
    console.error('导入存在失败组，未完全收敛');
    return 1;
  }
  if (failed || payload.ok !== true) throw new Error('Go 映射组导入未完成');
  if (conflicts > 0) {
    console.error('存在同 id 但内容不同的组（Go 保留原内容）；先人工确认再重跑');
    return 1;
  }
  return 0;
}

async function runVerify(nodeGroups, key) {
  const payload = await request(COLLECTION_PATH, { method: 'GET', key });
  const goGroups = payload.groups;
  console.log('verify: Node=' + nodeGroups.length + ' Go=' + goGroups.length);
  const diffs = compareGroups(nodeGroups, goGroups);
  if (diffs.length === 0) {
    console.log('对拍通过：幂等键与各字段一致');
    return 0;
  }
  for (const diff of diffs) console.log('DIFF ' + diff);
  console.error('对拍失败：共 ' + diffs.length + ' 处差异');
  return 1;
}

async function main() {
  const options = parseArgs(process.argv.slice(2));
  if (options.help) {
    printUsage();
    return 0;
  }
  // 兼容此脚本原有的 AI_HOME_DIR 参数。不要用副本中的凭据默认写入本机 9527。
  const explicit = process.env.AIH_HOME_DIR || process.env.AI_HOME_DIR;
  if (!options.dryRun && !options.verify && !configuredEndpoint && (explicit || process.env.AI_HOME || process.env.AIH_HOST_HOME)) {
    throw new Error('请用 AIH_UPSTREAM_MAPPING_ENDPOINT 明确指定写入目标');
  }
  const aiHomeDir = resolveAiHomeDir({ aiHomeDir: explicit });
  // 复用 store 的读函数：它已经做了 id / provider / rules 的归一化，
  // 自己解析 KV 会把「Node 归一化后的真值」变成另一份实现。
  const stored = readUpstreamErrorMappingGroups(fs, aiHomeDir);
  const groups = Array.isArray(stored.groups) ? stored.groups : [];
  console.log('Node 存量映射组: ' + groups.length + '（' + aiHomeDir + '）');
  printGroups(groups);

  if (options.verify) {
    const key = resolveManagementKey(aiHomeDir);
    if (!key) throw new Error('缺少 Management Key（app-state 的 config:server 或 AIH_SERVER_MANAGEMENT_KEY）');
    return runVerify(groups, key);
  }
  if (options.dryRun) {
    console.log('dry-run：不发送导入请求');
    return 0;
  }
  if (groups.length === 0) {
    console.log('没有需要导入的映射组');
    return 0;
  }
  const key = resolveManagementKey(aiHomeDir);
  if (!key) throw new Error('缺少 Management Key（app-state 的 config:server 或 AIH_SERVER_MANAGEMENT_KEY）');
  return runImport(groups, key);
}

main().then((code) => {
  process.exitCode = Number(code) || 0;
}).catch((error) => {
  console.error('import-upstream-mappings failed:', error && error.message);
  process.exitCode = 1;
});
