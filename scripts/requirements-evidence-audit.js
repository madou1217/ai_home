#!/usr/bin/env node
'use strict';

// Read-only audit of exported service records. Never generates execution events.
const fs = require('node:fs');
const path = require('node:path');
const crypto = require('node:crypto');
const { spawnSync } = require('node:child_process');
const { parseArgs } = require('node:util');
const { auditSnapshot } = require('./lib/requirements-evidence');
const { verifyPublication } = require('./lib/requirements-publication');
const { verifyRecoveryBoundary, verifyWorktreeInput } = require('./lib/requirements-stage-controls');

const HELP = [
  '用法: node scripts/requirements-evidence-audit.js --snapshot <JSON> --events <JSON>',
  '  [--id <需求ID> ...] [--workspace-prefix <路径前缀>] [--verify-checkpoints] [--require-publication] [--output <JSON>]',
  '只读核对执行、Review、提交及真实事件链；可选核对本地 Git 对象。',
  '事件输入: {"pages":[{"requirementId":"...","events":[...],"page":{...}}]}',
  '按需求保留 raw/all/all 倒序首页；续页放入 older（含请求的 before）；阶段工作流附完整 runs。',
  '跨卡归属和强制前置源码核对需一并导出上游卡片、事件及阶段记录，--id 和 --workspace-prefix 只筛选报告。',
  '--require-publication 要求源码发布回执。--verify-checkpoints 另行核对本地候选、失败交接快照、源码分支与已记录回执。',
  '导出时附带的 historicalTools 仅诊断历史缺项，不替代原始观测或修改通过条件。',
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

function workspaceGit(item) {
  if (!path.isAbsolute(item.workspacePath) || (item.workspaceKind && item.workspaceKind !== 'local')) {
    throw new Error('只能核对本机工作区');
  }
  const root = fs.realpathSync(item.workspacePath);
  const git = (args) => {
    const result = spawnSync('git', ['-C', root, '-c', 'core.hooksPath=/dev/null', '-c', 'core.fsmonitor=false', ...args], {
      encoding: 'utf8', timeout: 10000, maxBuffer: 1024 * 1024,
      env: { PATH: process.env.PATH, GIT_CONFIG_GLOBAL: '/dev/null', GIT_CONFIG_NOSYSTEM: '1',
        GIT_NO_REPLACE_OBJECTS: '1', GIT_NO_LAZY_FETCH: '1', GIT_OPTIONAL_LOCKS: '0', GIT_TERMINAL_PROMPT: '0' },
    });
    if (result.error || result.status !== 0) throw new Error('本地 Git 对象不可读');
    return result.stdout.trim();
  };
  const canonical = (value) => process.platform === 'win32' ? value.toLowerCase() : value;
  if (canonical(fs.realpathSync(git(['rev-parse', '--show-toplevel']))) !== canonical(root)) {
    throw new Error('工作区不是 Git 根目录');
  }
  return git;
}

function verifyCheckpoint(item, git) {
  const candidate = item.reviewSnapshot;
  if (!candidate || !/^(?:[0-9a-f]{40}|[0-9a-f]{64})$/.test(candidate.commitSha || '')) {
    throw new Error('缺少有效候选提交');
  }
  if (git(['cat-file', '-t', candidate.commitSha]) !== 'commit'
    || git(['show', '--no-show-signature', '-s', '--format=%T:%P', candidate.commitSha]) !== `${candidate.treeSha}:${candidate.baseSha || ''}`) {
    throw new Error('候选提交与已记录 tree 或基线不一致');
  }
  const diff = git(['diff-tree', '--no-ext-diff', '--root', '--no-commit-id', '--no-renames', '--name-status', '-r', '-z', candidate.commitSha]);
  if (diff !== candidate.files.map((file) => `${file.status}\0${file.path}\0`).join('')) throw new Error('文件清单不一致');
}

function main() {
  const { values } = parseArgs({ options: {
    snapshot: { type: 'string' }, events: { type: 'string' }, output: { type: 'string' },
    id: { type: 'string', multiple: true }, 'workspace-prefix': { type: 'string' },
    'verify-checkpoints': { type: 'boolean' }, 'require-publication': { type: 'boolean' }, help: { type: 'boolean', short: 'h' },
  } });
  if (values.help) { process.stdout.write(HELP + '\n'); return 0; }
  if (!values.snapshot || !values.events) throw new Error(HELP);
  const snapshotInput = readJSON(values.snapshot);
  const eventsInput = readJSON(values.events);
  const snapshot = snapshotInput.value.snapshot || snapshotInput.value;
  const { selected, results, pages, sources } = auditSnapshot(snapshot, eventsInput.value.pages, {
    ids: values.id, workspacePrefix: values['workspace-prefix'], requirePublication: values['require-publication'],
  });
  if (values['verify-checkpoints']) {
    const verifiedSources = new Map();
    const verifySource = (source) => {
      if (!verifiedSources.has(source.id)) {
        let verified = false;
        try {
          const git = workspaceGit(source);
          verifyCheckpoint(source, git);
          verified = verifyPublication(source, git);
        } catch (_error) { /* Missing workspace, candidate or receipt. */ }
        verifiedSources.set(source.id, verified);
      }
      return verifiedSources.get(source.id);
    };
    results.forEach((result, index) => {
      const item = selected[index];
      let git;
      try {
        git = workspaceGit(item);
        verifyCheckpoint(item, git);
        result.checkpointObject = 'verified';
      } catch (_error) {
        result.checkpointObject = 'unavailable_or_mismatched';
        result.issues.push({ code: 'checkpoint_object_unverified', field: 'reviewSnapshot' });
      }
      // A failed handoff uses a Do exit or a read-only Plan input, verifiable
      // before a later revision has a candidate, but can never replace one.
      const runs = pages.get(item.id)?.runs;
      const move = Array.isArray(item.interventions) && item.interventions.find((c) => c?.worktree);
      if (result.dependencySources === 'recorded') {
        result.dependencySources = 'verified';
        item.dependsOn.forEach((id, i) => {
          if (!verifySource(sources.published.get(id))) {
            result.dependencySources = 'unavailable_or_mismatched';
            result.issues.push({ code: 'dependency_source_unverified', field: `dependsOn[${i}]` });
          }
        });
      }
      if (move) {
        let verified = false;
        try { verified = !!git && verifyWorktreeInput(item, move, runs, sources, git, verifySource); }
        catch (_error) { /* Missing workspace, linked checkout or attestation. */ }
        result.worktreeInput = verified ? 'verified' : 'unavailable_or_mismatched';
        if (!verified) {
          if (result.dependencySources === 'verified') result.dependencySources = 'unavailable_or_mismatched';
          result.issues.push({ code: 'worktree_input_unverified', field: 'interventions' });
        }
      }
      if (Array.isArray(runs)) runs.forEach((run, i) => {
        if (!run?.recovery) return;
        let verified = false;
        try { verified = !!git && verifyRecoveryBoundary(run, git, item, runs.slice(0, i), sources, verifySource); }
        catch (_error) { /* Missing workspace or object. */ }
        if (!result.recoveryObjects) result.recoveryObjects = [];
        result.recoveryObjects.push({ runIndex: i, verified });
        if (!verified) result.issues.push({ code: 'recovery_object_unverified', field: `runs[${i}].${run.stage === 'plan' ? 'inputBoundarySha' : 'boundarySha'}` });
      });
      if (result.publication === 'recorded') {
        let verified = false;
        try { verified = result.checkpointObject === 'verified' && verifyPublication(item, git); }
        catch (_error) { /* Missing or malformed local receipt. */ }
        result.publication = verified ? 'verified' : 'unavailable_or_mismatched';
        if (!verified) result.issues.push({ code: 'source_object_unverified', field: 'publication' });
      }
    });
  }
  const gaps = results.filter((result) => result.issues.length > 0);
  const passed = results.length - gaps.length;
  const closed = gaps.filter((result) => ['done', 'archived'].includes(result.status)).length;
  const report = {
    schemaVersion: 2,
    scope: 'requirement_record_evidence',
    requirePublication: !!values['require-publication'],
    generatedAt: new Date().toISOString(),
    sources: [snapshotInput, eventsInput].map(({ path: sourcePath, sha256 }) => ({ path: sourcePath, sha256 })),
    counts: { selected: results.length, passed, gaps: gaps.length },
    gapBreakdown: { closed, open: gaps.length - closed },
    limits: [
      '核对记录一致性，不证明原始业务执行成功或页面体验。',
      '单次读取不能证明重复提交幂等性；repeatedSubmission 保持 not_observed。',
      '仅核对导出记录，事件游标不是签名；步骤长产出只核对事件中保留的预览。',
      '阶段按各自修订的配置核对，不证明历史任务使用当前调度账号。',
      '历史工具补查只作诊断；matched 不补录阶段身份，未知结果不得按成功或可重试处理。',
      '失败交接核对导出回执，不重查原生进程或外部影响。交接快照不是验收候选。',
      '只比对导出的阶段、线程及卡片分配；未导出的会话不可见，不能证明运行时或 MCP 对话隔离。',
      '强制前置只核对直接源码回执和迁树基线，不代替上游业务验收，也不能证明历史分支从未变动。',
      '未启用 --verify-checkpoints 时，不证明 Git 对象存在。源码回执不代表合入主线、推送或上线。',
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
