'use strict';

const crypto = require('node:crypto');
const fs = require('node:fs');
const path = require('node:path');
const { gzipSync } = require('node:zlib');

// Build once in staging, never compress an 8 MiB entry on the serving path.
// Bind the sidecar to the same source digest as webuiassets.prepareAssetStream:
// a stale file from an incremental or interrupted deploy must not be selected.
module.exports = function precompressAssets(distDir, files) {
  const bundles = crypto.createHash('sha256');
  let count = 0;
  let saved = 0;
  for (const name of files) {
    if (!/\.[a-f0-9]{8,}\.(?:async\.)?(?:m?js|css)$/i.test(name)) continue;
    const source = path.join(distDir, name);
    const stat = fs.lstatSync(source);
    if (!stat.isFile()) continue;
    // Oversized development bundles are not buffered or compressed. Always
    // invalidate the worker cache when these outputs are rebuilt.
    if (stat.size > 32 * 1024 * 1024) {
      bundles.update(name).update(String(stat.size)).update(String(stat.mtimeMs));
      continue;
    }
    const raw = fs.readFileSync(source);
    const digest = crypto.createHash('sha256').update(raw).digest('hex').slice(0, 32);
    bundles.update(name).update('\0').update(digest);
    if (raw.length < 16384) continue;
    const encoded = gzipSync(raw);
    if (encoded.length >= raw.length) continue;
    const destination = `${source}.${digest}.gz`;
    const temporary = `${destination}.${process.pid}.tmp`;
    fs.writeFileSync(temporary, encoded, { flag: 'wx' });
    fs.renameSync(temporary, destination);
    count++;
    saved += raw.length - encoded.length;
  }
  process.stdout.write(`precompress-assets: ${count} bundles, ${saved} bytes saved\n`);
  return bundles.digest('hex');
};
