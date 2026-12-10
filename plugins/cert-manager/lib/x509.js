'use strict';

// Minimal, zero-dependency RFC 5280 X.509 v3 DER/PEM certificate builder
// using Node.js built-in crypto (RSA-2048 + SHA-256). Works identically on
// macOS, Windows, and Linux without depending on system OpenSSL CLI versions.

const crypto = require('node:crypto');
const net = require('node:net');

function encodeLength(len) {
  if (len < 0x80) return Buffer.from([len]);
  const bytes = [];
  let v = len;
  while (v > 0) {
    bytes.unshift(v & 0xff);
    v >>= 8;
  }
  return Buffer.from([0x80 | bytes.length, ...bytes]);
}

function derTag(tag, content) {
  const buf = Buffer.isBuffer(content) ? content : Buffer.concat(content);
  return Buffer.concat([Buffer.from([tag]), encodeLength(buf.length), buf]);
}

function derSeq(items) {
  return derTag(0x30, items);
}

function derSet(items) {
  return derTag(0x31, items);
}

function derOctetString(buf) {
  return derTag(0x04, buf);
}

function derBitString(buf) {
  return derTag(0x03, Buffer.concat([Buffer.from([0x00]), buf]));
}

function derBoolean(val) {
  return derTag(0x01, Buffer.from([val ? 0xff : 0x00]));
}

function derInteger(bufOrNum) {
  let buf;
  if (Buffer.isBuffer(bufOrNum)) {
    buf = bufOrNum;
  } else {
    let n = BigInt(bufOrNum);
    if (n === 0n) {
      buf = Buffer.from([0x00]);
    } else {
      const out = [];
      while (n > 0n) {
        out.unshift(Number(n & 0xffn));
        n >>= 8n;
      }
      buf = Buffer.from(out);
    }
  }
  // Trim leading zeros while keeping positive sign bit.
  let i = 0;
  while (i < buf.length - 1 && buf[i] === 0) i++;
  buf = buf.subarray(i);
  if (buf[0] & 0x80) {
    buf = Buffer.concat([Buffer.from([0x00]), buf]);
  }
  return derTag(0x02, buf);
}

function derOID(oidStr) {
  const parts = oidStr.split('.').map(Number);
  const out = [parts[0] * 40 + parts[1]];
  for (let i = 2; i < parts.length; i++) {
    let val = parts[i];
    if (val === 0) {
      out.push(0);
      continue;
    }
    const stack = [];
    while (val > 0) {
      stack.unshift(val & 0x7f);
      val >>= 7;
    }
    for (let j = 0; j < stack.length - 1; j++) {
      stack[j] |= 0x80;
    }
    out.push(...stack);
  }
  return derTag(0x06, Buffer.from(out));
}

function derUTF8(str) {
  return derTag(0x0c, Buffer.from(String(str), 'utf8'));
}

function derNull() {
  return Buffer.from([0x05, 0x00]);
}

function derTime(date) {
  const pad = (n) => String(n).padStart(2, '0');
  const y = date.getUTCFullYear();
  const base =
    pad(date.getUTCMonth() + 1) +
    pad(date.getUTCDate()) +
    pad(date.getUTCHours()) +
    pad(date.getUTCMinutes()) +
    pad(date.getUTCSeconds()) +
    'Z';
  if (y >= 1950 && y <= 2049) {
    return derTag(0x17, Buffer.from(String(y).slice(-2) + base, 'ascii'));
  }
  return derTag(0x18, Buffer.from(String(y) + base, 'ascii'));
}

function derName(attrs) {
  const rdns = [];
  const mapping = {
    C: '2.5.4.6',
    O: '2.5.4.10',
    OU: '2.5.4.11',
    CN: '2.5.4.3'
  };
  for (const [k, v] of Object.entries(attrs)) {
    if (!v || !mapping[k]) continue;
    rdns.push(derSet([derSeq([derOID(mapping[k]), derUTF8(v)])]));
  }
  return derSeq(rdns);
}

function derExt(oid, valueDer, critical = false) {
  const parts = [derOID(oid)];
  if (critical) parts.push(derBoolean(true));
  parts.push(derOctetString(valueDer));
  return derSeq(parts);
}

function encodeIPv4(ip) {
  return Buffer.from(ip.split('.').map((part) => Number(part) & 0xff));
}

