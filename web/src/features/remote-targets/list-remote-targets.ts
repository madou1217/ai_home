import type { RemoteTargetListResponse, RemoteTargetQuery } from './remote-targets-model';

type ReadPage = (query: RemoteTargetQuery) => Promise<RemoteTargetListResponse>;

function rejectsListOption(error: unknown): boolean {
  const response = (error as { response?: { status?: number; data?: { error?: string; message?: string } } })?.response;
  return response?.status === 400 && response.data?.error === 'invalid_query'
    && Boolean(response.data.message?.includes('unknown query parameter'));
}

export async function listRemoteTargets(query: RemoteTargetQuery, read: ReadPage): Promise<RemoteTargetListResponse> {
  try {
    return await read(query);
  } catch (error) {
    if (!rejectsListOption(error)) throw error;
  }
  const { search, offset = 0, limit = 0, readyOnly, includeCandidates, includeInventory, ...selector } = query;
  // Older servers either paginate without search, or reject all list options.
  let full: RemoteTargetListResponse;
  try {
    full = await read({ ...selector, limit: 0 });
  } catch (error) {
    if (!rejectsListOption(error)) throw error;
    full = await read(selector);
  }
  if (full.truncated) throw new Error('当前 Server 返回了不完整的目标目录，请缩小筛选范围');
  const words = search?.trim().toLowerCase().split(/\s+/).filter(Boolean) || [];
  const matches = (full.candidates || []).filter(({ id, workspace, model, account, runner, preflight }) => {
    if (readyOnly && !preflight.ready) return false;
    if (!words.length) return true;
    const fields = [
      id, workspace.id, workspace.label, workspace.host, workspace.remoteRoot, workspace.rootLabel,
      workspace.state, runner.id, model.provider, account.accountRef, model.catalogModelId, model.cliModelName
    ].join(' ').toLowerCase();
    return words.every((word) => fields.includes(word));
  });
  return {
    ...full,
    inventory: includeInventory === false ? { ...full.inventory, workspaces: [], runners: [], accounts: [], models: [] } : full.inventory,
    candidates: includeCandidates === false ? [] : matches.slice(offset, limit > 0 ? offset + limit : undefined),
    totalCandidates: includeCandidates === false ? 0 : matches.length,
    offset, limit: includeCandidates === false ? 0 : limit,
    truncated: includeCandidates !== false && limit > 0 && offset + limit < matches.length
  };
}
