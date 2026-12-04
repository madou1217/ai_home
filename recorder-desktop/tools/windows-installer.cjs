const fs = require('node:fs/promises');
const os = require('node:os');
const path = require('node:path');
const { execFileSync } = require('node:child_process');
const { version } = require('../package.json');

async function build(bundle, output) {
  const root = path.resolve(bundle);
  const prefix = process.platform === 'win32' ? '/' : '-';
  const temp = await fs.mkdtemp(path.join(os.tmpdir(), 'aih-recorder-nsis-'));
  const manifest = path.join(temp, 'uninstall.nsh');
  const entries = await fs.readdir(root, { recursive: true, withFileTypes: true });
  const commands = entries.map(entry => {
    const relative = path.relative(root, path.join(entry.parentPath, entry.name)).split(path.sep).join('\\');
    if (/["$\r\n]/.test(relative)) throw new Error('Unsupported installer filename');
    return { relative, directory: entry.isDirectory() };
  }).sort((a, b) => Number(a.directory) - Number(b.directory) || b.relative.length - a.relative.length);
  try {
    await fs.writeFile(manifest, commands.map(({ relative, directory }) =>
      (directory ? 'RMDir' : 'Delete') + ' "$INSTDIR\\' + relative + '"').join('\n'));
    execFileSync(process.env.MAKENSIS || 'makensis', [
      prefix + 'DBUNDLE=' + root, prefix + 'DOUTPUT=' + path.resolve(output),
      prefix + 'DVERSION=' + version, prefix + 'DUNINSTALL_FILES=' + manifest,
      path.join(__dirname, 'windows-installer.nsi')
    ], { stdio: 'inherit' });
  } finally { await fs.rm(temp, { recursive: true, force: true }); }
}
build(...process.argv.slice(2)).catch(error => { console.error(error); process.exitCode = 1; });