function encodeIPv6(ip) {
  const cleaned = ip.split('%')[0];
  const halves = cleaned.split('::');
  const left = halves[0] ? halves[0].split(':').filter(Boolean) : [];
  const right = halves[1] ? halves[1].split(':').filter(Boolean) : [];
  const missing = 8 - left.length - right.length;
  const groups = [...left, ...Array(Math.max(0, missing)).fill('0'), ...right];
  const buf = Buffer.alloc(16);
  for (let i = 0; i < 8; i++) {
    buf.writeUInt16BE(parseInt(groups[i] || '0', 16), i * 2);
  }
  return buf;
}

function encodeSANExtension(dnsNames, ipAddresses) {
  const entries = [];
  for (const dns of dnsNames || []) {
    const clean = String(dns || '').trim();
    if (clean) entries.push(derTag(0x82, Buffer.from(clean, 'ascii')));
  }
  for (const ip of ipAddresses || []) {
    const clean = String(ip || '').trim();
    const ver = net.isIP(clean);
    if (ver === 4) {
      entries.push(derTag(0x87, encodeIPv4(clean)));
    } else if (ver === 6) {
      entries.push(derTag(0x87, encodeIPv6(clean)));
    }
  }
  if (entries.length === 0) return null;
  return derExt('2.5.29.17', derSeq(entries), false);
}

function encodeKeyUsage(isCA) {
  // Bit string with unused bits byte:
  // CA: keyCertSign (bit 5) + cRLSign (bit 6) => 0x06, unused=1
  // Leaf: digitalSignature (bit 0) + keyEncipherment (bit 2) => 0xA0, unused=5
  const bits = isCA ? Buffer.from([0x01, 0x06]) : Buffer.from([0x05, 0xa0]);
  return derExt('2.5.29.15', derTag(0x03, bits), true);
}

function encodeExtKeyUsage() {
  // serverAuth (1.3.6.1.5.5.7.3.1) + clientAuth (1.3.6.1.5.5.7.3.2)
  return derExt('2.5.29.37', derSeq([derOID('1.3.6.1.5.5.7.3.1'), derOID('1.3.6.1.5.5.7.3.2')]), false);
}

function subjectKeyIdFromSpki(spkiDer) {
  return crypto.createHash('sha1').update(spkiDer).digest();
}

function derToPem(label, derBuf) {
  const b64 = derBuf.toString('base64');
  const lines = b64.match(/.{1,64}/g) || [];
  return '-----BEGIN ' + label + '-----\n' + lines.join('\n') + '\n-----END ' + label + '-----\n';
}

function generateRSAKeyPair() {
  return crypto.generateKeyPairSync('rsa', {
    modulusLength: 2048,
    publicKeyEncoding: { type: 'spki', format: 'der' },
    privateKeyEncoding: { type: 'pkcs8', format: 'pem' }
  });
}

function buildSignedCert({
  subject,
  issuer,
  subjectPublicKeySpkiDer,
  issuerPrivateKeyPem,
  issuerPublicKeySpkiDer,
  isCA,
  days,
  dnsNames,
  ipAddresses
}) {
  const serialBytes = crypto.randomBytes(16);
  serialBytes[0] &= 0x7f; // Ensure positive ASN.1 integer.
  if (serialBytes[0] === 0) serialBytes[0] = 0x01;

  const now = new Date();
  const notBefore = new Date(now.getTime() - 5 * 60 * 1000);
  const notAfter = new Date(now.getTime() + days * 24 * 60 * 60 * 1000);

  // sha256WithRSAEncryption (1.2.840.113549.1.1.11)
  const sigAlg = derSeq([derOID('1.2.840.113549.1.1.11'), derNull()]);

  const ski = subjectKeyIdFromSpki(subjectPublicKeySpkiDer);
  const aki = subjectKeyIdFromSpki(issuerPublicKeySpkiDer || subjectPublicKeySpkiDer);

  const exts = [];
  // BasicConstraints (2.5.29.19)
  exts.push(derExt('2.5.29.19', isCA ? derSeq([derBoolean(true)]) : derSeq([]), true));
  // KeyUsage (2.5.29.15)
  exts.push(encodeKeyUsage(isCA));
  if (!isCA) {
    exts.push(encodeExtKeyUsage());
    const san = encodeSANExtension(dnsNames, ipAddresses);
    if (san) exts.push(san);
  }
  // SubjectKeyIdentifier (2.5.29.14)
  exts.push(derExt('2.5.29.14', derOctetString(ski), false));
  // AuthorityKeyIdentifier (2.5.29.35) -> keyIdentifier [0] IMPLICIT OCTET STRING
  exts.push(derExt('2.5.29.35', derSeq([derTag(0x80, aki)]), false));

  const tbs = derSeq([
    derTag(0xa0, derInteger(2)), // v3
    derInteger(serialBytes),
    sigAlg,
    derName(issuer),
    derSeq([derTime(notBefore), derTime(notAfter)]),
    derName(subject),
    subjectPublicKeySpkiDer,
    derTag(0xa3, derSeq(exts))
  ]);

  const signer = crypto.createSign('SHA256');
  signer.update(tbs);
  signer.end();
  const signature = signer.sign(issuerPrivateKeyPem);

  const certDer = derSeq([tbs, sigAlg, derBitString(signature)]);
  return derToPem('CERTIFICATE', certDer);
}

