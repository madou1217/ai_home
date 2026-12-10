'use strict';

// AI Home capability plugin: Certificate Manager (`aih.cert-manager`)
// Manages a local Root CA, CA-signed / self-signed X.509 v3 SAN certificates,
// imported external PEM certificates (Let's Encrypt, corporate, cloud), OS trust
// installation, and safe export for Apollo/Sunshine or local HTTPS services.

const fs = require('node:fs');
const os = require('node:os');
const path = require('node:path');
const crypto = require('node:crypto');
const { spawnSync } = require('node:child_process');
const {
  createRootCA,
  createLeafCertificate,
  inspectCertificatePem,
  verifyKeyMatchesCert
} = require('./lib/x509');

const CONTRIBUTION_ID = 'aih.cert-manager.command';
const PLUGIN_ID = 'aih.cert-manager';

function resolveStateRoot(config) {
  if (config && typeof config.stateRoot === 'string' && config.stateRoot.trim()) {
    return path.resolve(config.stateRoot.trim());
  }
  const aihHome = String(process.env.AIH_HOME_DIR || '').trim() || path.join(os.homedir(), '.ai_home');
  return path.join(aihHome, 'plugin-state', PLUGIN_ID);
}

function ensureDir(dir) {
  fs.mkdirSync(dir, { recursive: true, mode: 0o700 });
}

function writePrivateFile(filePath, content) {
  ensureDir(path.dirname(filePath));
  fs.writeFileSync(filePath, content, { encoding: 'utf8', mode: 0o600 });
  try { fs.chmodSync(filePath, 0o600); } catch {}
}

function writePublicFile(filePath, content) {
  ensureDir(path.dirname(filePath));
  fs.writeFileSync(filePath, content, { encoding: 'utf8', mode: 0o644 });
}

function caPaths(root) {
  const dir = path.join(root, 'ca');
  return {
    dir,
    cert: path.join(dir, 'root-ca.crt'),
    key: path.join(dir, 'root-ca.key')
  };
}

function certsDir(root) {
  return path.join(root, 'certs');
}

function sanitizeId(raw) {
  const clean = String(raw || '').trim().toLowerCase().replace(/[^a-z0-9_-]/g, '');
  if (!clean || clean.length > 64) {
    throw new Error('invalid_certificate_id');
  }
  return clean;
}

function checkOSTrust(caCertPath) {
  if (!fs.existsSync(caCertPath)) {
    return { trusted: false, method: 'none', detail: 'Root CA 尚未初始化' };
  }
  if (process.platform === 'darwin') {
    const info = inspectCertificatePem(fs.readFileSync(caCertPath, 'utf8'));
    const shaNoColons = info.fingerprint256.replace(/:/g, '').toUpperCase();
    const loginKC = path.join(os.homedir(), 'Library', 'Keychains', 'login.keychain-db');
    const findRes = spawnSync('/usr/bin/security', ['find-certificate', '-a', '-Z', '-c', info.commonName || 'AI Home Local Root CA', loginKC], {
      encoding: 'utf8',
      timeout: 8000
    });
    const inLoginKC = findRes.status === 0 && (findRes.stdout || '').toUpperCase().includes(shaNoColons);
    const sysRes = spawnSync('/usr/bin/security', ['find-certificate', '-a', '-Z', '-c', info.commonName || 'AI Home Local Root CA', '/Library/Keychains/System.keychain'], {
      encoding: 'utf8',
      timeout: 8000
    });
    const inSystemKC = sysRes.status === 0 && (sysRes.stdout || '').toUpperCase().includes(shaNoColons);
    if (inLoginKC || inSystemKC) {
      return {
        trusted: true,
        method: inSystemKC ? 'macos-system-keychain' : 'macos-login-keychain',
        detail: inSystemKC ? '已信任（macOS 系统钥匙串）' : '已信任（macOS 登录钥匙串）'
      };
    }
    return {
      trusted: false,
      method: 'macos-keychain',
      detail: '尚未添加到 macOS 钥匙串信任'
    };
  }
  if (process.platform === 'win32') {
    const info = inspectCertificatePem(fs.readFileSync(caCertPath, 'utf8'));
    const shaNoColons = info.fingerprint256.replace(/:/g, '').toLowerCase();
    const res = spawnSync('certutil.exe', ['-user', '-store', 'Root'], {
      encoding: 'utf8',
      timeout: 8000,
      windowsHide: true
    });
    const trusted = res.status === 0 && (res.stdout || '').toLowerCase().replace(/\s+/g, '').includes(shaNoColons);
    return {
      trusted,
      method: 'windows-user-root',
      detail: trusted ? '已信任（Windows 当前用户受信任根证书颁发机构）' : '尚未添加到 Windows 根证书存储'
    };
  }
  return { trusted: false, method: 'manual', detail: '请下载 CA 证书并手动导入系统信任库' };
}

