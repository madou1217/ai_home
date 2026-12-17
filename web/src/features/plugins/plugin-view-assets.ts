import { ViewError, type ViewAPI, type ViewAsset } from './plugin-view-api';
import { assetSHA256 } from './plugin-view-sha256';

const chunkSize = 128 * 1024;
const maxBundleBytes = 4 * 1024 * 1024;

export async function loadViewAssets(api: ViewAPI, handle: string, assets: ViewAsset[], signal: AbortSignal) {
  const invalid = new ViewError('plugin_ui_asset_invalid', '插件界面资源不完整或校验失败。', true);
  if (!Array.isArray(assets) || assets.length < 1 || assets.length > 2) throw invalid;
  const names = new Set<string>();
  let total = 0;
  for (const { name, size, sha256 } of assets) {
    if ((name !== 'js' && name !== 'css') || names.has(name) || !Number.isSafeInteger(size) || size <= 0
      || !/^[0-9a-f]{64}$/.test(sha256)) throw invalid;
    names.add(name);
    total += size;
  }
  if (!names.has('js') || total > maxBundleBytes) throw invalid;

  const bundle = { js: '', css: '' };
  for (const { name, size, sha256 } of assets) {
    const bytes = new Uint8Array(size);
    for (let offset = 0; offset < size;) {
      const { data } = await api.asset(handle, name, offset, signal);
      if (typeof data !== 'string' || !data || data.length > Math.ceil(chunkSize / 3) * 4) throw invalid;
      const chunk = atob(data);
      if (!chunk.length || chunk.length > chunkSize || offset + chunk.length > size) throw invalid;
      for (let i = 0; i < chunk.length; i++) bytes[offset++] = chunk.charCodeAt(i);
    }
    if (await assetSHA256(bytes) !== sha256) throw invalid;
    signal.throwIfAborted();
    bundle[name] = new TextDecoder('utf-8', { fatal: true }).decode(bytes);
  }
  return bundle;
}
