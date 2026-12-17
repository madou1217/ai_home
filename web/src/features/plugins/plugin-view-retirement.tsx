import type { WebUiTransportTarget } from '@/services/webui-auth-transport';
import { pluginViewAPI, randomId, sameView, type View, type ViewAPI } from './plugin-view-api';

async function readSummary(api: ViewAPI, view: View, signal: AbortSignal): Promise<string> {
  if (!view.retireAction) return '';
  const opened = await api.open(view.id, signal);
  try {
    if (!sameView(view, opened.view)) throw new Error();
    const result = await api.call({
      handle: opened.handle, action: view.retireAction, params: {}, requestId: randomId()
    }, signal);
    const value = 'value' in result ? result.value : null;
    if (!value || typeof value !== 'object' || !('summary' in value)
        || typeof value.summary !== 'string' || value.summary.length > 4096) {
      throw new Error();
    }
    return value.summary;
  } finally {
    void api.close(opened.handle).catch(() => {});
  }
}

// Resolve before presenting the confirmation. Never gate emergency disable on
// an unresponsive handler, or treat a missing response as a clean shutdown.
export async function retirementInfo(target: WebUiTransportTarget, instanceId: string, digest?: string) {
  const api = pluginViewAPI(target);
  const deadline = AbortSignal.timeout(3000);
  const unavailable = '未能核实未完成事项。继续可能中断工作，请先检查外部资源。';
  try {
    const views = (await api.list(deadline)).filter(view => view.instanceId === instanceId && (!digest || view.digest === digest));
    if (!views.length) return null;
    const lines = await Promise.all(views.map(view => readSummary(api, view, deadline).catch(() => unavailable)));
    const paths = [...new Set(views.map(view => view.statePath).filter(Boolean))];
    return <div style={{ overflowWrap: 'anywhere' }}>
      {lines.map((line, i) => line && <p key={views[i].id} style={{ whiteSpace: 'pre-wrap', maxHeight: 160, overflow: 'auto' }}>
        {views[i].title} · {line}
      </p>)}
      {paths.map(path => <p key={path}>保留目标设备上的数据：<code>{`<AIH_HOME_DIR>/${path}`}</code></p>)}
    </div>;
  } catch {
    return <p>{unavailable}</p>;
  }
}
