#!/usr/bin/env node
'use strict';

// Separate authenticated collection from the credential-free offline audit.
const { createHash } = require('node:crypto');
const fs = require('node:fs');
const http = require('node:http');
const path = require('node:path');
const { parseArgs } = require('node:util');
const { collectEvidence, LIMIT } = require('./lib/requirements-collection');

const HELP = [
  '用法: node scripts/requirements-evidence-export.js (--id <需求ID> ... | --title-prefix <标题前缀>)',
  '  [--historical-tools] 另查封存历史中缺少模型观测的 Do（总共最多 32 次读取，含复查）。',
  '只读连接本机 127.0.0.1:9527，使用 AIH_SERVER_MANAGEMENT_KEY，逐层包含强制源码前置和迁树基线（含所选卡最多 200 张）。',
  '输出到仓库 .test-artifacts/ 下的新私有目录。回读一致不代表业务或审计通过。',
].join('\n');

function localReader(key) {
  const deadline = AbortSignal.timeout(120000);
  let requests = 0;
  return async (suffix) => {
    if (++requests > 2048 || deadline.aborted) throw new Error('导出请求数或时限已达上限');
    const response = await new Promise((resolve, reject) => {
      http.get({ host: '127.0.0.1', port: 9527, agent: false,
        path: '/v1/management/webui/requirements' + suffix,
        headers: { Authorization: 'Bearer ' + key, Accept: 'application/json' },
        signal: AbortSignal.any([deadline, AbortSignal.timeout(15000)]),
      }, resolve).on('error', reject);
    });
    if (response.statusCode !== 200) {
      response.destroy();
      throw new Error('本机管理接口 HTTP ' + response.statusCode);
    }
    const chunks = [];
    let size = 0;
    for await (const chunk of response) {
      size += chunk.length;
      if (size > 16 * 1024 * 1024) throw new Error('单个管理响应超过 16 MiB');
      chunks.push(chunk);
    }
    let value;
    try { value = JSON.parse(Buffer.concat(chunks).toString('utf8')); }
    catch (_error) { throw new Error('管理响应不是 JSON'); }
    if (value?.ok !== true) throw new Error('管理端未返回成功状态');
    return value;
  };
}

function save({ snapshot, timeline, pass, reads }) {
  const files = { 'snapshot.json': JSON.stringify(snapshot), 'timeline.json': JSON.stringify(timeline) };
  if (Object.values(files).some((text) => Buffer.byteLength(text) > LIMIT)) throw new Error('文件超过 64 MiB');
  const root = path.join(fs.realpathSync(path.resolve(__dirname, '..')), '.test-artifacts');
  if (!fs.existsSync(root)) fs.mkdirSync(root, { mode: 0o700 });
  if (!fs.lstatSync(root).isDirectory() || fs.realpathSync(root) !== root) throw new Error('证据目录不可用');
  const dir = fs.mkdtempSync(path.join(root, 'requirements-'));
  const write = (name, body) => fs.writeFileSync(path.join(dir, name), body, { flag: 'wx', mode: 0o600 });
  const sha256 = {};
  for (const [name, body] of Object.entries(files)) {
    write(name, body);
    sha256[name] = createHash('sha256').update(body).digest('hex');
  }
  const receipt = { collectedAt: new Date().toISOString(), cards: timeline.pages.length, pass, reads, sha256 };
  write('complete.json', JSON.stringify(receipt, null, 2) + '\n');
  process.stdout.write(JSON.stringify({ directory: dir, ...receipt }) + '\n');
}

async function main() {
  let args;
  try {
    args = parseArgs({ options: { id: { type: 'string', multiple: true }, 'title-prefix': { type: 'string' },
      'historical-tools': { type: 'boolean' }, help: { type: 'boolean', short: 'h' } } }).values;
  } catch (_error) { throw new Error(HELP); }
  if (args.help) return process.stdout.write(HELP + '\n');
  const prefix = args['title-prefix'];
  const ids = args.id || [];
  if (prefix === undefined ? !ids.length : !prefix.trim() || ids.length) throw new Error(HELP);
  const key = process.env.AIH_SERVER_MANAGEMENT_KEY;
  if (!key?.trim()) throw new Error('未设置 AIH_SERVER_MANAGEMENT_KEY');
  save(await collectEvidence(localReader(key), { ids, prefix, historicalTools: args['historical-tools'] }));
}

main().catch((error) => {
  // Never print a response body, header, stack, server message or raw arguments.
  const message = error.code || error.name !== 'Error' ? '读取本机服务或写入文件失败' : error.message;
  process.stderr.write('需求采集失败: ' + message + '\n');
  process.exitCode = 2;
});