function createRootCA({ commonName = 'AI Home Local Root CA', organization = 'AI Home', days = 3650 } = {}) {
  const { publicKey, privateKey } = generateRSAKeyPair();
  const subject = { C: 'CN', O: organization, CN: commonName };
  const certPem = buildSignedCert({
    subject,
    issuer: subject,
    subjectPublicKeySpkiDer: publicKey,
    issuerPrivateKeyPem: privateKey,
    issuerPublicKeySpkiDer: publicKey,
    isCA: true,
    days
  });
  return { certPem, keyPem: privateKey };
}

function createLeafCertificate({
  commonName = 'localhost',
  organization = 'AI Home',
  dnsNames = ['localhost'],
  ipAddresses = ['127.0.0.1', '::1'],
  days = 365,
  caCertPem = '',
  caKeyPem = ''
} = {}) {
  const { publicKey, privateKey } = generateRSAKeyPair();
  const subject = { C: 'CN', O: organization, CN: commonName };

  if (caCertPem && caKeyPem) {
    const caX509 = new crypto.X509Certificate(caCertPem);
    const caSpki = caX509.publicKey.export({ type: 'spki', format: 'der' });
    const issuerCN = extractFieldFromSubject(caX509.subject, 'CN') || 'AI Home Local Root CA';
    const issuerO = extractFieldFromSubject(caX509.subject, 'O') || 'AI Home';
    const issuerC = extractFieldFromSubject(caX509.subject, 'C') || 'CN';
    const certPem = buildSignedCert({
      subject,
      issuer: { C: issuerC, O: issuerO, CN: issuerCN },
      subjectPublicKeySpkiDer: publicKey,
      issuerPrivateKeyPem: caKeyPem,
      issuerPublicKeySpkiDer: caSpki,
      isCA: false,
      days,
      dnsNames,
      ipAddresses
    });
    return { certPem, keyPem: privateKey, fullchainPem: certPem + caCertPem };
  }

  const certPem = buildSignedCert({
    subject,
    issuer: subject,
    subjectPublicKeySpkiDer: publicKey,
    issuerPrivateKeyPem: privateKey,
    issuerPublicKeySpkiDer: publicKey,
    isCA: false,
    days,
    dnsNames,
    ipAddresses
  });
  return { certPem, keyPem: privateKey, fullchainPem: certPem };
}

function extractFieldFromSubject(subjectStr, field) {
  const lines = String(subjectStr || '').split(/\r?\n/);
  const prefix = field + '=';
  for (const line of lines) {
    if (line.startsWith(prefix)) return line.slice(prefix.length).trim();
  }
  return '';
}

function inspectCertificatePem(certPem) {
  const x = new crypto.X509Certificate(certPem);
  const validToMs = Date.parse(x.validTo);
  const validFromMs = Date.parse(x.validFrom);
  const daysRemaining = Number.isFinite(validToMs)
    ? Math.floor((validToMs - Date.now()) / (24 * 60 * 60 * 1000))
    : 0;
  return {
    subject: x.subject,
    commonName: extractFieldFromSubject(x.subject, 'CN'),
    issuer: x.issuer,
    issuerCN: extractFieldFromSubject(x.issuer, 'CN'),
    subjectAltName: x.subjectAltName || '',
    serialNumber: x.serialNumber,
    fingerprint256: x.fingerprint256,
    validFrom: x.validFrom,
    validTo: x.validTo,
    validFromMs: Number.isFinite(validFromMs) ? validFromMs : 0,
    validToMs: Number.isFinite(validToMs) ? validToMs : 0,
    daysRemaining,
    isCA: !!x.ca
  };
}

function verifyKeyMatchesCert(certPem, keyPem) {
  const x = new crypto.X509Certificate(certPem);
  const privKey = crypto.createPrivateKey(keyPem);
  const pubFromPriv = crypto.createPublicKey(privKey);
  const a = x.publicKey.export({ type: 'spki', format: 'der' });
  const b = pubFromPriv.export({ type: 'spki', format: 'der' });
  return a.equals(b);
}

module.exports = {
  createRootCA,
  createLeafCertificate,
  inspectCertificatePem,
  verifyKeyMatchesCert
};
