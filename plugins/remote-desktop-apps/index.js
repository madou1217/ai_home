'use strict';

// AI Home app.install v1 plugin for Apollo (Windows virtual-display host),
// Sunshine (cross-platform host), and Moonlight (macOS/Windows client).
//
// Design principles:
// - Strict official GitHub release resolution via releases/latest redirect +
//   expanded_assets (avoids unauthenticated api.github.com 403 rate limits),
//   with optional API digest verification when available.
// - macOS installs atomically into ~/Applications with codesign verification
//   and seeds non-destructive Moonlight office-mode defaults.
// - Windows supports silent Apollo/Sunshine service installation + portable
//   Moonlight installation under %LOCALAPPDATA%\AIHome\Apps\Moonlight.

const fs = require('node:fs');
const os = require('node:os');
const path = require('node:path');
const crypto = require('node:crypto');
const { spawn, spawnSync } = require('node:child_process');

const CONTRIBUTION_ID = 'remote-desktop.apps.install';
const IS_MAC = process.platform === 'darwin';
const IS_WIN = process.platform === 'win32';
const HOME = os.homedir();
const MAC_APP_DIR = path.join(HOME, 'Applications');
const WIN_PROGRAM_FILES = process.env.ProgramFiles || 'C:\\Program Files';
const WIN_LOCAL_APPDATA = process.env.LOCALAPPDATA || path.join(HOME, 'AppData', 'Local');
const WIN_CURL = path.join(process.env.SystemRoot || 'C:\\Windows', 'System32', 'curl.exe');
const CURL_BIN = IS_WIN ? (fs.existsSync(WIN_CURL) ? WIN_CURL : 'curl.exe') : '/usr/bin/curl';

const PRODUCTS = {
  apollo: {
    name: 'Apollo',
    repo: 'ClassicOldSong/Apollo',
    platforms: ['windows'],
    order: 49,
    requiresAdmin: true,
    matchAsset(name) {
      return /^Apollo-[0-9][0-9.]*\.exe$/i.test(name);
    }
  },
  moonlight: {
    name: 'Moonlight',
    repo: 'moonlight-stream/moonlight-qt',
    platforms: ['macos', 'windows'],
    order: 50,
    requiresAdmin: false,
    matchAsset(name) {
      if (IS_MAC) {
        return /^Moonlight-[0-9][0-9.]*\.dmg$/i.test(name);
      }
      if (IS_WIN) {
        const arch = process.arch === 'arm64' ? 'arm64' : 'x64';
        return new RegExp('^MoonlightPortable-' + arch + '-[0-9][0-9.]*\\.zip$', 'i').test(name);
      }
      return false;
    }
  },
  sunshine: {
    name: 'Sunshine',
    repo: 'SunshineStream/Sunshine',
    platforms: ['macos', 'windows'],
    order: 51,
    requiresAdmin: IS_WIN,
    matchAsset(name) {
      if (IS_MAC) {
        const arch = process.arch === 'arm64' ? 'arm64' : 'x86_64';
        return name === 'Sunshine-macOS-' + arch + '.dmg';
      }
      if (IS_WIN) {
        return /^sunshine-windows-installer\.exe$/i.test(name);
      }
      return false;
    }
  }
};

function run(bin, args, timeout = 30000) {
  const res = spawnSync(bin, args, {
    encoding: 'utf8',
    timeout,
    maxBuffer: 16 * 1024 * 1024,
    stdio: ['ignore', 'pipe', 'pipe'],
    windowsHide: true
  });
  if (res.error || res.status !== 0) {
    const detail = (res.stderr || res.stdout || '').trim().split(/\r?\n/).slice(-2).join(' | ');
    throw new Error(path.basename(bin) + ': ' + (res.error?.message || ('exit ' + res.status + (detail ? ' (' + detail + ')' : ''))));
  }
  return (res.stdout || '').trim();
}

