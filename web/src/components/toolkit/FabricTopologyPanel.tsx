import { useCallback, useEffect, useRef, useState } from 'react';
import { ReloadOutlined } from '@ant-design/icons';
import { Input, Popconfirm, Space, Switch, Tag } from 'antd';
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
export type Path = {
  ID: string;
  PathID?: string;
  Target: string;
  Service: string;
  Transport: string;
  Endpoint: string;
  Mode: string;
  EvidenceSource?: string;
  RelayBytes?: number;
  evidenceSource?: string;
  relayBytes?: number;
};
export type Snapshot = { ok: true; nodeId: string; publicKey: string; probeListen: string; clipboardListen?: string; discoveryState?: string; discoveryInterface?: string; p2p?: unknown; peers: Peer[]; paths: Path[] };

const AUTO_REFRESH_MS = 5000;

function isRemoteTarget() {
  return resolveActiveTransportTarget().isRemote;
}

function isSnapshot(value: unknown): value is Snapshot {
  if (!value || typeof value !== 'object') return false;
  const s = value as Partial<Snapshot>;
  return s.ok === true && typeof s.nodeId === 'string' && typeof s.publicKey === 'string' &&
    typeof s.probeListen === 'string' && Array.isArray(s.peers) && Array.isArray(s.paths);
}

function formatRelayBytes(value?: number): string {
  if (typeof value !== 'number' || !Number.isFinite(value) || value < 0) return '0 B';
  if (value < 1024) return `${value} B`;
  if (value < 1024 * 1024) return `${(value / 1024).toFixed(1)} KB`;
  return `${(value / (1024 * 1024)).toFixed(2)} MB`;
}

function pathEvidence(path: Path) {
  const pathId = path.PathID || path.ID;
  const mode = path.Mode || 'unknown';
  const transport = path.Transport || 'unknown';
  const evidenceSource = path.EvidenceSource || path.evidenceSource || 'configured';
  const relayBytes = typeof path.RelayBytes === 'number'
    ? path.RelayBytes
    : typeof path.relayBytes === 'number'
      ? path.relayBytes
      : undefined;
  return { pathId, mode, transport, evidenceSource, relayBytes };
}

const labels: Record<string, string> = { pending: '待确认', trusted: '已信任', revoked: '已撤销' };

