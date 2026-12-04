const { execFile } = require('node:child_process');
const fs = require('node:fs/promises');
const os = require('node:os');
const path = require('node:path');

async function locate() {
  const home = os.homedir();
  const candidates = process.platform === 'darwin'
    ? [path.join(home, 'Applications/Lingua.app/Contents/MacOS/lingua-desktop'), '/Applications/Lingua.app/Contents/MacOS/lingua-desktop']
    : process.platform === 'win32'
      ? [process.env.LOCALAPPDATA, process.env.ProgramFiles, process.env['ProgramFiles(x86)']].filter(Boolean)
        .flatMap(dir => ['Lingua', 'Programs/Lingua'].map(sub => path.join(dir, sub, 'lingua-desktop.exe')))
      : ['/usr/bin/lingua-desktop', '/usr/local/bin/lingua-desktop', path.join(home, '.local/bin/lingua-desktop')];
  if (process.env.AIH_LINGUA_EXECUTABLE && path.isAbsolute(process.env.AIH_LINGUA_EXECUTABLE)) {
    candidates.unshift(process.env.AIH_LINGUA_EXECUTABLE);
  }
  let found = false;
  async function compatible(paths) {
    for (const binary of new Set(paths)) {
      if (!await fs.stat(binary).then(s => s.isFile(), () => false)) continue;
      found = true;
      try {
        const info = JSON.parse(await run(binary, ['--build-info'], undefined, 10000));
        const [major, minor] = String(info.version).split('.').map(Number);
        if (major > 0 || (major === 0 && minor >= 16)) return binary;
      } catch { /* Another installation may already support image exchange. */ }
    }
  }
  let binary = await compatible(candidates);
  if (!binary && process.platform === 'win32') binary = await compatible(await windowsInstallations());
  if (binary) return binary;
  throw new Error(found ? '请将 Lingua 更新至 0.16 或更高版本。' : '请先安装 Lingua 0.16 或更高版本。');
}

// NSIS preserves a user-selected installation directory in its uninstall entry.
// Read paths as UTF-8 so Windows users can install under Chinese folder names.
async function windowsInstallations() {
  if (!process.env.SystemRoot) return [];
  const powershell = path.join(process.env.SystemRoot,'System32','WindowsPowerShell','v1.0','powershell.exe');
  const command = [
    '[Console]::OutputEncoding=[Text.UTF8Encoding]::new($false)',
    "$keys=@('HKCU:\\SOFTWARE\\Microsoft\\Windows\\CurrentVersion\\Uninstall\\Lingua','HKLM:\\SOFTWARE\\Microsoft\\Windows\\CurrentVersion\\Uninstall\\Lingua','HKLM:\\SOFTWARE\\WOW6432Node\\Microsoft\\Windows\\CurrentVersion\\Uninstall\\Lingua')",
    '$paths=@(Get-ItemProperty -Path $keys -Name InstallLocation -ErrorAction SilentlyContinue | ForEach-Object { $_.InstallLocation.Trim([char]34) })',
    'ConvertTo-Json -InputObject $paths -Compress'
  ].join(';');
  try {
    const locations = JSON.parse(await run(powershell, ['-NoProfile','-NonInteractive','-Command',command], undefined, 5000));
    return locations.filter(dir => typeof dir === 'string' && path.isAbsolute(dir))
      .map(dir => path.join(dir, 'lingua-desktop.exe'));
  } catch { return []; }
}

function run(binary, args, input, timeout) {
  return new Promise((resolve, reject) => {
    const proc = execFile(binary, args, { timeout, maxBuffer: 4 * 1024 * 1024, windowsHide: true }, (error, output, stderr) => {
      if (error) reject(new Error(stderr.trim().slice(-400) || 'Lingua 识别进程未完成'));
      else resolve(output.trim());
    });
    proc.stdin.on('error', () => {}); // The exit handler reports a rejected input.
    proc.stdin.end(input);
  });
}
async function useImage(action, bytes, mode) {
  if (!(bytes instanceof Uint8Array) || bytes.length > 20 * 1024 * 1024 ||
      !Buffer.from(bytes.subarray(0, 8)).equals(Buffer.from('89504e470d0a1a0a','hex'))) {
    throw new Error('请选择 20 MB 内的 PNG 图片');
  }
  const binary = await locate();
  if (action === 'translate') {
    const receipt = await run(binary, ['--import-png'], bytes, 15000);
    if (receipt !== 'image-queued') throw new Error('Lingua 未确认接收图片');
    return;
  }
  if (action !== 'ocr' || !['auto','verify','Apple Vision','Windows OCR','RapidOCR','Tesseract'].includes(mode)) throw new Error('识别方式无效');
  const dir = await fs.mkdtemp(path.join(os.tmpdir(), 'aih-recorder-ocr-'));
  try {
    const file = path.join(dir, 'selection.png');
    await fs.writeFile(file, bytes, { mode: 0o600 });
    return JSON.parse(await run(binary, ['--ocr-report',file,'自动检测',mode], undefined, 245000));
  } finally { await fs.rm(dir, { recursive: true, force: true }); }
}
module.exports = { useImage };
