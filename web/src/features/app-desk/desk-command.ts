import { runBoundCommand } from '@/services/bound-command';
import { resolveActiveTransportTarget } from '@/services/webui-auth-transport';
import { withDeskFetch } from './desk-network';

export function runDeskCommand<T>(path: string, body: unknown): Promise<T> {
  const target = resolveActiveTransportTarget();
  const run = (send: typeof fetch) => runBoundCommand<T>(path, 'app_desk', body, target, send);
  return target.isRemote ? run(fetch) : withDeskFetch(run);
}

// One GET and, only on 202, GETs for that receipt on the original device.
export function readDeskSnapshot<T>(localPath: string, remotePath: string): Promise<T> {
  const target = resolveActiveTransportTarget();
  const path = target.isRemote ? remotePath : localPath;
  const run = (send: typeof fetch) => runBoundCommand<T>(path, 'app_desk_snapshot', undefined, target, send);
  return target.isRemote ? run(fetch) : withDeskFetch(run);
}
