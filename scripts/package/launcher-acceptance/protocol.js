#!/usr/bin/env node
'use strict';
const fs = require('node:fs');
const path = require('node:path');
const { spawnSync } = require('node:child_process');

const [binary, evidenceDirectory, ...flags] = process.argv.slice(2);
if (!binary || !evidenceDirectory || flags.some(flag => flag !== '--no-runtime-path')) {
  throw new Error('Usage: protocol.js <native-binary> <evidence-directory> [--no-runtime-path]');
}
const evidence = path.resolve(evidenceDirectory);
fs.mkdirSync(evidence, { recursive: true });
const environment = { ...process.env };
if (flags.includes('--no-runtime-path')) environment.PATH = '/nonexistent';
// GUI-subsystem executables do not reliably set PowerShell LASTEXITCODE.
// Wait on the actual process and retain its streams and exit status instead.
const result = spawnSync(path.resolve(binary), ['--protocol-only'], {
  input: [JSON.stringify({ version: 1, type: 'hello' }), JSON.stringify({ version: 1, type: 'shutdown' }), ''].join('\n'),
  encoding: 'utf8',
  env: environment,
  windowsHide: true,
  timeout: 30000,
  maxBuffer: 4 * 1024 * 1024,
});
const stdout = (result.stdout || '').replace(/^\uFEFF/, '');
const stderr = result.stderr || '';
fs.writeFileSync(path.join(evidence, 'protocol.log'), stdout);
fs.writeFileSync(path.join(evidence, 'protocol-stderr.log'), stderr);
fs.writeFileSync(path.join(evidence, 'protocol-exit.json'), JSON.stringify({
  status: result.status,
  signal: result.signal,
  error: result.error ? String(result.error) : null,
  withoutRuntimePath: flags.includes('--no-runtime-path'),
}, null, 2) + '\n');
if (result.error || result.status !== 0) {
  throw new Error(`Native protocol failed: ${result.error || `exit ${result.status}, signal ${result.signal}`}; ${stderr}`);
}
const rows = stdout.split(/\r?\n/).filter(line => line.trim()).map(line => JSON.parse(line));
if (rows.filter(row => row.type === 'ready').length !== 1) {
  throw new Error('Native protocol must emit exactly one ready event');
}
process.stdout.write(stdout);
console.log('PASS_NATIVE_PROTOCOL_EXIT_0');
