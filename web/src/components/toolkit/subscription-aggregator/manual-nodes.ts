import type { AggregatorProbePort, AggregatorProbeResult, AggregatorSource, AggregatorSourceInput, AggregatorSourceNode } from './types';

/** 手动节点：节点库字段原样保存（protocol / name / server / port / 各协议字段）。 */
export type ManualNode = Record<string, unknown> & { protocol: string; name: string; server: string; port: number };

/** 手动节点存成一个本地订阅源，内容是本系统的中立 JSON（与 json 输出同一格式）。 */
export function parseManualContent(content: string | undefined): ManualNode[] | null {
  try {
    const document = JSON.parse(String(content || ''));
    if (!document || typeof document !== 'object' || Number(document.version) !== 1 || !Array.isArray(document.nodes)) return null;
    return document.nodes.filter((node: unknown) => node && typeof node === 'object' && typeof (node as ManualNode).protocol === 'string');
  } catch (_error) {
    return null;
  }
}

export function serializeManualNodes(nodes: ManualNode[]) {
  return `${JSON.stringify({ version: 1, nodes }, null, 2)}\n`;
}

type NodeAddress = Pick<ManualNode, 'protocol' | 'server' | 'port' | 'name'>;
const address = (node: NodeAddress) => JSON.stringify([node.protocol, String(node.server).trim().toLowerCase(), Number(node.port)]);
const namedAddress = (node: NodeAddress) => JSON.stringify([address(node), String(node.name || '').trim()]);
const nodeId = (node: ManualNode | AggregatorSourceNode) => typeof node.id === 'string' ? node.id.trim() : '';

function uniqueIndex<T>(nodes: T[], key: (node: T) => string) {
  const index = new Map<string, T | null>();
  for (const node of nodes) {
    const value = key(node);
    if (value) index.set(value, index.has(value) ? null : node);
  }
  return index;
}

/** 解析可能跳过部分手动行，不能按下标或地址的第一/最后一条认领节点库记录。 */
export function matchManualNodes(manual: ManualNode[], stored: AggregatorSourceNode[]) {
  const byId = uniqueIndex(stored, nodeId);
  const bySourceId = uniqueIndex(stored, (node) => node.sourceNodeId || node.id);
  const byAddress = uniqueIndex(stored, address);
  const byName = uniqueIndex(stored, namedAddress);
  const manualAddresses = uniqueIndex(manual, address);
  const manualNames = uniqueIndex(manual, namedAddress);
  const matches = manual.map((node) => {
    const id = nodeId(node);
    const key = address(node);
    const named = namedAddress(node);
    if (id) return bySourceId.get(id);
    if (manualNames.get(named) && byName.get(named)) return byName.get(named);
    return manualAddresses.get(key) && byAddress.get(key);
  });
  const claimed = uniqueIndex(matches.filter((item): item is AggregatorSourceNode => Boolean(item)), nodeId);
  return matches.map((match) => match && byId.get(match.id) && claimed.get(match.id) ? match : null);
}

/** 去掉空值（空串、空数组、undefined / null），保存的 JSON 只留填了的字段。 */
export function compactNode(node: Record<string, unknown>): ManualNode {
  const entries = Object.entries(node).filter(([, value]) => value !== undefined && value !== null && value !== ''
    && !(Array.isArray(value) && value.length === 0));
  return Object.fromEntries(entries) as ManualNode;
}

export const MANUAL_SOURCE_NAME = '手动节点';

/** 手动添加的节点追加到第一个手动节点源（内容是中立 JSON 的本地源）；还没有就新建一个。 */
export function manualNodeSaveInput(sources: Array<Pick<AggregatorSource, 'id' | 'name' | 'kind' | 'content' | 'revision'>>, node: ManualNode): AggregatorSourceInput {
  const target = sources.find((source) => source.kind === 'local' && parseManualContent(source.content) !== null);
  if (!target) return { name: MANUAL_SOURCE_NAME, kind: 'local', content: serializeManualNodes([node]) };
  return { id: target.id, revision: target.revision, name: target.name, kind: 'local', content: serializeManualNodes([...(parseManualContent(target.content) || []), node]) };
}

/** 新增（index 为 -1）或替换第 index 个节点。 */
export function upsertManualNode(nodes: ManualNode[], node: ManualNode, index = -1, storedId?: string) {
  if (index < 0 || index >= nodes.length) return [...nodes, node];
  return nodes.map((item, position) => {
    if (position !== index) return item;
    // 旧手动行没有源 ID。显式编辑时带回本源已匹配的 ID，名称和地址一起改也不换节点。
    const id = item.id || storedId;
    return id ? { ...node, id } : node;
  });
}

export function removeManualNode(nodes: ManualNode[], index: number) {
  return nodes.filter((_node, position) => position !== index);
}

const TLS_CANDIDATES = new Set(['trojan', 'vless', 'vmess', 'anytls', 'https']);

/**
 * 用探测结果预填表单：取第一个识别出协议的开放端口和它最可能的协议；TLS 端口打开 TLS，
 * 证书与地址不符（疑似 REALITY）时安全层选 reality、SNI 填证书上的网站。
 */
export function prefillFromProbe(result: Pick<AggregatorProbeResult, 'host'>, port: AggregatorProbePort, protocol = port.candidates[0]) {
  const node: Record<string, unknown> = { protocol, server: result.host, port: port.port, name: `${result.host}:${port.port}` };
  if (port.tls && TLS_CANDIDATES.has(protocol)) {
    node.tls = true;
    if (port.tls.sniMatch === false && port.tls.names.length) {
      node.sni = port.tls.names[0].replace(/^\*\./, 'www.');
      if (protocol === 'vless') node.security = 'reality';
    } else if (port.tls.sniMatch) {
      node.sni = result.host;
    }
    if (port.tls.alpn) node.alpn = [port.tls.alpn];
  }
  return compactNode(node);
}