function trustCAInOS(caCertPath) {
  if (!fs.existsSync(caCertPath)) {
    throw new Error('root_ca_not_initialized');
  }
  if (process.platform === 'darwin') {
    const loginKC = path.join(os.homedir(), 'Library', 'Keychains', 'login.keychain-db');
    const res = spawnSync(
      '/usr/bin/security',
      ['add-trusted-cert', '-r', 'trustRoot', '-k', loginKC, caCertPath],
      { encoding: 'utf8', timeout: 30000 }
    );
    if (res.status !== 0) {
      const msg = (res.stderr || res.stdout || '').trim();
      return {
        ok: false,
        trusted: false,
        needsManualStep: true,
        manualCommand: 'security add-trusted-cert -r trustRoot -k ~/Library/Keychains/login.keychain-db "' + caCertPath + '"',
        message: msg || 'macOS 需要你在弹窗或终端确认钥匙串授权'
      };
    }
    return { ok: true, trusted: true, detail: '已写入并信任到 macOS 登录钥匙串' };
  }
  if (process.platform === 'win32') {
    const res = spawnSync('certutil.exe', ['-user', '-addstore', '-f', 'Root', caCertPath], {
      encoding: 'utf8',
      timeout: 20000,
      windowsHide: true
    });
    if (res.status !== 0) {
      throw new Error((res.stderr || res.stdout || 'certutil failed').trim());
    }
    return { ok: true, trusted: true, detail: '已信任到 Windows 当前用户根证书库' };
  }
  return {
    ok: false,
    trusted: false,
    needsManualStep: true,
    message: '当前平台请下载 CA 证书手动导入系统信任'
  };
}

function getCAStatus(root) {
  const p = caPaths(root);
  if (!fs.existsSync(p.cert) || !fs.existsSync(p.key)) {
    return { initialized: false, certPath: p.cert, trusted: false, trustDetail: '尚未初始化本地 Root CA' };
  }
  const certPem = fs.readFileSync(p.cert, 'utf8');
  const parsed = inspectCertificatePem(certPem);
  const trust = checkOSTrust(p.cert);
  return {
    initialized: true,
    certPath: p.cert,
    trusted: trust.trusted,
    trustMethod: trust.method,
    trustDetail: trust.detail,
    ...parsed
  };
}

function ensureCA(root, { commonName = 'AI Home Local Root CA', force = false } = {}) {
  const p = caPaths(root);
  if (!force && fs.existsSync(p.cert) && fs.existsSync(p.key)) {
    return getCAStatus(root);
  }
  const { certPem, keyPem } = createRootCA({ commonName });
  writePublicFile(p.cert, certPem);
  writePrivateFile(p.key, keyPem);
  return getCAStatus(root);
}

function listCerts(root) {
  const base = certsDir(root);
  if (!fs.existsSync(base)) return [];
  const entries = fs.readdirSync(base, { withFileTypes: true });
  const list = [];
  for (const ent of entries) {
    if (!ent.isDirectory()) continue;
    const dir = path.join(base, ent.name);
    const certPath = path.join(dir, 'cert.pem');
    const keyPath = path.join(dir, 'key.pem');
    const metaPath = path.join(dir, 'meta.json');
    if (!fs.existsSync(certPath)) continue;
    try {
      const certPem = fs.readFileSync(certPath, 'utf8');
      const parsed = inspectCertificatePem(certPem);
      let meta = {};
      if (fs.existsSync(metaPath)) {
        try { meta = JSON.parse(fs.readFileSync(metaPath, 'utf8')); } catch {}
      }
      list.push({
        id: ent.name,
        name: meta.name || parsed.commonName || ent.name,
        source: meta.source || (parsed.issuer === parsed.subject ? 'self_signed' : 'ca_signed'),
        createdAtMs: meta.createdAtMs || 0,
        hasPrivateKey: fs.existsSync(keyPath),
        certPath,
        keyPath: fs.existsSync(keyPath) ? keyPath : '',
        dnsNames: meta.dnsNames || [],
        ipAddresses: meta.ipAddresses || [],
        deployedTargets: meta.deployedTargets || [],
        ...parsed
      });
    } catch {
      // Skip malformed entry cleanly.
    }
  }
  list.sort((a, b) => (b.createdAtMs || 0) - (a.createdAtMs || 0));
  return list;
}

