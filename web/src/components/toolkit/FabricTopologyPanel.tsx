import { useEffect, useRef, useState } from 'react';
import { ReloadOutlined } from '@ant-design/icons';
import { Input, Popconfirm } from 'antd';
import Button from '@/components/ui/AppButton';
import InlineNote from '@/components/ui/InlineNote';
import SectionCard from '@/components/ui/SectionCard';
import {
  fetchAuthorizedWebUiResource, resolveActiveTransportTarget, subscribeTransportTargetChange
} from '@/services/webui-auth-transport';
import './FabricTopologyPanel.css';
import FabricOperations from './FabricOperations';
import FabricConnectionPool from './FabricConnectionPool';
import FabricTransferJobs from './FabricTransferJobs';
import FabricSessionDashboard from './FabricSessionDashboard';

export type Peer = { Node: string; State: string; Epoch: number; AllowedServices: Record<string, boolean> | null };
export type Path = { ID: string; Target: string; Service: string; Transport: string; Endpoint: string; Mode: string };
export type Snapshot = { ok: true; nodeId: string; publicKey: string; probeListen: string; clipboardListen?: string; discoveryState?: string; discoveryInterface?: string; p2p?: unknown; peers: Peer[]; paths: Path[] };

function localScope() {
  const t = resolveActiveTransportTarget();
  // Do not send local management credentials via the remote profile or proxy.
  return !t.isRemote && ['127.0.0.1', '[::1]'].includes(window.location.hostname);
}
function isSnapshot(value: unknown): value is Snapshot {
  if (!value || typeof value !== 'object') return false;
  const s = value as Partial<Snapshot>;
  return s.ok === true && typeof s.nodeId === 'string' && typeof s.publicKey === 'string' &&
    typeof s.probeListen === 'string' && Array.isArray(s.peers) && Array.isArray(s.paths);
}
const labels: Record<string, string> = { pending: '待确认', trusted: '已信任', revoked: '已撤销' };

