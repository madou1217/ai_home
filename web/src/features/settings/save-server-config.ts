import { configAPI } from '@/services/api';
import { rotateManagementKey } from '@/services/management-key-rotation';
import type { WebUiTransportTarget } from '@/services/webui-auth-transport';
import type { ServerConfig } from '@/types';
import { buildServerConfigPatch } from './settings-config';

/** Only write changed fields. A management-key rotation cannot be atomic with a listener update. */
export async function saveServerConfig(values: ServerConfig, saved: ServerConfig, boundTarget: WebUiTransportTarget) {
  const { patch, managementKey } = buildServerConfigPatch(values);
  if (patch.host === saved.host && patch.openNetwork === saved.openNetwork) {
    delete patch.host;
    delete patch.openNetwork;
  }
  if (patch.port === saved.port) delete patch.port;
  if (patch.proxyUrl === saved.proxyUrl) delete patch.proxyUrl;
  const changed = Object.keys(patch).length > 0;
  if (managementKey) {
    if (changed) throw new Error('请单独保存 Management Key，避免其他修改只生效一部分。');
    await rotateManagementKey(boundTarget, managementKey);
    return { ...saved, managementKeyConfigured: true };
  }
  return changed ? configAPI.updateServer(patch, { boundTarget }) : saved;
}