function parseListInput(val) {
  if (Array.isArray(val)) {
    return val.map((x) => String(x || '').trim()).filter(Boolean);
  }
  if (typeof val === 'string') {
    return val.split(/[\s,;]+/).map((x) => x.trim()).filter(Boolean);
  }
  return [];
}

function issueCert(root, req) {
  const mode = req.mode === 'self_signed' ? 'self_signed' : 'ca_signed';
  const commonName = String(req.commonName || '').trim() || 'localhost';
  const name = String(req.name || '').trim() || commonName;
  const dnsNames = parseListInput(req.dnsNames);
  const ipAddresses = parseListInput(req.ipAddresses);
  if (dnsNames.length === 0 && ipAddresses.length === 0) {
    dnsNames.push('localhost');
    ipAddresses.push('127.0.0.1', '::1');
  }
  let days = Number(req.days) || 365;
  if (mode === 'ca_signed') {
    // Apple/Chrome enforce <= 398 days for leaf server certificates.
    days = Math.max(1, Math.min(397, Math.floor(days)));
  } else {
    days = Math.max(1, Math.min(3650, Math.floor(days)));
  }

  let caCertPem = '';
  let caKeyPem = '';
  if (mode === 'ca_signed') {
    ensureCA(root);
    const p = caPaths(root);
    caCertPem = fs.readFileSync(p.cert, 'utf8');
    caKeyPem = fs.readFileSync(p.key, 'utf8');
  }

  const generated = createLeafCertificate({
    commonName,
    dnsNames,
    ipAddresses,
    days,
    caCertPem,
    caKeyPem
  });

  const id = 'cert_' + crypto.randomBytes(6).toString('hex');
  const dir = path.join(certsDir(root), id);
  writePublicFile(path.join(dir, 'cert.pem'), generated.certPem);
  writePublicFile(path.join(dir, 'fullchain.pem'), generated.fullchainPem);
  writePrivateFile(path.join(dir, 'key.pem'), generated.keyPem);
  writePublicFile(
    path.join(dir, 'meta.json'),
    JSON.stringify(
      {
        id,
        name,
        source: mode,
        dnsNames,
        ipAddresses,
        createdAtMs: Date.now(),
        deployedTargets: []
      },
      null,
      2
    )
  );
  return listCerts(root).find((c) => c.id === id);
}

function importCert(root, req) {
  const certPem = String(req.certPem || '').trim();
  const keyPem = String(req.keyPem || '').trim();
  const chainPem = String(req.chainPem || '').trim();
  if (!certPem.includes('BEGIN CERTIFICATE')) {
    throw new Error('无效的 PEM 证书内容（缺少 BEGIN CERTIFICATE）');
  }
  const parsed = inspectCertificatePem(certPem);
  if (keyPem) {
    if (!keyPem.includes('PRIVATE KEY')) {
      throw new Error('无效的 PEM 私钥内容（缺少 PRIVATE KEY）');
    }
    if (!verifyKeyMatchesCert(certPem, keyPem)) {
      throw new Error('私钥与证书公钥不匹配，请检查是否配套');
    }
  }
  const id = 'ext_' + crypto.randomBytes(6).toString('hex');
  const name = String(req.name || '').trim() || parsed.commonName || id;
  const dir = path.join(certsDir(root), id);
  writePublicFile(path.join(dir, 'cert.pem'), certPem + '\n');
  writePublicFile(
    path.join(dir, 'fullchain.pem'),
    chainPem ? certPem + '\n' + chainPem + '\n' : certPem + '\n'
  );
  if (keyPem) {
    writePrivateFile(path.join(dir, 'key.pem'), keyPem + '\n');
  }
  writePublicFile(
    path.join(dir, 'meta.json'),
    JSON.stringify(
      {
        id,
        name,
        source: 'imported',
        createdAtMs: Date.now(),
        deployedTargets: []
      },
      null,
      2
    )
  );
  return listCerts(root).find((c) => c.id === id);
}

