'use strict';

const fs = require('node:fs');
const path = require('node:path');
const { spawnSync } = require('node:child_process');
const { isDeepStrictEqual } = require('node:util');
const { resolveAiHomeDir } = require('../../lib/runtime/aih-home');
const { expectedPublication } = require('./requirements-publication');

function reader(root) {
  const git = (args) => {
    const result = spawnSync('git', ['-C', root, '-c', 'core.hooksPath=/dev/null', '-c', 'core.fsmonitor=false', ...args], {
      encoding: 'utf8', timeout: 10000, maxBuffer: 1024 * 1024,
      env: { PATH: process.env.PATH, GIT_CONFIG_GLOBAL: '/dev/null', GIT_CONFIG_NOSYSTEM: '1',
        GIT_NO_REPLACE_OBJECTS: '1', GIT_NO_LAZY_FETCH: '1', GIT_ALLOW_PROTOCOL: '', GIT_OPTIONAL_LOCKS: '0', GIT_TERMINAL_PROMPT: '0' },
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

function check(condition) {
  if (!condition) throw new Error('发布仓库、工作树关联或原始回执已变化');
}

function directory(root, privateOnly = false) {
  const st = fs.lstatSync(root, { bigint: true });
  check(st.isDirectory() && fs.realpathSync(root) === root && !/[\r\n]/.test(root)
    && st.uid === BigInt(process.geteuid()) && !(st.mode & 0o022n)
    && (!privateOnly || (st.mode & 0o777n) === 0o700n));
  return st;
}

function smallFile(file, pin = false) {
  const { O_RDONLY, O_NOFOLLOW, O_NONBLOCK } = fs.constants;
  const fd = fs.openSync(file, O_RDONLY | O_NOFOLLOW | O_NONBLOCK);
  try {
    const st = fs.fstatSync(fd);
    check(st.isFile() && st.size > 0 && st.size <= (pin ? 16384 : 4096));
    if (pin) check(st.uid === process.geteuid() && st.nlink === 1 && (st.mode & 0o777) === 0o600);
    const buf = Buffer.alloc(st.size + 1);
    check(fs.readSync(fd, buf, 0, buf.length, 0) === st.size);
    return buf.toString('utf8', 0, st.size);
  } finally {
    fs.closeSync(fd);
  }
}

function repository(root, common, dir) {
  const git = reader(root);
  check(git(['rev-parse', '--path-format=absolute', '--show-toplevel', '--git-common-dir', '--absolute-git-dir', '--is-bare-repository'])
    === [root, common, dir, 'false'].join('\n'));
  return git;
}

function checkLinked(workspace, common) {
  // A retired path may no longer exist. An existing checkout must still
  // point back to this exact repository, never a symlink or replacement.
  if (!fs.lstatSync(workspace, { throwIfNoEntry: false })) {
    let parent = path.dirname(workspace);
    while (!fs.lstatSync(parent, { throwIfNoEntry: false })) {
      check(parent !== path.dirname(parent));
      parent = path.dirname(parent);
    }
    check(fs.realpathSync(parent) === parent);
    return;
  }
  directory(workspace, true);
  const file = path.join(workspace, '.git');
  const line = (name) => smallFile(name).replace(/\n$/, '');
  const pointer = line(file);
  check(pointer.startsWith('gitdir: '));
  const dir = pointer.slice(8);
  check(path.dirname(dir) === path.join(common, 'worktrees'));
  directory(dir);
  check(line(path.join(dir, 'gitdir')) === file && line(path.join(dir, 'commondir')) === '../..');
  repository(workspace, common, dir);
}

function retainedGit(item) {
  if (!['darwin', 'linux'].includes(process.platform) || item.workspaceKind !== 'local' || !['done', 'archived'].includes(item.status)
    || !item.publication || !(item.publication.publishedAt > 0)) return null;
  const plan = expectedPublication(item);
  check(plan && isDeepStrictEqual(plan, item.publication));
  const home = resolveAiHomeDir();
  const dir = path.join(home, 'requirement-publication-pins');
  if (!fs.lstatSync(dir, { throwIfNoEntry: false })) return null;
  directory(home);
  directory(dir, true);
  const file = path.join(dir, plan.operationId + '.json');
  if (!fs.lstatSync(file, { throwIfNoEntry: false })) return null;
  // No alternate root supplied by the export or a command line flag.
  const raw = smallFile(file, true);
  const { repository: root, receiptOid } = JSON.parse(raw);
  const workspace = item.workspacePath;
  const common = path.join(root, '.git');
  directory(root);
  const st = directory(common);
  const pin = { version: 1, workspace, repository: root, gitIdentity: `${st.dev}:${st.ino}`,
    receiptOid, operationId: plan.operationId, commit: plan.sourceCommit, base: item.reviewSnapshot?.baseSha || '' };
  check(typeof receiptOid === 'string' && /^(?:[a-f0-9]{40}|[a-f0-9]{64})$/.test(receiptOid)
    && raw === JSON.stringify(pin).replace(/[<>&\u2028\u2029]/g, (c) => '\\u' + c.charCodeAt(0).toString(16).padStart(4, '0')));
  checkLinked(workspace, common);
  const git = repository(root, common, common);
  check(Number(git(['cat-file', '-s', plan.sourceCommit])) <= 32768 && git(['cat-file', '-t', plan.sourceTree]) === 'tree');
  if (pin.base) check(/^(?:[a-f0-9]{40}|[a-f0-9]{64})$/.test(pin.base) && git(['cat-file', '-t', pin.base]) === 'commit');
  const header = git(['cat-file', 'commit', plan.sourceCommit]).split('\n\n', 1)[0].split('\n');
  check(header[0] === 'tree ' + plan.sourceTree && isDeepStrictEqual(header.filter((s) => s.startsWith('parent ')),
    pin.base ? ['parent ' + pin.base] : []));
  git.receiptOid = receiptOid;
  return git;
}

function workspaceGit(item) {
  if (!path.isAbsolute(item.workspacePath) || (item.workspaceKind && item.workspaceKind !== 'local')) {
    throw new Error('只能核对本机工作区');
  }
  return retainedGit(item) || reader(fs.realpathSync(item.workspacePath));
}

module.exports = { workspaceGit };