export default function FabricTopologyPanel() {
  const [local, setLocal] = useState(localScope);
  const [snapshot, setSnapshot] = useState<Snapshot | null>(null);
  const [readAt, setReadAt] = useState(0);
  const [note, setNote] = useState('');
  const [busy, setBusy] = useState(false);
  const [publicKey, setPublicKey] = useState('');
  const [selected, setSelected] = useState('');
  const [fingerprint, setFingerprint] = useState('');
  const controller = useRef<AbortController | null>(null);
  const generation = useRef(0);
  const [pathId, setPathId] = useState('');
  const [endpoint, setEndpoint] = useState('');
  const [targetNode, setTargetNode] = useState('');
  const [probeResult, setProbeResult] = useState('');

  useEffect(() => {
    const unsubscribe = subscribeTransportTargetChange(() => {
      generation.current++;
      controller.current?.abort();
      controller.current = null;
      setLocal(localScope()); setSnapshot(null); setBusy(false); setNote('');
      setPublicKey(''); setSelected(''); setFingerprint('');
      setPathId(''); setEndpoint(''); setTargetNode(''); setProbeResult('');
    });
    return () => { unsubscribe(); generation.current++; controller.current?.abort(); };
  }, []);

  const request = async (op: string, input?: Record<string, unknown>) => {
    if (!localScope() || controller.current) return;
    const seq = generation.current;
    const target = resolveActiveTransportTarget();
    const abort = new AbortController();
    controller.current = abort; setBusy(true); setNote(''); setProbeResult('');
    const call = async (name: string, body?: Record<string, unknown>) => {
      if (!localScope() || seq !== generation.current) throw new Error('管理目标已变化');
      const response = await fetchAuthorizedWebUiResource('/v1/management/network-fabric/' + name, {
        method: body ? 'POST' : 'GET',
        headers: body ? { 'Content-Type': 'application/json' } : undefined,
        body: body ? JSON.stringify(body) : undefined,
        cache: 'no-store', credentials: 'omit', redirect: 'error', signal: abort.signal
      }, target);
      if (response.status === 404) throw new Error('Fabric 未启用或此 Server 尚未支持');
      if (!response.ok) throw new Error('操作未通过（HTTP ' + response.status + '），请检查本机权限及输入');
      return response.json() as Promise<unknown>;
    };
    try {
      const result = await call(op, input);
      const next = op === 'snapshot' ? result : await call('snapshot');
      if (!isSnapshot(next)) throw new Error('Fabric 返回了无法识别的状态');
      if (seq !== generation.current || !localScope()) return;
      setSnapshot(next); setReadAt(Date.now());
      if (op === 'pair-begin') setPublicKey('');
      if (op === 'pair-confirm') { setFingerprint(''); setSelected(''); }
      if (op === 'path-add' || op === 'path-add-lan') { setPathId(''); setEndpoint(''); setTargetNode(''); }
      if (op === 'probe') {
        const ms = (result as { connectionAndProbeMs?: number }).connectionAndProbeMs;
        setProbeResult('认证探针成功' + (typeof ms === 'number' ? ' · ' + ms + ' ms（连接与挑战总耗时）' : ''));
      }
    } catch (error) {
      if (seq === generation.current && !abort.signal.aborted) {
        setNote(error instanceof Error ? error.message : 'Fabric 请求失败');
        // Never use old trust or path data to make decisions after a failed refresh.
        setSnapshot(null);
      }
    } finally {
      if (controller.current === abort) { controller.current = null; setBusy(false); }
    }
  };

  const pending = snapshot?.peers.find(p => p.Node === selected && p.State === 'pending');
  return (
    <SectionCard title="Network Fabric · 节点与路径" extra={
      <Button size="small" icon={<ReloadOutlined />} loading={busy} disabled={!local} onClick={() => void request('snapshot')}>读取本机拓扑</Button>
    }>
      {!local ? <InlineNote>仅支持直接访问字面回环地址的本机 Server；远端配置不发送管理请求。</InlineNote> : null}
      {local && !snapshot && !note ? <InlineNote>按需读取已登记节点和路径；配置不代表实际可达。</InlineNote> : null}
      {note ? <InlineNote tone="warning">{note}</InlineNote> : null}
      {local && snapshot ? <div className="fabric-topology">
        <dl className="fabric-identity">
          <dt>本机 Node ID</dt><dd><code>{snapshot.nodeId}</code></dd>
          <dt>本机公钥</dt><dd><code>{snapshot.publicKey}</code></dd>
          <dt>探针监听</dt><dd>{snapshot.probeListen || '未启用'}</dd>
        </dl>
        <h3>节点信任</h3>
        {snapshot.peers.length === 0 ? <p>没有已登记节点</p> : snapshot.peers.map(peer => (
          <div className="fabric-record" key={peer.Node}>
            <code>{peer.Node}</code>
            <span>{labels[peer.State] || peer.State} · Epoch {peer.Epoch}</span>
            {peer.State === 'pending' ? <Button size="small" disabled={busy} onClick={() => { setSelected(peer.Node); setFingerprint(''); }}>确认配对</Button> : null}
            {peer.State !== 'revoked' ? <Popconfirm title="撤销该节点信任？" description="已有本机认证通道会关闭。" onConfirm={() => void request('revoke', { nodeId: peer.Node, epoch: peer.Epoch })}>
              <Button danger size="small" disabled={busy}>撤销</Button>
            </Popconfirm> : null}
          </div>
        ))}
        <div className="fabric-controls">
          <Input aria-label="目标设备公钥" placeholder="目标设备 Base64 公钥" value={publicKey} maxLength={128} onChange={e => setPublicKey(e.target.value)} disabled={busy} />
          <Button disabled={busy || !publicKey.trim()} onClick={() => void request('pair-begin', { publicKey: publicKey.trim() })}>登记待配对</Button>
        </div>
        {pending ? <div className="fabric-confirm">
          <InlineNote tone="warning">通过独立渠道核验对端完整 Node ID 后输入。仅授权 fabric-probe。</InlineNote>
          <code>{pending.Node}</code>
          <Input aria-label="独立核验的完整 Node ID" value={fingerprint} maxLength={71} onChange={e => setFingerprint(e.target.value)} disabled={busy} />
          <Button type="primary" disabled={busy || fingerprint.trim() !== pending.Node} onClick={() => void request('pair-confirm', { nodeId: pending.Node, confirmedNodeId: fingerprint.trim(), epoch: pending.Epoch })}>确认信任</Button>
        </div> : null}
        <h3>已登记路径（不代表在线）</h3>
        {snapshot.paths.length === 0 ? <p>暂无路径</p> : snapshot.paths.map(path => (
          <div className="fabric-record" key={path.ID}>
            <strong>{path.ID}</strong><code>{path.Endpoint}</code><span>{path.Mode} · {path.Service}</span>
            <code>{path.Target}</code>
            <Button size="small" disabled={busy || !['tcp', 'lan'].includes(path.Transport) || path.Service !== 'fabric-probe' || !snapshot.peers.some(p => p.Node === path.Target && p.State === 'trusted')} onClick={() => void request('probe', { pathId: path.ID })}>认证探测</Button>
            <Popconfirm title="删除该候选路径？" onConfirm={() => void request('path-remove', { pathId: path.ID })}><Button danger size="small" disabled={busy}>删除</Button></Popconfirm>
          </div>
        ))}
        <div className="fabric-controls">
          <Input aria-label="路径 ID" placeholder="路径 ID" value={pathId} maxLength={96} onChange={e => setPathId(e.target.value)} disabled={busy} />
          <Input aria-label="已信任目标 Node ID" placeholder="已信任目标 Node ID" value={targetNode} maxLength={71} onChange={e => setTargetNode(e.target.value)} disabled={busy} />
          <Input aria-label="私有 IP 和端口" placeholder="私有 IP:端口" value={endpoint} maxLength={100} onChange={e => setEndpoint(e.target.value)} disabled={busy} />
          <Button disabled={busy || !pathId.trim() || !endpoint.trim() || !snapshot.peers.some(p => p.Node === targetNode.trim() && p.State === 'trusted')} onClick={() => void request('path-add', { pathId: pathId.trim(), nodeId: targetNode.trim(), endpoint: endpoint.trim() })}>登记 TCP 探针路径</Button>
        </div>
        {probeResult ? <InlineNote tone="success">{probeResult}</InlineNote> : null}
        <FabricSessionDashboard key={snapshot.nodeId} nodeId={snapshot.nodeId} busy={busy} />
        <FabricConnectionPool p2p={snapshot.p2p} readAt={readAt} />
        <FabricTransferJobs key={snapshot.nodeId} nodeId={snapshot.nodeId} p2p={snapshot.p2p} busy={busy} />
        <FabricOperations snapshot={snapshot} busy={busy} refresh={() => request('snapshot')} />
      </div> : null}
    </SectionCard>
  );
}
