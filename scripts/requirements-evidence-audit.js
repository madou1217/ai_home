#!/usr/bin/env node
'use strict';

// Read-only audit of exported service records. Never generates execution events.
const fs = require('node:fs');
const path = require('node:path');
const crypto = require('node:crypto');
const { spawnSync } = require('node:child_process');
const { parseArgs } = require('node:util');
const { auditSnapshot } = require('./lib/requirements-evidence');

const HELP = [
  '用法: node scripts/requirements-evidence-audit.js --snapshot <JSON> --events <JSON>',
  '  [--id <需求ID> ...] [--workspace-prefix <路径前缀>] [--verify-checkpoints] [--output <JSON>]',
  '只读核对执行、Review、提交及真实事件链；可选核对本地 Git 对象。',
  '事件输入: {"pages":[{"requirementId":"...","events":[...],"page":{...}}]}',
  '每条需求需完整的 raw/all/all 倒序首页；hasMore=true 会报告证据缺口。',
  '退出码: 0=所选记录核对通过；1=证据缺口；2=输入或执行错误。',
].join('\n');

function readJSON(filename) {
  const resolved = fs.realpathSync(filename);
  if (fs.statSync(resolved).size > 64 * 1024 * 1024) throw new Error('输入超过 64 MiB，请缩小导出范围');
  const bytes = fs.readFileSync(resolved);
  let value;
  try { value = JSON.parse(bytes.toString('utf8')); }
  catch (_error) { throw new Error('输入不是有效 JSON: ' + resolved); }
  if (value?.ok === false) throw new Error('输入包含服务失败响应: ' + resolved);
  return { value, path: resolved, sha256: crypto.createHash('sha256').update(bytes).digest('hex') };
}

function verifyCheckpoint(item) {
  const root = fs.realpathSync(item.workspacePath);
  const git = (args) => {
    const result = spawnSync('git', ['-C', root, ...args], {
      encoding: 'utf8', timeout: 10000, maxBuffer: 1024 * 1024,
      env: { ...process.env, GIT_NO_LAZY_FETCH: '1', GIT_OPTIONAL_LOCKS: '0', GIT_TERMINAL_PROMPT: '0' },
    });
    if (result.error || result.status !== 0) throw new Error('本地 Git 对象不可读');
    return result.stdout.trim();
  };
  const canonical = (value) => process.platform === 'win32' ? value.toLowerCase() : value;
  if (canonical(fs.realpathSync(git(['rev-parse', '--show-toplevel']))) !== canonical(root)) {
    throw new Error('工作区不是 Git 根目录');
  }
  const candidate = item.reviewSnapshot;
  if (!candidate || !/^(?:[0-9a-f]{40}|[0-9a-f]{64})$/.test(candidate.commitSha || '')) {
    throw new Error('缺少有效候选提交');
  }
  if (git(['rev-parse', '--verify', candidate.commitSha + '^{tree}']) !== candidate.treeSha) {
    throw new Error('候选提交与已记录 tree 不一致');
  }
}

function main() {
  const { values } = parseArgs({ options: {
    snapshot: { type: 'string' }, events: { type: 'string' }, output: { type: 'string' },
    id: { type: 'string', multiple: true }, 'workspace-prefix': { type: 'string' },
    'verify-checkpoints': { type: 'boolean' }, help: { type: 'boolean', short: 'h' },
  } });
  if (values.help) { process.stdout.write(HELP + '\n'); return 0; }
  if (!values.snapshot || !values.events) throw new Error(HELP);
  const snapshotInput = readJSON(values.snapshot);
  const eventsInput = readJSON(values.events);
  const snapshot = snapshotInput.value.snapshot || snapshotInput.value;
  const { selected, results } = auditSnapshot(snapshot, eventsInput.value.pages, {
    ids: values.id, workspacePrefix: values['workspace-prefix'],
  });
  if (values['verify-checkpoints']) {
    results.forEach((result, index) => {
      try {
        verifyCheckpoint(selected[index]);
        result.checkpointObject = 'verified';
      } catch (_error) {
        result.checkpointObject = 'unavailable_or_mismatched';
        result.issues.push({ code: 'checkpoint_object_unverified', field: 'reviewSnapshot.treeSha' });
      }
    });
  }
  const passed = results.filter((result) => result.issues.length === 0).length;
  const report = {
    schemaVersion: 1,
    scope: 'legacy_requirement_record_evidence',
    generatedAt: new Date().toISOString(),
    sources: [snapshotInput, eventsInput].map(({ path: sourcePath, sha256 }) => ({ path: sourcePath, sha256 })),
    counts: { selected: results.length, passed, gaps: results.length - passed },
    limits: [
      '核对记录一致性，不证明原始业务执行成功或页面体验。',
      '单次读取不能证明重复提交幂等性；repeatedSubmission 保持 not_observed。',
      '阶段工作流须另行核对 stage-runs，当前明确报告未覆盖。',
      '未启用 --verify-checkpoints 时，不证明 Git 对象存在。',
    ],
    results,
  };
  const body = JSON.stringify(report, null, 2) + '\n';
  if (values.output) {
    const outputPath = path.resolve(values.output);
    const outputTarget = fs.existsSync(outputPath) ? fs.realpathSync(outputPath) : outputPath;
    if ([snapshotInput.path, eventsInput.path].includes(outputTarget)) throw new Error('输出不能覆盖输入');
    fs.mkdirSync(path.dirname(outputPath), { recursive: true });
    fs.writeFileSync(outputPath, body);
  }
  process.stdout.write(body);
  return passed === results.length ? 0 : 1;
}

try {
  process.exitCode = main();
} catch (error) {
  process.stderr.write('需求证据审计失败: ' + error.message + '\n');
  process.exitCode = 2;
}