function exportCert(root, req) {
  const id = sanitizeId(req.id);
  const dir = path.join(certsDir(root), id);
  const certPath = path.join(dir, 'cert.pem');
  const fullchainPath = path.join(dir, 'fullchain.pem');
  const keyPath = path.join(dir, 'key.pem');
  if (!fs.existsSync(certPath)) {
    throw new Error('certificate_not_found');
  }
  const result = {
    id,
    certPath,
    keyPath: fs.existsSync(keyPath) ? keyPath : '',
    certPem: fs.readFileSync(certPath, 'utf8'),
    fullchainPem: fs.existsSync(fullchainPath) ? fs.readFileSync(fullchainPath, 'utf8') : fs.readFileSync(certPath, 'utf8')
  };
  if (req.includeKey && fs.existsSync(keyPath)) {
    result.keyPem = fs.readFileSync(keyPath, 'utf8');
  }
  const ca = caPaths(root);
  if (fs.existsSync(ca.cert)) {
    result.caCertPem = fs.readFileSync(ca.cert, 'utf8');
  }
  return result;
}

function markDeployed(root, req) {
  const id = sanitizeId(req.id);
  const target = String(req.target || '').trim();
  if (!target) return { ok: true };
  const metaPath = path.join(certsDir(root), id, 'meta.json');
  if (!fs.existsSync(metaPath)) return { ok: false };
  const meta = JSON.parse(fs.readFileSync(metaPath, 'utf8'));
  const set = new Set(Array.isArray(meta.deployedTargets) ? meta.deployedTargets : []);
  set.add(target);
  meta.deployedTargets = Array.from(set);
  writePublicFile(metaPath, JSON.stringify(meta, null, 2));
  return { ok: true, deployedTargets: meta.deployedTargets };
}

function deleteCert(root, req) {
  const id = sanitizeId(req.id);
  const dir = path.join(certsDir(root), id);
  if (!fs.existsSync(dir)) {
    throw new Error('certificate_not_found');
  }
  fs.rmSync(dir, { recursive: true, force: true });
  return { ok: true, deletedId: id };
}

function createHandler(config) {
  return async function handle(payload) {
    const req = payload && typeof payload === 'object' ? payload : {};
    const action = String(req.action || 'status').trim();

    try {
      const root = resolveStateRoot(config);
      ensureDir(root);
      switch (action) {
        case 'status':
        case 'list':
          return {
            ok: true,
            platform: process.platform,
            stateRoot: root,
            ca: getCAStatus(root),
            certs: listCerts(root)
          };
        case 'init_ca':
          return {
            ok: true,
            ca: ensureCA(root, { commonName: req.commonName, force: !!req.force })
          };
        case 'get_ca_pem': {
          const p = caPaths(root);
          if (!fs.existsSync(p.cert)) throw new Error('root_ca_not_initialized');
          return {
            ok: true,
            filename: 'AIHome-Local-Root-CA.crt',
            certPem: fs.readFileSync(p.cert, 'utf8')
          };
        }
        case 'trust_ca': {
          ensureCA(root);
          const trustRes = trustCAInOS(caPaths(root).cert);
          return {
            ...trustRes,
            ca: getCAStatus(root)
          };
        }
        case 'issue': {
          const cert = issueCert(root, req);
          return { ok: true, cert, ca: getCAStatus(root) };
        }
        case 'import': {
          const cert = importCert(root, req);
          return { ok: true, cert };
        }
        case 'export':
          return { ok: true, ...exportCert(root, req) };
        case 'mark_deployed':
          return markDeployed(root, req);
        case 'delete':
          return deleteCert(root, req);
        default:
          return { ok: false, error: 'unsupported_action: ' + action };
      }
    } catch (err) {
      return { ok: false, error: err && err.message ? err.message : String(err) };
    }
  };
}

module.exports = {
  apply(ctx, config) {
    const settings = config && typeof config === 'object' ? config : {};
    ctx.aih.register(CONTRIBUTION_ID, createHandler(settings));
  }
};
