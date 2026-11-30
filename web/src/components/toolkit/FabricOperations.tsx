import { useEffect, useRef, useState } from 'react';
import { Input, Popconfirm, Select } from 'antd';
import Button from '@/components/ui/AppButton';
import InlineNote from '@/components/ui/InlineNote';
import { fetchAuthorizedWebUiResource, resolveActiveTransportTarget, subscribeTransportTargetChange } from '@/services/webui-auth-transport';
import type { Snapshot } from './FabricTopologyPanel';

type Candidate = { nodeId: string; publicKey: string; endpoint: string; observedAt: string };
type Watch = { pathId: string; state: string; intervalSeconds: number; samples: number; last?: { outcome: string; observedAt: string } };
type Clip = { id: string; preview: string; kind: string; byteSize: number; materialized: boolean };
type Props = { snapshot: Snapshot; busy: boolean; refresh: () => Promise<void> };
function localScope() {
  return !resolveActiveTransportTarget().isRemote && ['127.0.0.1', '[::1]'].includes(window.location.hostname);
}
export default function FabricOperations({ snapshot, busy, refresh }: Props) {
  const [working, setWorking] = useState(false);
  const [note, setNote] = useState('');
  const [found, setFound] = useState<Candidate[]>([]);
  const [watches, setWatches] = useState<Watch[]>([]);
  const [clips, setClips] = useState<Clip[]>([]);
  const [node, setNode] = useState('');
  const [fingerprint, setFingerprint] = useState('');
  const [pathId, setPathId] = useState('');
  const [endpoint, setEndpoint] = useState('');
  const [watchPath, setWatchPath] = useState('');
  const [interval, setInterval] = useState('10');
  const [itemId, setItemId] = useState('');
  const [sendPath, setSendPath] = useState('');
  const abortRef = useRef<AbortController | null>(null);
  const generation = useRef(0);
  const [valid, setValid] = useState(localScope);
  useEffect(() => {
    const reset = () => {
      generation.current++;
      abortRef.current?.abort(); abortRef.current = null;
      setValid(localScope()); setWorking(false); setNote('');
      setFound([]); setWatches([]); setClips([]);
      setNode(''); setFingerprint(''); setPathId(''); setEndpoint('');
      setWatchPath(''); setItemId(''); setSendPath('');
    };
    const stop = subscribeTransportTargetChange(reset);
    return () => { stop(); generation.current++; abortRef.current?.abort(); };
  }, []);
  const disabled = busy || working || !valid;
  const run = async (op: string, body?: Record<string, unknown>) => {
    if (disabled || !localScope() || abortRef.current) return;
    const seq = generation.current;
    const target = resolveActiveTransportTarget();
    const abort = new AbortController();
    abortRef.current = abort; setWorking(true); setNote('');
    const call = async (name: string, data?: Record<string, unknown>, clipboard = false) => {
      if (seq !== generation.current || !localScope()) throw new Error('管理目标已变化');
      const prefix = clipboard ? '/v1/management/webui/clipboard/' : '/v1/management/network-fabric/';
      const response = await fetchAuthorizedWebUiResource(prefix + name, {
        method: data ? 'POST' : 'GET', headers: data ? { 'Content-Type': 'application/json' } : undefined,
        body: data ? JSON.stringify(data) : undefined, cache: 'no-store', credentials: 'omit', redirect: 'error', signal: abort.signal
      }, target);
      if (!response.ok) throw new Error('操作未通过（HTTP ' + response.status + '）');
      return await response.json();
    };
    try {
      if (op === 'discover') setFound([]);
      if (op === 'health') setWatches([]);
      if (op === 'items') { setClips([]); setItemId(''); }
      const result = await call(op, body, op === 'items');
      if (seq !== generation.current || !localScope()) return;
      if (op === 'discover') {
        setFound(Array.isArray(result.candidates) ? result.candidates : []);
        setNote('扫描完成：发现结果不是信任或在线证明。');
      } else if (op === 'items') {
        const rows = Array.isArray(result.items) ? result.items : [];
        setClips(rows.filter((v: Clip) => v.kind === 'text' && v.materialized && v.byteSize > 0 && v.byteSize <= 65536));
      } else if (op === 'health' || op === 'health-start' || op === 'health-stop') {
        const state = op === 'health' ? result : await call('health');
        if (seq === generation.current && localScope()) setWatches(Array.isArray(state.watches) ? state.watches : []);
      } else {
        if (op === 'clipboard-send') { setNote('接收端已确认入库。'); setItemId(''); }
        else { await refresh(); if (seq === generation.current && localScope()) setNote('操作已提交，请核对最新拓扑。'); }
      }
    } catch (error) {
      if (seq === generation.current && !abort.signal.aborted) {
        setNote(error instanceof Error ? error.message : '操作失败');
        setWatches([]); setFound([]); setClips([]); setItemId('');
      }
    } finally { if (abortRef.current === abort) { abortRef.current = null; setWorking(false); } }
  };
  const trusted = snapshot.peers.filter(p => p.State === 'trusted');
  const peer = trusted.find(p => p.Node === node);
  const probePaths = snapshot.paths.filter(p => p.Transport === 'tcp' && p.Service === 'fabric-probe' && trusted.some(t => t.Node === p.Target && t.AllowedServices?.['fabric-probe']));
  const clipPaths = snapshot.paths.filter(p => p.Transport === 'tcp' && p.Service === 'clipboard-text' && trusted.some(t => t.Node === p.Target && t.AllowedServices?.['clipboard-text']));
  const selectedClip = clips.find(c => c.id === itemId);
  const selectedPath = clipPaths.find(p => p.ID === sendPath);
  if (!valid) return null;
  return <div className="fabric-topology">
    <h3>LAN 设备发现</h3>
    <InlineNote>公告仅包含签名设备身份，不代表信任或在线。{snapshot.discoveryState || 'disabled'} · {snapshot.discoveryInterface || '未配置网卡'}</InlineNote>
    <div className="fabric-controls"><Button disabled={disabled || !snapshot.discoveryInterface} onClick={() => void run('discover', {})}>扫描局域网</Button></div>
    {found.map(v => <div className="fabric-record" key={v.nodeId}>
      <code>{v.nodeId}</code><code>{v.endpoint}</code><span>公告时间 {new Date(v.observedAt).toLocaleTimeString()}</span>
      <Button size="small" disabled={disabled || snapshot.peers.some(p => p.Node === v.nodeId) || Date.now() - Date.parse(v.observedAt) > 15000} onClick={() => void run('pair-begin', { publicKey: v.publicKey })}>登记待配对</Button>
      <Button size="small" disabled={disabled || !trusted.some(p => p.Node === v.nodeId)} onClick={() => { setNode(v.nodeId); setEndpoint(v.endpoint); }}>选择已信任候选</Button>
    </div>)}
    <div className="fabric-controls">
      <Select aria-label="已信任设备" placeholder="已信任设备" value={node || undefined} onChange={v => { setNode(v); setFingerprint(''); setEndpoint(''); }} options={trusted.map(p => ({ value: p.Node, label: p.Node }))} disabled={disabled} style={{ minWidth: 160, flex: '1 1 180px' }} />
      <Input aria-label="业务路径 ID" placeholder="路径 ID" value={pathId} onChange={e => setPathId(e.target.value)} maxLength={96} disabled={disabled} />
      <Input aria-label="业务路径地址" placeholder="目标 IP:端口" value={endpoint} onChange={e => setEndpoint(e.target.value)} maxLength={100} disabled={disabled} />
      <Button disabled={disabled || !peer || !pathId.trim() || !endpoint.trim() || !snapshot.discoveryInterface} onClick={() => void run('path-add-lan', { nodeId: node, pathId: pathId.trim(), endpoint: endpoint.trim() })}>登记 LAN 探针路径</Button>
    </div>
    <h3>持续健康监测</h3>
    <div className="fabric-controls">
      <Select aria-label="监测路径" placeholder="选择 TCP 探针路径" value={watchPath || undefined} onChange={setWatchPath} options={probePaths.map(p => ({ value: p.ID, label: p.ID }))} disabled={disabled} style={{ minWidth: 160 }} />
      <Input aria-label="监测间隔秒数" value={interval} onChange={e => setInterval(e.target.value)} disabled={disabled} />
      <Button disabled={disabled || !probePaths.some(p => p.ID === watchPath) || !Number.isInteger(Number(interval)) || Number(interval) < 5 || Number(interval) > 600} onClick={() => void run('health-start', { pathId: watchPath, intervalSeconds: Number(interval) })}>开始监测</Button>
      <Button disabled={disabled} onClick={() => void run('health')}>刷新监测状态</Button>
    </div>
    {watches.map(w => <div className="fabric-record" key={w.pathId}>
      <strong>{w.pathId}</strong><span>{w.state} · {w.samples} 次</span>
      {w.last ? <span>{w.last.outcome} · {new Date(w.last.observedAt).toLocaleTimeString()}（历史采样）</span> : null}
      <Button size="small" disabled={disabled} onClick={() => void run('health-stop', { pathId: w.pathId })}>停止监测</Button>
    </div>)}
    <h3>Clipboard · 单条文本发送</h3>
    <InlineNote>仅发送明确选择的本机历史文本，接收端只入库，不自动粘贴。{snapshot.clipboardListen || '服务未启用'}</InlineNote>
    {snapshot.clipboardListen ? <>
      <div className="fabric-controls">
        <Input aria-label="Clipboard 独立核验 Node ID" placeholder="独立核验完整 Node ID" value={fingerprint} onChange={e => setFingerprint(e.target.value)} maxLength={71} disabled={disabled} />
        <Button disabled={disabled || !peer || fingerprint.trim() !== node || !!peer.AllowedServices?.['clipboard-text']} onClick={() => void run('clipboard-authorize', { nodeId: node, confirmedNodeId: fingerprint.trim(), epoch: peer?.Epoch, clipboardText: true })}>授权 Clipboard 文本</Button>
        <Button disabled={disabled || !peer?.AllowedServices?.['clipboard-text'] || !pathId.trim() || !endpoint.trim()} onClick={() => void run('clipboard-path-add', { nodeId: node, pathId: pathId.trim(), endpoint: endpoint.trim() })}>登记 Clipboard 路径</Button>
      </div>
      <div className="fabric-controls">
        <Button disabled={disabled} onClick={() => void run('items')}>读取本机文本历史</Button>
        <Select aria-label="发送文本历史" placeholder="选择一条文本历史" value={itemId || undefined} onChange={setItemId} options={clips.map(c => ({ value: c.id, label: c.preview || c.id }))} disabled={disabled} style={{ minWidth: 160, flex: '1 1 180px' }} />
        <Select aria-label="发送路径" placeholder="选择 Clipboard 路径" value={sendPath || undefined} onChange={setSendPath} options={clipPaths.map(p => ({ value: p.ID, label: p.ID }))} disabled={disabled} style={{ minWidth: 160 }} />
        <Popconfirm title="发送所选文本到目标设备？" description={selectedPath ? selectedPath.Target + ' · ' + selectedPath.Endpoint + ' · ' + (selectedClip?.byteSize || 0) + ' bytes' : ''} disabled={disabled || !selectedClip || !selectedPath} onConfirm={() => { if (selectedPath && selectedClip) void run('clipboard-send', { pathId: selectedPath.ID, nodeId: selectedPath.Target, endpoint: selectedPath.Endpoint, itemId: selectedClip.id, confirmSend: true }); }}>
          <Button type="primary" disabled={disabled || !selectedClip || !selectedPath}>发送选中文本</Button>
        </Popconfirm>
      </div>
    </> : null}
    {note ? <InlineNote>{note}</InlineNote> : null}
  </div>;
}