function validateProxy(proxy) {
  if (!proxy) return '';
  const u = new URL(proxy);
  if (!['http:', 'https:'].includes(u.protocol)) throw new Error('invalid proxy protocol');
  if (!['127.0.0.1', 'localhost', '[::1]'].includes(u.hostname)) throw new Error('proxy must be loopback');
  if (u.username || u.password) throw new Error('proxy must not contain credentials');
  return proxy;
}

function curlRequest(url, proxy, { output = '', headOnly = false, timeout = 60, followRedirects = true } = {}) {
  const args = [
    '-fsS',
    '--retry', '2',
    '--connect-timeout', '15',
    '--max-time', String(timeout),
    '--proto', '=https',
    '--proto-redir', '=https'
  ];
  if (followRedirects) args.push('-L');
  if (headOnly) args.push('-I');
  const safeProxy = validateProxy(proxy);
  if (safeProxy) args.push('-x', safeProxy);
  if (output) args.push('-o', output);
  args.push(url);
  return run(CURL_BIN, args, (timeout + 30) * 1000);
}

function resolveReleaseAsset(product, proxy) {
  const repo = product.repo;
  const repoLower = repo.toLowerCase();

  // Primary path: GitHub releases/latest redirect + expanded_assets HTML (no 403 API limit).
  let tag = '';
  let assetName = '';
  let downloadUrl = '';
  let expectedSha256 = '';

  try {
    const headers = curlRequest('https://github.com/' + repo + '/releases/latest', proxy, {
      headOnly: true,
      followRedirects: false,
      timeout: 30
    });
    const locMatch = headers.match(/^location:\s*(\S+)/im);
    if (locMatch) {
      const locUrl = new URL(locMatch[1], 'https://github.com');
      const tagMatch = locUrl.pathname.match(/\/releases\/tag\/([^/?#]+)/i);
      if (tagMatch) tag = decodeURIComponent(tagMatch[1]);
    }
  } catch {
    // Fall through to releases page or API fallback.
  }

  if (tag) {
    try {
      const html = curlRequest(
        'https://github.com/' + repo + '/releases/expanded_assets/' + encodeURIComponent(tag),
        proxy,
        { timeout: 45 }
      );
      const hrefRegex = /href="([^"]*\/releases\/download\/[^"]+)"/gi;
      const matches = [];
      let m;
      while ((m = hrefRegex.exec(html)) !== null) {
        const href = m[1];
        const u = new URL(href, 'https://github.com');
        if (u.origin !== 'https://github.com') continue;
        if (!u.pathname.toLowerCase().startsWith('/' + repoLower + '/releases/download/')) continue;
        const base = decodeURIComponent(path.posix.basename(u.pathname));
        if (product.matchAsset(base) && !matches.some((item) => item.name === base)) {
          matches.push({ name: base, url: u.toString() });
        }
      }
      if (matches.length === 1) {
        assetName = matches[0].name;
        downloadUrl = matches[0].url;
      }
    } catch {
      // Fall through to GitHub API fallback.
    }
  }

  // Fallback & optional SHA-256 enrichment via GitHub Releases API.
  if (!downloadUrl) {
    const raw = curlRequest('https://api.github.com/repos/' + repo + '/releases/latest', proxy, { timeout: 45 });
    const release = JSON.parse(raw);
    tag = release.tag_name || tag;
    const assets = (release.assets || []).filter((a) => product.matchAsset(a.name));
    if (assets.length !== 1) {
      throw new Error('Official release asset not uniquely identified for ' + product.name);
    }
    const chosen = assets[0];
    const assetURL = new URL(chosen.browser_download_url);
    if (assetURL.origin !== 'https://github.com' || !assetURL.pathname.toLowerCase().startsWith('/' + repoLower + '/releases/download/')) {
      throw new Error('Unexpected release asset URL');
    }
    assetName = chosen.name;
    downloadUrl = chosen.browser_download_url;
    if (typeof chosen.digest === 'string' && chosen.digest.startsWith('sha256:')) {
      expectedSha256 = chosen.digest.slice(7).toLowerCase();
    }
  }

  if (!downloadUrl) {
    throw new Error('Could not resolve official release asset for ' + product.name);
  }
  return { tag: tag || 'latest', assetName, downloadUrl, expectedSha256 };
}

function sha256File(filePath) {
  const hash = crypto.createHash('sha256');
  const fd = fs.openSync(filePath, 'r');
  try {
    const buf = Buffer.allocUnsafe(1024 * 1024);
    let bytesRead = 0;
    while ((bytesRead = fs.readSync(fd, buf, 0, buf.length, null)) > 0) {
      hash.update(buf.subarray(0, bytesRead));
    }
  } finally {
    fs.closeSync(fd);
  }
  return hash.digest('hex').toLowerCase();
}

// ---------------------------------------------------------------------------
// macOS detection, installation & Moonlight office preset
// ---------------------------------------------------------------------------

function macTarget(id) {
  return path.join(MAC_APP_DIR, PRODUCTS[id].name + '.app');
}

function macInstalled(id) {
  const candidates = [macTarget(id), '/Applications/' + PRODUCTS[id].name + '.app'];
  return candidates.find((p) => fs.existsSync(path.join(p, 'Contents', 'Info.plist'))) || '';
}

function macStatus(id) {
  const executable = macInstalled(id);
  let version = '';
  let running = false;
  if (executable) {
    try {
      version = run('/usr/libexec/PlistBuddy', [
        '-c', 'Print :CFBundleShortVersionString',
        path.join(executable, 'Contents', 'Info.plist')
      ]);
    } catch {}
    running = spawnSync('/usr/bin/pgrep', ['-f', '/' + PRODUCTS[id].name + '[.]app/Contents/MacOS/']).status === 0;
  }
  return { appId: id, installed: !!executable, state: executable ? 'installed' : 'missing', executable, version, running };
}

function seedMacMoonlightOfficeDefaults(steps) {
  // Non-destructive office-mode defaults for Moonlight on macOS.
  // Only writes keys that are not already customized by the user.
  const domain = 'com.moonlight-stream.Moonlight';
  const defaults = [
    ['absoluteMouseMode', '-bool', 'true'],
    ['captureSysKeysMode', '-int', '1'],
    ['videoCodecConfig', '-int', '0'],
    ['videoDecoderSelection', '-int', '0'],
    ['windowMode', '-int', '2'],
    ['fps', '-int', '60'],
    ['bitrate', '-int', '20000'],
    ['muteHostOnStream', '-bool', 'false'],
    ['enableMdns', '-bool', 'true']
  ];
  let applied = 0;
  for (const [key, flag, value] of defaults) {
    const exists = spawnSync('/usr/bin/defaults', ['read', domain, key], { stdio: 'ignore' });
    if (exists.status !== 0) {
      const writeRes = spawnSync('/usr/bin/defaults', ['write', domain, key, flag, value], { stdio: 'ignore' });
      if (writeRes.status === 0) applied++;
    }
  }
  if (applied > 0) {
    steps.push({ id: 'preset', label: 'Seed Moonlight office defaults (' + applied + ' keys)', ok: true });
  }
}

function macInstall(id, proxy, action, steps) {
  const product = PRODUCTS[id];
  const existing = macInstalled(id);
  const dst = macTarget(id);
  if (existing && action === 'install') {
    if (id === 'moonlight') seedMacMoonlightOfficeDefaults(steps);
    return false;
  }
  if (existing && existing !== dst) {
    throw new Error('System-level installation is not managed by this plugin');
  }
  if (macStatus(id).running) {
    throw new Error('Close ' + product.name + ' before updating');
  }

  fs.mkdirSync(MAC_APP_DIR, { recursive: true });
  const tmp = fs.mkdtempSync(path.join(os.tmpdir(), 'aih-stream-'));
  const mount = path.join(tmp, 'mount');
  const dmg = path.join(tmp, 'official.dmg');
  const stage = path.join(MAC_APP_DIR, '.aih-stream-' + crypto.randomUUID() + '.app');
  let attached = false;
  let backup = '';

  try {
    const release = resolveReleaseAsset(product, proxy);
    curlRequest(release.downloadUrl, proxy, { output: dmg, timeout: 600 });
    if (release.expectedSha256 && sha256File(dmg) !== release.expectedSha256) {
      throw new Error('SHA256 mismatch');
    }
    steps.push({ id: 'download', label: 'Download official ' + product.name + ' ' + release.tag, ok: true });

    fs.mkdirSync(mount);
    run('/usr/bin/hdiutil', ['attach', '-readonly', '-nobrowse', '-mountpoint', mount, dmg], 120000);
    attached = true;

    const src = path.join(mount, product.name + '.app');
    if (!fs.existsSync(path.join(src, 'Contents', 'Info.plist'))) {
      throw new Error('Expected app bundle not found in DMG');
    }
    run('/usr/bin/ditto', [src, stage], 180000);
    run('/usr/bin/codesign', ['--verify', '--deep', '--strict', stage], 120000);
    steps.push({ id: 'verify', label: 'Verify macOS code signature', ok: true });

    if (fs.existsSync(dst)) {
      backup = path.join(MAC_APP_DIR, '.aih-stream-backup-' + crypto.randomUUID() + '.app');
      fs.renameSync(dst, backup);
    }
    try {
      fs.renameSync(stage, dst);
    } catch (err) {
      if (backup) fs.renameSync(backup, dst);
      throw err;
    }
    if (backup) fs.rmSync(backup, { recursive: true, force: true });
    steps.push({ id: 'install', label: 'Install to ~/Applications', ok: true });

    if (id === 'moonlight') {
      seedMacMoonlightOfficeDefaults(steps);
    }
    return true;
  } finally {
    if (attached) {
      try { run('/usr/bin/hdiutil', ['detach', mount], 30000); } catch {}
    }
    if (fs.existsSync(stage)) fs.rmSync(stage, { recursive: true, force: true });
    if (!attached || !(spawnSync('/usr/bin/mount', [], { encoding: 'utf8' }).stdout || '').includes(' on ' + mount + ' ')) {
      fs.rmSync(tmp, { recursive: true, force: true });
    }
  }
}

// ---------------------------------------------------------------------------
// Windows detection & installation (Apollo / Sunshine / Moonlight Portable)
// ---------------------------------------------------------------------------

function winMoonlightDir() {
  return path.join(WIN_LOCAL_APPDATA, 'AIHome', 'Apps', 'Moonlight');
}

function winInstalled(id) {
  if (id === 'apollo') {
    const candidates = [
      path.join(WIN_PROGRAM_FILES, 'Apollo', 'sunshine.exe'),
      path.join(WIN_PROGRAM_FILES, 'Apollo', 'apollo.exe'),
      path.join(WIN_LOCAL_APPDATA, 'Programs', 'Apollo', 'sunshine.exe')
    ];
    return candidates.find((p) => fs.existsSync(p)) || '';
  }
  if (id === 'sunshine') {
    const candidates = [
      path.join(WIN_PROGRAM_FILES, 'Sunshine', 'sunshine.exe'),
      path.join(WIN_LOCAL_APPDATA, 'Programs', 'Sunshine', 'sunshine.exe')
    ];
    return candidates.find((p) => fs.existsSync(p)) || '';
  }
  if (id === 'moonlight') {
    const candidates = [
      path.join(winMoonlightDir(), 'Moonlight.exe'),
      path.join(WIN_PROGRAM_FILES, 'Moonlight Game Streaming', 'Moonlight.exe')
    ];
    return candidates.find((p) => fs.existsSync(p)) || '';
  }
  return '';
}

function winFileVersion(exePath) {
  if (!exePath) return '';
  try {
    const safe = exePath.replace(/'/g, "''");
    return run('powershell.exe', [
      '-NoProfile', '-Command',
      "(Get-Item '" + safe + "').VersionInfo.ProductVersion"
    ], 10000);
  } catch {
    return '';
  }
}

function winIsRunning(id) {
  try {
    if (id === 'apollo' || id === 'sunshine') {
      const out = run('powershell.exe', [
        '-NoProfile', '-Command',
        "$svc = Get-Service ApolloService,SunshineService -ErrorAction SilentlyContinue | Where-Object { $_.Status -eq 'Running' }; " +
        "$proc = Get-Process sunshine,apollo -ErrorAction SilentlyContinue; " +
        "if ($svc -or $proc) { '1' } else { '0' }"
      ], 10000);
      return out.trim() === '1';
    }
    if (id === 'moonlight') {
      const out = run('powershell.exe', [
        '-NoProfile', '-Command',
        "if (Get-Process Moonlight -ErrorAction SilentlyContinue) { '1' } else { '0' }"
      ], 10000);
      return out.trim() === '1';
    }
  } catch {}
  return false;
}

function winStatus(id) {
  const executable = winInstalled(id);
  return {
    appId: id,
    installed: !!executable,
    state: executable ? 'installed' : 'missing',
    executable,
    version: executable ? winFileVersion(executable) : '',
    running: executable ? winIsRunning(id) : false
  };
}

function winEnsureFirewallRules(steps) {
  try {
    const cmd = [
      "if (-not (Get-NetFirewallRule -DisplayName 'AIH Remote Desktop TCP' -ErrorAction SilentlyContinue)) {",
      "  New-NetFirewallRule -DisplayName 'AIH Remote Desktop TCP' -Direction Inbound -Protocol TCP -LocalPort 47984,47989,47990,48010 -Action Allow | Out-Null",
      "}",
      "if (-not (Get-NetFirewallRule -DisplayName 'AIH Remote Desktop UDP' -ErrorAction SilentlyContinue)) {",
      "  New-NetFirewallRule -DisplayName 'AIH Remote Desktop UDP' -Direction Inbound -Protocol UDP -LocalPort 47998-48002,48010 -Action Allow | Out-Null",
      "}"
    ].join(' ');
    run('powershell.exe', ['-NoProfile', '-Command', cmd], 20000);
    steps.push({ id: 'firewall', label: 'Ensure Windows Firewall inbound rules (47984-48010)', ok: true });
  } catch (err) {
    steps.push({ id: 'firewall', label: 'Windows Firewall rule skipped (non-admin)', ok: true, error: err.message });
  }
}

function winInstall(id, proxy, action, steps) {
  const product = PRODUCTS[id];
  const existing = winInstalled(id);
  if (existing && action === 'install') return false;

  const tmp = fs.mkdtempSync(path.join(os.tmpdir(), 'aih-stream-win-'));
  try {
    const release = resolveReleaseAsset(product, proxy);
    const dlPath = path.join(tmp, release.assetName);
    curlRequest(release.downloadUrl, proxy, { output: dlPath, timeout: 600 });
    if (release.expectedSha256 && sha256File(dlPath) !== release.expectedSha256) {
      throw new Error('SHA256 mismatch');
    }
    steps.push({ id: 'download', label: 'Download official ' + product.name + ' ' + release.tag, ok: true });

    if (id === 'moonlight') {
      const dst = winMoonlightDir();
      const stage = dst + '.stage-' + crypto.randomUUID().slice(0, 8);
      fs.mkdirSync(path.dirname(dst), { recursive: true });
      run('powershell.exe', [
        '-NoProfile', '-Command',
        "Expand-Archive -LiteralPath '" + dlPath.replace(/'/g, "''") + "' -DestinationPath '" + stage.replace(/'/g, "''") + "' -Force"
      ], 180000);
      if (!fs.existsSync(path.join(stage, 'Moonlight.exe'))) {
        throw new Error('Moonlight.exe not found in archive');
      }
      let backup = '';
      if (fs.existsSync(dst)) {
        backup = dst + '.backup-' + crypto.randomUUID().slice(0, 8);
        fs.renameSync(dst, backup);
      }
      try {
        fs.renameSync(stage, dst);
      } catch (err) {
        if (backup) fs.renameSync(backup, dst);
        throw err;
      }
      if (backup) fs.rmSync(backup, { recursive: true, force: true });
      steps.push({ id: 'install', label: 'Install Moonlight Portable to %LOCALAPPDATA%\\AIHome\\Apps\\Moonlight', ok: true });
      return true;
    }

    // Apollo / Sunshine silent NSIS installer (installs Windows Service + virtual display driver for Apollo).
    run(dlPath, ['/S'], 300000);
    steps.push({ id: 'install', label: 'Run silent installer for ' + product.name, ok: true });
    winEnsureFirewallRules(steps);
    return true;
  } finally {
    fs.rmSync(tmp, { recursive: true, force: true });
  }
}

function winOpen(id) {
  const exe = winInstalled(id);
  if (!exe) throw new Error('Not installed');
  if (id === 'apollo' || id === 'sunshine') {
    try {
      run('powershell.exe', [
        '-NoProfile', '-Command',
        "Get-Service ApolloService,SunshineService -ErrorAction SilentlyContinue | Where-Object { $_.Status -ne 'Running' } | Start-Service -ErrorAction SilentlyContinue; Start-Process 'https://localhost:47990'"
      ], 15000);
    } catch {
      spawn(exe, [], { detached: true, stdio: 'ignore', windowsHide: true }).unref();
    }
    return;
  }
  spawn(exe, [], { detached: true, stdio: 'ignore' }).unref();
}

function winUninstall(id, steps) {
  const exe = winInstalled(id);
  if (!exe) return false;
  if (id === 'moonlight') {
    const dir = winMoonlightDir();
    if (!exe.toLowerCase().startsWith(dir.toLowerCase())) {
      throw new Error('System-level Moonlight installation is not managed by this plugin');
    }
    if (winIsRunning(id)) throw new Error('Close Moonlight before uninstalling');
    fs.rmSync(dir, { recursive: true, force: true });
    steps.push({ id: 'uninstall', label: 'Removed Moonlight Portable directory', ok: true });
    return true;
  }
  const uninstaller = path.join(path.dirname(exe), 'Uninstall.exe');
  if (!fs.existsSync(uninstaller)) {
    throw new Error('Uninstaller not found at ' + uninstaller);
  }
  run(uninstaller, ['/S'], 180000);
  steps.push({ id: 'uninstall', label: 'Executed silent uninstaller for ' + PRODUCTS[id].name, ok: true });
  return true;
}

// ---------------------------------------------------------------------------
// Plugin capability entrypoint
// ---------------------------------------------------------------------------

function currentStatus(id) {
  if (IS_MAC) return macStatus(id);
  if (IS_WIN) return winStatus(id);
  return { appId: id, installed: false, state: 'missing', executable: '', version: '', running: false };
}

async function waitForMoonlight(running) {
  for (let attempt = 0; attempt < 20; attempt++) {
    if (currentStatus('moonlight').running === running) return;
    await new Promise((resolve) => setTimeout(resolve, 250));
  }
  throw new Error(running ? 'Moonlight exited before its window was ready; check its client log' : 'Moonlight did not close');
}

async function closeMoonlight() {
  if (!currentStatus('moonlight').running) return false;
  if (IS_MAC) {
    try { run('/usr/bin/osascript', ['-e', 'tell application "Moonlight" to quit'], 5000); } catch {}
    if (currentStatus('moonlight').running) run('/usr/bin/pkill', ['-x', 'Moonlight']);
  } else {
    run('taskkill.exe', ['/IM', 'Moonlight.exe', '/T', '/F']);
  }
  await waitForMoonlight(false);
  return true;
}

// A live process alone can be an error dialog or a host-search spinner.
// Inspect only Moonlight's own current log and require the first media packet.
async function waitForMacStream(launcherLog) {
  for (let attempt = 0; attempt < 80; attempt++) {
    const redirect = fs.readFileSync(launcherLog, 'utf8').match(/Redirecting log output to (\/tmp\/Moonlight-[0-9]+\.log)/);
    if (redirect && fs.existsSync(redirect[1])) {
      const log = fs.readFileSync(redirect[1], 'utf8');
      if (/Received first video packet/.test(log)) return;
      if (/Failed to (?:connect|find application)|Connection terminated|No video received|Starting video stream.*failed/i.test(log)) {
        throw new Error('Moonlight stream failed before its first video packet; inspect the client window');
      }
    }
    if (!currentStatus('moonlight').running) throw new Error('Moonlight exited before receiving video');
    await new Promise((resolve) => setTimeout(resolve, 250));
  }
  throw new Error('Moonlight did not receive video within 20 seconds; inspect the client window and bridge status');
}

async function openMoonlight(target) {
  const host = String(target?.host || '').trim();
  const appName = String(target?.appName || '').trim();
  if (host && !['127.0.0.1', '::1', 'localhost'].includes(host)) throw new Error('Moonlight bridge target must be loopback');
  if (appName.length > 256 || /[\x00-\x1f]/.test(appName)) throw new Error('Invalid stream application name');
  const bitrateKbps = target?.bitrateKbps == null || target.bitrateKbps === 0 ? 1500 : Number(target.bitrateKbps);
  if (!Number.isInteger(bitrateKbps) || bitrateKbps < 500 || bitrateKbps > 100000) throw new Error('Stream bitrate must be 500-100000 Kbps');
  if (host && appName) {
    // LaunchServices ignores new CLI args for an already-running GUI app.
    // Close the old client and authenticate the paired application list first;
    // otherwise a missing host can leave a spinner while the plugin reports success.
    await closeMoonlight();
    const executable = IS_MAC ? path.join(macInstalled('moonlight'), 'Contents', 'MacOS', 'Moonlight') : winStatus('moonlight').executable;
    if (!executable || !fs.existsSync(executable)) throw new Error('Moonlight is not installed');
    const apps = run(executable, ['list', host], 15000).split(/\r?\n/).map((line) => line.trim());
    if (!apps.some((name) => name.toLowerCase() === appName.toLowerCase())) {
      throw new Error('Requested application is unavailable; pair Moonlight with the bridge host first');
    }
  }
  const args = host && appName ? ['stream', host, appName,
    bitrateKbps <= 2500 ? '--720' : '--1080', '--fps', bitrateKbps <= 2500 ? '30' : '60',
    // Keep each video packet inside one encrypted bridge datagram.
    // 1024 is Moonlight's minimum; the bridge fits it into one QUIC datagram.
    '--packet-size', '1024', '--bitrate', String(bitrateKbps), '--display-mode', 'windowed', '--video-codec', 'HEVC',
    '--no-hdr', '--no-vsync', '--no-frame-pacing', '--absolute-mouse', '--keep-awake'] : [];
  let executable;
  let launchArgs = args;
  if (IS_MAC) {
    const appPath = macInstalled('moonlight');
    if (!appPath) throw new Error('Moonlight is not installed');
    if (!args.length) {
      run('/usr/bin/open', ['-a', appPath]);
      await waitForMoonlight(true);
      return;
    }
    // LaunchServices gives GUI apps the logged-in user's Aqua session even
    // when the server was restarted from SSH or another background service.
    // Spawning the Mach-O child can exit before a window is created.
    const clientLogs = path.join(os.homedir(), '.ai_home', 'plugin-state', 'remote-desktop.apps');
    fs.mkdirSync(clientLogs, { recursive: true, mode: 0o700 });
    const clientLog = path.join(clientLogs, 'moonlight.log');
    fs.writeFileSync(clientLog, '', { mode: 0o600 });
    run('/usr/bin/open', ['-a', appPath, '--stdout', clientLog, '--stderr', clientLog,
      '--args', '-qwindowgeometry', '1280x720+80+80', ...args]);
    await waitForMoonlight(true);
    await new Promise((resolve) => setTimeout(resolve, 500));
    if (!currentStatus('moonlight').running) throw new Error('Moonlight exited during startup; check its client log');
    await waitForMacStream(clientLog);
    return;
  } else {
    executable = winStatus('moonlight').executable;
    if (!executable) throw new Error('Moonlight is not installed');
  }
  const child = spawn(executable, launchArgs, { detached: true, stdio: 'ignore', windowsHide: false });
  await new Promise((resolve, reject) => { child.once('spawn', resolve); child.once('error', reject); });
  child.unref();
  await new Promise((resolve) => setTimeout(resolve, 500));
  if (child.exitCode !== null) throw new Error('Moonlight exited during startup: ' + child.exitCode);
  await waitForMoonlight(true);
  if (IS_MAC) {
    await new Promise((resolve) => setTimeout(resolve, 250));
    try {
      run('/usr/bin/osascript', ['-l', 'JavaScript', '-e', 'ObjC.import("AppKit"); $.NSRunningApplication.runningApplicationWithProcessIdentifier(' + child.pid + ').activateWithOptions(3);']);
    } catch { /* Focus activation may be denied while the stream remains active. */ }
  }
}

async function handle(v) {
  if (v.kind === 'describe') {
    return {
      apps: Object.keys(PRODUCTS).map((id) => {
        const p = PRODUCTS[id];
        return {
          appId: id,
          provider: '',
          name: p.name,
          kind: 'desktop',
          accountKind: 'none',
          platforms: p.platforms,
          order: p.order,
          capabilities: {
            install: true,
            update: true,
            uninstall: true,
            open: true,
            accountScope: false,
            openMode: 'plugin'
          },
          install: {
            requiresConfirmation: true,
            requiresAdmin: p.requiresAdmin
          },
          uninstall: {
            removesUserData: false
          },
          open: {
            mode: 'plugin'
          }
        };
      })
    };
  }

  if (v.kind === 'status') {
    const ids = Array.isArray(v.appIds) && v.appIds.length ? v.appIds : Object.keys(PRODUCTS);
    return {
      apps: ids.filter((id) => Object.hasOwn(PRODUCTS, id)).map(currentStatus)
    };
  }

  const id = v.appId;
  const action = v.action;
  const steps = [];
  if (v.kind !== 'operate' || !Object.hasOwn(PRODUCTS, id) || (!IS_MAC && !IS_WIN)) {
    return { ok: false, changed: false, message: 'Unsupported operation or platform', steps };
  }

  try {
    let changed = false;
    if (IS_MAC) {
      if (action === 'install' || action === 'update') {
        changed = macInstall(id, v.proxyUrl || '', action, steps);
      } else if (action === 'close' && id === 'moonlight') {
        changed = await closeMoonlight();
      } else if (action === 'open' && id === 'moonlight') {
        await openMoonlight(v.openTarget);
      } else if (action === 'open') {
        const p = macInstalled(id);
        if (!p) throw new Error('Not installed');
        run('/usr/bin/open', [p]);
      } else if (action === 'uninstall') {
        const p = macInstalled(id);
        if (p && p !== macTarget(id)) {
          throw new Error('System-level installation is not managed by this plugin');
        }
        if (macStatus(id).running) throw new Error('Close app before uninstalling');
        if (p) {
          const trash = path.join(HOME, '.Trash');
          fs.renameSync(p, path.join(trash, PRODUCTS[id].name + '-' + crypto.randomUUID() + '.app'));
          changed = true;
        }
      } else {
        throw new Error('Unsupported action: ' + action);
      }
    } else if (IS_WIN) {
      if (action === 'install' || action === 'update') {
        changed = winInstall(id, v.proxyUrl || '', action, steps);
      } else if (action === 'close' && id === 'moonlight') {
        changed = await closeMoonlight();
      } else if (action === 'open' && id === 'moonlight') {
        await openMoonlight(v.openTarget);
      } else if (action === 'open') {
        winOpen(id);
      } else if (action === 'uninstall') {
        changed = winUninstall(id, steps);
      } else {
        throw new Error('Unsupported action: ' + action);
      }
    }
    return { ok: true, changed, steps, status: currentStatus(id) };
  } catch (err) {
    return { ok: false, changed: false, steps, status: currentStatus(id), message: err.message };
  }
}

module.exports = {
  apply(ctx) {
    ctx.aih.register(CONTRIBUTION_ID, handle);
  }
};
