#!/usr/bin/env node
'use strict';

// Builds the Go CLI (cmd/aih) into bin/native/<platform>-<arch>/aih-go[.exe].
//
// The aih launcher runs this binary directly;
// a missing binary is an explicit install/build error, never a Node fallback.

const fs = require('node:fs');
const path = require('node:path');
const { spawnSync } = require('node:child_process');

const REPOSITORY_ROOT = path.resolve(__dirname, '..');
const GOOS_BY_PLATFORM = Object.freeze({ darwin: 'darwin', linux: 'linux', win32: 'windows' });
const GOARCH_BY_ARCH = Object.freeze({ x64: 'amd64', arm64: 'arm64' });

function buildGoCLIPlan(options = {}) {
  const repositoryRoot = options.repositoryRoot || REPOSITORY_ROOT;
  const platform = options.platform || process.platform;
  const arch = options.arch || process.arch;
  const goos = GOOS_BY_PLATFORM[platform];
  const goarch = GOARCH_BY_ARCH[arch];
  if (!goos || !goarch) throw new Error('unsupported Go CLI target: ' + platform + '-' + arch);
  const directory = path.join(repositoryRoot, 'bin', 'native', platform + '-' + arch);
  const output = path.join(directory, platform === 'win32' ? 'aih-go.exe' : 'aih-go');
  const revision = options.desktopRevision || String(Date.now());
  const version = JSON.parse(fs.readFileSync(path.join(repositoryRoot, 'package.json'), 'utf8')).version;
  const temporaryOutput = output + '.build-' + process.pid;
  const wslHelpers = platform === 'win32' ? ['amd64', 'arm64'].map((helperArch) => {
    const helperOutput = path.join(directory, 'aih-wsl-mount-linux-' + helperArch);
    const helperTemporary = helperOutput + '.build-' + process.pid;
    return {
      arch: helperArch, output: helperOutput, temporaryOutput: helperTemporary,
      args: ['build', '-trimpath', '-ldflags', '-s -w', '-o', helperTemporary, './cmd/aih-remotefs'],
      env: { ...(options.baseEnv || process.env), GOOS: 'linux', GOARCH: helperArch, CGO_ENABLED: '0' }
    };
  }) : [];
  return {
    repositoryRoot, target: platform + '-' + arch, output, temporaryOutput, wslHelpers,
    args: ['build', '-trimpath', '-ldflags', '-s -w -X github.com/madou1217/ai_home/internal/runtime/desktopversion.EmbeddedRevision=' + revision + ' -X github.com/madou1217/ai_home/internal/runtime/desktopversion.EmbeddedVersion=' + version, '-o', temporaryOutput, './cmd/aih'],
    env: { ...(options.baseEnv || process.env), GOOS: goos, GOARCH: goarch, CGO_ENABLED: '0' }
  };
}

function buildGoCLI(options = {}) {
  const plan = buildGoCLIPlan(options);
  fs.mkdirSync(path.dirname(plan.output), { recursive: true });
  const temporaryOutputs = [plan.temporaryOutput, ...plan.wslHelpers.map((item) => item.temporaryOutput)];
  const runGoBuild = (args, env) => {
    const result = spawnSync('go', args, { cwd: plan.repositoryRoot, env, stdio: options.stdio || 'inherit' });
    if (result.error) throw result.error;
    if (result.status !== 0) throw new Error('go build exited with ' + result.status);
  };
  try {
    runGoBuild(plan.args, plan.env);
    for (const helper of plan.wslHelpers) runGoBuild(helper.args, helper.env);
    fs.renameSync(plan.temporaryOutput, plan.output);
    for (const helper of plan.wslHelpers) fs.renameSync(helper.temporaryOutput, helper.output);
  } catch (error) {
    for (const temporary of temporaryOutputs) fs.rmSync(temporary, { force: true });
    throw error;
  }
  buildManPage(plan.repositoryRoot);
  return { output: plan.output, target: plan.target, wslHelpers: plan.wslHelpers.map((item) => ({ arch: item.arch, output: item.output })) };
}

// buildManPage 把命令手册生成为发布产物 dist/man/index.html 与 dist/man/aih.1。
// 页面和 roff man 页是编译结果，不是手写资产：数据来自 cmd/aih-manpage 读取的补全命令树。
function buildManPage(repositoryRoot) {
  if (process.env.AIH_SKIP_MANPAGE === '1') return;
  const packageJSON = path.join(repositoryRoot, 'package.json');
  let version = '';
  try {
    version = JSON.parse(fs.readFileSync(packageJSON, 'utf8')).version || '';
  } catch (_) {}
  const output = path.join(repositoryRoot, 'dist', 'man', 'index.html');
  const manOutput = path.join(repositoryRoot, 'dist', 'man', 'aih.1');
  const args = ['run', './cmd/aih-manpage', '--', '--out', output, '--man-out', manOutput];
  if (version) args.push('--version', version);
  const result = spawnSync('go', args, { cwd: repositoryRoot, stdio: 'inherit' });
  if (result.error || result.status !== 0) {
    throw new Error('aih-manpage generation failed');
  }
  return output;
}

if (require.main === module) {
  try {
    const built = buildGoCLI();
    console.log(`[aih] Go CLI built: ${path.relative(REPOSITORY_ROOT, built.output)}`);
  } catch (error) {
    console.error(`[aih] go CLI build failed: ${error.message}`);
    process.exitCode = 1;
  }
}

module.exports = { buildGoCLI, buildGoCLIPlan };