export default function FabricTopologyPanel() {
  const [remote, setRemote] = useState(isRemoteTarget);
  const [autoRefresh, setAutoRefresh] = useState(false);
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
      setRemote(isRemoteTarget()); setSnapshot(null); setBusy(false); setNote('');
      setPublicKey(''); setSelected(''); setFingerprint('');
      setPathId(''); setEndpoint(''); setTargetNode(''); setProbeResult('');
    });
    return () => { unsubscribe(); generation.current++; controller.current?.abort(); };
  }, []);

  const request = useCallback(async (op: string, input?: Record<string, unknown>, silent = false) => {
    if (controller.current) return;
    const seq = generation.current;
    const target = resolveActiveTransportTarget();
    const abort = new AbortController();
    controller.current = abort;
    if (!silent) {
      setBusy(true);
      setNote('');
      setProbeResult('');
    }
    const call = async (name: string, body?: Record<string, unknown>) => {
      if (seq !== generation.current) throw new Error('管理目标已变化');
      const response = await fetchAuthorizedWebUiResource('/v1/management/network-fabric/' + name, {
        method: body ? 'POST' : 'GET',
        headers: body ? { 'Content-Type': 'application/json' } : undefined,
        body: body ? JSON.stringify(body) : undefined,
        cache: 'no-store', credentials: 'omit', redirect: 'error', signal: abort.signal
      }, target);
      if (response.status === 404) throw new Error('Fabric 未启用或此 Server 尚未支持');
      if (!response.ok) throw new Error('操作未通过（HTTP ' + response.status + '），请检查管理权限及输入');
      return response.json() as Promise<unknown>;
    };
    try {
      const result = await call(op, input);
      const next = op === 'snapshot' ? result : await call('snapshot');
      if (!isSnapshot(next)) throw new Error('Fabric 返回了无法识别的状态');
      if (seq !== generation.current) return;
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
        if (!silent) {
          // Never use old trust or path data to make decisions after a failed explicit refresh.
          setSnapshot(null);
        }
      }
    } finally {
      if (controller.current === abort) {
        controller.current = null;
        if (!silent) setBusy(false);
      }
    }
  }, []);

  useEffect(() => {
    if (!autoRefresh) return undefined;
    if (!snapshot) void request('snapshot');
    const timer = window.setInterval(() => {
      if (document.visibilityState === 'visible') {
        void request('snapshot', undefined, true);
      }
    }, AUTO_REFRESH_MS);
    return () => window.clearInterval(timer);
  }, [autoRefresh, request, snapshot]);

  const pending = snapshot?.peers.find(p => p.Node === selected && p.State === 'pending');
  return (
    <SectionCard title="Network Fabric · 节点与路径" extra={
      <Space size={8}>
        <Tag bordered={false} color={remote ? 'processing' : 'default'}>
          {remote ? '远端控制面' : '当前 Server'}
        </Tag>
        <label className="fabric-auto-refresh">
          <Switch size="small" checked={autoRefresh} onChange={setAutoRefresh} />
          <span>自动刷新</span>
        </label>
        <Button size="small" icon={<ReloadOutlined />} loading={busy} onClick={() => void request('snapshot')}>
          读取拓扑
        </Button>
      </Space>
    }>
      {!snapshot && !note ? <InlineNote>按需读取已登记节点和路径；配置不代表实际可达。</InlineNote> : null}
      {note ? <InlineNote tone="warning">{note}</InlineNote> : null}
      {snapshot ? <div className="fabric-topology">
        <dl className="fabric-identity">
          <dt>节点 Node ID</dt><dd><code>{snapshot.nodeId}</code></dd>
          <dt>节点公钥</dt><dd><code>{snapshot.publicKey}</code></dd>
          <dt>探针监听</dt><dd>{snapshot.probeListen || '未启用'}</dd>
        </dl>
        <h3>节点信任</h3>
        {snapshot.peers.length === 0 ? <p>没有已登记节点</p> : snapshot.peers.map(peer => (
          <div className="fabric-record" key={peer.Node}>
            <code>{peer.Node}</code>
            <span>{labels[peer.State] || peer.State} · Epoch {peer.Epoch}</span>
            {peer.State === 'pending' ? <Button size="small" disabled={busy} onClick={() => { setSelected(peer.Node); setFingerprint(''); }}>确认配对</Button> : null}
            {peer.State !== 'revoked' ? <Popconfirm title="撤销该节点信任？" description="已有认证通道会关闭。" onConfirm={() => void request('revoke', { nodeId: peer.Node, epoch: peer.Epoch })}>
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
        {snapshot.paths.length === 0 ? <p>暂无路径</p> : snapshot.paths.map(path => {
          const ev = pathEvidence(path);
          return (
            <div className="fabric-record" key={path.ID}>
              <strong>{ev.pathId}</strong>
              <code>{path.Endpoint}</code>
              <Tag bordered={false}>PathID: {ev.pathId}</Tag>
              <Tag bordered={false} color={ev.mode.includes('direct') ? 'success' : 'default'}>Mode: {ev.mode}</Tag>
              <Tag bordered={false}>Transport: {ev.transport}</Tag>
              <Tag bordered={false}>Evidence: {ev.evidenceSource}</Tag>
              {ev.relayBytes !== undefined ? <Tag bordered={false}>Relay: {formatRelayBytes(ev.relayBytes)}</Tag> : null}
              <span>{path.Service}</span>
              <code>{path.Target}</code>
              <Button size="small" disabled={busy || !['tcp', 'lan'].includes(path.Transport) || path.Service !== 'fabric-probe' || !snapshot.peers.some(p => p.Node === path.Target && p.State === 'trusted')} onClick={() => void request('probe', { pathId: path.ID })}>认证探测</Button>
              <Popconfirm title="删除该候选路径？" onConfirm={() => void request('path-remove', { pathId: path.ID })}><Button danger size="small" disabled={busy}>删除</Button></Popconfirm>
            </div>
          );
        })}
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
