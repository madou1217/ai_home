const { execFileSync } = require('node:child_process');
const fs = require('node:fs');
const path = require('node:path');

function buildProbe(arch, destination) {
  fs.mkdirSync(path.dirname(destination), { recursive: true });
  const source = path.resolve(__dirname, '../../native/desktop/shortcut-probe.c');
  execFileSync('xcrun', ['clang','-O2','-arch',arch === 'x64' ? 'x86_64' : arch,
    '-DAIH_SHORTCUT_PROBE_CLI',source,'-framework','Carbon','-o',destination]);
  return destination;
}
if (require.main === module && process.platform === 'darwin') {
  buildProbe(process.arch, path.resolve(__dirname,'../out/dev/shortcut-probe'));
}
module.exports = {buildProbe};
