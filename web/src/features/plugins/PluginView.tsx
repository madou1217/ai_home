import { useEffect, useLayoutEffect, useRef, useState } from 'react';
import { Modal, Spin } from 'antd';
import {
  ArrowLeftOutlined, AuditOutlined, ExpandOutlined, FullscreenExitOutlined,
  FullscreenOutlined, ReloadOutlined, SafetyCertificateOutlined
} from '@ant-design/icons';
import Button from '@/components/ui/AppButton';
import type { WebUiTransportTarget } from '@/services/webui-auth-transport';
import { pluginViewAPI, ViewError, type View } from './plugin-view-api';
import { startViewSession, type ViewPrompt } from './plugin-view-session';
import './PluginView.css';

interface Props {
  pluginId: string;
  pluginName: string;
  instanceId: string;
  digest?: string;
  target: WebUiTransportTarget;
  targetName: string;
  onDiagnostics: () => void;
}

function ViewSession({ view, target, address, onReopen, onDiagnostics }: {
  view: View;
  target: WebUiTransportTarget;
  address: string;
  onReopen: () => void;
  onDiagnostics: () => void;
}) {
  const container = useRef<HTMLDivElement>(null);
  const [ready, setReady] = useState(false);
  const [error, setError] = useState('');
  const [prompt, setPrompt] = useState<ViewPrompt | null>(null);
  useLayoutEffect(() => {
    if (!container.current) return;
    return startViewSession(container.current, target, view, {
      ready: () => setReady(true),
      fail: message => { setPrompt(null); setError(message); },
      prompt: setPrompt
    });
  }, [target, view]);

  return <>
    <div className="plugin-view-stage" ref={container} aria-busy={!ready && !error} />
    {error ? <div className="plugin-view-feedback" role="status">
      <span>{error}</span>
      <Button icon={<ReloadOutlined />} onClick={onReopen}>重新打开</Button>
      <Button type="link" onClick={onDiagnostics}>查看诊断</Button>
    </div> : !ready ? <div className="plugin-view-feedback" role="status"><Spin /> 正在校验并加载插件界面…</div> : null}
    {prompt ? <Modal open centered title={<><SafetyCertificateOutlined /> 确认插件操作</>}
      className="plugin-view-confirm" width={720} zIndex={1200} maskClosable={false} closable={false}
      onCancel={() => prompt.decide(false)}
      footer={<>
        <Button autoFocus onClick={() => prompt.decide(false)}>取消</Button>
        <Button type="primary" onClick={() => prompt.decide(true)}>确认执行</Button>
      </>}>
      <dl className="plugin-view-facts">
        <dt>目标设备</dt><dd>{address}</dd>
        <dt>插件实例</dt><dd>{view.pluginId} · {view.instanceId}</dd>
        <dt>发布者</dt><dd>{view.publisher}</dd>
        <dt>操作</dt><dd><strong><bdi>{prompt.action.label}</bdi></strong> · {prompt.action.name}</dd>
      </dl>
      <div className="plugin-view-caption">插件提供的操作摘要 · 确认在 2 分钟内有效</div>
      <pre className="plugin-view-summary" tabIndex={0} aria-label="操作摘要">{prompt.summary}</pre>
    </Modal> : null}
  </>;
}

export default function PluginView({ target, targetName, pluginId, pluginName, instanceId, digest, onDiagnostics }: Props) {
  const [views, setViews] = useState<View[]>([]);
  const [selected, setSelected] = useState<View | null>(null);
  const [expanded, setExpanded] = useState(false);
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState('');
  const [refresh, setRefresh] = useState(0);
  const reopen = useRef<View | null>(null);
  const address = `${targetName} · ${target.remoteEndpoint || target.targetOrigin}`;

  useEffect(() => {
    const controller = new AbortController();
    const { signal } = controller;
    setLoading(true);
    setError('');
    pluginViewAPI(target).list(signal).then(items => {
      if (signal.aborted) return;
      const available = items.filter(item => item.pluginId === pluginId && item.instanceId === instanceId
        && (!digest || digest === item.digest));
      setViews(available);
      const previous = reopen.current;
      if (previous) {
        const next = available.find(item => item.contributionId === previous.contributionId
          && item.publisher === previous.publisher && item.digest === previous.digest);
        if (next) setSelected(next);
        else setError('原界面已更改或停用，请重新选择。');
      }
    }).catch(reason => {
      if (signal.aborted) return;
      setViews([]);
      setError(reason instanceof ViewError ? reason.message : '无法读取插件界面，请检查设备连接。');
    }).finally(() => {
      if (!signal.aborted) {
        reopen.current = null;
        setLoading(false);
      }
    });
    return () => controller.abort();
  }, [target, pluginId, instanceId, digest, refresh]);

  function reload(previous: View | null) {
    reopen.current = previous;
    setSelected(null);
    setRefresh(count => count + 1);
  }

  function diagnostics() {
    setSelected(null);
    onDiagnostics();
  }

  return <section className="plugin-view-list" aria-label="插件界面">
    <div className="plugin-view-row">
      <strong>插件界面</strong>
      <Button type="text" size="small" icon={<ReloadOutlined />} loading={loading} onClick={() => reload(null)}>刷新</Button>
    </div>
    {loading && views.length === 0 ? <div role="status"><Spin size="small" /> 正在读取可用界面…</div> : <>
      {error || !views.length ? <div role="status" className="plugin-view-caption">
        {error || '此实例当前没有可用的插件界面。'} <Button size="small" type="link" onClick={diagnostics}>查看诊断</Button>
      </div> : null}
      {views.map(view => <div key={view.id} className="plugin-view-row">
        <div><strong><bdi>{view.title}</bdi></strong><div className="plugin-view-caption">{view.contributionId}</div></div>
        <Button type="primary" icon={<ExpandOutlined />} onClick={() => { setExpanded(false); setSelected(view); }}>打开界面</Button>
      </div>)}
    </>}
    {selected ? <Modal open centered footer={null} closable={false} maskClosable={false} keyboard={false}
      className={`plugin-view-dialog${expanded ? ' plugin-view-expanded' : ''}`}
      width={expanded ? '100vw' : 'min(1280px, 96vw)'}
      title={<>
        <div className="plugin-view-row">
          <Button icon={<ArrowLeftOutlined />} onClick={() => reload(null)}>返回</Button>
          <div className="plugin-view-title"><bdi>{selected.title}</bdi> · {pluginName}</div>
          <Button icon={<AuditOutlined />} onClick={diagnostics}>诊断</Button>
          <Button icon={expanded ? <FullscreenExitOutlined /> : <FullscreenOutlined />}
            onClick={() => setExpanded(value => !value)}>{expanded ? '还原' : '放大'}</Button>
        </div>
        <div className="plugin-view-identity">
          <span>设备：{address}</span><span>发布者：{selected.publisher}</span>
        </div>
      </>}>
      <ViewSession view={selected} target={target} address={address} onReopen={() => reload(selected)} onDiagnostics={diagnostics} />
    </Modal> : null}
  </section>;
}
