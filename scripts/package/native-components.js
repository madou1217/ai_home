'use strict';

const fs = require('node:fs');
const path = require('node:path');
const { copyTree, ensureDir, sha256File } = require('./fs-utils');
const { isWindows, targetKey } = require('./targets');
const launcherNative = require('./launcher-native');
const { verifyBuildStamp, readPackageVersion, computeRouteManifestHash } = require('../../lib/cli/services/server/go-core-build-stamp');

// Both components are required by current CLI ownership. Never publish a
// bundle that silently turns missing compilation into a disabled feature.
function copyNativeComponents(repositoryRoot, bundleRoot, target) {
  const key = targetKey(target);
  const suffix = isWindows(target) ? '.exe' : '';
  const engineNames = ['aih-engine-mihomo', 'aih-engine-singbox', 'aih-render-subscriptions'];
  // macOS ships a rarely changed launcher: TCC grants are bound to its code
  // identity, so it must not be rebuilt with the server.
  const launcherNames = target.goos === 'darwin' ? ['aih-launch'] : [];
  // 共享 MCP 桥的薄 shim：所有平台都分发，缺失时运行时会话回退到完整桥。
  const shimNames = ['aih-mcp-shim'];
  const names = ['aih-server', 'aih-go', ...launcherNames, ...shimNames, ...engineNames].map((name) => name + suffix);
  const engineStart = 2 + launcherNames.length + shimNames.length;
  const sourceDir = path.join(repositoryRoot, 'bin', 'native', key);
  const files = names.map((name) => {
    const file = path.join(sourceDir, name);
    if (!fs.existsSync(file) || !fs.statSync(file).isFile()) throw new Error(`required_native_component_missing:${key}/${name}`);
    return { name, file, sha256: sha256File(file) };
  });
  const wslHelpers = isWindows(target) ? ['amd64','arm64'].map((arch) => {
    const name='aih-wsl-mount-linux-'+arch;
    const file=path.join(sourceDir,name);
    if(!fs.existsSync(file)||!fs.statSync(file).isFile()) throw new Error('required_native_component_missing:'+key+'/'+name);
    return {name,file};
  }) : [];

  const stampPath = path.join(sourceDir, `${names[0]}.build.json`);
  if (!fs.existsSync(stampPath)) throw new Error('required_server_build_stamp_missing');
  const verified = verifyBuildStamp(fs, {
    binaryPath: files[0].file,
    expectedVersion: readPackageVersion(fs, repositoryRoot),
    expectedRouteManifestHash: computeRouteManifestHash(fs, repositoryRoot)
  });
  if (!verified.ok || verified.stamp.target !== key) throw new Error(`native_server_build_stamp_mismatch:${verified.code || 'target'}`);
  const destination = path.join(bundleRoot, 'bin', 'native', key);
  ensureDir(destination);
  for (const item of files) {
    copyTree(item.file, path.join(destination, item.name), { dereference: true });
    if (!isWindows(target)) fs.chmodSync(path.join(destination, item.name), 0o755);
  }
  for (const helper of wslHelpers) copyTree(helper.file,path.join(destination,helper.name),{dereference:true});
  copyTree(stampPath, path.join(destination, `${names[0]}.build.json`));
  const desktop = launcherNative.verify(repositoryRoot, target);
  let launcher, macDesktop;
  if (desktop && target.goos === 'darwin') {
    copyTree(desktop.file,path.join(destination,'mac-desktop'));
    macDesktop={directory:'bin/native/'+key+'/mac-desktop',files:desktop.files};
  } else if (desktop) {
    const name = launcherNative.filename(target);
    copyTree(desktop.file, path.join(destination, name));
    if (!isWindows(target)) fs.chmodSync(path.join(destination, name), 0o755);
    launcher = { binary: 'bin/native/' + key + '/' + name, sha256: desktop.sha256 };
  }
  let webview2;
  if (isWindows(target)) {
    const name = 'webview2-runtime.exe';
    const src = path.join(sourceDir,name);
    if (!fs.existsSync(src)) throw new Error('required_webview2_offline_installer_missing:'+key);
    copyTree(src,path.join(destination,name));
    webview2 = { binary: 'bin/native/'+key+'/'+name, sha256: sha256File(src) };
  }
  return {
    binary: `bin/native/${key}/${names[0]}`,
    sha256: files[0].sha256,
    cli: { binary: `bin/native/${key}/${names[1]}`, sha256: files[1].sha256 },
    launcher,
    mac_desktop: macDesktop,
    webview2,
    wsl_mount_helpers: wslHelpers.map((helper)=>({binary:'bin/native/'+key+'/'+helper.name,sha256:sha256File(helper.file)})),
    engines: files.slice(engineStart).map((file) => ({
      binary: `bin/native/${key}/${file.name}`,
      sha256: file.sha256
    }))
  };
}

module.exports = { copyNativeComponents };
